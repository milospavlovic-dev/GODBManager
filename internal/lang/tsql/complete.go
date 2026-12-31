package tsql

import (
	"sort"
	"strings"
)

// Suggestion kinds; the UI shows an icon for each.
const (
	SugKeyword   = "keyword"
	SugType      = "type"
	SugFunction  = "function" // built-in
	SugDatabase  = "database"
	SugSchema    = "schema"
	SugTable     = "table"
	SugView      = "view"
	SugSynonym   = "synonym"
	SugTableFunc = "tablefunction"
	SugScalar    = "scalarfunction"
	SugProc      = "procedure"
	SugColumn    = "column"
	SugAlias     = "alias"
	SugJoin      = "join" // a whole ON condition
	SugVariable  = "variable"
	SugTemp      = "temptable"
	SugCTE       = "cte"
	SugParameter = "parameter"
	SugDerived   = "derived" // hover only
)

// Suggestion is one item of the completion list.
type Suggestion struct {
	Label  string `json:"label"`
	Insert string `json:"insert"`
	Kind   string `json:"kind"`
	Detail string `json:"detail,omitempty"`
	Back   int    `json:"back,omitempty"` // the cursor goes this many bytes (ASCII) before the end

	score int
}

// ColumnNeed names objects whose columns or details are missing in the catalog.
type ColumnNeed struct {
	DB  string  `json:"db"` // empty: system objects
	IDs []int64 `json:"ids"`
}

// Need is what Complete looked for and the catalog does not have.
type Need struct {
	Databases bool         `json:"databases,omitempty"`
	Objects   []string     `json:"objects,omitempty"` // databases; "" is the system objects
	Columns   []ColumnNeed `json:"columns,omitempty"`
	Info      []ColumnNeed `json:"info,omitempty"` // parameters and descriptions
}

// Completion is the answer for one cursor position. From and To are byte
// offsets of the word that a suggestion replaces.
type Completion struct {
	From, To int
	Items    []Suggestion
	More     bool // there are more items than MaxItems
	// Soft means the user may be writing a new name (an alias): Enter must
	// not take a suggestion here.
	Soft bool
	// Open means the list is worth opening before anything is typed, as
	// after FROM or a dot.
	Open bool
	Need Need
}

// MaxItems limits the list.
const MaxItems = 300

type completer struct {
	src     string
	s       *script
	cat     *Catalog
	db      string
	first   string // the database before any USE
	loc     locals
	prefix  string // what is typed of the word, unquoted
	quoted  bool   // the word begins with [ or "
	out     Completion
	seen    map[string]bool
	related map[*ObjectInfo]bool // tables offered after JOIN because of a key
	worst   *Suggestion          // the last item kept, when the list is full
}

// Complete returns the suggestions at byte offset pos of src. db is the
// current database of the session; USE in the script changes it.
func Complete(src string, pos int, db string, cat *Catalog) Completion {
	pos = max(0, min(pos, len(src)))
	toks := Lex(src)
	// ci is the token that ends at the cursor or contains it.
	ci := sort.Search(len(toks), func(i int) bool { return toks[i].End >= pos })
	c := newAnalysis(src, toks, db, cat)
	c.out.From, c.out.To = pos, pos
	if ci < len(toks) && toks[ci].Start < pos {
		t := toks[ci]
		text := t.Text(src)
		switch t.Kind {
		case LineComment:
			return c.out
		case BlockComment:
			if pos < t.End || len(text) < 4 || !strings.HasSuffix(text, "*/") {
				return c.out
			}
		case String:
			if pos < t.End || !closed(text, '\'') {
				return c.out
			}
		case Number:
			return c.out
		case Word:
			c.out.From, c.out.To = t.Start, t.End
			c.prefix = src[t.Start:pos]
		case QuotedIdent:
			if pos == t.End && closed(text, closing(text[0])) {
				return c.out // after a complete name
			}
			typed := src[t.Start+1 : pos]
			if strings.ContainsAny(typed, "\r\n") {
				return c.out
			}
			if !closed(text, closing(text[0])) || strings.ContainsAny(text, "\r\n") {
				// Not closed yet, so it swallowed what follows: close it at
				// the cursor and read the script again.
				fixed := src[:pos] + string(closing(text[0])) + src[pos:]
				c.src, toks = fixed, Lex(fixed)
				c.out.From, c.out.To = t.Start, pos
			} else {
				c.out.From, c.out.To = t.Start, t.End
			}
			c.prefix, c.quoted = strings.ReplaceAll(typed, "]]", "]"), true
		}
	}
	c.loc.toks = toks
	if ci < len(toks) && toks[ci].End == pos && toks[ci].Kind == Punct && toks[ci].Text(src) == "*" {
		c.useBefore(toks, toks[ci].Start)
		c.s = newScript(src, toks, toks[ci].Start)
		if c.star(pos) {
			c.finish()
			return c.out
		}
	}
	c.useBefore(toks, c.out.From)
	c.s = newScript(c.src, toks, c.out.From)
	c.run()
	c.finish()
	return c.out
}

func closing(open byte) byte {
	if open == '[' {
		return ']'
	}
	return '"'
}

// closed reports whether a quoted token has its closing character, not
// only an escaped one.
func closed(text string, q byte) bool {
	n := 0
	for i := len(text) - 1; i > 0 && text[i] == q; i-- {
		n++
	}
	if len(text) > 1 && strings.Trim(text, string(q)) == "" && q == '\'' {
		n = len(text) - 1 // only quotes: '' is closed, ''' is not
	}
	return n%2 == 1
}

