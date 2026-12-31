package mssql

import (
	"context"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"strings"
	"time"

	"godbmanager/internal/engine"
)

//go:embed queries/drop_database.sql
var dropDatabaseQuery string

var _ engine.DatabaseDropper = (*server)(nil)

// dropState is what decides whether and how a database is deleted.
type dropState struct {
	name, state, access  string
	system, snapshot     bool
	replicated, mirrored bool
	group, snapshots     string // the availability group it is in; the snapshots of it
	files                string // one on each line, when it is not online
}

// lines reads a column of a small query, one value on each line.
func (s *server) lines(ctx context.Context, sep, text, name string) (string, error) {
	var out []string
	err := s.each(ctx, "", namesPrefix+text, []any{name}, func(scan func(...any) error) error {
		var v string
		err := scan(&v)
		out = append(out, v)
		return err
	})
	return strings.Join(out, sep), err
}

const filesOfDatabase = `SELECT physical_name FROM sys.master_files WHERE database_id = DB_ID(@p1) ORDER BY file_id`

func (s *server) dropState(ctx context.Context, name string) (*dropState, error) {
	x := &dropState{}
	var inGroup bool
	err := s.meta.QueryRowContext(ctx, namesPrefix+dropDatabaseQuery, name).Scan(&x.name, &x.state, &x.access, &x.system, &x.snapshot, &x.replicated, &inGroup)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("The database %s is no longer on the server.", name)
	}
	if err != nil {
		return nil, serverError(err)
	}
	if inGroup {
		x.group, err = s.lines(ctx, ", ", `SELECT g.name FROM sys.databases AS d JOIN sys.availability_replicas AS r ON r.replica_id = d.replica_id
  JOIN sys.availability_groups AS g ON g.group_id = r.group_id WHERE d.name = @p1`, name)
		if x.group == "" {
			x.group = "it belongs to" // its name cannot be read, which is no reason to go on
		}
		return x, err
	}
	mirror, err := s.lines(ctx, "", `SELECT N'yes' FROM sys.database_mirroring WHERE database_id = DB_ID(@p1) AND mirroring_guid IS NOT NULL`, name)
	if err != nil {
		return nil, err
	}
	x.mirrored = mirror != ""
	if x.snapshots, err = s.lines(ctx, ", ", `SELECT name FROM sys.databases WHERE source_database_id = DB_ID(@p1) ORDER BY name`, name); err != nil {
		return nil, err
	}
	if x.state != "ONLINE" {
		x.files, err = s.lines(ctx, "\n", filesOfDatabase, name)
	}
	return x, err
}

// DropDatabaseInfo implements engine.DatabaseDropper. The queries are apart
// and small, and one that fails or takes too long leaves out only its line.
func (s *server) DropDatabaseInfo(ctx context.Context, name string) []string {
	notes := []string{}
	ask := func(text string) (string, bool) {
		actx, cancel := context.WithTimeout(ctx, 15*time.Second)
		defer cancel()
		v, err := s.lines(actx, "\n", text, name)
		return v, err == nil
	}
	if v, ok := ask(`SELECT CAST(SUM(CAST(size AS bigint)) / 128 AS nvarchar(20)) FROM sys.master_files WHERE database_id = DB_ID(@p1) HAVING COUNT(*) > 0`); ok && v != "" {
		notes = append(notes, "Its files are "+v+" MB.")
	}
	v, ok := ask(`SELECT CAST(COUNT(*) AS nvarchar(20)) FROM sys.dm_exec_sessions WHERE database_id = DB_ID(@p1) AND is_user_process = 1`)
	switch {
	case !ok:
		notes = append(notes, "The server did not say in time whether it is in use.")
	case v != "0":
		notes = append(notes, "Sessions in it now: "+v+". A database in use cannot be deleted, unless its connections are closed.")
	}
	// Not the backups of an earlier database of this name.
	v, ok = ask(`SELECT TOP (1) CONVERT(varchar(19), b.backup_finish_date, 120) FROM msdb.dbo.backupset AS b
 WHERE b.database_name = @p1 AND b.type = 'D' AND b.server_name = @@SERVERNAME AND b.is_damaged = 0
   AND b.backup_finish_date >= (SELECT create_date FROM sys.databases WHERE name = @p1) ORDER BY b.backup_finish_date DESC`)
	switch {
	case !ok:
		return append(notes, "The server did not say in time when it was last backed up.")
	case v != "":
		return append(notes, "Its last full backup on this server is of "+v+". What was done later, and is not in a log backup, is lost.")
	}
	notes = append(notes, "It was NEVER backed up on this server.")
	if v, ok = ask(`SELECT TOP (1) m.physical_device_name FROM msdb.dbo.restorehistory AS h
  JOIN msdb.dbo.backupset AS b ON b.backup_set_id = h.backup_set_id
  JOIN msdb.dbo.backupmediafamily AS m ON m.media_set_id = b.media_set_id
 WHERE h.destination_database_name = @p1 AND h.restore_type = 'D'
   AND h.restore_date >= (SELECT DATEADD(minute, -1, create_date) FROM sys.databases WHERE name = @p1)
 ORDER BY h.restore_history_id DESC, m.family_sequence_number`); ok && v != "" {
		notes = append(notes, "It was restored from "+v+". What was done since then is lost.")
	}
	return notes
}

