//go:build integration

package mssql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"regexp"
	"sort"
	"strings"
	"testing"

	mssqldriver "github.com/microsoft/go-mssqldb"

	"godbmanager/internal/engine"
	"godbmanager/internal/lang/tsql"
)

func objectID(t *testing.T, srv engine.Server, db, kind, label string) int64 {
	t.Helper()
	folder := map[string]string{"table": "tables", "view": "views", "procedure": "procedures"}[kind]
	return find(t, children(t, srv, engine.NodeRef{Kind: folder, DB: db}), label).ID
}

func TestScriptDump(t *testing.T) {
	if os.Getenv("DUMP") == "" {
		t.Skip("DUMP not set")
	}
	srv := openServer(t, "GODBM_TEST_DSN")
	sc := srv.(*server)
	for _, o := range [][3]string{{os.Getenv("DUMPDB"), "table", os.Getenv("DUMP")}} {
		text, err := sc.scriptAs(context.Background(), o[0], objectID(t, srv, o[0], o[1], o[2]), engine.ScriptCreate)
		if err != nil {
			t.Fatal(err)
		}
		t.Log("\n" + text)
	}
}

// Round trip (ADR-0005): objects with most table features are scripted,
// the scripts run in an empty database, and both catalogs must match.
func TestScriptRoundTrip(t *testing.T) {
	dsn := os.Getenv("GODBM_TEST_DSN")
	if dsn == "" {
		t.Skip("GODBM_TEST_DSN not set")
	}
	srv := openServer(t, "GODBM_TEST_DSN")
	raw, err := sql.Open("sqlserver", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() }) // after the databases are dropped
	ctx := context.Background()
	src, dst := "godbm_rt_src", "godbm_rt_dst"
	drop := func() {
		for _, d := range []string{src, dst} {
			raw.ExecContext(ctx, "IF DB_ID(@p1) IS NOT NULL BEGIN ALTER DATABASE "+quoteName(d)+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+quoteName(d)+"; END", d)
		}
	}
	drop()
	t.Cleanup(drop)
	run := func(db, script string) {
		t.Helper()
		conn, err := raw.Conn(ctx)
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		if _, err := conn.ExecContext(ctx, "USE "+quoteName(db)); err != nil {
			t.Fatal(err)
		}
		batches, err := tsql.Split(script)
		if err != nil {
			t.Fatal(err)
		}
		for _, b := range batches {
			if strings.TrimSpace(b.Text) == "" {
				continue
			}
			if _, err := conn.ExecContext(ctx, b.Text); err != nil {
				t.Fatalf("batch at line %d failed: %v\n%s", b.StartLine, err, b.Text)
			}
		}
	}
	for _, d := range []string{src, dst} {
		if _, err := raw.ExecContext(ctx, "CREATE DATABASE "+quoteName(d)); err != nil {
			t.Fatal(err)
		}
	}
	prereq := "CREATE SCHEMA app\nGO\nCREATE TYPE app.Code FROM nvarchar(20) NOT NULL\nGO\n"
	run(src, prereq+`
CREATE TABLE app.Parent (
  ParentID int IDENTITY(10,5) NOT NULL CONSTRAINT PK_Parent PRIMARY KEY CLUSTERED,
  Code app.Code,
  Doc xml NULL,
  CONSTRAINT UQ_Parent_Code UNIQUE NONCLUSTERED (Code DESC))
GO
CREATE TABLE app.Child (
  ChildID bigint NOT NULL,
  ParentID int NULL,
  Amount decimal(19,4) NOT NULL CONSTRAINT DF_Child_Amount DEFAULT (0),
  Qty int NOT NULL,
  Total AS (Amount * Qty) PERSISTED,
  Note varchar(max) COLLATE Latin1_General_BIN2 NULL,
  Guid uniqueidentifier ROWGUIDCOL NOT NULL CONSTRAINT DF_Child_Guid DEFAULT newsequentialid(),
  Created datetime2(3) NOT NULL,
  Ratio float(24) NULL,
  CONSTRAINT PK_Child PRIMARY KEY NONCLUSTERED (ChildID) WITH (FILLFACTOR = 90),
  CONSTRAINT FK_Child_Parent FOREIGN KEY (ParentID) REFERENCES app.Parent (ParentID) ON DELETE CASCADE,
  CONSTRAINT CK_Child_Qty CHECK (Qty > 0))
GO
CREATE CLUSTERED INDEX CIX_Child_Created ON app.Child (Created DESC)
GO
CREATE NONCLUSTERED INDEX IX_Child_Parent ON app.Child (ParentID) INCLUDE (Amount, Qty) WHERE ParentID IS NOT NULL
GO
CREATE PRIMARY XML INDEX PXML_Parent_Doc ON app.Parent (Doc)
GO
CREATE XML INDEX XPATH_Parent_Doc ON app.Parent (Doc) USING XML INDEX PXML_Parent_Doc FOR PATH
GO
ALTER TABLE app.Child NOCHECK CONSTRAINT CK_Child_Qty
GO
CREATE TRIGGER app.trChild ON app.Child AFTER INSERT AS SET NOCOUNT ON;
GO
DISABLE TRIGGER app.trChild ON app.Child
GO
EXEC sys.sp_addextendedproperty N'MS_Description', N'Child''s quantity', N'SCHEMA', N'app', N'TABLE', N'Child', N'COLUMN', N'Qty'
GO
EXEC sys.sp_addextendedproperty N'MS_Description', N'Children', N'SCHEMA', N'app', N'TABLE', N'Child'
GO
CREATE TABLE app.Heap (a int NULL, b nvarchar(10) NULL)
GO
CREATE NONCLUSTERED COLUMNSTORE INDEX NCCX_Heap ON app.Heap (b, a) WHERE a > 0
GO
CREATE TABLE app.Rate (
  RateID int NOT NULL CONSTRAINT PK_Rate PRIMARY KEY,
  Value decimal(9,4) NOT NULL,
  ValidFrom datetime2(7) GENERATED ALWAYS AS ROW START HIDDEN NOT NULL,
  ValidTo datetime2(7) GENERATED ALWAYS AS ROW END HIDDEN NOT NULL,
  PERIOD FOR SYSTEM_TIME (ValidFrom, ValidTo))
WITH (SYSTEM_VERSIONING = ON (HISTORY_TABLE = app.Rate_History, HISTORY_RETENTION_PERIOD = 6 MONTHS))
GO
CREATE VIEW app.vChild AS SELECT ChildID, Total FROM app.Child
GO
CREATE PROCEDURE app.uspGet @id bigint AS SELECT ChildID FROM app.Child WHERE ChildID = @id
GO
CREATE FUNCTION app.fnTwice (@x int) RETURNS int AS BEGIN RETURN @x * 2 END
GO
CREATE TABLE app.Item (ItemID int NOT NULL CONSTRAINT PK_Item PRIMARY KEY, Kind int NOT NULL, Price int NOT NULL)
GO
CREATE VIEW app.vItem WITH SCHEMABINDING AS SELECT Kind, SUM(Price) AS Total, COUNT_BIG(*) AS N FROM app.Item GROUP BY Kind
GO
CREATE UNIQUE CLUSTERED INDEX ZCIX_vItem ON app.vItem (Kind)
GO
CREATE INDEX IX_vItem_N ON app.vItem (N)
GO
EXEC sys.sp_addextendedproperty N'MS_Description', N'Totals', N'SCHEMA', N'app', N'VIEW', N'vItem'
GO
EXEC sys.sp_addextendedproperty N'MS_Description', N'The id', N'SCHEMA', N'app', N'PROCEDURE', N'uspGet', N'PARAMETER', N'@id'
GO`)
	run(dst, prereq)

	sc := srv.(*server)
	for _, name := range []string{"Parent", "Child", "Heap", "Rate", "vChild", "uspGet", "fnTwice", "Item", "vItem"} {
		var id int64
		if err := raw.QueryRowContext(ctx, "SELECT OBJECT_ID(@p1)", src+".app."+name).Scan(&id); err != nil || id == 0 {
			t.Fatalf("object id of %s: %v", name, err)
		}
		text, err := sc.scriptAs(ctx, src, id, engine.ScriptCreate)
		if err != nil {
			t.Fatalf("script %s: %v", name, err)
		}
		if !strings.HasPrefix(text, "USE [godbm_rt_src]\nGO\n") {
			t.Fatalf("script of %s does not start with USE: %q", name, text[:40])
		}
		run(dst, strings.Replace(text, "USE [godbm_rt_src]", "USE [godbm_rt_dst]", 1))
	}

	compare := func(step string) {
		t.Helper()
		a, b := fingerprint(t, raw, src), fingerprint(t, raw, dst)
		if a != b {
			al, bl := strings.Split(a, "\n"), strings.Split(b, "\n")
			for i := 0; i < len(al) || i < len(bl); i++ {
				var x, y string
				if i < len(al) {
					x = al[i]
				}
				if i < len(bl) {
					y = bl[i]
				}
				if x != y {
					t.Errorf("after %s the catalogs differ:\n src: %s\n dst: %s", step, x, y)
				}
			}
		}
		t.Logf("%s: %d catalog facts", step, strings.Count(a, "\n"))
	}
	compare("CREATE")

	dstID := func(name string) int64 { // 0 when there is none
		t.Helper()
		var id sql.NullInt64
		if err := raw.QueryRowContext(ctx, "SELECT OBJECT_ID(@p1)", dst+".app."+name).Scan(&id); err != nil {
			t.Fatalf("object id of %s: %v", name, err)
		}
		return id.Int64
	}
	script := func(name, kind string) string {
		t.Helper()
		text, err := sc.scriptAs(ctx, dst, dstID(name), kind)
		if err != nil {
			t.Fatalf("%s %s: %v", kind, name, err)
		}
		return text
	}
	// The scripts of the copy, run on the copy, must change nothing.
	for _, name := range []string{"vChild", "uspGet", "fnTwice", "vItem"} {
		run(dst, script(name, engine.ScriptAlter))
	}
	compare("ALTER")
	for _, name := range []string{"Child", "Heap", "Rate", "vChild", "uspGet", "fnTwice", "vItem"} {
		run(dst, script(name, engine.ScriptDropCreate))
	}
	compare("DROP And CREATE")

	// Data scripts with the placeholders filled in.
	run(dst, strings.NewReplacer("<Code, [app].[Code],>", "N'x'", "<Doc, xml,>", "N'<a/>'").Replace(script("Parent", engine.ScriptInsert)))
	run(dst, strings.NewReplacer("<Code, [app].[Code],>", "N'y'", "<Doc, xml,>", "NULL", "<Search Conditions,,>", "Code = N'x'").Replace(script("Parent", engine.ScriptUpdate)))
	var n int
	if err := raw.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+dst+".app.Parent WHERE Code = N'y' AND Doc IS NULL").Scan(&n); err != nil || n != 1 {
		t.Fatalf("insert and update scripts: %d rows, %v", n, err)
	}
	run(dst, strings.Replace(script("Parent", engine.ScriptDelete), "<Search Conditions,,>", "Code = N'y'", 1))
	if err := raw.QueryRowContext(ctx, "SELECT COUNT(*) FROM "+dst+".app.Parent").Scan(&n); err != nil || n != 0 {
		t.Fatalf("delete script: %d rows left, %v", n, err)
	}

	// After sp_rename the ALTER script must change the renamed object, not
	// the one that has its old name now.
	run(dst, "EXEC sp_rename 'app.uspGet', 'usp.New'\nGO\nCREATE PROC app.uspGet AS SELECT 'other'\nGO")
	run(dst, strings.Replace(script("[usp.New]", engine.ScriptAlter), "SELECT ChildID", "SELECT 42 AS answer, ChildID", 1))
	got := fingerprint(t, raw, dst)
	if !strings.Contains(got, "SELECT 42 AS answer") || !strings.Contains(got, "SELECT 'other'") {
		t.Fatalf("the ALTER script changed the wrong procedure:\n%s", got)
	}

	if text := script("Parent", engine.ScriptDrop); !strings.Contains(text, "ALTER TABLE [app].[Child] DROP CONSTRAINT [FK_Child_Parent]") {
		t.Fatalf("the blocking foreign key is not named:\n%s", text)
	}
	run(dst, script("Rate", engine.ScriptDrop))
	if id := dstID("Rate"); id != 0 {
		t.Fatal("the temporal table was not dropped")
	}
	if dstID("Rate_History") == 0 {
		t.Fatal("the history table must be kept")
	}
}