// useBefore applies USE statements above the cursor.
func (c *completer) useBefore(toks []Token, pos int) {
	prev, last := -1, -1 // last two significant tokens
	for i, t := range toks {
		if t.Start >= pos {
			return
		}
		if t.Kind == Whitespace || t.Kind == Newline || t.Kind == LineComment || t.Kind == BlockComment {
			continue
		}
		if last >= 0 && (t.Kind == Word || t.Kind == QuotedIdent) && t.End < pos && toks[last].Kind == Word &&
			toks[last].Line == t.Line && strings.EqualFold(toks[last].Text(c.src), "USE") &&
			(prev < 0 || toks[prev].Line < toks[last].Line || toks[prev].Text(c.src) == ";") {
			c.db = unquote(t.Text(c.src))
			c.loc.uses = append(c.loc.uses, useDB{t.Start, c.db})
		}
		prev, last = last, i
	}
}

// newScript takes the batch around the cursor and marks the cursor token:
// the word that begins at from, or an empty one put there.
func newScript(src string, toks []Token, from int) *script {
	lo, hi := batchAround(src, toks, from)
	return buildScript(src, toks[lo:hi], from)
}

func batchAround(src string, toks []Token, from int) (lo, hi int) {
	// The batch: between the GO lines around the cursor.
	hi = len(toks)
	lineStart := 0
	for i := 0; i <= len(toks); i++ {
		if i < len(toks) && toks[i].Kind != Newline {
			continue
		}
		if _, isGo, _ := goLine(toks[lineStart:i], src); isGo && lineStart < len(toks) {
			if end := toks[i-1].End; end < from {
				lo = i
			} else if toks[lineStart].Start > from {
				hi = lineStart
				break
			}
		}
		lineStart = i + 1
	}
	return lo, hi
}

// batches returns the ranges of toks between the GO lines.
func batches(src string, toks []Token) [][2]int {
	var out [][2]int
	lo, lineStart := 0, 0
	for i := 0; i <= len(toks); i++ {
		if i < len(toks) && toks[i].Kind != Newline {
			continue
		}
		if _, isGo, _ := goLine(toks[lineStart:i], src); isGo {
			if lineStart > lo {
				out = append(out, [2]int{lo, lineStart})
			}
			lo = i
		}
		lineStart = i + 1
	}
	if len(toks) > lo {
		out = append(out, [2]int{lo, len(toks)})
	}
	return out
}

// buildScript makes the script of one batch. from is where the cursor token
// begins, or -1 for a batch without it.
func buildScript(src string, toks []Token, from int) *script {
	n := 1
	for _, t := range toks {
		if t.Kind > BlockComment {
			n++
		}
	}
	s := &script{cur: -1, toks: make([]tok, 0, n)}
	first := true
	add := func(t tok) {
		t.first, t.match = first, -1
		first = false
		s.toks = append(s.toks, t)
	}
	for _, t := range toks {
		if from >= 0 && s.cur < 0 && t.Start >= from {
			s.cur = len(s.toks)
			if t.Start == from && (t.Kind == Word || t.Kind == QuotedIdent) {
				add(tok{kind: t.Kind, text: t.Text(src), up: "", start: t.Start, cur: true})
				continue
			}
			add(tok{kind: Word, start: from, cur: true})
		}
		switch t.Kind {
		case Whitespace, LineComment, BlockComment:
			continue
		case Newline:
			first = true
			continue
		}
		n := tok{kind: t.Kind, text: t.Text(src), start: t.Start}
		if t.Kind == Word {
			n.up = strings.ToUpper(n.text)
		}
		add(n)
	}
	if from >= 0 && s.cur < 0 {
		s.cur = len(s.toks)
		add(tok{kind: Word, start: from, cur: true})
	}
	matchParens(s.toks)
	return s
}

// place is what can be written at the cursor.
type place uint8

const (
	plExpr     place = iota // an operand
	plOperator              // after an operand: keywords only
	plTable                 // a table, view or table function
	plProc                  // a procedure
	plAny                   // any object
	plDatabase              // a database
	plSchema                // a schema
	plType                  // a data type
	plNewName               // a new name: nothing to suggest
	plTargetColumn
	plKeyword
	plHint
	plDatePart
)

func (c *completer) run() {
	s := c.s
	if strings.HasPrefix(c.prefix, "@@") {
		for _, w := range globals {
			c.add(w, w, SugFunction, "")
		}
		return
	}
	quals, at := c.qualifiers()
	levels := s.levels()
	in := levels[len(levels)-1]
	inner := s.sourcesOf(in.lo, in.hi, s.cur)
	pl := c.place(levels, inner, at)

	scope := c.scope(levels, inner)

	if len(levels) == 1 && len(quals) == 0 && c.execParams(in, at) {
		c.out.Open = true
		return
	}

	if len(quals) == 0 && c.afterInsert(in) {
		return
	}

	if !c.quoted && strings.HasPrefix(c.prefix, "@") {
		if len(quals) == 0 {
			c.variables(pl)
		}
		return
	}
	if strings.HasPrefix(c.prefix, "#") {
		c.temporary(pl, quals, scope)
		return
	}
	if at > 0 && pl == plExpr && inner.clause == clOn && s.toks[at-1].is("ON") {
		c.out.Open = true
		c.joinConditions(inner.sources, at, quals)
	}
	if at > 0 && pl == plTable && s.toks[at-1].is("JOIN") {
		c.relatedTables(inner.sources, at, quals)
	}
	if len(quals) > 0 {
		c.out.Open = true
		c.member(quals, pl, scope)
		return
	}
	c.list(pl, scope, levels)
}

// scope returns the tables in scope: this query, then the ones around it.
func (c *completer) scope(levels []level, inner query) [][]source {
	s := c.s
	scope := [][]source{inner.sources}
	for n := len(levels) - 1; n > 0; n-- {
		if s.isolated(levels, n) {
			break
		}
		l := levels[n-1]
		scope = append(scope, s.sourcesOf(l.lo, l.hi, l.child).sources)
	}
	c.addPseudo(levels, scope)
	return scope
}

