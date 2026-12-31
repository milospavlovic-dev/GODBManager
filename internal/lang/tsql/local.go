package tsql

import (
	"sort"
	"strings"
)

// Names that the script itself defines (ADR-0008): variables, parameters,
// temporary tables, table variables, common table expressions and derived
// tables. Their columns come from the definition, or from the SELECT that
// makes them, which may need columns of the catalog.

// scoreLocal puts the tables of the script above those of the database.
const scoreLocal = 150

// locals is filled on demand, for one call of Complete.
type locals struct {
	toks    []Token // the whole script
	uses    []useDB
	temps   []*tempTable
	scanned bool
	columns map[sourceKey][]ColumnInfo
}

type useDB struct {
	pos int
	db  string
}

type sourceKey struct {
	s   *script
	pos int
}

// dbAt returns the database that USE chose above a byte offset.
func (c *completer) dbAt(pos int) string {
	db := c.first
	for _, u := range c.loc.uses {
		if u.pos > pos {
			break
		}
		db = u.db
	}
	return db
}

// ---- tables ----

// localColumns returns the columns of a table that the script defines; ok
// is false when the source is not such a table.
func (c *completer) localColumns(x *source) (cols []ColumnInfo, ok bool) {
	s := x.s
	if s == nil {
		return nil, false
	}
	var find func() []ColumnInfo
	n := len(x.parts)
	switch {
	case n == 0:
		if x.pos >= len(s.toks) || !s.toks[x.pos].punct("(") {
			return nil, true
		}
		find = func() []ColumnInfo { return c.groupOutput(s, x.pos) }
	case strings.HasPrefix(x.parts[n-1], "#"):
		find = func() []ColumnInfo { return c.tempColumns(x.parts[n-1], s.toks[x.pos].start) }
	case n == 1 && strings.HasPrefix(x.parts[0], "@"):
		v := s.variable(x.parts[0], x.pos)
		if v == nil || v.table == 0 {
			return nil, true
		}
		find = func() []ColumnInfo { return s.columnDefs(v.table+1, min(s.toks[v.table].match, len(s.toks))) }
	case n == 1:
		if x.call {
			if f, known := rowsets[strings.ToUpper(x.parts[0])]; known {
				return f, true
			}
		}
		e := s.cte(x.parts[0], x.pos)
		if e == nil {
			return nil, false
		}
		find = func() []ColumnInfo {
			out := c.groupOutput(s, e.body)
			if e.list > 0 {
				out = s.rename(e.list, out)
			}
			return out
		}
	default:
		return nil, false
	}
	key := sourceKey{s, x.pos}
	if cols, done := c.loc.columns[key]; done {
		return cols, true
	}
	if c.loc.columns == nil {
		c.loc.columns = map[sourceKey][]ColumnInfo{}
	}
	c.loc.columns[key] = nil // a definition that refers to itself ends here
	cols = find()
	c.loc.columns[key] = cols
	return cols, true
}

// rowsets are the built-in functions that return a table.
var rowsets = map[string][]ColumnInfo{
	"STRING_SPLIT":    {{Name: "value"}, {Name: "ordinal", Detail: "bigint"}},
	"GENERATE_SERIES": {{Name: "value"}},
	"OPENJSON":        {{Name: "key", Detail: "nvarchar(4000)"}, {Name: "value", Detail: "nvarchar(max)"}, {Name: "type", Detail: "int"}},
}

// rename applies a list of column names: d (a, b).
func (s *script) rename(open int, cols []ColumnInfo) []ColumnInfo {
	var out []ColumnInfo
	for _, it := range s.items(open+1, min(s.toks[open].match, len(s.toks))) {
		if t := &s.toks[it[0]]; it[1] == it[0]+1 && t.isName() && t.text != "" {
			x := ColumnInfo{Name: unquote(t.text)}
			if n := len(out); n < len(cols) {
				x.Detail, x.PK = cols[n].Detail, cols[n].PK
			}
			out = append(out, x)
		}
	}
	return out
}

