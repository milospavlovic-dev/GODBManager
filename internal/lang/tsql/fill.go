package tsql

import (
	"fmt"
	"strings"
)

// This file writes column lists for the user: the columns that * stands
// for, and the list and the VALUES of INSERT (ADR-0008).

// SugFill is a suggestion that writes a list of columns.
const SugFill = "fill"

const (
	scoreFill = 5000 // before everything else
	lineWidth = 100  // a longer list goes one column to a line,
	shortList = 60   // but not one as short as this

	deepIndent = 40 // from here on the lines begin under the statement
)

// visible leaves out the columns that * does not return.
func visible(cols []ColumnInfo) []ColumnInfo {
	for i := range cols {
		if cols[i].Hidden {
			out := append([]ColumnInfo(nil), cols[:i]...)
			for _, x := range cols[i:] {
				if !x.Hidden {
					out = append(out, x)
				}
			}
			return out
		}
	}
	return cols
}

// star handles the cursor right after a * that stands for columns. The
// cursor token is before the *. It reports whether there is such a *.
func (c *completer) star(end int) bool {
	s := c.s
	quals, at := c.qualifiers()
	if at == 0 {
		return false
	}
	levels := s.levels()
	in := levels[len(levels)-1]
	inner := s.sourcesOf(in.lo, in.hi, s.cur)
	p := &s.toks[at-1]
	if !p.is("SELECT", "DISTINCT", "ALL", "OUTPUT") && !p.punct(",") && !c.afterTop(at) {
		return false
	}
	if len(quals) == 0 && inner.clause != clSelect || len(quals) > 0 && inner.clause != clSelect && inner.clause != clWhere {
		return false
	}
	var from []*source
	if len(quals) == 0 {
		for i := range inner.sources {
			if x := &inner.sources[i]; !x.target && x.name() != "" {
				from = append(from, x)
			}
		}
		c.scope(levels, inner) // inserted and deleted of a trigger get their table
	} else {
		scope := c.scope(levels, inner)
		for _, l := range scope {
			for i := range l {
				if len(from) == 0 && l[i].matches(quals) {
					from = append(from, &l[i])
				}
			}
		}
	}
	if len(from) == 0 {
		return true
	}
	var names []string
	for _, x := range from {
		cols := visible(c.columnList(x))
		if len(cols) == 0 {
			return true // not known (yet): a part of the list would be wrong
		}
		for _, col := range cols {
			if col.Name == "" {
				return true
			}
			n := QuoteIfNeeded(col.Name)
			switch {
			case len(quals) > 0:
				n = c.src[s.toks[at].start:s.toks[s.cur].start] + n // as the user wrote it
			case len(from) > 1:
				n = QuoteIfNeeded(x.name()) + "." + n
			}
			names = append(names, n)
		}
	}
	c.out.From, c.out.To = s.toks[at].start, end
	c.out.Soft = true
	c.fill(columnCount("* → ", len(names)), c.wrap(names, c.out.From, ""), 0, names)
	return true
}

func columnCount(before string, n int) string {
	if n == 1 {
		return before + "1 column"
	}
	return fmt.Sprintf("%s%d columns", before, n)
}

// fill adds a suggestion that writes text and puts the cursor back bytes
// before its end.
func (c *completer) fill(label, text string, back int, names []string) {
	detail := strings.Join(names[:min(len(names), 3)], ", ")
	if len(names) > 3 {
		detail += ", …"
	}
	c.keep(Suggestion{Label: label, Insert: text, Kind: SugFill, Detail: detail, Back: back, score: scoreFill - len(c.out.Items)})
}

// wrap writes names on one line, or each on its own line under the first
// one, which begins at offset at of the text, after more blanks. Far to
// the right they go under the beginning of the line instead.
func (c *completer) wrap(names []string, at int, more string) string {
	lineStart := strings.LastIndexByte(c.src[:at], '\n') + 1
	pad := strings.Map(func(r rune) rune {
		if r == '\t' {
			return r
		}
		return ' '
	}, c.src[lineStart:at]) + more
	one := strings.Join(names, ", ")
	if len(pad)+len(one) <= lineWidth || len(one) <= shortList {
		return one
	}
	if len(pad) > deepIndent {
		line := c.src[lineStart:at]
		pad = line[:len(line)-len(strings.TrimLeft(line, " \t"))] + "    "
	}
	return strings.Join(names, ",\n"+pad)
}

// fillable returns the columns of a table that INSERT can write.
func fillable(cols []ColumnInfo) []string {
	var out []string
	for _, x := range cols {
		if x.Auto == "" && x.Name != "" {
			out = append(out, QuoteIfNeeded(x.Name))
		}
	}
	return out
}

// insertTarget returns the table of the INSERT at l and the index after its
// name, or nil.
func (c *completer) insertTarget(l level) (*source, int) {
	s := c.s
	if l.lo >= l.hi || !s.toks[l.lo].is("INSERT") {
		return nil, 0
	}
	q := s.sourcesOf(l.lo, l.hi, -1)
	for i := range q.sources {
		if x := &q.sources[i]; x.target {
			_, end := s.readName(x.pos, l.hi)
			return x, end
		}
	}
	return nil, 0
}