// temporary is for names that begin with #: tables, or in an expression
// those that the query reads.
func (c *completer) temporary(pl place, quals []string, scope [][]source) {
	switch pl {
	case plTable:
		if len(quals) == 0 || strings.EqualFold(quals[0], "tempdb") {
			c.localTables()
		}
	case plExpr:
		for _, l := range scope {
			for i := range l {
				if n := l[i].name(); len(quals) == 0 && strings.HasPrefix(n, "#") && matchLocal(c.prefix, n) > 0 {
					c.push(Suggestion{Label: n, Insert: QuoteIfNeeded(n), Kind: SugTemp, score: matchLocal(c.prefix, n)})
				}
			}
		}
	}
}

// isolated reports whether level n is a derived table or a CTE, which do
// not see the tables around them. The one of APPLY does.
func (s *script) isolated(levels []level, n int) bool {
	open := levels[n].open
	if open < 1 || !s.toks[open+1].is("SELECT", "WITH") {
		return false
	}
	p := &s.toks[open-1]
	if p.punct(",") {
		l := levels[n-1]
		return s.sourcesOf(l.lo, l.hi, l.child).table
	}
	return p.is("FROM", "JOIN", "USING") || p.is("AS") && s.isCTE(open-1)
}

// isCTE reports whether the AS at p belongs to WITH name (cols) AS (.
func (s *script) isCTE(p int) bool {
	i := p - 1
	if i >= 0 && s.toks[i].punct(")") && s.toks[i].match >= 0 {
		i = s.toks[i].match - 1
	}
	return i > 0 && s.toks[i].isName() && (s.toks[i-1].is("WITH") || s.toks[i-1].punct(","))
}

// addPseudo adds inserted and deleted for OUTPUT and triggers.
func (c *completer) addPseudo(levels []level, scope [][]source) {
	target := func(list []source) *source {
		for i := range list {
			if list[i].target {
				return &list[i]
			}
		}
		return nil
	}
	var t *source
	for _, l := range scope {
		if t = target(l); t != nil {
			break
		}
	}
	s := c.s
	if s.toks[0].is("CREATE", "ALTER") { // CREATE TRIGGER name ON table
		for i := 1; i < len(s.toks) && i < 4; i++ {
			if !s.toks[i].is("TRIGGER") {
				continue
			}
			if _, j := s.readName(i+1, len(s.toks)); j+1 < len(s.toks) && s.toks[j].is("ON") {
				parts, _ := s.readName(j+1, len(s.toks))
				t = &source{parts: parts, s: s, pos: j + 1}
			}
		}
	}
	if t == nil || len(t.parts) == 0 {
		return
	}
	last := len(scope) - 1
	for _, n := range []string{"inserted", "deleted"} {
		scope[last] = append(scope[last], source{parts: t.parts, alias: n, pseudo: true, s: t.s, pos: t.pos})
	}
	// FROM inserted AS i: the columns of the trigger's table.
	for _, l := range scope {
		for i := range l {
			if x := &l[i]; len(x.parts) == 1 && (strings.EqualFold(x.parts[0], "inserted") || strings.EqualFold(x.parts[0], "deleted")) {
				if x.alias == "" {
					x.alias = x.parts[0]
				}
				x.parts, x.s, x.pos = t.parts, t.s, t.pos
			}
		}
	}
}

// qualifiers returns the names before the cursor ("a.b." gives a, b) and
// the index where the whole name begins.
func (c *completer) qualifiers() ([]string, int) {
	s := c.s
	i := s.cur
	var parts []string
	for i > 0 && s.toks[i-1].punct(".") {
		i--
		if i > 0 && (s.toks[i-1].kind == QuotedIdent || s.toks[i-1].kind == Word) {
			i--
			parts = append([]string{unquote(s.toks[i].text)}, parts...)
		} else {
			parts = append([]string{""}, parts...)
		}
	}
	return parts, i
}

var objectWords = map[string]place{
	"TABLE": plTable, "VIEW": plTable, "PROCEDURE": plProc, "PROC": plProc, "FUNCTION": plAny, "TRIGGER": plAny,
	"DATABASE": plDatabase, "SCHEMA": plSchema, "SYNONYM": plAny,
}

