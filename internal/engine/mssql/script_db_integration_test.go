//go:build integration

package mssql

import (
	"context"
	"database/sql"
	"os"
	"slices"
	"sort"
	"strings"
	"testing"

	"godbmanager/internal/engine"
	"godbmanager/internal/lang/tsql"
)

// A whole database, scripted under another name and run, must give the same
// catalog (ADR-0018).
func TestGenerateScript(t *testing.T) {
	dsn := os.Getenv("GODBM_TEST_DSN")
	if dsn == "" {
		t.Skip("GODBM_TEST_DSN not set")
	}
	for _, src := range []string{"AdventureWorks2022", "WideWorldImporters", "AdventureWorksDW2022"} {
		t.Run(src, func(t *testing.T) {
			t.Parallel()
			generateAndRun(t, dsn, src, "godbm_gen_"+strings.ToLower(src))
		})
	}
}

func generateAndRun(t *testing.T, dsn, src, dst string) {
	ctx := context.Background()
	srv := openServer(t, "GODBM_TEST_DSN").(*server)
	raw, err := sql.Open("sqlserver", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { raw.Close() })
	drop := func() {
		if _, err := raw.ExecContext(ctx, "IF DB_ID(@p1) IS NOT NULL BEGIN ALTER DATABASE "+quoteName(dst)+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+quoteName(dst)+"; END", dst); err != nil {
			t.Errorf("drop %s: %v", dst, err)
		}
	}
	drop()
	t.Cleanup(drop)

	calls := 0
	out, err := srv.GenerateScript(ctx, src, engine.DatabaseScriptOptions{Name: dst, Create: true, Security: true}, func(done, total int) { calls++ })
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%d objects, %d KB, not scripted: %q", out.Objects, len(out.Text)/1024, out.Missing)
	if calls == 0 || out.Objects == 0 {
		t.Fatal("no progress or no objects")
	}
	if f := os.Getenv("DUMPDIR"); f != "" {
		os.WriteFile(f+"/"+dst+".sql", []byte(out.Text), 0o600)
	}
	batches, err := tsql.Split(out.Text)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := raw.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	var fullText bool
	if err := raw.QueryRowContext(ctx, "SELECT CAST(FULLTEXTSERVICEPROPERTY('IsFullTextInstalled') AS bit)").Scan(&fullText); err != nil {
		t.Fatal(err)
	}
	failed := 0
	for _, b := range batches {
		if strings.Contains(b.Text, "USE "+quoteName(src)) {
			t.Fatalf("line %d uses the source database", b.StartLine)
		}
		if _, err := conn.ExecContext(ctx, b.Text); err != nil {
			// The container has no full-text search: the index and the one
			// procedure that uses it cannot be created here.
			if n, ok := sqlError(err); ok && !fullText && (n.Number == 7609 || n.Number == 7601) {
				continue
			}
			if failed++; failed > 8 {
				t.Fatal("too many errors")
			}
			t.Errorf("line %d: %v\n%.700s", b.StartLine, err, b.Text)
		}
	}
	if src == "AdventureWorksDW2022" { // run again: the database exists, so nothing may change
		errs := 0
		for _, b := range batches {
			if _, err := conn.ExecContext(ctx, b.Text); err != nil {
				if errs == 0 && !strings.Contains(err.Error(), "already exists. Nothing is executed") {
					t.Errorf("second run, line %d: %v", b.StartLine, err)
				}
				errs++
			}
		}
		if errs == 0 {
			t.Error("the second run did not stop")
		}
	}
	conn.ExecContext(ctx, "USE master")
	for _, f := range []func(*testing.T, *sql.DB, string) string{fingerprint, databaseFacts} {
		a, b := strings.Split(f(t, raw, src), "\n"), strings.Split(f(t, raw, dst), "\n")
		if !fullText {
			skip := false // the definition has many lines, up to the next fact
			a = slices.DeleteFunc(a, func(x string) bool {
				if x == "" || strings.HasPrefix(x, "mod ") || strings.HasPrefix(x, "tbl ") || strings.HasPrefix(x, "tr ") {
					skip = strings.Contains(x, "uspSearchCandidateResumes") || skip && x == ""
				}
				return skip || strings.Contains(x, "uspSearchCandidateResumes")
			})
		}
		diffLines(t, src, a, b)
		t.Logf("%d facts compared", len(a))
	}
}

