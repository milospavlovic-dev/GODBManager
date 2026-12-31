package mssql

import (
	"strings"
	"testing"
	"time"
)

func TestFormatTimes(t *testing.T) {
	ts := time.Date(2026, 12, 24, 10, 11, 12, 123456700, time.FixedZone("", 3600))
	tests := []struct {
		typ   string
		scale int
		want  string
	}{
		{"DATE", 0, "2026-12-24"},
		{"TIME", 3, "10:11:12.123"},
		{"TIME", 0, "10:11:12"},
		{"DATETIME", 0, "2026-12-24 10:11:12.123"},
		{"SMALLDATETIME", 0, "2026-12-24 10:11:12"},
		{"DATETIME2", 7, "2026-12-24 10:11:12.1234567"},
		{"DATETIME2", 2, "2026-12-24 10:11:12.12"},
		{"DATETIMEOFFSET", 4, "2026-12-24 10:11:12.1234 +01:00"},
	}
	for _, tt := range tests {
		if got := *(colFormat{typ: tt.typ, scale: tt.scale}).format(ts); got != tt.want {
			t.Errorf("%s(%d) = %q, want %q", tt.typ, tt.scale, got, tt.want)
		}
	}
}

func TestFormatScalars(t *testing.T) {
	tests := []struct {
		typ  string
		v    any
		want string
	}{
		{"BIT", true, "1"},
		{"BIGINT", int64(-9223372036854775808), "-9223372036854775808"},
		{"REAL", float64(float32(0.1)), "0.1"},
		{"FLOAT", 1e20, "1E+20"},
		{"FLOAT", 1234567.0, "1234567"},
		{"FLOAT", -123456789012345.0, "-123456789012345"},
		{"FLOAT", 1e15, "1E+15"},
		{"FLOAT", 0.0001, "0.0001"},
		{"FLOAT", 0.00001, "1E-05"},
		{"FLOAT", 0.0, "0"},
		{"REAL", float64(float32(1234567)), "1234567"},
		{"REAL", 1e7, "1E+07"},
		{"SQL_VARIANT", []byte("1.50"), "1.50"},
		{"SQL_VARIANT", []byte{1, 2}, "0x0102"},
		{"DECIMAL", []byte("12.50"), "12.50"},
		{"VARBINARY", []byte{0x0a, 0xff}, "0x0AFF"},
	}
	for _, tt := range tests {
		if got := *(colFormat{typ: tt.typ}).format(tt.v); got != tt.want {
			t.Errorf("%s %v = %q, want %q", tt.typ, tt.v, got, tt.want)
		}
	}
	if (colFormat{typ: "INT"}).format(nil) != nil {
		t.Error("NULL must stay nil")
	}
}

func TestTruncateLikeSSMSGrid(t *testing.T) {
	long := strings.Repeat("ž", maxNonXMLChars+10)
	if got := []rune(*(colFormat{typ: "NVARCHAR"}).format(long)); len(got) != maxNonXMLChars {
		t.Errorf("nvarchar kept %d chars, want %d", len(got), maxNonXMLChars)
	}
	if got := []rune(*(colFormat{typ: "XML"}).format(long)); len(got) != maxNonXMLChars+10 {
		t.Errorf("xml truncated to %d chars", len(got))
	}
}