// items splits toks[lo:hi] at the commas outside parentheses.
func (s *script) items(lo, hi int) [][2]int {
	var out [][2]int
	start := lo
	for i := lo; i < hi; {
		if s.toks[i].punct(",") {
			if i > start {
				out = append(out, [2]int{start, i})
			}
			start = i + 1
		}
		if s.toks[i].punct("(") {
			i = s.groupEnd(i)
		} else {
			i++
		}
	}
	if hi > start {
		out = append(out, [2]int{start, hi})
	}
	return out
}

// columnDefs reads column definitions: name type [constraints], ...
func (s *script) columnDefs(lo, hi int) []ColumnInfo {
	var out []ColumnInfo
	var pk []string
	for _, it := range s.items(lo, hi) {
		i, end := it[0], it[1]
		t := &s.toks[i]
		isPK := false
		for j := i; j+1 < end; j++ {
			if s.toks[j].is("PRIMARY") && s.toks[j+1].is("KEY") {
				isPK = true
				for k := j + 2; k < end && !t.isName(); k++ { // PRIMARY KEY (a, b)
					if s.toks[k].punct("(") {
						for m := k + 1; m < min(s.toks[k].match, end); m++ {
							if s.toks[m].isName() {
								pk = append(pk, unquote(s.toks[m].text))
							}
						}
						break
					}
				}
			}
		}
		if !t.isName() || t.text == "" || t.is("PERIOD") && i+1 < end && s.toks[i+1].is("FOR") {
			continue
		}
		x := ColumnInfo{Name: unquote(t.text), PK: isPK}
		if i+1 < end && !s.toks[i+1].is("AS") {
			x.Detail, _ = s.typeText(i+1, end)
			if t := strings.ToLower(x.Detail); t == "rowversion" || t == "timestamp" {
				x.Auto = "rowversion"
			}
			for j := i + 2; j < end; j = s.groupEndOr(j) {
				if s.toks[j].is("IDENTITY") {
					x.Auto = "identity"
				}
			}
		} else if i+1 < end {
			x.Auto = "computed"
		}
		out = append(out, x)
	}
	for i := range out {
		for _, n := range pk {
			if strings.EqualFold(n, out[i].Name) {
				out[i].PK = true
			}
		}
		if out[i].PK {
			out[i].Detail = strings.TrimSuffix("PK, "+out[i].Detail, ", ")
		}
	}
	return out
}

// typeText reads a data type at i and returns it with the index after it.
func (s *script) typeText(i, hi int) (string, int) {
	if i < hi && s.toks[i].cur {
		return "", i + 1
	}
	parts, j := s.readName(i, hi)
	if len(parts) == 0 {
		return "", i
	}
	text := strings.Join(parts, ".")
	if j < hi && s.toks[j].punct("(") {
		end := s.groupEnd(j)
		for ; j < end && j < hi; j++ {
			text += s.toks[j].text
			if s.toks[j].punct(",") {
				text += " "
			}
		}
		j = end
	}
	return text, j
}

// ---- the columns a query returns ----

// groupOutput returns the columns of the query in the group that opens at
// open. Columns without a name are there with an empty one.
func (c *completer) groupOutput(s *script, open int) []ColumnInfo {
	lo, hi := open+1, min(s.toks[open].match, len(s.toks))
	for lo < hi && s.toks[lo].punct("(") { // ((SELECT ...) UNION ...)
		hi = min(s.toks[lo].match, hi)
		lo++
	}
	if lo < hi && s.toks[lo].is("WITH") {
		for lo < hi && !s.toks[lo].is("SELECT") {
			if s.toks[lo].punct("(") {
				lo = s.groupEnd(lo)
			} else {
				lo++
			}
		}
	}
	if lo >= hi || !s.toks[lo].is("SELECT") {
		return nil
	}
	// The first part of a UNION gives the names.
	lo, hi = s.segment(lo, hi, lo)
	return c.selectOutput(s, lo, hi)
}

