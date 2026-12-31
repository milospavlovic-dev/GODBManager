package tsql

import (
	"strings"
	"testing"
)

func kinds(src string) string {
	var b []string
	for _, t := range Lex(src) {
		if t.Kind == Whitespace {
			continue
		}
		b = append(b, t.Kind.String()+":"+t.Text(src))
	}
	return strings.Join(b, " ")
}

func TestLex(t *testing.T) {
	tests := []struct{ src, want string }{
		{"SELECT 1", "Word:SELECT Number:1"},
		{"N'it''s'", "String:N'it''s'"},
		{"'a\nb' x", "String:'a\nb' Word:x"},
		{"[my]]col] \"q\"\"x\"", "QuotedIdent:[my]]col] QuotedIdent:\"q\"\"x\""},
		{"/* a /* b */ c */x", "BlockComment:/* a /* b */ c */ Word:x"},
		{"-- c\nx", "LineComment:-- c Newline:\n Word:x"},
		{"@v @@ROWCOUNT #t ##g", "Word:@v Word:@@ROWCOUNT Word:#t Word:##g"},
		{"1.5e-3 .5 0x1F", "Number:1.5e-3 Number:.5 Number:0x1F"},
		{"a<>b>=c", "Word:a Punct:<> Word:b Punct:>= Word:c"},
		{"'open", "String:'open"},
		{"/* open", "BlockComment:/* open"},
		{"čćž_1", "Word:čćž_1"},
		{"SET\u00a0a\u2003\x01\u200bb\u3000", "Word:SET Word:a Word:b"},
		{"-- a\u2028b\u0085c\nd", "LineComment:-- a\u2028b\u0085c Newline:\n Word:d"},
		{"’a \xc2", "Word:’a Word:\xc2"},
		{"a\r\nb", "Word:a Newline:\r\n Word:b"},
	}
	for _, tt := range tests {
		if got := kinds(tt.src); got != tt.want {
			t.Errorf("Lex(%q)\n got %s\nwant %s", tt.src, got, tt.want)
		}
	}
}

func TestLexLines(t *testing.T) {
	src := "a\n'x\ny'\nb\r\nc\r/*\n*/d"
	var got []int
	for _, tk := range Lex(src) {
		if tk.Kind == Word {
			got = append(got, tk.Line)
		}
	}
	want := []int{1, 4, 5, 7}
	if len(got) != len(want) {
		t.Fatalf("lines %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("lines %v, want %v", got, want)
		}
	}
}

func FuzzLex(f *testing.F) {
	for _, s := range []string{"SELECT 1", "'a''b", "/*/*", "[x]]", "N'", "GO 5", "\r\n\r"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, src string) {
		var b strings.Builder
		prev := 0
		for _, tk := range Lex(src) {
			if tk.Start != prev || tk.End <= tk.Start {
				t.Fatalf("bad token %+v after %d", tk, prev)
			}
			b.WriteString(tk.Text(src))
			prev = tk.End
		}
		if b.String() != src {
			t.Fatal("tokens do not rebuild the source")
		}
	})
}
