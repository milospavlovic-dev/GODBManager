package tsql

import "strings"

// UpperWord looks at the word that ends at byte offset end. If it is a
// T-SQL word written with small letters, it returns where the word begins
// and how it is written in capitals.
//
// Only words that cannot be a name at that place count: a column may be
// called type or date, and in a case-sensitive database its case matters.
// A data type counts where a type is written.
func UpperWord(src string, end int) (start int, upper string, ok bool) {
	toks := Lex(src)
	at := -1
	var sig []Token // tokens without trivia, up to the word
	for i, t := range toks {
		if t.Start >= end {
			break
		}
		if t.Kind <= BlockComment {
			continue
		}
		sig = append(sig, t)
		if t.End == end {
			at = i
		}
	}
	if at < 0 || toks[at].Kind != Word {
		return 0, "", false
	}
	word := toks[at].Text(src)
	up := strings.ToUpper(word)
	if up == word {
		return 0, "", false
	}
	n := len(sig) - 1 // the word in sig
	prev := func(k int) string {
		if n-k < 0 {
			return ""
		}
		return strings.ToUpper(sig[n-k].Text(src))
	}
	next := ""
	for _, t := range toks[at+1:] {
		if t.Kind > BlockComment {
			next = t.Text(src)
			break
		}
	}
	yes := func() (int, string, bool) { return toks[at].Start, up, true }

	switch {
	case prev(1) == "." || up == "PUBLIC": // public is also the name of a role
		return 0, "", false
	case strings.HasPrefix(up, "@@"):
		for _, g := range globals {
			if g == up {
				return yes()
			}
		}
		return 0, "", false
	case reserved[up]:
		return yes()
	case up == "GO":
		lo, hi := at, at
		for lo > 0 && toks[lo-1].Kind != Newline {
			lo--
		}
		for hi < len(toks) && toks[hi].Kind != Newline {
			hi++
		}
		if _, isGo, _ := goLine(toks[lo:hi], src); isGo {
			return yes()
		}
		return 0, "", false
	case words[up] == Function && next == "(":
		// "INSERT INTO format (" and "WITH rank (" are names.
		switch prev(1) {
		case "INTO", "TABLE", "VIEW", "REFERENCES", "WITH", "ON", "UPDATE", "INDEX", "INSERT", "EXEC", "EXECUTE", "AS":
			return 0, "", false
		}
		return yes()
	}
	if upperTypes[up] {
		c := newAnalysis(src, toks, "", &Catalog{})
		c.s = newScript(src, toks, toks[at].Start)
		levels := c.s.levels()
		in := levels[len(levels)-1]
		if c.place(levels, c.s.sourcesOf(in.lo, in.hi, c.s.cur), c.s.cur) == plType {
			return yes()
		}
	}
	for _, p := range strings.Fields(upperAfter[up]) {
		if p == prev(1) {
			return yes()
		}
	}
	for _, h := range tableHints {
		if h != up {
			continue
		}
		for i := n - 1; i > 0; i-- { // WITH (a, b
			switch sig[i].Text(src) {
			case "(":
				if strings.EqualFold(sig[i-1].Text(src), "WITH") || up == "NOLOCK" && i == n-1 && next == ")" {
					return yes()
				}
				return 0, "", false
			case ")", ";":
				return 0, "", false
			}
		}
	}
	return 0, "", false
}

// upperTypes are the data types that are words of the language.
var upperTypes = func() map[string]bool {
	m := map[string]bool{"TIMESTAMP": true, "INTEGER": true, "DEC": true, "CHARACTER": true}
	for _, w := range dataTypes {
		if w == strings.ToUpper(w) {
			m[w] = true
		}
	}
	return m
}()

// upperAfter lists the words that are not reserved, with the words that
// make them T-SQL when they stand before them.
var upperAfter = map[string]string{
	"APPLY": "CROSS OUTER", "TRY": "BEGIN END", "CATCH": "BEGIN END", "MATCHED": "WHEN NOT", "THROW": "BEGIN ; THEN ELSE",
	"PARTITION": "(", "ROWS": "ROWS", "UNBOUNDED": "BETWEEN AND ROWS RANGE", "PRECEDING": "UNBOUNDED", "FOLLOWING": "UNBOUNDED",
	"NEXT": "FETCH", "FIRST": "FETCH", "ONLY": "ROWS ROW READ", "TIES": "WITH",
	"NOCOUNT": "SET", "XACT_ABORT": "SET", "QUOTED_IDENTIFIER": "SET", "ANSI_NULLS": "SET", "ANSI_PADDING": "SET", "ANSI_WARNINGS": "SET",
	"ARITHABORT": "SET", "CONCAT_NULL_YIELDS_NULL": "SET", "IO": "STATISTICS", "TIME": "STATISTICS",
	"ISOLATION": "TRANSACTION", "LEVEL": "ISOLATION", "SNAPSHOT": "LEVEL", "SERIALIZABLE": "LEVEL", "REPEATABLE": "LEVEL",
	"COMMITTED": "READ", "UNCOMMITTED": "READ", "RECOMPILE": "( WITH", "SCHEMABINDING": "WITH",
	"SEQUENCE": "CREATE ALTER DROP", "SYNONYM": "CREATE ALTER DROP", "LOGIN": "CREATE ALTER DROP", "ROLE": "CREATE ALTER DROP", "TYPE": "CREATE DROP",
	"RETURNS": ")",
}
