package tsql

import "strings"

// This file finds what is around the cursor: the batch, the statement or
// subquery, its clause, and the tables it reads. It works on tokens and
// never fails; a statement it does not understand gives no tables, and does
// not affect the statements around it (ADR-0008 §1).

// tok is a token that matters for the analysis (no trivia).
type tok struct {
	kind  Kind
	text  string // as written
	up    string // upper case for words, "" for quoted names
	start int
	first bool // first token on its line
	match int  // index of the matching parenthesis, or -1
	cur   bool // the token the cursor is in (possibly empty)
}

// isName reports whether the token can be a name.
func (t *tok) isName() bool {
	return t.kind == QuotedIdent || t.kind == Word && (t.cur || !reserved[t.up])
}

// is reports whether the token is one of the keywords. The word being typed
// is never a keyword yet.
func (t *tok) is(words ...string) bool {
	if t.kind != Word || t.cur {
		return false
	}
	for _, w := range words {
		if t.up == w {
			return true
		}
	}
	return false
}

func (t *tok) punct(s string) bool { return t.kind == Punct && t.text == s }

// script is one batch, analyzed around the cursor.
type script struct {
	toks []tok
	cur  int // index of the cursor token, -1 in the other batches

	// What the batch defines, read when it is needed (local.go).
	ctes     []cteDef
	ctesRead bool
	vars     []variable
	varsRead bool
	newVar   int // the cursor, if it is where a variable is declared
	newType  int // the cursor, if it is at the type of a variable
}

// starters begin a statement (or a query) when they are not part of another
// one; see boundary.
var starters = func() map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(`SELECT INSERT UPDATE DELETE MERGE WITH CREATE ALTER DROP TRUNCATE DECLARE
		SET EXEC EXECUTE IF WHILE BEGIN END ELSE PRINT RETURN USE RAISERROR THROW GRANT DENY REVOKE BACKUP RESTORE
		COMMIT ROLLBACK SAVE OPEN CLOSE FETCH DEALLOCATE WAITFOR KILL DBCC GOTO BREAK CONTINUE CHECKPOINT
		RECONFIGURE REVERT UNION EXCEPT INTERSECT GO`) {
		m[w] = true
	}
	return m
}()

// matchParens pairs parentheses. An opening one without a pair ends at the
// next statement, so that "WHERE x IN (" being typed does not swallow the
// rest of the batch.
func matchParens(toks []tok) {
	var stack []int
	for i := range toks {
		switch {
		case toks[i].punct("("):
			stack = append(stack, i)
		case toks[i].punct(")") && len(stack) > 0:
			o := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			toks[o].match, toks[i].match = i, o
		}
	}
	// From the last one, so that inner ones are closed before outer ones.
	for n := len(stack) - 1; n >= 0; n-- {
		o := stack[n]
		end := len(toks)
		for i := o + 1; i < len(toks); i++ {
			if m := toks[i].match; m > i {
				i = m
				continue
			}
			t := &toks[i]
			if t.punct(";") || i > o+1 && t.first && !t.cur && starters[t.up] && !toks[i-1].punct("(") &&
				!toks[i-1].is("AS", "ALL", "UNION", "EXCEPT", "INTERSECT") && !t.is("UNION", "EXCEPT", "INTERSECT", "WITH", "ELSE", "END") {
				end = i
				break
			}
		}
		toks[o].match = end // the end is not a parenthesis: one past the group
	}
}

// groupEnd returns the index after the group that opens at i.
func (s *script) groupEnd(i int) int {
	m := s.toks[i].match
	if m < 0 {
		return i + 1
	}
	if m < len(s.toks) && s.toks[m].punct(")") {
		return m + 1
	}
	return max(m, i+1)
}

// inside reports whether index c lies in the group that opens at i. The
// closing parenthesis itself is outside.
func (s *script) inside(i, c int) bool {
	if c <= i {
		return false
	}
	m := s.toks[i].match
	return m >= 0 && c < m
}

// level is one level of nesting around the cursor.
type level struct {
	open   int // the parenthesis that opens it, -1 for the batch itself
	lo, hi int // the statement or query on this level: toks[lo:hi]
	child  int // the token on this level the cursor is in
}