// selectOutput returns the columns of the SELECT in toks[lo:hi].
func (c *completer) selectOutput(s *script, lo, hi int) []ColumnInfo {
	i := lo + 1
	for i < hi && s.toks[i].is("ALL", "DISTINCT") {
		i++
	}
	if i < hi && s.toks[i].is("TOP") {
		if i++; i < hi {
			i = s.groupEndOr(i)
		}
		if i < hi && s.toks[i].is("PERCENT") {
			i++
		}
		if i+1 < hi && s.toks[i].is("WITH") && s.toks[i+1].is("TIES") {
			i += 2
		}
	}
	end := i
	for end < hi && !s.toks[end].is("INTO", "FROM", "WHERE", "GROUP", "HAVING", "ORDER", "FOR", "OPTION") {
		end = s.groupEndOr(end)
	}
	end = min(end, hi)
	sources := s.sourcesOf(lo, hi, -1).sources
	var out []ColumnInfo
	for _, it := range s.items(i, end) {
		a, b := it[0], it[1]
		last := &s.toks[b-1]
		if last.punct("*") && (b == a+1 || s.toks[b-2].punct(".")) {
			var quals []string
			if b > a+1 {
				quals, _ = s.readName(a, b-2)
			}
			for n := range sources {
				if x := &sources[n]; len(quals) == 0 || x.matches(quals) {
					out = append(out, passed(visible(c.columnList(x)))...)
				}
			}
			continue
		}
		if last.cur && last.text == "" {
			if b--; b == a {
				continue
			}
			last = &s.toks[b-1]
		}
		name := ""
		switch {
		case b > a+1 && s.toks[a+1].punct("="): // name = expression
			if strings.HasPrefix(s.toks[a].text, "@") {
				continue // an assignment returns nothing
			}
			name, a = s.aliasText(a), a+2
		case b > a+1 && (s.toks[b-2].is("AS") || s.operandEnd(b-2) && !s.toks[b-2].is("CASE")):
			if name = s.aliasText(b - 1); name != "" {
				if b--; s.toks[b-1].is("AS") {
					b--
				}
			}
		}
		x := ColumnInfo{Name: name}
		if a < b {
			parts, j := s.readName(a, b)
			if j == b && len(parts) > 0 && !strings.HasPrefix(parts[0], "@") {
				x = c.passedColumn(sources, parts)
				if name != "" {
					x.Name = name
				}
			} else {
				x.Detail = s.exprType(a, b)
			}
		}
		out = append(out, x)
	}
	return out
}

func (s *script) groupEndOr(i int) int {
	if s.toks[i].punct("(") {
		return s.groupEnd(i)
	}
	return i + 1
}

// aliasText returns the name of a column alias, which may be a string.
func (s *script) aliasText(i int) string {
	t := &s.toks[i]
	if t.kind == String {
		return strings.ReplaceAll(strings.Trim(strings.TrimLeft(t.text, "Nn"), "'"), "''", "'")
	}
	if t.isName() {
		return unquote(t.text)
	}
	return ""
}

// passedColumn finds the column that parts name in the sources of a query.
func (c *completer) passedColumn(sources []source, parts []string) ColumnInfo {
	n := len(parts) - 1
	for i := range sources {
		x := &sources[i]
		if n > 0 && !x.matches(parts[:n]) {
			continue
		}
		cols := c.columnList(x)
		for k, col := range cols {
			if strings.EqualFold(col.Name, parts[n]) {
				return passed(cols)[k]
			}
		}
	}
	return ColumnInfo{Name: parts[n]}
}