// When the database cannot be opened nothing may land in master.
func TestGenerateScriptStopsWithoutDatabase(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN").(*server)
	ctx := context.Background()
	out, err := srv.GenerateScript(ctx, "AdventureWorksDW2022", engine.DatabaseScriptOptions{Name: "godbm_does_not_exist"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	ses, err := srv.dbSession(ctx, "tempdb") // stands in for master
	if err != nil {
		t.Fatal(err)
	}
	defer ses.Close()
	batches, err := tsql.Split(out.Text)
	if err != nil {
		t.Fatal(err)
	}
	errs := 0
	for _, b := range batches[:min(len(batches), 40)] {
		if _, err := ses.conn.ExecContext(ctx, b.Text); err != nil {
			errs++
		}
	}
	ses.conn.ExecContext(ctx, "SET NOEXEC OFF")
	var n int
	if err := ses.conn.QueryRowContext(ctx, "SELECT COUNT(*) FROM sys.tables WHERE name LIKE 'Dim%' OR name LIKE 'Fact%'").Scan(&n); err != nil || n != 0 || errs != 2 {
		t.Fatalf("%d tables were created, %d errors, %v", n, errs, err)
	}
}

// Script Database as CREATE holds every object, not only the empty database.
func TestScriptDatabaseHasEverything(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN").(*server)
	ctx := context.Background()
	ref := engine.NodeRef{Kind: "database", DB: "AdventureWorks2022"}
	var objs []engine.Node
	for _, f := range []string{"tables", "views", "procedures", "tvfunctions", "scalarfunctions"} {
		objs = append(objs, children(t, srv, engine.NodeRef{Kind: f, DB: ref.DB})...)
	}
	for _, kind := range []string{engine.ScriptCreate, engine.ScriptDropCreate} {
		text, err := srv.Script(ctx, ref, kind)
		if err != nil {
			t.Fatal(err)
		}
		if has := strings.Contains(text, "\nDROP DATABASE [AdventureWorks2022]"); has != (kind == engine.ScriptDropCreate) || !strings.Contains(text, "\nCREATE DATABASE [AdventureWorks2022]") {
			t.Errorf("%s: DROP DATABASE present: %v", kind, has)
		}
		n := 0
		for _, o := range objs {
			if o.ID <= 0 {
				continue // the System Tables folder
			}
			if n++; !strings.Contains(text, " "+twoPart(o.Schema, o.Name)+"    Script Date:") {
				t.Errorf("%s: %s is missing", kind, o.Label)
			}
		}
		t.Logf("%s: %d objects", kind, n)
	}
}

// diffLines reports the lines only one side has.
func diffLines(t *testing.T, what string, a, b []string) {
	t.Helper()
	count := map[string]int{}
	for _, x := range a {
		count[x]++
	}
	for _, x := range b {
		count[x]--
	}
	var diff []string
	for x, n := range count {
		if n > 0 {
			diff = append(diff, x+"   <- only in the original")
		} else if n < 0 {
			diff = append(diff, x+"   <- only in the copy")
		}
	}
	sort.Strings(diff)
	for i, d := range diff {
		if i == 30 {
			t.Errorf("... %d differences", len(diff))
			break
		}
		t.Errorf("%s: %.300s", what, d)
	}
}

// databaseFacts is what fingerprint does not describe.
func databaseFacts(t *testing.T, db *sql.DB, name string) string {
	t.Helper()
	q := strings.ReplaceAll(`
SELECT 'schema ' + s.name + ' ' + p.name COLLATE DATABASE_DEFAULT FROM {db}.sys.schemas AS s JOIN {db}.sys.database_principals AS p ON p.principal_id = s.principal_id
UNION ALL SELECT CONCAT('object ', s.name, '.', o.name, ' ', o.type) COLLATE DATABASE_DEFAULT FROM {db}.sys.objects AS o JOIN {db}.sys.schemas AS s ON s.schema_id = o.schema_id
  WHERE o.is_ms_shipped = 0 AND o.type NOT IN ('TT', 'ST') AND NOT (o.parent_object_id IN (SELECT type_table_object_id FROM {db}.sys.table_types))
UNION ALL SELECT CONCAT('type ', s.name, '.', t.name, ' ', t.max_length, ',', t.precision, ',', t.scale, ' ', t.is_nullable, t.is_table_type) COLLATE DATABASE_DEFAULT
  FROM {db}.sys.types AS t JOIN {db}.sys.schemas AS s ON s.schema_id = t.schema_id WHERE t.is_user_defined = 1
UNION ALL SELECT CONCAT('ttcol ', t.name, '.', c.name, ' ', c.system_type_id, ',', c.max_length, ' ', c.is_nullable, c.is_identity, ' mem=', t.is_memory_optimized) COLLATE DATABASE_DEFAULT
  FROM {db}.sys.table_types AS t JOIN {db}.sys.all_columns AS c ON c.object_id = t.type_table_object_id
UNION ALL SELECT CONCAT('ttidx ', t.name, ' ', i.type, i.is_primary_key, i.is_unique, ' ', h.bucket_count) COLLATE DATABASE_DEFAULT
  FROM {db}.sys.table_types AS t JOIN {db}.sys.indexes AS i ON i.object_id = t.type_table_object_id
  LEFT JOIN {db}.sys.hash_indexes AS h ON h.object_id = i.object_id AND h.index_id = i.index_id
UNION ALL SELECT CONCAT('seq ', q.name, ' ', CAST(q.start_value AS varchar(30)), ' ', CAST(q.increment AS varchar(30)), ' ', CAST(q.minimum_value AS varchar(30)), ' ',
  CAST(q.maximum_value AS varchar(30)), ' ', q.is_cycling, q.is_cached, q.cache_size, ' ', q.system_type_id) COLLATE DATABASE_DEFAULT FROM {db}.sys.sequences AS q
UNION ALL SELECT CONCAT('mask ', OBJECT_NAME(object_id, DB_ID('{name}')), '.', name, ' ', masking_function) COLLATE DATABASE_DEFAULT FROM {db}.sys.masked_columns WHERE is_masked = 1
UNION ALL SELECT CONCAT('mem ', name, ' ', is_memory_optimized, durability_desc, ' ', lock_escalation_desc) COLLATE DATABASE_DEFAULT FROM {db}.sys.tables
UNION ALL SELECT CONCAT('hash ', OBJECT_NAME(object_id, DB_ID('{name}')), ' ', name, ' ', bucket_count) COLLATE DATABASE_DEFAULT FROM {db}.sys.hash_indexes AS h
  WHERE NOT EXISTS (SELECT * FROM {db}.sys.table_types AS t WHERE t.type_table_object_id = h.object_id)
UNION ALL SELECT CONCAT('stat ', OBJECT_NAME(st.object_id, DB_ID('{name}')), ' ', st.name, ' ', st.no_recompute, st.is_incremental, ' ', st.filter_definition, ' ', c.name, ' ', x.stats_column_id) COLLATE DATABASE_DEFAULT
  FROM {db}.sys.stats AS st JOIN {db}.sys.stats_columns AS x ON x.object_id = st.object_id AND x.stats_id = st.stats_id JOIN {db}.sys.columns AS c ON c.object_id = x.object_id AND c.column_id = x.column_id
  WHERE st.user_created = 1
UNION ALL SELECT CONCAT('part ', OBJECT_NAME(p.object_id, DB_ID('{name}')), ' ', i.name, ' ', p.partition_number, ' ', p.data_compression_desc) COLLATE DATABASE_DEFAULT
  FROM {db}.sys.partitions AS p JOIN {db}.sys.indexes AS i ON i.object_id = p.object_id AND i.index_id = p.index_id JOIN {db}.sys.tables AS t ON t.object_id = p.object_id
UNION ALL SELECT CONCAT('range ', f.name, ' ', f.boundary_value_on_right, ' ', v.boundary_id, ' ', CONVERT(nvarchar(60), v.value, 121)) COLLATE DATABASE_DEFAULT
  FROM {db}.sys.partition_functions AS f JOIN {db}.sys.partition_range_values AS v ON v.function_id = f.function_id
UNION ALL SELECT CONCAT('dest ', ps.name, ' ', d.destination_id, ' ', ds.name) COLLATE DATABASE_DEFAULT FROM {db}.sys.partition_schemes AS ps
  JOIN {db}.sys.destination_data_spaces AS d ON d.partition_scheme_id = ps.data_space_id JOIN {db}.sys.data_spaces AS ds ON ds.data_space_id = d.data_space_id
UNION ALL SELECT CONCAT('xmlns ', c.name, ' ', n.name) COLLATE DATABASE_DEFAULT FROM {db}.sys.xml_schema_collections AS c JOIN {db}.sys.xml_schema_namespaces AS n ON n.xml_collection_id = c.xml_collection_id
UNION ALL SELECT CONCAT('xmlcomp ', c.name, ' ', COUNT(*)) COLLATE DATABASE_DEFAULT FROM {db}.sys.xml_schema_collections AS c
  JOIN {db}.sys.xml_schema_components AS n ON n.xml_collection_id = c.xml_collection_id GROUP BY c.name
UNION ALL SELECT CONCAT('user ', name, ' ', type, ' ', authentication_type, ' ', default_schema_name) COLLATE DATABASE_DEFAULT FROM {db}.sys.database_principals
UNION ALL SELECT CONCAT('member ', r.name, ' ', m.name) COLLATE DATABASE_DEFAULT FROM {db}.sys.database_role_members AS x
  JOIN {db}.sys.database_principals AS r ON r.principal_id = x.role_principal_id JOIN {db}.sys.database_principals AS m ON m.principal_id = x.member_principal_id
UNION ALL SELECT CONCAT('perm ', p.state, ' ', p.permission_name, ' ', g.name, ' ', p.class, ' ', CASE WHEN p.class = 1 THEN OBJECT_NAME(p.major_id, DB_ID('{name}')) END, ' ', p.minor_id) COLLATE DATABASE_DEFAULT
  FROM {db}.sys.database_permissions AS p JOIN {db}.sys.database_principals AS g ON g.principal_id = p.grantee_principal_id WHERE p.major_id >= 0
UNION ALL SELECT CONCAT('policy ', p.name, ' ', p.is_enabled, p.is_schema_bound, ' ', x.predicate_type_desc, ' ', x.operation_desc, ' ', x.predicate_definition) COLLATE DATABASE_DEFAULT
  FROM {db}.sys.security_policies AS p JOIN {db}.sys.security_predicates AS x ON x.object_id = p.object_id
UNION ALL SELECT CONCAT('file ', name, ' ', type, ' ', growth, ' ', max_size, ' ', is_percent_growth) COLLATE DATABASE_DEFAULT FROM {db}.sys.database_files
UNION ALL SELECT CONCAT('group ', name, ' ', type, ' ', is_default) COLLATE DATABASE_DEFAULT FROM {db}.sys.filegroups
UNION ALL SELECT CONCAT('db ', compatibility_level, ' ', recovery_model_desc, ' ', collation_name, ' ', page_verify_option_desc, ' ', is_read_committed_snapshot_on, snapshot_isolation_state,
  is_ansi_nulls_on, is_quoted_identifier_on, is_auto_create_stats_on, is_auto_update_stats_async_on, is_query_store_on, is_parameterization_forced, is_broker_enabled, is_memory_optimized_elevate_to_snapshot_on,
  ' ', target_recovery_time_in_seconds, ' ', delayed_durability_desc, ' ', containment) COLLATE DATABASE_DEFAULT FROM sys.databases WHERE name = '{name}'`, "{db}", quoteName(name))
	rows, err := db.Query(strings.ReplaceAll(q, "{name}", name))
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
	return strings.Join(lines, "\n")
}

// Statistics that someone made are part of the database.
func TestGenerateScriptStatistics(t *testing.T) {
	dsn := os.Getenv("GODBM_TEST_DSN")
	if dsn == "" {
		t.Skip("GODBM_TEST_DSN not set")
	}
	t.Parallel()
	const src = "godbm_stat_src"
	ctx := context.Background()
	raw, err := sql.Open("sqlserver", dsn)
	if err != nil {
		t.Fatal(err)
	}
	drop := func() {
		raw.ExecContext(ctx, "IF DB_ID(N'"+src+"') IS NOT NULL BEGIN ALTER DATABASE "+src+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+src+"; END")
	}
	t.Cleanup(func() { drop(); raw.Close() })
	drop()
	conn, err := raw.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	for _, x := range []string{
		"CREATE DATABASE " + src, "USE " + src,
		"CREATE PARTITION FUNCTION pf (int) AS RANGE RIGHT FOR VALUES (10, 20)", "CREATE PARTITION SCHEME ps AS PARTITION pf ALL TO ([PRIMARY])",
		"CREATE TABLE dbo.[a ]]b] (id int NOT NULL PRIMARY KEY, x int NOT NULL, [y z] nvarchar(20) NULL, twice AS x * 2)",
		"CREATE TABLE dbo.part (id int NOT NULL, x int NULL) ON ps (id)",
		"CREATE STATISTICS [two ]] cols] ON dbo.[a ]]b] ([y z], x)", "CREATE STATISTICS filtered ON dbo.[a ]]b] (x) WHERE [y z] = N'it''s' AND x > 5 WITH NORECOMPUTE",
		"CREATE STATISTICS computed ON dbo.[a ]]b] (twice)", "CREATE STATISTICS inc ON dbo.part (x) WITH NORECOMPUTE, INCREMENTAL = ON",
		"CREATE VIEW dbo.v WITH SCHEMABINDING AS SELECT id, x FROM dbo.[a ]]b]", "CREATE UNIQUE CLUSTERED INDEX cv ON dbo.v (id)", "CREATE STATISTICS onview ON dbo.v (x)",
		"USE master",
	} {
		if _, err := conn.ExecContext(ctx, x); err != nil {
			t.Fatalf("%s: %v", x, err)
		}
	}
	if n := strings.Count(databaseFacts(t, raw, src), "stat "); n != 6 { // one has two columns
		t.Fatalf("%d facts about statistics", n)
	}
	generateAndRun(t, dsn, src, "godbm_gen_stat")
}