// place finds what can be written at the name that begins at index at.
func (c *completer) place(levels []level, q query, at int) place {
	s := c.s
	in := levels[len(levels)-1]
	if at <= in.lo && in.open < 0 {
		return plKeyword // the beginning of a statement
	}
	if at == in.open+1 && in.open >= 0 && s.readsParameter(at) {
		return plNewName
	}
	if at == in.open+1 && in.open >= 0 || at == in.lo && in.lo > in.open+1 {
		if at == in.lo && in.lo > in.open+1 {
			return plKeyword
		}
		return c.groupPlace(levels, at)
	}
	p := &s.toks[at-1]
	verb := &s.toks[in.lo]
	s.readVariables()
	switch {
	case at == s.newType || p.is("RETURNS"):
		return plType
	case at == s.newVar:
		return plNewName
	}
	if p.is("ON") && verb.is("GRANT", "DENY", "REVOKE") {
		return plAny
	}
	if in.open >= 0 {
		if pl, ok := c.listPlace(levels, at); ok {
			return pl
		}
	}
	if q.table && !p.is("AS") {
		return plTable
	}
	switch {
	case p.is("USE"):
		return plDatabase
	case p.is("EXEC", "EXECUTE"):
		return plProc
	case p.punct("=") && verb.is("EXEC", "EXECUTE") && at == in.lo+3: // EXEC @rc = proc
		return plProc
	case verb.is("EXEC", "EXECUTE") && !p.punct(",") && !p.punct("="):
		return plOperator
	case p.is("IF", "WHILE", "RETURN", "PRINT", "ELSE", "BEGIN", "THEN", "WHEN", "BY", "SELECT", "DISTINCT", "ALL", "ON", "WHERE", "HAVING", "AND", "OR", "NOT", "IN", "LIKE", "BETWEEN", "CASE", "SET", "IS", "ANY", "SOME", "ESCAPE", "OUTPUT"):
		if p.is("SET") && verb.is("UPDATE", "MERGE") {
			return plTargetColumn
		}
		if p.is("BEGIN") || p.is("ELSE") && !c.inCase(in, at) {
			return plKeyword
		}
		return plExpr
	case p.is("FROM", "JOIN", "INTO", "UPDATE", "REFERENCES", "TRUNCATE"):
		if verb.is("SELECT") && p.is("INTO") {
			return plNewName
		}
		return plTable
	case p.is("AS"):
		if verb.is("CREATE", "ALTER") {
			return plKeyword
		}
		return plNewName
	case p.is("COLUMN") && verb.is("ALTER"):
		return plTargetColumn
	case p.is("EXISTS") && at-3 >= in.lo && s.toks[at-2].is("IF") && s.toks[at-3].kind == Word: // DROP TABLE IF EXISTS
		if pl, ok := objectWords[s.toks[at-3].up]; ok {
			return pl
		}
		return plOperator
	case p.kind == Word && !p.cur && verb.is("CREATE", "ALTER", "DROP", "TRUNCATE"):
		if pl, ok := objectWords[p.up]; ok && at-1 <= in.lo+3 {
			if verb.is("CREATE") && !s.toks[min(in.lo+1, len(s.toks)-1)].is("OR") {
				return plNewName
			}
			return pl
		}
		if p.is("INDEX") {
			return plNewName
		}
	case p.is("SCHEMA", "AUTHORIZATION"):
		return plSchema
	}
	if verb.is("DECLARE") && p.kind == Word && strings.HasPrefix(p.text, "@") {
		return plType
	}
	if verb.is("ALTER") && in.open < 0 && s.toks[min(in.lo+1, len(s.toks)-1)].is("TABLE") && at-2 > in.lo && p.isName() {
		// ALTER TABLE t ADD a int, b int; ALTER COLUMN a int
		if b := &s.toks[at-2]; b.is("ADD", "COLUMN") && !p.is("COLUMN") || b.punct(",") {
			return plType
		}
	}
	if p.punct("::") {
		return plAny
	}
	if p.punct("*") && at >= 2 {
		// SELECT *, t.*: all columns, not a multiplication.
		b := &s.toks[at-2]
		if b.is("SELECT", "DISTINCT", "ALL") || b.punct(",") || b.punct(".") || c.afterTop(at-1) {
			return plOperator
		}
	}
	if c.afterTop(at) {
		return plExpr
	}
	if q.clause == clSet && p.punct(",") {
		return plTargetColumn
	}
	if s.operandEnd(at - 1) {
		return plOperator
	}
	if p.kind == Punct {
		return plExpr
	}
	if q.clause != clNone && q.clause != clFrom {
		return plExpr
	}
	return plOperator
}

// readsParameter reports whether a parameter is declared at index at.
func (s *script) readsParameter(at int) bool {
	s.readVariables()
	return at == s.newVar
}

// inCase reports whether the ELSE before at belongs to CASE.
func (c *completer) inCase(l level, at int) bool {
	depth := 0
	for i := l.lo; i < at; i++ {
		if c.s.toks[i].is("CASE") {
			depth++
		} else if depth > 0 && c.s.toks[i].is("END") {
			depth--
		}
	}
	return depth > 0
}

// afterTop reports whether the tokens before at are TOP n, TOP (n) with
// PERCENT or WITH TIES.
func (c *completer) afterTop(at int) bool {
	t := c.s.toks
	i := at - 1
	if i > 0 && t[i].is("TIES") && t[i-1].is("WITH") {
		i -= 2
	}
	if i > 0 && t[i].is("PERCENT") {
		i--
	}
	if i > 0 && t[i].punct(")") && t[i].match > 0 {
		i = t[i].match
	} else if i <= 0 || t[i].kind != Number && !strings.HasPrefix(t[i].text, "@") {
		return false
	}
	return i > 0 && t[i-1].is("TOP")
}

// operandEnd reports whether the token at i ends an operand, so that an
// operator or a new clause follows.
func (s *script) operandEnd(i int) bool {
	t := &s.toks[i]
	switch t.kind {
	case QuotedIdent, String, Number:
		return true
	case Punct:
		return t.text == ")"
	case Word:
		return !reserved[t.up] || t.is("END", "NULL", "CURRENT_TIMESTAMP", "CURRENT_USER", "SESSION_USER", "SYSTEM_USER", "USER", "ASC", "DESC", "DEFAULT")
	}
	return false
}

// groupPlace is for the first word after an opening parenthesis.
func (c *completer) groupPlace(levels []level, at int) place {
	s := c.s
	open := at - 1
	if s.fromParen(open) {
		return plTable
	}
	if pl, ok := c.listPlace(levels, at); ok {
		return pl
	}
	if open > 0 {
		p := &s.toks[open-1]
		switch {
		case p.is("CONVERT", "TRY_CONVERT"):
			return plType
		case p.kind == Word && dateFunctions[p.up]:
			return plDatePart
		case p.is("WITH"):
			return plHint
		}
	}
	return plExpr
}

var dateFunctions = map[string]bool{"DATEADD": true, "DATEDIFF": true, "DATEDIFF_BIG": true, "DATENAME": true, "DATEPART": true, "DATETRUNC": true, "DATE_BUCKET": true}

