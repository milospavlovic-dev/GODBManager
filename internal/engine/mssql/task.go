package mssql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"godbmanager/internal/engine"
)

// Maintenance tasks (ADR-0019). A script goes over its databases with a
// cursor, goes on after a database that failed, and fails at the end.

var (
	_ engine.TaskScripter   = (*server)(nil)
	_ engine.ProgressReader = (*server)(nil)
)

// TaskScript implements engine.TaskScripter.
func (*server) TaskScript(t engine.Task) (string, error) { return taskScript(t) }

func taskScript(t engine.Task) (string, error) {
	switch t.Kind {
	case engine.TaskCheckDB:
		return checkDBScript(t)
	case engine.TaskBackup:
		return backupScript(t)
	case engine.TaskIndexes:
		return indexScript(t)
	case engine.TaskCleanup:
		return cleanupScript(t)
	case engine.TaskSQL:
		return sqlScript(t)
	}
	return "", errors.New("unknown task")
}

// sqlScript is a script of the user as one batch: a step of SQL Server Agent
// does not know GO. A database that is not there ends the batch at USE.
func sqlScript(t engine.Task) (string, error) {
	o := t.SQL
	if o == nil {
		return "", errors.New("unknown task")
	}
	if o.Name == "" || o.Name != oneLine(strings.TrimSpace(o.Name)) || len([]rune(o.Name)) > 100 {
		return "", errors.New("Enter a name for the step, of up to 100 characters.")
	}
	if o.Database == "" {
		return "", errors.New("Choose the database.")
	}
	if strings.TrimSpace(o.Text) == "" {
		return "", errors.New("Enter the T-SQL of the step.")
	}
	if goLine.MatchString(o.Text) {
		return "", errors.New("SQL Server Agent does not know GO. Put each batch in a step of its own.")
	}
	return "USE " + quoteName(o.Database) + ";\n" + o.Text, nil
}

var goLine = regexp.MustCompile(`(?im)^[ \t]*GO([ \t]+[0-9]+)?[ \t]*;?[ \t\r]*$`)

func checkDBScript(t engine.Task) (string, error) {
	o := t.CheckDB
	switch {
	case o.PhysicalOnly && (o.Extended || o.DataPurity):
		return "", errors.New("PHYSICAL_ONLY leaves out the logical checks, so it cannot be combined with EXTENDED_LOGICAL_CHECKS or DATA_PURITY.")
	case o.NoIndex && o.Extended:
		return "", errors.New("NOINDEX leaves out the indexes that EXTENDED_LOGICAL_CHECKS is for.")
	case o.MaxDOP < 0 || o.MaxDOP > 32767:
		return "", errors.New("MAXDOP must be from 0 to 32767.")
	}
	with := []string{"NO_INFOMSGS", "ALL_ERRORMSGS"}
	for _, x := range []struct {
		on   bool
		text string
	}{{o.PhysicalOnly, "PHYSICAL_ONLY"}, {o.Extended, "EXTENDED_LOGICAL_CHECKS"}, {o.DataPurity, "DATA_PURITY"}, {o.TabLock, "TABLOCK"},
		{o.MaxDOP > 0, "MAXDOP = " + strconv.Itoa(o.MaxDOP)}} {
		if x.on {
			with = append(with, x.text)
		}
	}
	noIndex := ""
	if o.NoIndex {
		noIndex = ", NOINDEX"
	}
	return forDatabases(t.Databases, dbLoop{title: "Check Database Integrity", what: "DBCC CHECKDB",
		// TRY ... CATCH would hide the errors DBCC finds and never get to CATCH.
		body: `    SET @sql = N'DBCC CHECKDB (' + QUOTENAME(@db) + N'` + noIndex + `) WITH ` + strings.Join(with, ", ") + `;';
    EXEC sys.sp_executesql @sql;
    SET @error = @@ERROR;
`})
}

// dbLoop is work on several databases.
type dbLoop struct {
	title   string
	what    string // the statement, for messages
	declare string // more variables
	skip    string // WHEN ... THEN N'why' for databases d the work is not for
	body    string // has the name in @db and the time in @start, and leaves 0 in @error when all went well
}

// skipSecondary leaves out what an availability group only copies here: the
// work is for the primary, where the same plan does it.
const skipSecondary = "            WHEN sys.fn_hadr_is_primary_replica(d.name) = 0 THEN N'here it is a secondary copy of an availability group'\n"