// fingerprint describes the user objects of a database, one fact per line.
func fingerprint(t *testing.T, db *sql.DB, name string) string {
	t.Helper()
	q := strings.ReplaceAll(`
SELECT 'col ' + o.name + '.' + c.name + ' ' + t.name + ' ' + CONCAT(c.max_length, ',', c.precision, ',', c.scale)
  + ' null=' + CONCAT(c.is_nullable, ' id=', c.is_identity, ':', CAST(ic.seed_value AS varchar(20)), ':', CAST(ic.increment_value AS varchar(20)),
  ' comp=', cc.definition, ':', cc.is_persisted, ' guid=', c.is_rowguidcol, ' coll=', c.collation_name COLLATE DATABASE_DEFAULT, ' def=', dc.name, ':', dc.definition)
FROM {db}.sys.columns AS c JOIN {db}.sys.objects AS o ON o.object_id = c.object_id AND o.type = 'U'
JOIN {db}.sys.types AS t ON t.user_type_id = c.user_type_id
LEFT JOIN {db}.sys.identity_columns AS ic ON ic.object_id = c.object_id AND ic.column_id = c.column_id
LEFT JOIN {db}.sys.computed_columns AS cc ON cc.object_id = c.object_id AND cc.column_id = c.column_id
LEFT JOIN {db}.sys.default_constraints AS dc ON dc.parent_object_id = c.object_id AND dc.parent_column_id = c.column_id
UNION ALL
SELECT 'idx ' + o.name + '.' + ISNULL(i.name, '(heap)') + CONCAT(' type=', i.type, ' u=', i.is_unique, ' pk=', i.is_primary_key, ' uq=', i.is_unique_constraint,
  ' ff=', i.fill_factor, ' f=', i.filter_definition, ' ds=', ds.name, ' keys=',
  (SELECT STRING_AGG(cl.name + IIF(x.is_descending_key = 1, ' DESC', ''), ',') WITHIN GROUP (ORDER BY x.key_ordinal, x.index_column_id)
   FROM {db}.sys.index_columns AS x JOIN {db}.sys.columns AS cl ON cl.object_id = x.object_id AND cl.column_id = x.column_id
   WHERE x.object_id = i.object_id AND x.index_id = i.index_id AND x.is_included_column = 0),
  ' incl=',
  (SELECT STRING_AGG(cl.name, ',') WITHIN GROUP (ORDER BY cl.name)
   FROM {db}.sys.index_columns AS x JOIN {db}.sys.columns AS cl ON cl.object_id = x.object_id AND cl.column_id = x.column_id
   WHERE x.object_id = i.object_id AND x.index_id = i.index_id AND x.is_included_column = 1),
  ' xml=', xi.secondary_type_desc COLLATE DATABASE_DEFAULT)
FROM {db}.sys.indexes AS i JOIN {db}.sys.objects AS o ON o.object_id = i.object_id AND o.type IN ('U', 'V')
LEFT JOIN {db}.sys.data_spaces AS ds ON ds.data_space_id = i.data_space_id
LEFT JOIN {db}.sys.xml_indexes AS xi ON xi.object_id = i.object_id AND xi.index_id = i.index_id
UNION ALL
SELECT 'fk ' + fk.name + CONCAT(' ', OBJECT_NAME(fk.parent_object_id, DB_ID('{name}')), '->', OBJECT_NAME(fk.referenced_object_id, DB_ID('{name}')),
  ' del=', fk.delete_referential_action_desc COLLATE DATABASE_DEFAULT, ' upd=', fk.update_referential_action_desc COLLATE DATABASE_DEFAULT, ' dis=', fk.is_disabled, ' trusted=', 1 - fk.is_not_trusted)
FROM {db}.sys.foreign_keys AS fk
UNION ALL
SELECT 'ck ' + name + CONCAT(' ', definition, ' dis=', is_disabled, ' trusted=', 1 - is_not_trusted) FROM {db}.sys.check_constraints
UNION ALL
SELECT 'tr ' + name + CONCAT(' dis=', is_disabled) FROM {db}.sys.triggers
UNION ALL
SELECT 'tbl ' + t.name + CONCAT(' temporal=', t.temporal_type, ' hist=', OBJECT_NAME(t.history_table_id, DB_ID('{name}')),
  ' ret=', t.history_retention_period, ':', t.history_retention_period_unit)
FROM {db}.sys.tables AS t
UNION ALL
SELECT 'gen ' + OBJECT_NAME(c.object_id, DB_ID('{name}')) + '.' + c.name + CONCAT(' ', c.generated_always_type, ' hidden=', c.is_hidden)
FROM {db}.sys.columns AS c WHERE c.generated_always_type <> 0
UNION ALL
-- leading blank lines come from the batch after GO (as with SSMS scripts), not from the object
SELECT 'mod ' + ISNULL(OBJECT_NAME(m.object_id, DB_ID('{name}')), '(database trigger)') + ' ' + TRIM(CHAR(13) + CHAR(10) + ' ' FROM m.definition) FROM {db}.sys.sql_modules AS m
UNION ALL
SELECT 'ep ' + CONCAT(ep.class, ' ', OBJECT_NAME(ep.major_id, DB_ID('{name}')), ' ', CASE WHEN ep.class = 7 THEN ix.name ELSE CAST(ep.minor_id AS nvarchar(10)) END, ' ', ep.name, '=', CAST(ep.value AS nvarchar(4000)))
FROM {db}.sys.extended_properties AS ep LEFT JOIN {db}.sys.indexes AS ix ON ep.class = 7 AND ix.object_id = ep.major_id AND ix.index_id = ep.minor_id`, "{db}", quoteName(name))
	q = strings.ReplaceAll(q, "{name}", name)
	rows, err := db.Query(q)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		lines = append(lines, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n") + "\n"
}

// Every table, view, procedure and function of the sample databases scripts
// without an error and without unsupported parts.
func TestScriptSampleDatabases(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN")
	sc := srv.(*server)
	n := 0
	for _, db := range []string{"AdventureWorks2022", "WideWorldImporters"} {
		var objs []engine.Node
		for _, f := range []string{"tables", "views", "procedures", "tvfunctions", "scalarfunctions"} {
			for _, o := range children(t, srv, engine.NodeRef{Kind: f, DB: db}) {
				if o.ID != 0 {
					objs = append(objs, o)
				}
			}
		}
		for _, o := range objs {
			text, err := sc.scriptAs(context.Background(), db, o.ID, engine.ScriptCreate)
			if err != nil && strings.Contains(err.Error(), "memory-optimized") {
				continue // known gap, refused clearly instead of a wrong script
			}
			if err != nil {
				t.Errorf("%s %s: %v", db, o.Label, err)
				continue
			}
			if strings.Contains(text, "not scripted yet") {
				t.Errorf("%s %s has unsupported parts:\n%s", db, o.Label, text)
			}
			n++
		}
	}
	t.Logf("%d objects scripted", n)
}

var filled = regexp.MustCompile(`<[^<\n]*,>`)

// Every script the menu offers for the sample databases compiles, without
// running: DDL is only parsed, data scripts are compiled (NOEXEC) with NULL
// in the placeholders.
func TestScriptAsSampleDatabases(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN").(*server)
	const shards = 5
	for _, db := range []string{"AdventureWorks2022", "WideWorldImporters"} {
		var objs []engine.Node
		for _, f := range []string{"tables", "views", "procedures", "tvfunctions", "scalarfunctions"} {
			objs = append(objs, children(t, srv, engine.NodeRef{Kind: f, DB: db})...)
		}
		for _, f := range []string{"sysviews", "sysprocedures"} { // a sample of the system objects
			sys := children(t, srv, engine.NodeRef{Kind: f, DB: db})
			objs = append(objs, sys[:min(15, len(sys))]...)
		}
		for shard := range shards {
			t.Run(fmt.Sprintf("%s/%d", db, shard), func(t *testing.T) {
				t.Parallel()
				var mine []engine.Node
				for i := shard; i < len(objs); i += shards {
					mine = append(mine, objs[i])
				}
				compileScripts(t, srv, db, mine)
			})
		}
	}
}

func compileScripts(t *testing.T, srv *server, db string, objs []engine.Node) {
	ctx := context.Background()
	ses, err := srv.dbSession(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	defer ses.Close()
	conn := ses.conn
	n := 0
	for _, o := range objs {
		for _, kind := range o.Scripts {
			text, err := srv.scriptAs(ctx, db, o.ID, kind)
			if err != nil {
				if !strings.Contains(err.Error(), "memory-optimized") && !strings.Contains(err.Error(), "no T-SQL definition") {
					t.Errorf("%s %s %s: %v", db, o.Label, kind, err)
				}
				continue
			}
			n++
			if kind == engine.ScriptCreate && o.ID < 0 {
				continue // system modules use functions only the server may use
			}
			mode := "NOEXEC"
			switch kind {
			case engine.ScriptCreate, engine.ScriptAlter, engine.ScriptDrop, engine.ScriptDropCreate:
				mode = "PARSEONLY"
			}
			text = filled.ReplaceAllString(strings.ReplaceAll(text, "<Search Conditions,,>", "1 = 0"), "NULL")
			batches, err := tsql.Split(text)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := conn.ExecContext(ctx, "SET "+mode+" ON"); err != nil {
				t.Fatal(err)
			}
			for _, b := range batches[1:] { // the first is USE
				_, err := conn.ExecContext(ctx, b.Text)
				var me mssqldriver.Error
				if errors.As(err, &me) && (o.Kind == "view" && me.Number >= 4401 && me.Number <= 4427 || me.Number >= 13559 && me.Number <= 13561) {
					continue // this view or history table cannot be changed; SSMS offers the script too
				}
				if err != nil {
					t.Errorf("%s %s %s: %v\n%s", db, o.Label, kind, err, b.Text)
				}
			}
			if _, err := conn.ExecContext(ctx, "SET "+mode+" OFF"); err != nil {
				t.Fatal(err)
			}
		}
	}
	t.Logf("%d scripts checked", n)
}