// listPlace handles groups that are lists of a statement: the columns of
// INSERT, of an index or a key, the definition of a table, and hints.
func (c *completer) listPlace(levels []level, at int) (place, bool) {
	s := c.s
	in := levels[len(levels)-1]
	open := in.open
	if open <= 0 || s.toks[open+1].is("SELECT", "WITH") {
		return 0, false
	}
	p := &s.toks[at-1]
	b := &s.toks[open-1]
	itemStart := at == open+1 || p.punct(",")
	if p.is("AS") && b.is("CAST", "TRY_CAST", "PARSE", "TRY_PARSE") {
		return plType, true
	}
	out := levels[len(levels)-2]
	verb := &s.toks[out.lo]
	// The name before the parenthesis and the word before that name.
	n := open - 1
	for n > out.lo && (s.toks[n-1].punct(".") || s.toks[n].punct(".")) {
		n--
	}
	var w *tok
	if n > out.lo {
		w = &s.toks[n-1]
	}
	named := b.isName()
	switch {
	case b.is("WITH") && open > 1 && s.toks[open-2].punct(")") && c.isOpenJSON(s.toks[open-2].match):
		switch {
		case itemStart:
			return plNewName, true
		case at-1 == open+1 || s.toks[at-2].punct(","):
			return plType, true
		}
		return plOperator, true
	case b.is("WITH"):
		if itemStart {
			return plHint, true
		}
		return plOperator, true
	case b.is("OVER"):
		return 0, false
	case named && verb.is("INSERT") && n == out.lo+1, named && verb.is("INSERT", "UPDATE", "DELETE", "MERGE") && w != nil && w.is("INTO"):
		if itemStart {
			return plTargetColumn, true
		}
		return plOperator, true
	case named && w != nil && (w.is("ON") && verb.is("CREATE") && s.onTable(out.lo) || w.is("REFERENCES")), b.up == "INCLUDE" && verb.is("CREATE"):
		if itemStart {
			return plTargetColumn, true
		}
		return plOperator, true
	case b.is("INSERT") && verb.is("MERGE"):
		return plTargetColumn, itemStart
	case b.is("TABLE") || named && w != nil && w.is("TABLE") && verb.is("CREATE"):
		switch {
		case itemStart:
			return plNewName, true
		case p.isName() && (at-1 == open+1 || at >= 2 && s.toks[at-2].punct(",")):
			return plType, true
		}
		return plOperator, true
	}
	return 0, false
}

// isOpenJSON reports whether the group at open has the arguments of
// OPENJSON; a WITH after it defines columns.
func (c *completer) isOpenJSON(open int) bool {
	return open > 0 && c.s.toks[open-1].is("OPENJSON")
}

// ---- names after a dot ----

func (c *completer) member(quals []string, pl place, scope [][]source) {
	switch pl {
	case plNewName, plType, plHint, plDatePart:
		if pl == plNewName {
			return
		}
	case plTable, plProc, plAny, plDatabase, plSchema:
		c.objectsIn(quals, pl)
		return
	}
	// An alias or a table of the query.
	for _, l := range scope {
		for i := range l {
			if x := &l[i]; x.matches(quals) {
				c.columnsOf(x, "")
				return
			}
		}
	}
	if len(quals) == 1 || len(quals) == 2 {
		c.objectsIn(quals, plExpr)
	}
}

// matches reports whether quals name the source: its alias, or without an
// alias the table with or without schema and database.
func (x *source) matches(quals []string) bool {
	if x.alias != "" {
		return len(quals) == 1 && strings.EqualFold(quals[0], x.alias)
	}
	if len(x.parts) == 0 {
		return false
	}
	for i := 1; i <= len(quals); i++ {
		if i > len(x.parts) {
			return false
		}
		if a, b := quals[len(quals)-i], x.parts[len(x.parts)-i]; !strings.EqualFold(a, b) && !(i == 2 && a == "") {
			return false
		}
	}
	return true
}

// objects returns the list of a database, or notes that it is needed.
func (c *completer) objects(db string) *DB {
	var d *DB
	if db == "" {
		d = c.cat.system
	} else {
		d = c.cat.dbs[strings.ToLower(db)]
	}
	if d == nil {
		for _, n := range c.out.Need.Objects {
			if strings.EqualFold(n, db) {
				return nil
			}
		}
		c.out.Need.Objects = append(c.out.Need.Objects, db)
	}
	return d
}

func (c *completer) databases() []string {
	if c.cat.Databases == nil {
		c.out.Need.Databases = true
	}
	return c.cat.Databases
}

// database returns the name as the server has it, if there is such one.
func (c *completer) database(name string) (string, bool) {
	for _, d := range c.databases() {
		if strings.EqualFold(d, name) {
			return d, true
		}
	}
	return "", false
}

// objectsIn lists what follows "schema.", "database." or "database.schema.".
func (c *completer) objectsIn(quals []string, pl place) {
	switch len(quals) {
	case 1:
		if isSystemSchema(quals[0]) {
			c.objectsOf(c.objects(""), quals[0], pl, false)
			return
		}
		if c.db != "" {
			if d := c.objects(c.db); d != nil && d.hasSchema(quals[0]) {
				c.objectsOf(d, quals[0], pl, false)
			}
		}
		if db, ok := c.database(quals[0]); ok {
			c.schemasOf(db)
		}
	case 2:
		db, ok := c.database(quals[0])
		if !ok {
			return
		}
		schema := quals[1]
		if schema == "" { // db..table
			schema = "dbo"
		}
		if isSystemSchema(schema) {
			c.objectsOf(c.objects(""), schema, pl, false)
			return
		}
		if d := c.objects(db); d != nil {
			c.objectsOf(d, schema, pl, false)
		}
	}
}

func (c *completer) schemasOf(db string) {
	if d := c.objects(db); d != nil {
		for _, n := range d.Schemas {
			c.addName(n, SugSchema, "")
		}
		c.addName("sys", SugSchema, "")
		c.addName("INFORMATION_SCHEMA", SugSchema, "")
	}
}

func fits(k ObjectKind, pl place) bool {
	switch pl {
	case plTable:
		return k == KindTable || k == KindView || k == KindSynonym || k == KindTableFunc
	case plProc:
		return k == KindProc || k == KindSynonym
	case plExpr, plOperator, plKeyword, plTargetColumn:
		return k == KindScalar
	}
	return true
}