// passed returns columns as a query gives them on: the type stays, the keys
// do not. A key of one column still says which row it is.
func passed(cols []ColumnInfo) []ColumnInfo {
	out := make([]ColumnInfo, len(cols))
	keys := 0
	for i, x := range cols {
		if x.PK {
			keys++
		}
		for _, p := range []string{"PK, ", "FK, ", "computed, ", "identity, "} {
			x.Detail = strings.TrimPrefix(x.Detail, p)
		}
		x.Auto, x.Hidden = "", false
		out[i] = x
	}
	for i := range out {
		out[i].PK = out[i].PK && keys == 1
	}
	return out
}

// exprType tells the type of the few expressions that show it.
func (s *script) exprType(a, b int) string {
	if a+1 >= b || !s.toks[a+1].punct("(") {
		return ""
	}
	// A parenthesis that is still open ends with the script.
	if e := s.groupEnd(a + 1); e != b && (e >= len(s.toks) || !s.toks[e].is("OVER")) {
		return ""
	}
	end := min(s.toks[a+1].match, b)
	switch s.toks[a].up {
	case "COUNT":
		return "int"
	case "COUNT_BIG", "ROW_NUMBER", "RANK", "DENSE_RANK", "NTILE":
		return "bigint"
	case "CONVERT", "TRY_CONVERT":
		text, _ := s.typeText(a+2, end)
		return text
	case "CAST", "TRY_CAST":
		for i := a + 2; i < end; i = s.groupEndOr(i) {
			if s.toks[i].is("AS") {
				text, _ := s.typeText(i+1, end)
				return text
			}
		}
	}
	return ""
}

// ---- common table expressions ----

type cteDef struct {
	name       string
	at         int // index of the name
	list, body int // the groups of the column names (or 0) and of the query
	end        int // index after the statement that can use it
}

// cte returns the expression with this name that can be used at index pos.
func (s *script) cte(name string, pos int) *cteDef {
	list := s.cteList()
	for i := len(list) - 1; i >= 0; i-- {
		if e := &list[i]; e.at < pos && pos < e.end && strings.EqualFold(e.name, name) {
			return e
		}
	}
	return nil
}

func (s *script) cteList() []cteDef {
	if s.ctesRead {
		return s.ctes
	}
	s.ctesRead = true
	for i := 0; i < len(s.toks); i++ {
		if !s.toks[i].is("WITH") {
			continue
		}
		first := len(s.ctes)
		for j := i + 1; j < len(s.toks) && s.toks[j].isName() && s.toks[j].text != ""; {
			e := cteDef{name: unquote(s.toks[j].text), at: j}
			if j++; j < len(s.toks) && s.toks[j].punct("(") {
				e.list, j = j, s.groupEnd(j)
			}
			if j+1 >= len(s.toks) || !s.toks[j].is("AS") || !s.toks[j+1].punct("(") {
				break
			}
			e.body = j + 1
			e.end = s.groupEnd(e.body)
			s.ctes = append(s.ctes, e)
			if j = e.end; j >= len(s.toks) || !s.toks[j].punct(",") {
				break
			}
			j++
		}
		if len(s.ctes) == first {
			continue
		}
		end := s.usersEnd(s.ctes[len(s.ctes)-1].end)
		for k := first; k < len(s.ctes); k++ {
			s.ctes[k].end = end
		}
	}
	return s.ctes
}

// usersEnd returns the end of the statement that begins at i, right after a
// WITH list: with all parts of a UNION, and the SELECT of an INSERT.
func (s *script) usersEnd(i int) int {
	start := i
	insert := i < len(s.toks) && s.toks[i].is("INSERT")
	for ; i < len(s.toks); i = s.groupEndOr(i) {
		t := &s.toks[i]
		if t.punct(";") || t.punct(")") {
			return i
		}
		if i == start || !s.boundary(start, i) || t.is("UNION", "EXCEPT", "INTERSECT") {
			continue
		}
		if t.is("SELECT") && (insert || s.toks[i-1].is("UNION", "EXCEPT", "INTERSECT", "ALL") || s.toks[start].cur) {
			insert = false
			continue
		}
		if t.is("ELSE", "END") && s.openCase(start, i) {
			continue
		}
		return i
	}
	return i
}