// levels returns the nesting around the cursor, outermost first.
func (s *script) levels() []level {
	var out []level
	open, lo, hi := -1, 0, len(s.toks)
	for {
		child := s.cur
		for i := lo; i < hi && i < s.cur; {
			if !s.toks[i].punct("(") {
				i++
				continue
			}
			if s.inside(i, s.cur) {
				child = i
				break
			}
			i = s.groupEnd(i)
		}
		a, b := s.segment(lo, hi, child)
		out = append(out, level{open: open, lo: a, hi: b, child: child})
		if child == s.cur {
			return out
		}
		open, lo, hi = child, child+1, min(s.toks[child].match, len(s.toks))
	}
}

// segment finds the statement or query within [lo, hi) that contains c.
func (s *script) segment(lo, hi, c int) (a, b int) {
	s.statements(lo, hi, func(x, y int) bool {
		a, b = x, y
		return y < c
	})
	return a, b
}

// statements calls fn for the statements and queries within [lo, hi), until
// it returns false. The parts of a UNION come one by one.
func (s *script) statements(lo, hi int, fn func(lo, hi int) bool) {
	start := lo
	caseDepth := 0
	for i := lo; i < hi; {
		t := &s.toks[i]
		switch {
		case t.is("CASE"):
			caseDepth++
		case caseDepth > 0 && t.is("END"):
			caseDepth--
		case caseDepth > 0 && t.is("ELSE"):
		case t.punct(";"):
			if !fn(start, i) {
				return
			}
			start, caseDepth = i+1, 0
		case i > start && s.boundary(start, i):
			if !fn(start, i) {
				return
			}
			start, caseDepth = i, 0
		}
		if t.punct("(") {
			i = s.groupEnd(i)
		} else {
			i++
		}
	}
	fn(start, hi)
}

// boundary reports whether the word at i begins a new statement or query
// after the one that begins at start.
func (s *script) boundary(start, i int) bool {
	t := &s.toks[i]
	if t.kind != Word || t.cur || !starters[t.up] {
		return false
	}
	p := &s.toks[i-1]
	if p.punct(".") && !t.first || p.is("AS") && !t.is("SELECT", "WITH", "BEGIN", "INSERT", "UPDATE", "DELETE", "SET", "DECLARE", "RETURN", "IF", "EXEC", "EXECUTE", "MERGE", "TRUNCATE", "PRINT") {
		return false
	}
	verb := &s.toks[start]
	switch t.up {
	case "WITH":
		// A CTE list, not a table hint or an option.
		if i+1 >= len(s.toks) || !s.toks[i+1].isName() {
			return false
		}
		j := i + 2
		if j < len(s.toks) && s.toks[j].punct("(") {
			j = s.groupEnd(j)
		}
		return j < len(s.toks) && s.toks[j].is("AS")
	case "INSERT", "UPDATE", "DELETE":
		if verb.is("MERGE") && p.is("THEN") || p.is("ON", "FOR", "AFTER", "OF", "GRANT", "DENY", "REVOKE") {
			return false
		}
		if p.punct(",") || t.is("UPDATE") && i+1 < len(s.toks) && s.toks[i+1].punct("(") {
			return false // AFTER INSERT, UPDATE; IF UPDATE(col)
		}
	case "SELECT":
		return !p.is("GRANT", "DENY", "REVOKE")
	case "EXEC", "EXECUTE":
		return !p.is("WITH", "GRANT", "DENY", "REVOKE") && !p.punct(",")
	case "SET":
		if verb.is("ALTER") {
			return t.first && s.toks[min(start+1, len(s.toks)-1)].is("PROCEDURE", "PROC", "TRIGGER", "FUNCTION") || p.is("AS", "BEGIN")
		}
		if verb.is("MERGE") {
			return !p.is("UPDATE")
		}
		if verb.is("UPDATE") {
			for j := start; j < i; j++ {
				if s.toks[j].is("SET") {
					return true
				}
			}
			return false
		}
	case "DROP", "ALTER":
		return !(verb.is("ALTER") && !t.first) && !p.is("OR", "GRANT", "DENY")
	case "CREATE":
		return !p.is("GRANT", "DENY")
	case "IF":
		return !verb.is("DROP", "CREATE") || !(i+1 < len(s.toks) && s.toks[i+1].is("EXISTS")) || t.first
	case "FETCH":
		return !p.is("ROW", "ROWS")
	case "ELSE", "END":
	case "EXCEPT", "INTERSECT", "UNION":
	}
	return true
}

// source is a table in the scope of a query.
type source struct {
	parts  []string // server.database.schema.name, unquoted; empty for a derived table
	alias  string
	target bool // the table that INSERT, UPDATE, DELETE or MERGE changes
	pseudo bool // inserted or deleted: found only by its name
	pos    int  // index of its first token

	s    *script // the batch it is in
	list int     // the group with names for its columns: d (a, b)
	defs int     // the group with its column definitions: OPENJSON WITH
	call bool    // a function

	aliasAt int // index of the alias, or 0
}