var kindSug = map[ObjectKind]string{KindTable: SugTable, KindView: SugView, KindSynonym: SugSynonym, KindTableFunc: SugTableFunc, KindScalar: SugScalar, KindProc: SugProc}

// objectsOf lists the objects that fit; qualify writes them with schema.
func (c *completer) objectsOf(d *DB, schema string, pl place, qualify bool) {
	if d == nil {
		return
	}
	for _, o := range d.Objects {
		if schema != "" && !strings.EqualFold(o.Schema, schema) || !fits(o.Kind, pl) {
			continue
		}
		if c.related[o] {
			continue // already there, with its key
		}
		if !qualify {
			c.addName(o.Name, kindSug[o.Kind], "")
			continue
		}
		score := match(c.prefix, o.Name)
		if score == 0 && match(c.prefix, o.Schema) >= scorePrefix {
			score = scoreInside // the objects of a schema, by its name
		}
		if score == 0 {
			continue
		}
		if c.worst != nil && score < c.worst.score {
			c.out.More = true
			continue
		}
		c.keep(Suggestion{Label: o.full, Insert: o.quoted, Kind: kindSug[o.Kind], score: score})
	}
}

// resolve finds the object of a source, and the database it is in.
func (c *completer) resolve(x *source) (*ObjectInfo, string) {
	n := len(x.parts)
	if n == 0 || n > 3 || strings.HasPrefix(x.parts[n-1], "#") || strings.HasPrefix(x.parts[n-1], "@") {
		return nil, ""
	}
	db, schema := c.db, ""
	if x.s != nil {
		if n == 1 && x.s.cte(x.parts[0], x.pos) != nil {
			return nil, ""
		}
		db = c.dbAt(x.s.toks[x.pos].start)
	}
	if n >= 2 {
		schema = x.parts[n-2]
	}
	if n == 3 {
		db = x.parts[0]
		if schema == "" {
			schema = "dbo"
		}
	}
	if isSystemSchema(schema) {
		if d := c.objects(""); d != nil {
			return d.find(schema, x.parts[n-1]), ""
		}
		return nil, ""
	}
	if db == "" {
		return nil, ""
	}
	if d := c.objects(db); d != nil {
		return d.find(schema, x.parts[n-1]), db
	}
	return nil, ""
}

// columnList returns the columns of a source, or notes that they are needed.
func (c *completer) columnList(x *source) []ColumnInfo {
	if x.defs > 0 {
		return x.s.columnDefs(x.defs+1, min(x.s.toks[x.defs].match, len(x.s.toks)))
	}
	cols, local := c.localColumns(x)
	if !local {
		cols = c.catalogColumns(x)
	}
	if x.list > 0 {
		cols = x.s.rename(x.list, cols)
	}
	return cols
}

func (c *completer) catalogColumns(x *source) []ColumnInfo {
	o, db := c.resolve(x)
	if o == nil || o.Kind == KindProc || o.Kind == KindScalar {
		return nil
	}
	if !o.loaded {
		addNeed(&c.out.Need.Columns, db, o.ID)
		return nil
	}
	return o.columns
}

func (c *completer) columnsOf(x *source, qualifier string) {
	for i, col := range c.columnList(x) {
		if col.Name == "" {
			continue // an expression without a name
		}
		if s := match(c.prefix, col.Name); s > 0 {
			label, ins := col.Name, QuoteIfNeeded(col.Name)
			if qualifier != "" {
				label, ins = qualifier+"."+label, QuoteIfNeeded(qualifier)+"."+ins
			}
			if c.prefix == "" {
				s = 2000 - i // the order of the table until something is typed
			}
			c.push(Suggestion{Label: label, Insert: ins, Kind: SugColumn, Detail: col.Detail, score: s + 60})
		}
	}
}

// ---- lists without a dot ----

func (c *completer) list(pl place, scope [][]source, levels []level) {
	s := c.s
	cur := &s.toks[s.cur]
	switch pl {
	case plNewName:
		return
	case plDatabase:
		c.out.Open = true
		for _, d := range c.databases() {
			c.addName(d, SugDatabase, "")
		}
	case plSchema:
		if d := c.currentObjects(); d != nil {
			for _, n := range d.Schemas {
				c.addName(n, SugSchema, "")
			}
		}
	case plTable, plProc, plAny:
		c.out.Open = true
		if pl == plTable {
			c.localTables()
		}
		d := c.currentObjects()
		c.objectsOf(d, "", pl, true)
		if d != nil {
			for _, n := range d.Schemas {
				c.addName(n, SugSchema, "")
			}
			c.addName("sys", SugSchema, "")
			c.addName("INFORMATION_SCHEMA", SugSchema, "")
		}
		for _, n := range c.databases() {
			c.addName(n, SugDatabase, "")
		}
		if pl == plProc {
			c.systemProcs()
		}
		if pl != plProc && c.prefix != "" {
			c.keywords(-500) // a name is expected: after the names
		}
	case plType:
		c.out.Open = true
		for _, w := range dataTypes {
			c.add(w, w, SugType, "")
		}
		if d := c.currentObjects(); d != nil {
			for _, n := range d.Schemas {
				c.addName(n, SugSchema, "")
			}
		}
	case plHint:
		for _, w := range tableHints {
			c.add(w, w, SugKeyword, "")
		}
	case plDatePart:
		for _, w := range dateParts {
			c.add(w, w, SugKeyword, "")
		}
	case plTargetColumn:
		// "t (": the table before the parenthesis (INSERT, REFERENCES, ON).
		if open := levels[len(levels)-1].open; open > 0 {
			n := open - 1
			for n > 0 && (s.toks[n-1].punct(".") || s.toks[n].punct(".")) {
				n--
			}
			if parts, _ := s.readName(n, open); len(parts) > 0 && !strings.EqualFold(parts[0], "INCLUDE") {
				c.out.Open = true
				x := &source{parts: parts, s: s, pos: n}
				c.insertList(open, x)
				c.columnsOf(x, "")
				return
			}
		}
		for _, l := range scope {
			for i := range l {
				if l[i].target {
					c.out.Open = true
					if open := levels[len(levels)-1].open; open > 0 {
						c.insertList(open, &l[i])
					}
					c.columnsOf(&l[i], "")
					return
				}
			}
		}
	case plOperator:
		// After a table or an expression the user may be writing an alias;
		// a word on a new line is the next clause or statement.
		c.out.Soft = !cur.first
		c.keywords(0)
	case plKeyword:
		c.keywords(0)
		if p := strings.ToLower(c.prefix); strings.HasPrefix(p, "sp_") || strings.HasPrefix(p, "xp_") {
			c.systemProcs()
		}
	case plExpr:
		c.expression(scope)
		if c.prefix == "" {
			c.variables(pl)
		}
		c.keywords(0)
		for _, w := range builtins {
			if s := match(c.prefix, w); c.prefix != "" && s >= scorePrefix {
				c.push(Suggestion{Label: w, Insert: w, Kind: SugFunction, score: s})
			}
		}
	}
}

