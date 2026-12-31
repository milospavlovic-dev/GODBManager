//go:build integration

package mssql

import (
	"context"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// Every kind of index and statistics that needs special care, first as a job
// of SQL Server Agent, whose session has other settings than ours.
func TestIndexTask(t *testing.T) {
	srv, s := openSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const db = "godbm_index_]a'%s"
	run := func(q string) (errs, info string, rows [][]*string) {
		t.Helper()
		c := &collect{}
		if err := s.Execute(ctx, engine.Request{Text: q}, c); err != nil {
			t.Fatal(err)
		}
		for _, m := range c.msgs {
			if m.Error {
				errs += m.Text + "\n"
			} else {
				info += m.Text + "\n"
			}
		}
		return errs, info, c.rows[0]
	}
	must := func(q string) {
		t.Helper()
		if errs, _, _ := run(q); errs != "" {
			t.Fatalf("%.80s: %s", q, errs)
		}
	}
	drop := func() {
		run("USE master; IF DB_ID(" + nstr(db) + ") IS NOT NULL BEGIN ALTER DATABASE " + quoteName(db) + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE " + quoteName(db) + "; END")
	}
	drop()
	defer drop()
	must("CREATE DATABASE " + quoteName(db))
	must("ALTER DATABASE " + quoteName(db) + " SET RECOVERY SIMPLE")
	must("ALTER DATABASE " + quoteName(db) + " SET AUTO_UPDATE_STATISTICS OFF")
	use := "USE " + quoteName(db) + "; "
	must(use + "CREATE PARTITION FUNCTION pf (int) AS RANGE LEFT FOR VALUES (1000); CREATE PARTITION SCHEME ps AS PARTITION pf ALL TO ([PRIMARY])")
	// Rows in a random order fragment every index.
	must(use + `CREATE TABLE dbo.[plain]]t'] (g uniqueidentifier PRIMARY KEY, a int, b char(800) DEFAULT 'x', c AS a * 2);
CREATE INDEX [f%s] ON dbo.[plain]]t'] (b, a) WHERE a > 5;
CREATE INDEX computed ON dbo.[plain]]t'] (c) INCLUDE (b);
CREATE TABLE dbo.old (g uniqueidentifier PRIMARY KEY, x char(800) DEFAULT 'x', n ntext);
CREATE TABLE dbo.nolocks (g uniqueidentifier PRIMARY KEY WITH (ALLOW_PAGE_LOCKS = OFF), x char(800) DEFAULT 'x', n ntext);
CREATE TABLE dbo.part (id int, g uniqueidentifier, x char(800) DEFAULT 'x', CONSTRAINT pk PRIMARY KEY (id, g) ON ps (id));
CREATE INDEX part_g ON dbo.part (g) INCLUDE (x) ON ps (id);
CREATE TABLE dbo.cs (id int, INDEX cci CLUSTERED COLUMNSTORE);
CREATE TABLE dbo.disabled (g uniqueidentifier, x char(800) DEFAULT 'x', INDEX ix_off (g) INCLUDE (x))`)
	must(use + "EXEC(N'CREATE VIEW dbo.v WITH SCHEMABINDING AS SELECT g, a, b FROM dbo.[plain]]t''] WHERE a > 1')")
	must(use + "CREATE UNIQUE CLUSTERED INDEX vx ON dbo.v (g)")
	must(use + `SELECT TOP (2000) ROW_NUMBER() OVER (ORDER BY (SELECT 1)) AS n INTO #n FROM sys.all_columns;
INSERT dbo.[plain]]t'] (g, a) SELECT NEWID(), n FROM #n; INSERT dbo.old (g) SELECT NEWID() FROM #n; INSERT dbo.nolocks (g) SELECT NEWID() FROM #n;
INSERT dbo.part (id, g) SELECT n, NEWID() FROM #n; INSERT dbo.cs SELECT n FROM #n; INSERT dbo.disabled (g) SELECT NEWID() FROM #n; DROP TABLE #n`)
	must(use + "ALTER INDEX ix_off ON dbo.disabled DISABLE")
	must(use + "CREATE STATISTICS keep ON dbo.part (x) WITH FULLSCAN, NORECOMPUTE, INCREMENTAL = ON")
	// Fragmentation of a random insert is not the same each time: make sure.
	for i := 0; i < 3; i++ {
		must(use + "INSERT dbo.[plain]]t'] (g, a) SELECT TOP (300) NEWID(), a FROM dbo.[plain]]t']; INSERT dbo.old (g) SELECT TOP (300) NEWID() FROM dbo.old; INSERT dbo.nolocks (g) SELECT TOP (300) NEWID() FROM dbo.nolocks; INSERT dbo.part (id, g) SELECT TOP (300) id, NEWID() FROM dbo.part WHERE id <= 1000; INSERT dbo.part (id, g) SELECT TOP (300) id, NEWID() FROM dbo.part WHERE id > 1000 ORDER BY NEWID()")
	}
	frag := func() map[string]string {
		_, _, rows := run(use + "SELECT i.name + '/' + CAST(f.partition_number AS varchar(5)), CAST(CAST(f.avg_fragmentation_in_percent AS int) AS varchar(5)) FROM sys.dm_db_index_physical_stats(DB_ID(), NULL, NULL, NULL, 'LIMITED') f JOIN sys.indexes i ON i.object_id = f.object_id AND i.index_id = f.index_id WHERE i.index_id > 0 AND f.page_count > 20 AND f.alloc_unit_type_desc = 'IN_ROW_DATA' ORDER BY 1")
		m := map[string]string{}
		for _, r := range rows {
			m[*r[0]] = *r[1]
		}
		return m
	}
	before := frag()
	task := func(o engine.IndexOptions) engine.Task {
		o.MinPages = 20
		return engine.Task{Kind: engine.TaskIndexes, Databases: engine.DatabaseSet{Mode: engine.SetList, Names: []string{db}}, Indexes: o}
	}
	do := func(o engine.IndexOptions) (errs, info string) {
		t.Helper()
		script, err := srv.(engine.TaskScripter).TaskScript(task(o))
		if err != nil {
			t.Fatal(err)
		}
		must("USE master")
		errs, info, _ = run(script)
		return errs, info
	}
	agentRun(t, ctx, srv, task(engine.IndexOptions{Reorganize: 5, Rebuild: 30, Online: true, Statistics: "modified"}), "ok", "", "[dbo].[plain]]t'].[f%s]")
	after := frag()
	t.Log("before", before)
	t.Log("after ", after)
	for _, x := range []string{"f%s/1", "computed/1", "vx/1", "part_g/1", "part_g/2"} {
		if before[x] < "30" || len(before[x]) < 2 || len(after[x]) > 1 && after[x] > "20" {
			t.Errorf("%s: %s%% before, %s%% after", x, before[x], after[x])
		}
	}
	_, _, r := run(use + "SELECT CAST(no_recompute AS int) + 2 * CAST(is_incremental AS int) FROM sys.stats WHERE name = 'keep'")
	if *r[0][0] != "3" {
		t.Error("the update changed the settings of a statistics object", *r[0][0])
	}
	if _, _, r = run(use + "SELECT COUNT(*) FROM sys.stats s CROSS APPLY sys.dm_db_stats_properties(s.object_id, s.stats_id) p WHERE p.modification_counter > 0 AND OBJECTPROPERTY(s.object_id, 'IsMSShipped') = 0 AND s.name <> 'ix_off'"); *r[0][0] != "0" {
		t.Error("statistics with changes are left:", *r[0][0])
	}

	// Again: only what can never be mended is left, and that is said.
	errs, info := do(engine.IndexOptions{Reorganize: 5, Rebuild: 30, Online: true, Statistics: "modified"})
	if errs != "" || strings.Contains(info, "update statistics") || !strings.Contains(info, "skipped, it can be neither") || strings.Contains(info, "rebuild [dbo].[old]") {
		t.Errorf("again:\n%s\n%s", errs, info)
	}
	// Offline does it. A rebuild makes statistics that "all" must not replace.
	errs, info = do(engine.IndexOptions{Rebuild: 1, Statistics: "all"})
	if errs != "" || !strings.Contains(info, "rebuild [dbo].[nolocks]") || strings.Contains(info, "update statistics [dbo].[nolocks]") || !strings.Contains(info, "update statistics [dbo].[part].[keep]") {
		t.Errorf("offline:\n%s\n%s", errs, info)
	}
	must("ALTER DATABASE " + quoteName(db) + " SET READ_ONLY")
	if errs, _ = do(engine.IndexOptions{Rebuild: 30}); !strings.Contains(errs, "the database is read-only") {
		t.Errorf("read-only:\n%s", errs)
	}
	must("ALTER DATABASE " + quoteName(db) + " SET READ_WRITE")
}
