package tsql

import (
	"strings"
	"testing"
)

func TestUpperWord(t *testing.T) {
	tests := []struct{ src, want string }{ // the bar ends the word; empty: unchanged
		{"select|", "SELECT"}, {"Select| 1", "SELECT"}, {"SELECT|", ""},
		{"SELECT a from| t", "FROM"}, {"SELECT * FROM t order| by a", "ORDER"}, {"a left| join b", "LEFT"},
		{"SELECT count|(*)", "COUNT"}, {"SELECT getdate|()", "GETDATE"}, {"SELECT isnull| (a, 1)", "ISNULL"},
		{"SELECT count| FROM t", ""}, {"INSERT INTO format| (a)", ""}, {"WITH rank| (a) AS (", ""}, {"SELECT dbo.count|(1)", ""},
		{"SELECT type|, value FROM t", ""}, {"SELECT value| FROM t", ""}, {"SELECT status| FROM t", ""}, {"SELECT t.order|", ""},
		{"SELECT date| FROM t", ""}, {"DECLARE @a int|", "INT"}, {"DECLARE @a nvarchar|(10)", "NVARCHAR"},
		{"SELECT CAST(a AS date|) FROM t", "DATE"}, {"SELECT convert(varchar|(10), a)", "VARCHAR"}, {"SELECT TRY_CAST(a AS decimal|(10, 2))", "DECIMAL"},
		{"DECLARE @a INT = 1, @b datetime2|(3)", "DATETIME2"}, {"DECLARE @a sysname|", ""}, {"CREATE TABLE t (a int|, b date)", "INT"},
		{"CREATE TABLE #t (a INT, date date|)", "DATE"}, {"CREATE TABLE #t (a INT, date| date)", ""}, {"DECLARE @t TABLE (a bigint| NOT NULL)", "BIGINT"},
		{"ALTER TABLE t ADD a int|", "INT"}, {"ALTER TABLE t ADD a INT, b bit| NOT NULL", "BIT"}, {"ALTER TABLE t ALTER COLUMN a money|", "MONEY"}, {"ALTER TABLE t ADD date|", ""},
		{"CREATE PROC p @a int|, @b date", "INT"}, {"CREATE FUNCTION f (@a date|) RETURNS int", "DATE"}, {"CREATE FUNCTION f (@a DATE) RETURNS int| AS", "INT"},
		{"SELECT * FROM OPENJSON(@j) WITH (a int| '$.a')", "INT"}, {"SELECT 1 AS date|", ""}, {"SELECT a date| FROM t", ""}, {"SELECT a FROM t ORDER BY date|", ""},
		{"INSERT INTO t (date|)", ""}, {"SELECT text|, time FROM t", ""}, {"SELECT * FROM t AS date|", ""}, {"SELECT @select|", ""}, {"SELECT #from|", ""},
		{"SELECT [from|]", ""}, {"SELECT 'from| x'", ""}, {"-- from|", ""}, {"/* from| */", ""},
		{"SELECT @@rowcount|", "@@ROWCOUNT"}, {"SELECT @@mine|", ""},
		{"SELECT 1\ngo|\n", "GO"}, {"go| 5", "GO"}, {"SELECT go| FROM t", ""}, {"SELECT 1 go|\n", ""},
		{"a cross apply| f", "APPLY"}, {"begin try|", "TRY"}, {"end catch|", "CATCH"}, {"SELECT try| FROM t", ""},
		{"set nocount| on", "NOCOUNT"}, {"SELECT ROW_NUMBER() OVER (partition| BY a)", "PARTITION"},
		{"FROM t WITH (nolock|)", "NOLOCK"}, {"FROM t WITH (ROWLOCK, updlock|)", "UPDLOCK"}, {"FROM t (nolock|)", "NOLOCK"}, {"SELECT f(snapshot|)", ""},
		{"GRANT SELECT TO public|", ""}, {"SELECT 'š' as|", "AS"}, {"foo|", ""}, {"", ""},
	}
	for _, tt := range tests {
		end := max(strings.Index(tt.src, "|"), 0)
		src := strings.Replace(tt.src, "|", "", 1)
		start, up, ok := UpperWord(src, end)
		if up != tt.want || ok != (tt.want != "") || ok && !strings.EqualFold(src[start:end], up) {
			t.Errorf("%s: got %q %v, want %q", tt.src, up, ok, tt.want)
		}
	}
}
