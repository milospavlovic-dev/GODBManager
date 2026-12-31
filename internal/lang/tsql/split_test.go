package tsql

import (
	"errors"
	"testing"
)

func TestSplit(t *testing.T) {
	tests := []struct {
		name string
		src  string
		want []Batch
	}{
		{"no go", "SELECT 1", []Batch{{"SELECT 1", 1, 1}}},
		{"two batches", "SELECT 1\nGO\nSELECT 2", []Batch{{"SELECT 1\n", 1, 1}, {"SELECT 2", 3, 1}}},
		{"lower case and spaces", "a\n  go  \nb", []Batch{{"a\n", 1, 1}, {"b", 3, 1}}},
		{"repeat", "INSERT t DEFAULT VALUES\nGO 5\n", []Batch{{"INSERT t DEFAULT VALUES\n", 1, 5}}},
		{"comment after go", "a\nGO -- done\nb", []Batch{{"a\n", 1, 1}, {"b", 3, 1}}},
		{"go in string", "SELECT 'x\nGO\ny'", []Batch{{"SELECT 'x\nGO\ny'", 1, 1}}},
		{"go in block comment", "a\n/*\nGO\n*/\nb", []Batch{{"a\n/*\nGO\n*/\nb", 1, 1}}},
		{"go in line comment", "a\n-- GO\nb", []Batch{{"a\n-- GO\nb", 1, 1}}},
		{"go not alone", "SELECT go FROM t\nGO", []Batch{{"SELECT go FROM t\n", 1, 1}}},
		{"empty batches dropped", "GO\n\nGO\n-- c\nGO\na", []Batch{{"a", 6, 1}}},
		{"crlf", "a\r\nGO\r\nb", []Batch{{"a\r\n", 1, 1}, {"b", 3, 1}}},
		{"go last line no newline", "a\nGO", []Batch{{"a\n", 1, 1}}},
		{"label go: not separator", "a\nGO:\nb", []Batch{{"a\nGO:\nb", 1, 1}}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Split(tt.src)
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got %d batches %+v, want %+v", len(got), got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Errorf("batch %d = %+v, want %+v", i, got[i], tt.want[i])
				}
			}
		})
	}
}

func TestSplitBadCount(t *testing.T) {
	for _, src := range []string{"a\nGO 0", "a\nGO 99999999999"} {
		_, err := Split(src)
		var se *SplitError
		if !errors.As(err, &se) || se.Line != 2 {
			t.Errorf("Split(%q) err = %v, want SplitError on line 2", src, err)
		}
	}
}

func FuzzSplit(f *testing.F) {
	for _, s := range []string{"a\nGO\nb", "GO 3", "'\nGO\n'", "/*\nGO\n*/"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		bs, err := Split(src)
		if err != nil {
			return
		}
		for _, b := range bs {
			if b.Repeat < 1 || b.StartLine < 1 {
				t.Fatalf("bad batch %+v", b)
			}
		}
	})
}
