package mssql

import "testing"

func TestSetsParseOnly(t *testing.T) {
	for text, want := range map[string]int{
		"SET PARSEONLY OFF": 1,
		"SELECT 1;\nset /* x */ parseonly\n off; SELECT 2": 2,
		"SELECT 1\nSET -- x\nPARSEONLY ON":                 3,
		"SELECT 1\nSET\u00a0PARSEONLY\u00a0OFF":            2,
		"SET\x01PARSEONLY OFF":                             1,
		"SET NOEXEC, PARSEONLY OFF":                        1,
		"-- SET PARSEONLY OFF\nSELECT 'SET PARSEONLY OFF'": 0,
		"/* SET PARSEONLY OFF */ SELECT 1":                 0,
		"UPDATE t SET a = 1, parseonly = 2":                0,
		"SET NOCOUNT ON; SELECT parseonly FROM t":          0,
		"SELECT parseonly FROM t":                          0,
		"":                                                 0,
	} {
		if got := setsParseOnly(text); got != want {
			t.Errorf("%q: line %d, want %d", text, got, want)
		}
	}
}