// openCase reports whether a CASE between lo and i is not finished.
func (s *script) openCase(lo, i int) bool {
	depth := 0
	for ; lo < i; lo++ {
		if s.toks[lo].is("CASE") {
			depth++
		} else if depth > 0 && s.toks[lo].is("END") {
			depth--
		}
	}
	return depth > 0
}

// ---- variables and parameters ----

type variable struct {
	name, typ string
	table     int // the group with the columns of a table variable, or 0
	at, end   int // the declaration: toks[at:end]
	param     bool

	value, valueEnd int // the first value
}

// variable returns the declaration of name above index pos.
func (s *script) variable(name string, pos int) *variable {
	s.readVariables()
	for i := len(s.vars) - 1; i >= 0; i-- {
		if v := &s.vars[i]; v.end <= pos && strings.EqualFold(v.name, name) {
			return v
		}
	}
	return nil
}

func (s *script) readVariables() {
	if s.varsRead {
		return
	}
	s.varsRead, s.newVar, s.newType = true, -1, -1
	n := len(s.toks)
	for i := 0; i < n; i++ {
		switch t := &s.toks[i]; {
		case t.is("DECLARE"):
			i = s.declarations(i+1, n, false) - 1
		case t.is("CREATE", "ALTER"):
			j := i + 1
			if j+1 < n && s.toks[j].is("OR") && s.toks[j+1].is("ALTER") {
				j += 2
			}
			if j >= n || !s.toks[j].is("PROC", "PROCEDURE", "FUNCTION") {
				continue
			}
			name, k := s.readName(j+1, n)
			if len(name) == 0 {
				continue
			}
			if k < n && s.toks[k].punct("(") {
				s.declarations(k+1, min(s.toks[k].match, n), true)
				k = s.groupEnd(k)
			} else {
				k = s.declarations(k, n, true)
			}
			if k < n && s.toks[k].is("RETURNS") { // RETURNS @t TABLE (...)
				if k++; k < n && strings.HasPrefix(s.toks[k].text, "@") {
					k = s.declarations(k, n, false)
				}
			}
			i = max(i, k-1)
		}
	}
}

// declarations reads "@name type = value, ..." from i and returns the index
// after the list.
func (s *script) declarations(i, hi int, param bool) int {
	for i < hi {
		t := &s.toks[i]
		if t.cur {
			s.newVar = i
		}
		if t.kind != Word || !strings.HasPrefix(t.text, "@") {
			if t.cur {
				i++
			}
			return i
		}
		v := variable{name: t.text, at: i, param: param}
		typed := t.cur
		if i++; i < hi && s.toks[i].is("AS") {
			i++
		}
		if i >= hi {
			return i
		}
		if s.toks[i].cur {
			s.newType = i
		}
		if s.toks[i].is("TABLE") {
			v.typ = "TABLE"
			if i++; i < hi && s.toks[i].punct("(") {
				v.table, i = i, s.groupEnd(i)
			}
		} else if s.toks[i].is("CURSOR") {
			v.typ, i = "CURSOR", i+1
		} else {
			v.typ, i = s.typeText(i, hi)
		}
		for i < hi && s.toks[i].is("OUTPUT", "OUT", "READONLY", "NULL", "NOT", "VARYING") {
			i++
		}
		if i < hi && s.toks[i].punct("=") {
			depth := 0
			v.value = i + 1
			for i++; i < hi && !s.toks[i].punct(",") && !s.toks[i].punct(";"); i = s.groupEndOr(i) {
				x := &s.toks[i]
				if x.is("CASE") {
					depth++
				} else if depth > 0 && x.is("END") {
					depth--
				} else if depth == 0 && (x.is("AS", "WITH", "FOR", "RETURNS", "OUTPUT", "OUT", "READONLY") || x.kind == Word && !x.cur && starters[x.up]) {
					break
				}
			}
			v.valueEnd = i
			for i < hi && s.toks[i].is("OUTPUT", "OUT", "READONLY") {
				i++
			}
		}
		if v.end = i; !typed {
			s.vars = append(s.vars, v)
		}
		if i >= hi || !s.toks[i].punct(",") {
			return i
		}
		i++
	}
	return i
}