// name is how columns of the source are qualified.
func (x *source) name() string {
	if x.alias != "" {
		return x.alias
	}
	if len(x.parts) > 0 {
		return x.parts[len(x.parts)-1]
	}
	return ""
}

// readName reads a name of up to four parts at i ("a.b", "db..t"). It
// stops at the cursor. It returns the parts and the index after the name.
func (s *script) readName(i, hi int) ([]string, int) {
	var parts []string
	for i < hi {
		t := &s.toks[i]
		if t.punct(".") && len(parts) > 0 { // db..t
			parts = append(parts, "")
			i++
			continue
		}
		if !t.isName() && !(len(parts) > 0 && t.kind == Word && !t.first) {
			break
		}
		parts = append(parts, unquote(t.text))
		i++
		if i >= hi || !s.toks[i].punct(".") {
			break
		}
		i++
	}
	return parts, i
}

// notAlias are words that follow a table and are not reserved.
var notAlias = map[string]bool{"APPLY": true, "USING": true, "OUTPUT": true, "OFFSET": true, "GO": true, "WINDOW": true}

// readSource reads a table, function or derived table with its alias.
func (s *script) readSource(i, hi int) (source, int) {
	x := source{s: s, pos: i}
	derived := i < hi && s.toks[i].punct("(")
	if derived {
		i = s.groupEnd(i)
	} else {
		x.parts, i = s.readName(i, hi)
		if len(x.parts) == 0 {
			return x, i
		}
		if i < hi && s.toks[i].punct("(") { // a function, or INSERT columns
			i = s.groupEnd(i)
			x.call = true
			if i+1 < hi && s.toks[i].is("WITH") && s.toks[i+1].punct("(") && strings.EqualFold(x.parts[0], "OPENJSON") {
				x.defs, i = i+1, s.groupEnd(i+1)
			}
		}
	}
	if i < hi && s.toks[i].is("FOR") { // FOR SYSTEM_TIME AS OF ...
		if i+1 < hi && s.toks[i+1].is("SYSTEM_TIME") {
			for i++; i < hi && !s.toks[i].is("JOIN", "INNER", "LEFT", "RIGHT", "FULL", "CROSS", "OUTER", "WHERE", "GROUP", "ORDER", "ON") && !s.toks[i].punct(","); i++ {
				if s.toks[i].is("AS") && i+1 < hi && !s.toks[i+1].is("OF") {
					break
				}
			}
		}
	}
	if i < hi && s.toks[i].is("AS") {
		i++
	}
	if i < hi && s.toks[i].isName() && !s.toks[i].cur && !notAlias[s.toks[i].up] && s.toks[i].text[0] != '@' {
		x.alias, x.aliasAt = unquote(s.toks[i].text), i
		i++
		if (derived || x.call) && i < hi && s.toks[i].punct("(") {
			x.list, i = i, s.groupEnd(i)
		}
	}
	return x, i
}

// clause is the part of a statement the cursor is in.
type clause uint8

const (
	clNone clause = iota
	clSelect
	clFrom
	clOn
	clWhere // WHERE, HAVING, GROUP BY, ORDER BY, VALUES and other expressions
	clSet
	clInto
)

// query is what a statement or subquery reads.
type query struct {
	sources []source
	clause  clause // at the token child
	table   bool   // a table name is expected at child
}

