package mssql

import (
	"strings"
	"testing"
)

func TestStatistics(t *testing.T) {
	temp := "#c" + strings.Repeat("_", 114) + "0000000001C7"
	for _, c := range []struct {
		number       int
		text         string
		kind, table  string
		reads        int64
		values       int
		name         string // of the last value
		cpu, elapsed int64
	}{
		{3615, "Table 'Person'. Scan count 1, logical reads 67, physical reads 1, lob logical reads 0.", "io", "Person", 67, 4, "lob logical reads", 0, 0},
		{3615, "Table 'it's a. b, 5'. Scan count 1, logical reads 2.", "io", "it's a. b, 5", 2, 2, "logical reads", 0, 0},
		{3615, "Table '" + temp + "'. Scan count 0, logical reads 9.", "io", "#c", 9, 2, "logical reads", 0, 0},
		{3615, "Tabelle: „Store“. Anzahl von Überprüfungen: 1, logische Lesevorgänge: 2, LOB-Read-Ahead-Lesevorgänge: 0.", "io", "Store", 2, 3, "LOB-Read-Ahead-Lesevorgänge", 0, 0},
		{3615, "テーブル 'Store'。スキャン回数 1、論理読み取り数 2。", "io", "Store", 2, 2, "論理読み取り数", 0, 0},
		{3642, "Table 'f'. Segment reads 1, segment skipped 4.", "io", "f", 0, 2, "segment skipped", 0, 0},
		{3612, "\n SQL Server Execution Times:\n   CPU time = 7 ms,  elapsed time = 81 ms.", "time", "", 0, 0, "", 7, 81},
		{3613, "SQL Server-Analyse- und Kompilierzeit: \n, CPU-Zeit = 3 ms, verstrichene Zeit = 4 ms.", "compile", "", 0, 0, "", 3, 4},
	} {
		s := statistics(c.number, c.text)
		if s == nil {
			t.Errorf("%q: not read", c.text)
			continue
		}
		if s.Kind != c.kind || s.Table != c.table || s.Reads != c.reads || len(s.Values) != c.values || s.CPU != c.cpu || s.Elapsed != c.elapsed {
			t.Errorf("%q: %+v", c.text, *s)
		}
		if c.values > 0 && s.Values[len(s.Values)-1].Name != c.name {
			t.Errorf("%q: last value %q", c.text, s.Values[len(s.Values)-1].Name)
		}
	}
	for _, c := range []struct {
		number int
		text   string
	}{{0, "Table 'x'. Scan count 1, logical reads 1."}, {50000, "CPU 1 2"}, {3615, "something else"}, {3615, "Table 'x'. what"}, {3615, "Table 'x'. "}, {3615, "'. a 1"}, {3612, ""}} {
		if s := statistics(c.number, c.text); s != nil {
			t.Errorf("%d %q: %+v", c.number, c.text, *s)
		}
	}
}
