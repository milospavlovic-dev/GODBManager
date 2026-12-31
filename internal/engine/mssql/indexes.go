package mssql

import (
	_ "embed"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"godbmanager/internal/engine"
)

// The index and statistics task (ADR-0019 §5). For each database the script
// makes a list of commands and runs them one by one, so that one that fails
// does not stop the others.

var (
	//go:embed queries/task_indexes.sql
	taskIndexes string
	//go:embed queries/task_statistics.sql
	taskStatistics string
)

func indexScript(t engine.Task) (string, error) {
	o := t.Indexes
	percent := func(n int) bool { return n >= 0 && n <= 100 }
	switch {
	case !percent(o.Reorganize) || !percent(o.Rebuild):
		return "", errors.New("The fragmentation must be from 0 to 100 percent.")
	case o.Reorganize > 0 && o.Rebuild > 0 && o.Reorganize >= o.Rebuild:
		return "", errors.New("Reorganize must start at a lower fragmentation than rebuild.")
	case o.MinPages < 0 || o.MinPages > 1e9:
		return "", errors.New("The number of pages is not valid.")
	case o.MaxDOP < 0 || o.MaxDOP > 32767:
		return "", errors.New("MAXDOP must be from 0 to 32767.")
	case o.Minutes < 0 || o.Minutes > 100000:
		return "", errors.New("The time limit is not valid.")
	}
	bit := func(b bool) string {
		if b {
			return "1"
		}
		return "0"
	}
	var b strings.Builder
	if o.Reorganize > 0 || o.Rebuild > 0 {
		var with []string
		if o.Online {
			with = append(with, "ONLINE = ON")
		}
		if o.SortInTempdb {
			with = append(with, "SORT_IN_TEMPDB = ON")
		}
		if o.MaxDOP > 0 {
			with = append(with, "MAXDOP = "+strconv.Itoa(o.MaxDOP))
		}
		options := ""
		if len(with) > 0 {
			options = " WITH (" + strings.Join(with, ", ") + ")"
		}
		b.WriteString(indexPart(taskIndexes,
			"@reorganize int, @rebuild int, @pages bigint, @online bit, @with nvarchar(200)",
			fmt.Sprintf("@reorganize = %d, @rebuild = %d, @pages = %d, @online = %s, @with = %s", o.Reorganize, o.Rebuild, o.MinPages, bit(o.Online), nstr(options))))
	}
	switch o.Statistics {
	case "":
		if b.Len() == 0 {
			return "", errors.New("Nothing is chosen: neither indexes nor statistics.")
		}
	case engine.StatsModified, engine.StatsAll:
		with := ""
		if o.FullScan {
			with += ", FULLSCAN"
		}
		if o.MaxDOP > 0 {
			with += ", MAXDOP = " + strconv.Itoa(o.MaxDOP)
		}
		b.WriteString(indexPart(taskStatistics,
			"@all bit, @since datetime2(3), @with nvarchar(200)",
			fmt.Sprintf("@all = %s, @since = @start, @with = %s", bit(o.Statistics == engine.StatsAll), nstr(with))))
	default:
		return "", errors.New("Choose the statistics.")
	}
	return forDatabases(t.Databases, dbLoop{
		title: "Maintain Indexes and Statistics",
		what:  "Index and statistics maintenance",
		declare: `DECLARE @proc nvarchar(300), @n int, @command nvarchar(max), @text nvarchar(1000), @e int, @out bit = 0,
        @begin datetime2(3) = SYSDATETIME(), @minutes int = ` + strconv.Itoa(o.Minutes) + `; -- 0 is no time limit
-- SQL Server Agent runs with QUOTED_IDENTIFIER OFF, and then filtered indexes,
-- indexed views and indexes on computed columns cannot be changed.
SET QUOTED_IDENTIFIER, ANSI_NULLS, ANSI_PADDING, ANSI_WARNINGS, ARITHABORT, CONCAT_NULL_YIELDS_NULL ON;
SET NUMERIC_ROUNDABORT OFF;
IF OBJECT_ID(N'tempdb..#godbm_work') IS NOT NULL DROP TABLE #godbm_work; -- from an earlier run in this session
CREATE TABLE #godbm_work (id int IDENTITY PRIMARY KEY, command nvarchar(max) NULL, what nvarchar(1000) NULL);
`,
		skip: "            WHEN d.is_read_only = 1 THEN N'the database is read-only'\n" + skipSecondary,
		body: "    SET @proc = QUOTENAME(@db) + N'.sys.sp_executesql';\n" + b.String(),
	})
}

// indexPart runs a query that fills #godbm_work, in the database, and then the
// commands. ALTER INDEX and UPDATE STATISTICS that fail set @error.
func indexPart(query, params, args string) string {
	return `
    TRUNCATE TABLE #godbm_work;
    SET @sql = ` + nstr(strings.TrimSpace(query)) + `;
    IF @out = 0
    BEGIN
        EXEC @proc @sql, N'` + params + `',
             ` + args + `;
        SET @e = @@ERROR;
        IF @e <> 0 SET @error = @e;
    END;
    SET @n = 0;
    WHILE @out = 0
    BEGIN
        SELECT TOP (1) @n = id, @command = command, @text = what FROM #godbm_work WHERE id > @n ORDER BY id;
        IF @@ROWCOUNT = 0 BREAK;
        IF @minutes > 0 AND DATEDIFF(second, @begin, SYSDATETIME()) >= @minutes * 60
        BEGIN
            SET @out = 1;
            RAISERROR(N'The time limit of %d min is over, the rest is left for the next time.', 0, 1, @minutes) WITH NOWAIT;
            BREAK;
        END;
        RAISERROR(N'%s: %s', 0, 1, @db, @text) WITH NOWAIT;
        IF @command IS NULL CONTINUE;
        EXEC @proc @command;
        SET @e = @@ERROR;
        IF @e <> 0 SET @error = @e;
    END;
`
}
