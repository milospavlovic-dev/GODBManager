package tsql

import (
	"fmt"
	"strings"
	"testing"
)

func TestRisks(t *testing.T) {
	// want is "line!" for a loss of data and "line?" for the others.
	tests := []struct{ sql, want string }{
		{"SELECT * FROM t; INSERT t VALUES (1); CREATE TABLE a (b int); EXEC dbo.p; UPDATE STATISTICS t", ""},
		{"DROP TABLE dbo.t", "1!"},
		{"DROP\u00a0TABLE\u00a0dbo.t;\u00a0DELETE\u2003FROM\u00a0t", "1! 1!"},
		{"TRUNCATE\x01TABLE dbo.t", "1!"},
		{"DROP TABLE IF EXISTS #a, tempdb..#b", ""},
		{"DROP TABLE #a, dbo.b", "1!"},
		{"DROP INDEX i ON #t; DROP INDEX i ON dbo.t", "1!"},
		{"DROP DATABASE [x y]", "1!"},
		{"IF OBJECT_ID('t') IS NOT NULL DROP TABLE t", "1!"},
		{"IF EXISTS (SELECT 1 FROM t)\nBEGIN\n  TRUNCATE TABLE t\nEND", "3!"},
		{"TRUNCATE TABLE #t", ""},
		{"DELETE FROM t", "1!"},
		{"DELETE t WHERE a = 1", ""},
		{"DELETE FROM t WHERE a IN (SELECT a FROM b)", ""},
		{"DELETE FROM t OUTPUT deleted.a INTO @x (a)", "1!"},
		{"UPDATE t SET a = (SELECT 1 FROM b WHERE b.x = 1)", "1!"},
		{"UPDATE t SET a = CASE WHEN b = 1 THEN 2 ELSE 3 END WHERE c = 4", ""},
		{"UPDATE t SET a = 1\nSELECT * FROM t WHERE a = 2", "1!"},
		{"UPDATE #t SET a = 1; DELETE @t; DELETE FROM #t", ""},
		{"UPDATE x SET a = 1 FROM #t AS x", ""},
		{"UPDATE x SET a = 1 FROM dbo.t AS x", "1!"},
		{"DELETE x FROM dbo.t AS x JOIN #ids i ON i.id = x.id", "1?"},
		{"DELETE TOP (100) FROM dbo.t", "1?"},
		{"DELETE TOP (100) FROM #t", ""},
		{"WITH d AS (SELECT * FROM t) DELETE FROM d WHERE n > 1", ""},
		{"WITH d AS (SELECT * FROM t WHERE a = 1) DELETE FROM d", "1!"},
		{"ALTER TABLE t ADD c int", "1?"},
		{"ALTER TABLE t DROP COLUMN c", "1!"},
		{"ALTER TABLE t\nDROP COLUMN c", "1? 2!"},
		{"ALTER TABLE t DROP CONSTRAINT c", "1?"},
		{"ALTER TABLE #t ADD c int", ""},
		{"ALTER DATABASE x SET OFFLINE WITH ROLLBACK IMMEDIATE", "1?"},
		{"CREATE PROC p AS\nDELETE FROM t\nDROP TABLE t", ""},
		{"CREATE PROC p AS DELETE FROM t\nGO\nDELETE FROM t", "3!"},
		{"ALTER PROCEDURE p AS DELETE FROM t", "1?"},
		{"CREATE OR ALTER VIEW v AS SELECT 1 AS a", "1?"},
		{"CREATE TRIGGER x ON t AFTER INSERT, UPDATE, DELETE AS DELETE FROM u", ""},
		{"CREATE TABLE a (b int REFERENCES c ON DELETE CASCADE ON UPDATE CASCADE)", ""},
		{"GRANT DELETE ON t TO u; GRANT SELECT, ALTER ON t TO u", ""},
		{"DENY SELECT ON t TO u; REVOKE SELECT ON t TO u", "1? 1?"},
		{"MERGE t USING s ON t.a = s.a WHEN MATCHED THEN UPDATE SET b = 1 WHEN NOT MATCHED THEN INSERT (a) VALUES (1);", ""},
		{"MERGE INTO dbo.t AS t USING s ON t.a = s.a WHEN NOT MATCHED BY SOURCE THEN DELETE;", "1!"},
		{"MERGE TOP (5) t USING s ON t.a = s.a WHEN NOT MATCHED BY SOURCE THEN UPDATE SET b = 0;", "1?"},
		{"MERGE t USING s ON t.a = s.a WHEN NOT MATCHED BY SOURCE AND t.x = 1 THEN DELETE;", ""},
		{"WITH c AS (SELECT 1 AS a) MERGE #t AS t USING c ON t.a = c.a WHEN NOT MATCHED BY SOURCE THEN DELETE;", ""},
		{"RESTORE DATABASE x FROM DISK = 'a' WITH REPLACE", "1!"},
		{"RESTORE HEADERONLY FROM DISK = 'a'", ""},
		{"SELECT 1\nSHUTDOWN", "2!"},
		{"SHUTDOWN WITH NOWAIT", "1!"},
		{"KILL 55; RECONFIGURE; DBCC SHRINKFILE (1); DBCC CHECKDB", "1? 1? 1?"},
		{"DBCC CHECKDB (x, REPAIR_ALLOW_DATA_LOSS)", "1!"},
		{"EXEC ('DROP TABLE t'); EXEC sp_executesql N'\nDELETE FROM t'", "1! 2!"},
		{"EXEC dbo.p 'DROP TABLE t'", ""},
		{"-- DROP TABLE t\n/* DELETE FROM t */ PRINT 'DROP TABLE t'", ""},
		{"SELECT 1\nGO 3\nupdate t\nset a = 1", "3!"},
		{"DECLARE c CURSOR FOR SELECT a FROM t FOR UPDATE OF a", ""},
		{"UPDATE t SET a = 1 WHERE CURRENT OF c", ""},
		{"BEGIN TRAN DELETE dbo.t ROLLBACK", "1!"},
	}
	for _, tt := range tests {
		risks, err := Risks(tt.sql)
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, r := range risks {
			mark := "?"
			if r.Loss {
				mark = "!"
			}
			got = append(got, fmt.Sprint(r.Line)+mark)
			if r.Text == "" || r.Reason == "" {
				t.Errorf("%q: empty %+v", tt.sql, r)
			}
		}
		if g := strings.Join(got, " "); g != tt.want {
			t.Errorf("%q\n got %q, want %q: %+v", tt.sql, g, tt.want, risks)
		}
	}
}

func TestRisksFollowUse(t *testing.T) {
	risks, err := Risks("DROP TABLE a\nUSE [My DB]\nDROP TABLE b\nEXEC ('USE other DROP TABLE c')\nGO\nDROP TABLE d")
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, r := range risks {
		got = append(got, r.Database)
	}
	if g := strings.Join(got, ","); g != ",My DB,other,My DB" {
		t.Errorf("databases %q", g)
	}
}

func FuzzRisks(f *testing.F) {
	for _, s := range []string{"DROP TABLE a, b", "UPDATE TOP (1 t", "DELETE x FROM (SELECT 1", "EXEC ('EXEC(''DROP')", "DROP INDEX i ON", "ALTER", "TRUNCATE", "UPDATE TOP"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) { Risks(s) })
}