// DropDatabasePlan implements engine.DatabaseDropper.
func (s *server) DropDatabasePlan(ctx context.Context, r engine.DropDatabaseRequest) (*engine.DropPlan, error) {
	x, err := s.dropState(ctx, r.Name)
	if err != nil {
		return nil, err
	}
	return dropDatabasePlan(x, r)
}

func dropDatabasePlan(x *dropState, r engine.DropDatabaseRequest) (*engine.DropPlan, error) {
	switch {
	case x.system:
		return nil, fmt.Errorf("%s belongs to SQL Server and is not deleted here.", x.name)
	case x.group != "":
		return nil, fmt.Errorf("The database %s is in the availability group %s. Remove it from the group first.", x.name, x.group)
	case x.mirrored:
		return nil, fmt.Errorf("The database %s is mirrored. Remove the mirroring first.", x.name)
	case x.replicated:
		return nil, fmt.Errorf("The database %s is published for replication. Remove its publications first.", x.name)
	case x.snapshots != "":
		return nil, fmt.Errorf("The database %s has snapshots: %s. Delete them first.", x.name, x.snapshots)
	}
	online := x.state == "ONLINE" && !x.snapshot
	p := &engine.DropPlan{Notes: []string{}}
	note := func(format string, a ...any) { p.Notes = append(p.Notes, fmt.Sprintf(format, a...)) }
	if x.snapshot {
		note("It is a snapshot: the database it was made of stays.")
	}
	switch x.state {
	case "ONLINE":
	case "OFFLINE":
		note("It is offline, so SQL Server leaves its files on the disk:\n%s", x.files)
	default:
		note("Its state is %s. Files may stay on the disk:\n%s", x.state, x.files)
	}

	name, text := quoteName(x.name), nstr(x.name)
	var w strings.Builder
	w.WriteString("USE master;\n")
	if r.Close && online {
		fmt.Fprintf(&w, `DECLARE @closed bit = 0;
BEGIN TRY
    SET DEADLOCK_PRIORITY HIGH; -- applications that connect all the time lose
    USE %[1]s; -- so that the one connection it lets in is this one
    ALTER DATABASE %[1]s SET SINGLE_USER WITH ROLLBACK IMMEDIATE;
    SET @closed = 1;
    USE master;
    DROP DATABASE %[1]s;
END TRY
BEGIN CATCH
    -- It is still there: let the others in again.
    USE master;
    IF @closed = 1
    BEGIN
%[2]s    END;
    THROW;
END CATCH;
`, name, letIn(x.name, x.access, "        "))
	} else {
		fmt.Fprintf(&w, "DROP DATABASE %s;\n", name)
	}
	if r.History {
		// Only when it is gone; an error above can let the batch go on.
		fmt.Fprintf(&w, "IF DB_ID(%[1]s) IS NULL\n    EXEC msdb.dbo.sp_delete_database_backuphistory @database_name = %[1]s;\n", text)
	}
	p.Script = w.String()
	return p, nil
}

// DropDatabase implements engine.DatabaseDropper.
func (s *server) DropDatabase(ctx context.Context, r engine.DropDatabaseRequest, script string) error {
	p, err := s.DropDatabasePlan(ctx, r)
	if err != nil {
		return err
	}
	if p.Script != script {
		return errNotShown
	}
	return s.runSecurity(ctx, script)
}

// letIn opens a database again that was left in single-user mode. An
// application that tries all the time may have taken the one place, and then
// nobody else can change the mode: its session is ended. Only for a database
// that the script itself has closed: another administrator may work alone in it.
func letIn(db, access, indent string) string {
	if access == "SINGLE_USER" {
		return indent + "PRINT N'It stays in single-user mode, as it was.';\n"
	}
	s := fmt.Sprintf(`DECLARE @try int = 0, @kill nvarchar(20);
SET DEADLOCK_PRIORITY HIGH;
WHILE DATABASEPROPERTYEX(%[1]s, 'UserAccess') = N'SINGLE_USER' AND @try < 50
BEGIN
    SELECT @try += 1, @kill = NULL;
    SELECT @kill = N'KILL ' + CAST(session_id AS nvarchar(10)) FROM sys.dm_exec_sessions
     WHERE database_id = DB_ID(%[1]s) AND is_user_process = 1 AND session_id <> @@SPID;
    BEGIN TRY
        IF @kill IS NOT NULL EXEC (@kill);
        ALTER DATABASE %[2]s SET %[3]s;
    END TRY
    BEGIN CATCH
        WAITFOR DELAY '00:00:00.1';
    END CATCH;
END;
`, nstr(db), quoteName(db), access)
	return indent + strings.ReplaceAll(strings.TrimSuffix(s, "\n"), "\n", "\n"+indent) + "\n"
}