// afterInsert is for the place after "INSERT INTO table": the list of
// columns, with VALUES when that is not there yet. It reports whether the
// cursor is there.
func (c *completer) afterInsert(l level) bool {
	s := c.s
	x, end := c.insertTarget(l)
	if x == nil || end != s.cur || c.prefix != "" || c.quoted || s.toks[s.cur-1].punct(".") {
		return false
	}
	next := s.cur + 1
	if next < l.hi && !s.toks[next].is("VALUES", "OUTPUT", "DEFAULT") {
		return false
	}
	c.out.Open, c.out.Soft = true, true
	if names := fillable(c.columnList(x)); len(names) > 0 {
		at := s.toks[s.cur].start
		list := "(" + c.wrap(names, at, " ") + ")"
		if next >= l.hi {
			c.fill(columnCount("(", len(names))+") VALUES ()", list+"\nVALUES ()", 1, names)
		}
		c.fill(columnCount("(", len(names))+")", list, 0, names)
	}
	if next >= l.hi {
		for i, w := range []string{"VALUES", "SELECT", "OUTPUT", "DEFAULT VALUES", "EXEC"} {
			c.keep(Suggestion{Label: w, Insert: w, Kind: SugKeyword, score: 100 - i})
		}
	}
	return true
}

// insertList adds the whole list as the first suggestion after the
// parenthesis of an INSERT list that is still empty.
func (c *completer) insertList(open int, x *source) {
	s := c.s
	if c.prefix != "" || c.quoted || s.cur != open+1 {
		return
	}
	n := open - 1
	for n > 0 && (s.toks[n-1].punct(".") || s.toks[n].punct(".")) {
		n--
	}
	if !s.toks[n].is("INSERT") && !(n > 0 && s.toks[n-1].is("INTO", "INSERT")) {
		return
	}
	end := s.toks[open].match
	closed := end < len(s.toks) && s.toks[end].punct(")")
	if end > s.cur+1 {
		return // something is there
	}
	names := fillable(c.columnList(x))
	if len(names) < 2 {
		return
	}
	text := c.wrap(names, s.toks[s.cur].start, "")
	if !closed {
		text += ")"
	}
	c.fill(columnCount("all ", len(names)), text, 0, names)
}

// maxValues is how many columns the hint of VALUES shows at once.
const maxValues = 9

// values describes the row of VALUES in the group levels[n]: the column of
// the value at the cursor, with its type.
func (c *completer) values(levels []level, n int) (Signature, bool) {
	s := c.s
	if n == 0 {
		return Signature{}, false
	}
	open, out := levels[n].open, levels[n-1]
	k := open - 1
	for k > out.lo+1 && s.toks[k].punct(",") && s.toks[k-1].punct(")") && s.toks[k-1].match > out.lo { // rows before this one
		k = s.toks[k-1].match - 1
	}
	if k <= out.lo || !s.toks[k].is("VALUES") {
		return Signature{}, false
	}
	var x *source
	list := 0
	if s.toks[out.lo].is("MERGE") {
		q := s.sourcesOf(out.lo, out.hi, -1)
		for i := range q.sources {
			if q.sources[i].target {
				x = &q.sources[i]
			}
		}
		for i := k - 1; i > out.lo && !s.toks[i].is("WHEN"); i-- {
			if s.toks[i].is("INSERT") {
				list = i + 1
				break
			}
		}
		if list == 0 {
			return Signature{}, false // USING (VALUES ...)
		}
	} else {
		x, list = c.insertTarget(out)
	}
	if x == nil {
		return Signature{}, false
	}
	// "INSERT t (a) VALUES": the list is not a part of the table.
	cols := c.columnList(&source{parts: x.parts, s: x.s, pos: x.pos})
	var params []string
	if s.toks[list].punct("(") {
		for _, it := range s.items(list+1, min(s.toks[list].match, out.hi)) {
			name := unquote(s.toks[it[1]-1].text)
			p := name
			for i := range cols {
				if strings.EqualFold(cols[i].Name, name) {
					p = cols[i].declared()
				}
			}
			params = append(params, p)
		}
	} else {
		for i := range cols {
			if a := cols[i].Auto; a != "identity" && a != "computed" && !cols[i].Hidden {
				params = append(params, cols[i].declared())
			}
		}
	}
	if len(params) == 0 {
		return Signature{}, true
	}
	sig := Signature{From: s.toks[open].start, Name: "VALUES", Params: params}
	sig.Active = activeParam(params, s.commas(open+1, levels[n].child))
	if len(params) > maxValues { // the part around the cursor
		at := sig.Active
		if at < 0 {
			at = len(params) - 1
		}
		lo := max(0, min(at-maxValues/2, len(params)-maxValues))
		part := append([]string(nil), params[lo:lo+maxValues]...)
		if sig.Active >= 0 {
			sig.Active -= lo
		}
		if lo+maxValues < len(params) {
			part = append(part, "…")
		}
		if lo > 0 {
			part = append([]string{"…"}, part...)
			if sig.Active >= 0 {
				sig.Active++
			}
		}
		sig.Params = part
	}
	return sig, true
}

// declared is the column as in CREATE TABLE: Name nvarchar(50) NOT NULL.
func (x *ColumnInfo) declared() string {
	d := x.Detail
	for _, p := range []string{"PK, ", "FK, ", "computed, ", "identity, "} {
		d = strings.TrimPrefix(d, p)
	}
	if d == "PK" {
		d = ""
	}
	if t, ok := strings.CutSuffix(d, ", not null"); ok {
		d = t + " NOT NULL"
	} else if t, ok := strings.CutSuffix(d, ", null"); ok {
		d = t + " NULL"
	}
	return strings.TrimSpace(x.Name + " " + d)
}