func (c *completer) currentObjects() *DB {
	if c.db == "" {
		return nil
	}
	return c.objects(c.db)
}

// systemProcs lists sp_ and xp_ procedures; they are written without sys.
func (c *completer) systemProcs() {
	d := c.objects("")
	if d == nil || c.prefix == "" {
		return
	}
	for _, o := range d.Objects {
		if o.Kind == KindProc {
			c.addName(o.Name, SugProc, "")
		}
	}
}

// expression lists the columns and names an operand can use. A column that
// more than one table has is written with its table.
func (c *completer) expression(scope [][]source) {
	outer := map[string]bool{}
	for depth, l := range scope {
		count := map[string]int{}
		for i := range l {
			if l[i].pseudo {
				continue
			}
			for _, col := range c.columnList(&l[i]) {
				count[strings.ToLower(col.Name)]++
			}
		}
		for i := range l {
			x := &l[i]
			if n := x.name(); n != "" && !strings.HasPrefix(n, "@") && match(c.prefix, n) > 0 {
				detail := strings.Join(x.parts, ".")
				c.push(Suggestion{Label: n, Insert: QuoteIfNeeded(n), Kind: SugAlias, Detail: detail, score: match(c.prefix, n) + 70})
			}
			if x.pseudo {
				continue
			}
			for k, col := range c.columnList(x) {
				s := match(c.prefix, col.Name)
				if s == 0 || col.Name == "" {
					continue
				}
				if c.prefix == "" {
					s = max(1500-100*depth-10*i, 200) - k/10
				}
				label, ins := col.Name, QuoteIfNeeded(col.Name)
				if low := strings.ToLower(col.Name); (count[low] > 1 || outer[low]) && x.name() != "" {
					label, ins = x.name()+"."+label, QuoteIfNeeded(x.name())+"."+ins
				}
				c.push(Suggestion{Label: label, Insert: ins, Kind: SugColumn, Detail: col.Detail, score: s + 60 - depth})
			}
		}
		for n := range count {
			outer[n] = true
		}
	}
	if d := c.currentObjects(); d != nil && c.prefix != "" {
		for _, n := range d.Schemas {
			c.addName(n, SugSchema, "")
		}
		c.objectsOf(d, "", plExpr, true)
	}
}

func (c *completer) keywords(bonus int) {
	if c.quoted {
		return
	}
	for _, w := range keywordList {
		s := match(c.prefix, w)
		if s < scorePrefix {
			continue
		}
		c.push(Suggestion{Label: w, Insert: w, Kind: SugKeyword, score: s + common[w] + bonus})
	}
}

// add suggests a fixed word; only a prefix matches.
func (c *completer) add(label, insert, kind, detail string) {
	if s := match(c.prefix, label); s >= scorePrefix && !c.quoted {
		c.push(Suggestion{Label: label, Insert: insert, Kind: kind, Detail: detail, score: s})
	}
}

func (c *completer) addName(name, kind, detail string) {
	if s := match(c.prefix, name); s > 0 {
		switch kind { // containers after what they contain
		case SugSchema:
			s -= 10
		case SugDatabase:
			s -= 20
		}
		c.push(Suggestion{Label: name, Insert: QuoteIfNeeded(name), Kind: kind, Detail: detail, score: s})
	}
}

func (c *completer) push(x Suggestion) {
	key := x.Kind + "\x00" + x.Label
	if c.seen[key] {
		return
	}
	c.seen[key] = true
	c.keep(x)
}

// keep adds an item. It holds no more than twice MaxItems, so a database
// with very many objects costs little.
func (c *completer) keep(x Suggestion) {
	if c.worst != nil && !before(&x, c.worst) {
		c.out.More = true
		return
	}
	c.out.Items = append(c.out.Items, x)
	if len(c.out.Items) >= 2*MaxItems {
		c.cut()
	}
}

func before(a, b *Suggestion) bool {
	if a.score != b.score {
		return a.score > b.score
	}
	return cmpFold(a.Label, b.Label) < 0
}

func (c *completer) cut() {
	items := c.out.Items
	sort.SliceStable(items, func(a, b int) bool { return before(&items[a], &items[b]) })
	if len(items) > MaxItems {
		items, c.out.More = items[:MaxItems], true
		w := items[MaxItems-1]
		c.worst = &w
	}
	c.out.Items = items
}

// finish sorts and cuts the list, and quotes names begun with a bracket.
func (c *completer) finish() {
	c.cut()
	if !c.quoted {
		return
	}
	for i := range c.out.Items {
		if x := &c.out.Items[i]; x.Insert == x.Label {
			x.Insert = "[" + x.Insert + "]"
		}
	}
}