// isTable reports whether the variable can stand in FROM: a table, or a
// type of the user, which may be one.
func (v *variable) isTable() bool {
	if v.typ == "TABLE" {
		return true
	}
	base, _, _ := strings.Cut(v.typ, "(")
	for _, w := range dataTypes {
		if strings.EqualFold(w, base) {
			return false
		}
	}
	return v.typ != "" && !otherTypes[strings.ToLower(base)]
}

var otherTypes = map[string]bool{"integer": true, "dec": true, "character": true, "national": true, "double": true, "json": true, "vector": true, "timestamp": true}

// variables suggests the variables that fit at the cursor.
func (c *completer) variables(pl place) {
	s := c.s
	s.readVariables()
	tables := false
	switch pl {
	case plNewName, plType, plHint, plDatePart, plDatabase, plSchema:
		return
	case plTable, plAny:
		// FETCH ... INTO @a
		in := s.levels()
		tables = !s.toks[in[len(in)-1].lo].is("FETCH")
	}
	for i := len(s.vars) - 1; i >= 0; i-- { // the last declaration of a name
		v := &s.vars[i]
		if v.end > s.cur || tables && !v.isTable() || !tables && v.typ == "TABLE" {
			continue
		}
		if m := matchLocal(c.prefix, v.name); m > 0 {
			bonus := 60
			if tables {
				bonus = scoreLocal
			}
			c.push(Suggestion{Label: v.name, Insert: v.name, Kind: SugVariable, Detail: v.typ, score: m + bonus})
		}
	}
}

// matchLocal matches a name with its @ or # left out.
func matchLocal(typed, name string) int {
	if typed != "" && (typed[0] == '@' || typed[0] == '#') && typed[0] != name[0] {
		return 0
	}
	return match(strings.TrimLeft(typed, "@#"), strings.TrimLeft(name, "@#"))
}

// ---- temporary tables ----

type tempTable struct {
	name   string
	s      *script
	open   int // CREATE TABLE: the group of the columns
	lo, hi int // the statement
	start  int // byte offsets of the statement
	end    int
	added  bool // ALTER TABLE ... ADD: toks[open:hi] are more columns
}

// tempTables finds the temporary tables in the whole script: they live
// through GO.
func (c *completer) tempTables() []*tempTable {
	if c.loc.scanned {
		return c.loc.temps
	}
	c.loc.scanned = true
	if !strings.Contains(c.src, "#") {
		return nil
	}
	toks := c.loc.toks
	last := -1
	var wanted []int // where a definition may be
	for i, t := range toks {
		if t.Kind <= BlockComment {
			continue
		}
		if last >= 0 && (t.Kind == Word || t.Kind == QuotedIdent) && strings.HasPrefix(strings.TrimLeft(t.Text(c.src), "[\""), "#") &&
			isWord(toks[last].Text(c.src), "TABLE", "INTO", ".") {
			wanted = append(wanted, i)
		}
		last = i
	}
	if len(wanted) == 0 {
		return nil
	}
	for _, b := range batches(c.src, toks) {
		n := sort.SearchInts(wanted, b[0])
		if n == len(wanted) || wanted[n] >= b[1] {
			continue
		}
		s := c.s
		if len(s.toks) == 0 || toks[b[0]].Start > s.toks[s.cur].start || toks[b[1]-1].End < s.toks[s.cur].start {
			s = buildScript(c.src, toks[b[0]:b[1]], -1)
		}
		s.statements(0, len(s.toks), func(lo, hi int) bool {
			if x := s.tempTable(lo, hi); x != nil {
				c.loc.temps = append(c.loc.temps, x)
			}
			return true
		})
	}
	return c.loc.temps
}

