package tsql

import (
	"reflect"
	"testing"
	"unicode/utf16"
)

func TestHighlight(t *testing.T) {
	src := "SELECT TOP (10) t.Status, COUNT(*) AS n -- note\nFROM sys.objects t WHERE x IS NOT NULL AND @a = N'ž' + @@ROWCOUNT; EXEC sp_who"
	type got struct {
		Text  string
		Class Class
	}
	u := utf16.Encode([]rune(src))
	var out []got
	for _, s := range Highlight(src) {
		out = append(out, got{string(utf16.Decode(u[s.Start:s.End])), s.Class})
	}
	want := []got{
		{"SELECT", Keyword}, {"TOP", Keyword}, {"(", Operator}, {"10", NumberLit}, {")", Operator},
		{",", Operator}, {"COUNT", Function}, {"(*)", Operator}, {"AS", Keyword}, {"-- note", Comment},
		{"FROM", Keyword}, {"WHERE", Keyword}, {"IS", Operator}, {"NOT", Operator}, {"NULL", Operator},
		{"AND", Operator}, {"@a", Variable}, {"=", Operator}, {"N'ž'", StringLit}, {"+", Operator},
		{"@@ROWCOUNT", Global}, {";", Operator}, {"EXEC", Keyword}, {"sp_who", SysProc},
	}
	if !reflect.DeepEqual(out, want) {
		t.Fatalf("got  %v\nwant %v", out, want)
	}
}

func TestHighlightTempTable(t *testing.T) {
	want := []Span{{0, 4, Keyword}, {5, 7, TempTable}, {9, 13, TempTable}, {16, 21, TempTable}}
	if got := Highlight("FROM #a .[#b] x ##cde y"); !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v want %v", got, want)
	}
}

// Offsets are UTF-16 units: a character outside the BMP counts as two.
func TestHighlightUTF16(t *testing.T) {
	spans := Highlight("'😀' SELECT")
	want := []Span{{0, 4, StringLit}, {5, 11, Keyword}}
	if !reflect.DeepEqual(spans, want) {
		t.Fatalf("got %v want %v", spans, want)
	}
}

func FuzzHighlight(f *testing.F) {
	f.Add("SELECT 'a' /* x */ FROM t")
	f.Fuzz(func(t *testing.T, src string) {
		n := len(utf16.Encode([]rune(src)))
		last := 0
		for _, s := range Highlight(src) {
			if s.Start < last || s.End <= s.Start || s.End > n {
				t.Fatalf("bad span %v (last %d, len %d)", s, last, n)
			}
			last = s.End
		}
	})
}