// cmpFold compares without regard to the case of ASCII letters.
func cmpFold(a, b string) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if x, y := lower(a[i]), lower(b[i]); x != y {
			return int(x) - int(y)
		}
	}
	return len(a) - len(b)
}

// ---- matching ----

const (
	scoreExact  = 1200
	scorePrefix = 1000
	scoreHumps  = 600 // soh → SalesOrderHeader
	scoreInside = 300
)

// match scores name for what is typed; 0 is no match. Nothing typed
// matches everything.
func match(typed, name string) int {
	if typed == "" {
		return scorePrefix
	}
	if len(typed) <= len(name) && strings.EqualFold(typed, name[:len(typed)]) {
		if len(typed) == len(name) {
			return scoreExact
		}
		return scorePrefix
	}
	if len(typed) < 2 {
		return 0
	}
	if humps(typed, name, 0, true) {
		return scoreHumps
	}
	if len(typed) >= 3 && containsFold(name, typed) {
		return scoreInside
	}
	return 0
}

func containsFold(s, sub string) bool {
	for i := 0; i+len(sub) <= len(s); i++ {
		if lower(s[i]) == lower(sub[0]) && strings.EqualFold(s[i:i+len(sub)], sub) {
			return true
		}
	}
	return false
}

// humps reports whether typed is made of beginnings of the words of name,
// in order: "cusid" for CustomerID, "ohdr" for order_hdr.
func humps(typed, name string, i int, start bool) bool {
	if typed == "" {
		return true
	}
	// At a word start one can match as many letters as agree.
	for ; i < len(name); i++ {
		if !(start || wordStart(name, i)) || lower(name[i]) != lower(typed[0]) {
			start = false
			continue
		}
		n := 1
		for n < len(typed) && i+n < len(name) && lower(name[i+n]) == lower(typed[n]) {
			n++
		}
		for ; n > 0; n-- {
			if humps(typed[n:], name, i+n, false) {
				return true
			}
		}
		start = false
	}
	return false
}

func lower(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b | 0x20
	}
	return b
}

func wordStart(s string, i int) bool {
	if i == 0 {
		return true
	}
	c, p := s[i], s[i-1]
	up := func(b byte) bool { return b >= 'A' && b <= 'Z' }
	switch {
	case p == '_' || p == ' ' || p == '.' || p == '-':
		return true
	case up(c):
		return !up(p) || i+1 < len(s) && !up(s[i+1])
	case isDigit(c):
		return !isDigit(p)
	}
	return false
}

// ---- words ----

// The names in small letters are not words of the language: the server looks
// them up, and one with a case-sensitive collation may not find SYSNAME.

var dataTypes = strings.Fields(`BIGINT BINARY BIT CHAR DATE DATETIME DATETIME2 DATETIMEOFFSET DECIMAL FLOAT geography
	geometry hierarchyid IMAGE INT MONEY NCHAR NTEXT NUMERIC NVARCHAR REAL ROWVERSION SMALLDATETIME SMALLINT
	SMALLMONEY SQL_VARIANT sysname TEXT TIME TINYINT UNIQUEIDENTIFIER VARBINARY VARCHAR XML TABLE CURSOR`)

var tableHints = strings.Fields(`FORCESCAN FORCESEEK HOLDLOCK INDEX NOEXPAND NOLOCK NOWAIT PAGLOCK READCOMMITTED
	READCOMMITTEDLOCK READPAST READUNCOMMITTED REPEATABLEREAD ROWLOCK SERIALIZABLE SNAPSHOT TABLOCK TABLOCKX UPDLOCK XLOCK`)

var dateParts = strings.Fields(`year quarter month dayofyear day week weekday hour minute second millisecond microsecond
	nanosecond iso_week tzoffset`)

var globals = strings.Fields(`@@CONNECTIONS @@CPU_BUSY @@CURSOR_ROWS @@DATEFIRST @@DBTS @@ERROR @@FETCH_STATUS @@IDENTITY
	@@IDLE @@IO_BUSY @@LANGID @@LANGUAGE @@LOCK_TIMEOUT @@MAX_CONNECTIONS @@MAX_PRECISION @@NESTLEVEL @@OPTIONS
	@@PACK_RECEIVED @@PACK_SENT @@PACKET_ERRORS @@PROCID @@REMSERVER @@ROWCOUNT @@SERVERNAME @@SERVICENAME @@SPID
	@@TEXTSIZE @@TIMETICKS @@TOTAL_ERRORS @@TOTAL_READ @@TOTAL_WRITE @@TRANCOUNT @@VERSION`)

// keywordList and builtins come from the words the editor colors.
var keywordList, builtins = func() (k, f []string) {
	types := map[string]bool{}
	for _, w := range dataTypes {
		types[strings.ToUpper(w)] = true
	}
	types["TABLE"], types["CURSOR"] = false, false
	for w, c := range words {
		switch {
		case types[w]:
		case c == Keyword || c == Operator:
			k = append(k, w)
		case c == Function:
			f = append(f, w)
		}
	}
	sort.Strings(k)
	sort.Strings(f)
	return k, f
}()

// common puts the words that are written most before the others with the
// same beginning.
var common = func() map[string]int {
	m := map[string]int{}
	list := strings.Fields(`SELECT FROM WHERE AND INSERT UPDATE DELETE CREATE ALTER DROP ORDER GROUP BY JOIN LEFT INNER
		EXEC DECLARE BEGIN END SET VALUES INTO ON AS IN NOT NULL LIKE CASE WHEN THEN ELSE TOP DISTINCT UNION HAVING OR IS
		EXISTS BETWEEN PRINT TABLE PROCEDURE VIEW IF WITH USE COMMIT ROLLBACK TRANSACTION RETURN OVER DESC GO`)
	for i, w := range list {
		m[w] = len(list) - i
	}
	return m
}()