func isWord(s string, words ...string) bool {
	for _, w := range words {
		if strings.EqualFold(s, w) {
			return true
		}
	}
	return false
}

// tempTable reads the statement if it makes or extends a temporary table.
func (s *script) tempTable(lo, hi int) *tempTable {
	if hi-lo < 3 {
		return nil
	}
	x := &tempTable{s: s, lo: lo, hi: hi, start: s.toks[lo].start, end: s.toks[hi-1].start + len(s.toks[hi-1].text)}
	name := func(i int) int {
		parts, j := s.readName(i, hi)
		if n := len(parts); n > 0 && strings.HasPrefix(parts[n-1], "#") {
			x.name = parts[n-1]
			return j
		}
		return -1
	}
	switch verb := &s.toks[lo]; {
	case verb.is("CREATE") && s.toks[lo+1].is("TABLE"):
		if j := name(lo + 2); j > 0 && j < hi && s.toks[j].punct("(") {
			x.open = j
			// The statement being written may have no end yet.
			if g := min(s.groupEnd(j), hi); g > 0 {
				x.end = s.toks[g-1].start + len(s.toks[g-1].text)
			}
			return x
		}
	case verb.is("ALTER") && s.toks[lo+1].is("TABLE"):
		if j := name(lo + 2); j > 0 && j+1 < hi && s.toks[j].is("ADD") {
			x.open, x.added = j+1, true
			return x
		}
	case verb.is("SELECT"):
		for i := lo; i+1 < hi && !s.toks[i].is("FROM"); i = s.groupEndOr(i) {
			if s.toks[i].is("INTO") && name(i+1) > 0 {
				return x
			}
		}
	}
	return nil
}

// tempColumns returns the columns of a temporary table as it is at a byte
// offset: from the last definition above it, or else the first one below.
func (c *completer) tempColumns(name string, pos int) []ColumnInfo {
	list := c.tempTables()
	def := -1
	for i, x := range list {
		if x.added || !strings.EqualFold(x.name, name) {
			continue
		}
		if x.end <= pos || x.open > 0 && x.start <= pos {
			def = i
		} else if def < 0 && x.start > pos {
			def = i
			break
		}
	}
	if def < 0 {
		return nil
	}
	x := list[def]
	var out []ColumnInfo
	if x.open > 0 {
		out = x.s.columnDefs(x.open+1, min(x.s.toks[x.open].match, len(x.s.toks)))
	} else {
		for _, col := range c.selectOutput(x.s, x.lo, x.hi) {
			if col.Name != "" {
				out = append(out, col)
			}
		}
	}
	for _, y := range list[def+1:] {
		if y.added && y.end <= pos && strings.EqualFold(y.name, name) {
			out = append(out[:len(out):len(out)], y.s.columnDefs(y.open, y.hi)...)
		}
	}
	return out
}

// localTables suggests the tables of the script.
func (c *completer) localTables() {
	s := c.s
	at := s.toks[s.cur].start
	push := func(name, insert, kind string) {
		if m := matchLocal(c.prefix, name); m > 0 {
			c.push(Suggestion{Label: name, Insert: insert, Kind: kind, score: m + scoreLocal})
		}
	}
	for _, e := range s.cteList() {
		if e.at < s.cur && s.cur < e.end {
			push(e.name, QuoteIfNeeded(e.name), SugCTE)
		}
	}
	seen := map[string]bool{}
	for _, x := range c.tempTables() {
		if low := strings.ToLower(x.name); !seen[low] && !(x.start <= at && at <= x.end) {
			seen[low] = true
			push(x.name, QuoteIfNeeded(x.name), SugTemp)
		}
	}
	if !c.quoted {
		c.variables(plTable)
	}
}