// forDatabases writes a script that does the work for each database of the
// set. A database that cannot take part is skipped, but one that was chosen
// by name is a failure.
func forDatabases(set engine.DatabaseSet, x dbLoop) (string, error) {
	const system = "(N'master', N'model', N'msdb')"
	names := make([]string, 0, len(set.Names))
	for _, n := range set.Names {
		if n == "" || len([]rune(n)) > 128 {
			return "", errors.New("A database name is not valid.")
		}
		names = append(names, nstr(n))
	}
	var where string
	switch set.Mode {
	case engine.SetAll:
		where = "d.name <> N'tempdb'"
	case engine.SetSystem:
		where = "d.name IN " + system
	case engine.SetUser:
		where = "d.database_id > 4"
	case engine.SetList, engine.SetExcept:
		if len(names) == 0 {
			return "", errors.New("Choose at least one database.")
		}
		where = "d.name IN (" + strings.Join(names, ", ") + ")"
		if set.Mode == engine.SetExcept {
			where = "d.database_id > 4\n   AND d.name NOT IN (" + strings.Join(names, ", ") + ")"
		}
	default:
		return "", errors.New("Choose the databases.")
	}

	var w strings.Builder
	fmt.Fprintf(&w, `-- %s
SET NOCOUNT ON;
SET XACT_ABORT OFF;
DECLARE @db sysname, @skip nvarchar(200), @sql nvarchar(max), @error int, @seconds int, @start datetime2(3),
        @done int = 0, @failed nvarchar(max) = N'';
%s
`, x.title, x.declare)
	unavailable := "        RAISERROR(N'%s: skipped, %s.', 0, 1, @db, @skip) WITH NOWAIT;\n"
	if set.Mode == engine.SetList {
		unavailable = "        RAISERROR(N'%s: %s.', 16, 1, @db, @skip) WITH NOWAIT;\n        SET @failed += N', ' + @db;\n"
		w.WriteString("-- A database that was chosen must be there.\nSELECT @failed += N', ' + n.name\n  FROM (VALUES (" + strings.Join(names, "), (") + ")) AS n (name)\n" +
			" WHERE DB_ID(n.name) IS NULL;\nIF @failed <> N''\nBEGIN\n    SET @sql = STUFF(@failed, 1, 2, N'');\n    RAISERROR(N'Not found: %s', 16, 1, @sql) WITH NOWAIT;\nEND;\n\n")
	}
	fmt.Fprintf(&w, `DECLARE databases CURSOR LOCAL STATIC READ_ONLY FORWARD_ONLY FOR
SELECT d.name,
       CASE WHEN d.state <> 0 OR COALESCE(HAS_DBACCESS(d.name), 0) = 0 THEN N'the database is not available'
%s       END
  FROM sys.databases AS d
 WHERE d.source_database_id IS NULL -- not a snapshot
   AND %s
 ORDER BY d.name;
OPEN databases;
FETCH NEXT FROM databases INTO @db, @skip;
WHILE @@FETCH_STATUS = 0
BEGIN
    IF @skip IS NOT NULL
    BEGIN
%s        FETCH NEXT FROM databases INTO @db, @skip;
        CONTINUE;
    END;
    RAISERROR(N'%%s: %s', 0, 1, @db) WITH NOWAIT;
    SELECT @start = SYSDATETIME(), @error = 0;
%s    SELECT @done += 1, @seconds = DATEDIFF(second, @start, SYSDATETIME());
    IF @error = 0
        RAISERROR(N'%%s: done in %%d s', 0, 1, @db, @seconds) WITH NOWAIT;
    ELSE
    BEGIN
        RAISERROR(N'%%s: failed with error %%d after %%d s', 0, 1, @db, @error, @seconds) WITH NOWAIT;
        SET @failed += N', ' + @db;
    END;
    FETCH NEXT FROM databases INTO @db, @skip;
END;
CLOSE databases;
DEALLOCATE databases;

IF @failed <> N''
BEGIN
    SET @failed = STUFF(@failed, 1, 2, N'');
    RAISERROR(N'%s failed for: %%s', 16, 1, @failed);
END
ELSE
    RAISERROR(N'%s: %%d database(s), no errors.', 0, 1, @done) WITH NOWAIT;
`, x.skip, where, unavailable, x.what, x.body, x.what, x.what)
	return w.String(), nil
}

// Progress implements engine.ProgressReader.
func (s *server) Progress(ctx context.Context, sessionID string) (int, error) {
	id, err := strconv.Atoi(sessionID)
	if err != nil {
		return 0, err
	}
	var p sql.NullFloat64
	err = s.meta.QueryRowContext(ctx, `SELECT MAX(percent_complete) FROM sys.dm_exec_requests WHERE session_id = @p1`, id).Scan(&p)
	return int(p.Float64), serverErrorOrNil(err)
}