// sourcesOf reads the clauses of toks[lo:hi]. at is the token whose clause
// is wanted.
func (s *script) sourcesOf(lo, hi, at int) query {
	var q query
	if lo >= hi {
		return q
	}
	add := func(x source) {
		if len(x.parts) > 0 || x.alias != "" {
			q.sources = append(q.sources, x)
		}
	}
	cl := clNone
	verb := &s.toks[lo]
	i := lo
	// take reads a table at i and records whether the cursor is there.
	take := func(target bool) {
		if i == at || i < hi && s.atName(i, at) {
			q.table, q.clause = true, cl
		}
		if i < hi && s.toks[i].punct("(") && !s.isSubquery(i) && !target { // FROM (a JOIN b ON ...)
			sub := s.sourcesOf(i+1, min(s.toks[i].match, hi), at)
			if len(sub.sources) > 0 {
				q.sources = append(q.sources, sub.sources...)
				i = s.groupEnd(i)
				return
			}
		}
		x, j := s.readSource(i, hi)
		x.target = target
		add(x)
		i = max(j, i)
	}
	if lo > 0 && s.toks[lo-1].punct("(") && s.fromParen(lo-1) {
		cl = clFrom // FROM (a JOIN b ON ...): the group begins with a table
		take(false)
	}
	for i < hi {
		if i == at && q.clause == clNone {
			q.clause = cl
		}
		t := &s.toks[i]
		switch {
		case t.punct("("):
			i = s.groupEnd(i)
			continue
		case t.punct(",") && (cl == clFrom || cl == clOn && !verb.is("CREATE", "ALTER")):
			i++
			take(false)
			continue
		case t.kind != Word || t.cur || i > lo && s.toks[i-1].punct(".") && !t.first:
		case t.up == "SELECT":
			cl = clSelect
		case t.up == "FROM" && !verb.is("FETCH"), t.up == "JOIN", t.up == "APPLY" && i > lo && s.toks[i-1].is("CROSS", "OUTER"), t.up == "USING" && verb.is("MERGE"):
			cl = clFrom
			i++
			take(false)
			continue
		case t.up == "INTO":
			cl = clInto
			if verb.is("INSERT", "MERGE") {
				i++
				take(true)
				continue
			}
		case i == lo && t.is("INSERT", "UPDATE", "DELETE", "MERGE"):
			i++
			if i < hi && s.toks[i].is("TOP") {
				i++
				if i < hi && s.toks[i].punct("(") {
					i = s.groupEnd(i)
				}
				if i < hi && s.toks[i].is("PERCENT") {
					i++
				}
			}
			cl = clInto
			if i >= hi || !s.toks[i].is("FROM", "INTO") {
				take(true)
			} else if s.toks[i].is("FROM") { // DELETE FROM t
				i++
				take(true)
				cl = clFrom
			}
			continue
		case t.up == "ON":
			cl = clOn
			if verb.is("CREATE", "ALTER") && i+1 < hi && s.onTable(lo) {
				i++
				take(true)
				continue
			}
		case t.up == "SET":
			cl = clSet
		case t.up == "TABLE" && verb.is("ALTER", "TRUNCATE", "DROP"):
			i++
			if verb.is("DROP") && i+1 < hi && s.toks[i].is("IF") {
				i += 2
			}
			cl = clInto
			take(true)
			continue
		case t.is("WHERE", "HAVING", "GROUP", "ORDER", "VALUES", "OUTPUT", "WHEN"):
			cl = clWhere
		}
		i++
	}
	if at >= hi && q.clause == clNone {
		q.clause = cl
	}
	// "UPDATE o SET ... FROM Orders AS o": o is the alias, not a table.
	for n, x := range q.sources {
		if !x.target || len(x.parts) != 1 || x.alias != "" {
			continue
		}
		for m := range q.sources {
			if y := &q.sources[m]; m != n && strings.EqualFold(y.alias, x.parts[0]) {
				y.target = true
				q.sources = append(q.sources[:n], q.sources[n+1:]...)
				break
			}
		}
		break
	}
	return q
}

// onTable reports whether the CREATE or ALTER at lo names a table after ON.
func (s *script) onTable(lo int) bool {
	for i := lo + 1; i < len(s.toks) && i < lo+6; i++ {
		if s.toks[i].is("INDEX", "TRIGGER", "STATISTICS") {
			return true
		}
	}
	return false
}

// atName reports whether at is inside the name that begins at i.
func (s *script) atName(i, at int) bool {
	for j := i; j < at; j++ {
		t := &s.toks[j]
		if !(t.punct(".") || t.kind == QuotedIdent || t.kind == Word) {
			return false
		}
		if j > i && !t.punct(".") && !s.toks[j-1].punct(".") {
			return false
		}
	}
	return at > i && s.toks[at-1].punct(".")
}

// fromParen reports whether the group that opens at i stands for a table.
func (s *script) fromParen(i int) bool {
	return i > 0 && (s.toks[i-1].is("FROM", "JOIN", "APPLY", "USING") || s.toks[i-1].punct("(") && s.fromParen(i-1))
}

// isSubquery reports whether the group that opens at i holds a query.
func (s *script) isSubquery(i int) bool {
	return i+1 < len(s.toks) && (s.toks[i+1].is("SELECT", "WITH", "VALUES") || s.toks[i+1].punct("(") && s.isSubquery(i+1))
}
