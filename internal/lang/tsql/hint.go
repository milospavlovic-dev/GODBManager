package tsql

import (
	"sort"
	"strings"
)

// Parameter hints and hover (ADR-0008): what is being called at the cursor,
// and what a word of the script is.

// ObjectDetail is what the catalog knows about an object beyond its name
// and columns.
type ObjectDetail struct {
	Rows    *int64  `json:"rows"`
	Note    string  `json:"note"`
	Params  []Param `json:"params"`
	Returns string  `json:"returns"`
	Base    string  `json:"base"`
}

// Param is a parameter of a procedure or a function.
type Param struct {
	Name    string  `json:"name"`
	Type    string  `json:"type"`
	Output  bool    `json:"output"`
	Default *string `json:"default"`
}

// text writes the parameter as in its declaration.
func (p *Param) text() string {
	s := strings.TrimSpace(p.Name + " " + p.Type)
	if p.Default != nil {
		s += " = " + *p.Default
	}
	if p.Output {
		s += " OUTPUT"
	}
	return s
}

func paramTexts(list []Param) []string {
	out := make([]string, len(list))
	for i := range list {
		out[i] = list[i].text()
	}
	return out
}

// Signature describes the procedure or function whose arguments are being
// written. An empty Name means there is none.
type Signature struct {
	From    int      `json:"from"` // where its name begins
	Name    string   `json:"name"`
	Exec    bool     `json:"exec,omitempty"` // a procedure: no parentheses
	Params  []string `json:"params"`
	Active  int      `json:"active"` // the parameter at the cursor, or -1
	Returns string   `json:"returns,omitempty"`
	Note    string   `json:"note,omitempty"`
	Need    Need     `json:"need"`
}

// ObjectRef names an object of the catalog.
type ObjectRef struct {
	DB string `json:"db"`
	ID int64  `json:"id"`
}

// HoverInfo describes the word under the mouse. An empty Title means there
// is nothing to say.
type HoverInfo struct {
	From    int          `json:"from"`
	To      int          `json:"to"`
	Kind    string       `json:"kind"` // as in Suggestion, or "parameter", "derived"
	Title   string       `json:"title"`
	Alias   string       `json:"alias,omitempty"`  // the name the query gives it
	Of      string       `json:"of,omitempty"`     // the table of a column, the procedure of a parameter
	Detail  string       `json:"detail,omitempty"` // the type
	Note    string       `json:"note,omitempty"`
	Rows    *int64       `json:"rows,omitempty"`
	Call    bool         `json:"call,omitempty"` // Params and Returns count
	Params  []string     `json:"params,omitempty"`
	Returns string       `json:"returns,omitempty"`
	Columns []ColumnInfo `json:"columns,omitempty"` // of a table of the script
	More    int          `json:"more,omitempty"`    // columns left out
	Object  *ObjectRef   `json:"object,omitempty"`
	Need    Need         `json:"need"`
}

const maxHoverColumns = 12

func newAnalysis(src string, toks []Token, db string, cat *Catalog) *completer {
	c := &completer{src: src, cat: cat, db: db, first: db, seen: map[string]bool{}}
	c.loc.toks = toks
	return c
}

// detail returns what is known about an object, or notes that it is needed.
func (c *completer) detail(o *ObjectInfo, db string) *ObjectDetail {
	if o.detail == nil {
		addNeed(&c.out.Need.Info, db, o.ID)
	}
	return o.detail
}

func addNeed(list *[]ColumnNeed, db string, id int64) {
	for i := range *list {
		n := &(*list)[i]
		if n.DB != db {
			continue
		}
		for _, x := range n.IDs {
			if x == id {
				return
			}
		}
		n.IDs = append(n.IDs, id)
		return
	}
	*list = append(*list, ColumnNeed{DB: db, IDs: []int64{id}})
}

// object finds what a name stands for; procedures that begin with sp_ or
// xp_ are found in every database.
func (c *completer) object(parts []string, at int) (*ObjectInfo, string) {
	o, db := c.resolve(&source{parts: parts, s: c.s, pos: at})
	n := parts[len(parts)-1]
	if low := strings.ToLower(n); o == nil && (strings.HasPrefix(low, "sp_") || strings.HasPrefix(low, "xp_")) {
		if d := c.objects(""); d != nil {
			return d.find("sys", n), ""
		}
	}
	return o, db
}

// ---- parameter hints ----

// SignatureAt returns the call whose arguments are at byte offset pos.
func SignatureAt(src string, pos int, db string, cat *Catalog) Signature {
	pos = max(0, min(pos, len(src)))
	toks := Lex(src)
	from := pos
	i := sort.Search(len(toks), func(i int) bool { return toks[i].End >= pos })
	if i < len(toks) && toks[i].Start < pos {
		switch t := toks[i]; t.Kind {
		case LineComment, BlockComment:
			return Signature{}
		case Word, QuotedIdent:
			from = t.Start
		case String, Number:
			if pos < t.End {
				from = t.Start
			}
		}
	}
	c := newAnalysis(src, toks, db, cat)
	c.useBefore(toks, from)
	c.s = newScript(src, toks, from)
	out := c.signature()
	out.Need = c.out.Need
	return out
}

func (c *completer) signature() Signature {
	s := c.s
	levels := s.levels()
	for n := len(levels) - 1; n >= 0; n-- {
		l := levels[n]
		if l.open < 0 {
			break
		}
		if s.toks[l.open+1].is("SELECT", "WITH") {
			return Signature{} // a subquery is not an argument to help with
		}
		if x, ok := c.values(levels, n); ok {
			return x
		}
		if x, ok := c.called(l.open); ok {
			x.Active = activeParam(x.Params, s.commas(l.open+1, l.child))
			return x
		}
	}
	call, ok := s.execCall(levels[0])
	if !ok || s.cur < call.end {
		return Signature{}
	}
	cur, p := &s.toks[s.cur], &s.toks[s.cur-1]
	if cur.first && !p.punct(",") && s.cur > call.end && len(levels) == 1 && !p.punct("=") {
		return Signature{} // a new line after the arguments: the next statement
	}
	o, db := c.object(call.parts, call.at)
	if o == nil || o.Kind != KindProc && o.Kind != KindSynonym {
		return Signature{}
	}
	d := c.detail(o, db)
	if d == nil {
		return Signature{}
	}
	return Signature{From: s.toks[call.at].start, Name: o.full, Exec: true, Params: paramTexts(d.Params), Note: d.Note,
		Active: s.execActive(&call, levels[0].child, d.Params)}
}

// notCalls are the words before a name with a list of something else.
var notCalls = []string{"INTO", "TABLE", "VIEW", "REFERENCES", "WITH", "ON", "UPDATE", "INDEX", "INSERT", "FUNCTION", "PROC", "PROCEDURE", "EXEC", "EXECUTE", "TYPE"}

// called returns the function whose arguments are in the group at open.
func (c *completer) called(open int) (Signature, bool) {
	s := c.s
	if open == 0 || s.toks[open-1].kind != Word && s.toks[open-1].kind != QuotedIdent {
		return Signature{}, false
	}
	parts, at := s.nameBefore(open)
	if at > 0 && s.toks[at-1].is(notCalls...) {
		return Signature{}, false
	}
	x := Signature{From: s.toks[at].start}
	if name := s.toks[open-1]; at == open-1 && name.kind == Word {
		if params, returns, ok := builtinSignature(name.up); ok {
			// char(10) after a name or AS is the data type.
			if (name.up == "CHAR" || name.up == "NCHAR") && at > 0 && (s.toks[at-1].is("AS") || s.operandEnd(at-1)) {
				return Signature{}, false
			}
			x.Name, x.Params, x.Returns = name.up, params, returns
			return x, true
		}
		return Signature{}, false // functions of the user need the schema
	}
	o, db := c.object(parts, at)
	if o == nil || o.Kind != KindScalar && o.Kind != KindTableFunc {
		return Signature{}, false
	}
	x.Name = o.full
	if d := c.detail(o, db); d != nil {
		x.Params, x.Returns, x.Note = paramTexts(d.Params), d.Returns, d.Note
		return x, true
	}
	return Signature{}, true // not known yet
}

// nameBefore returns the name of one or more parts that ends before index
// i, and where it begins.
func (s *script) nameBefore(i int) ([]string, int) {
	name := func(k int) bool { return k >= 0 && (s.toks[k].kind == Word || s.toks[k].kind == QuotedIdent) }
	if !name(i - 1) {
		return nil, i
	}
	i--
	parts := []string{unquote(s.toks[i].text)}
	for i > 0 && s.toks[i-1].punct(".") {
		i--
		if name(i - 1) {
			i--
			parts = append([]string{unquote(s.toks[i].text)}, parts...)
		} else {
			parts = append([]string{""}, parts...)
		}
	}
	return parts, i
}

// commas counts the commas in toks[lo:hi] outside parentheses.
func (s *script) commas(lo, hi int) int {
	n := 0
	for i := lo; i < hi; i = s.groupEndOr(i) {
		if s.toks[i].punct(",") {
			n++
		}
	}
	return n
}

// activeParam is the parameter of the argument n; "..." repeats the one
// before it.
func activeParam(params []string, n int) int {
	last := len(params) - 1
	if last >= 0 && params[last] == "..." && n >= last-1 {
		return max(last-1, 0)
	}
	if n > last {
		return -1
	}
	return n
}

// execCall is EXEC [@rc =] name arguments.
type execCall struct {
	parts   []string
	at, end int // the name: toks[at:end]
	hi      int // end of the statement
}

func (s *script) execCall(l level) (execCall, bool) {
	x := execCall{hi: l.hi}
	if l.lo >= l.hi || !s.toks[l.lo].is("EXEC", "EXECUTE") {
		return x, false
	}
	i := l.lo + 1
	if i+1 < l.hi && strings.HasPrefix(s.toks[i].text, "@") && s.toks[i+1].punct("=") {
		i += 2
	}
	if i >= l.hi || strings.HasPrefix(s.toks[i].text, "@") || s.toks[i].text == "" {
		return x, false // EXEC @name: not known here
	}
	x.at = i
	x.parts, x.end = s.readName(i, l.hi)
	return x, len(x.parts) > 0
}

// named reports whether the argument that begins at i is @name = value.
func (s *script) named(i, hi int) bool {
	return i+1 < hi && strings.HasPrefix(s.toks[i].text, "@") && s.toks[i+1].punct("=")
}

// execUsed returns the parameters that already have a value: by position,
// how many, and by name. The argument at index skip does not count.
func (s *script) execUsed(x *execCall, skip int) (positional int, names map[string]bool) {
	names = map[string]bool{}
	for _, it := range s.items(x.end, x.hi) {
		if it[0] <= skip && skip < it[1] {
			continue
		}
		if s.named(it[0], it[1]) {
			names[strings.ToLower(s.toks[it[0]].text)] = true
		} else if it[0] < skip {
			positional++
		}
	}
	return positional, names
}

// execActive finds the parameter that the argument with the token at
// belongs to.
func (s *script) execActive(x *execCall, at int, params []Param) int {
	start := at
	for start > x.end && !s.toks[start-1].punct(",") {
		if start--; s.toks[start].punct(")") && s.toks[start].match >= x.end {
			start = s.toks[start].match
		}
	}
	find := func(name string) int {
		for i := range params {
			if strings.EqualFold(params[i].Name, name) {
				return i
			}
		}
		return -1
	}
	if t := s.toks[start].text; strings.HasPrefix(t, "@") {
		if i := find(t); i >= 0 || s.named(start, x.hi) {
			return i
		}
	}
	n, names := s.execUsed(x, at)
	if len(names) == 0 {
		if n < len(params) {
			return n
		}
		return -1
	}
	for i := n; i < len(params); i++ {
		if !names[strings.ToLower(params[i].Name)] {
			return i
		}
	}
	return -1
}

// execParams suggests the parameters of the procedure being executed. It
// returns true when nothing else belongs in the list.
func (c *completer) execParams(l level, at int) bool {
	s := c.s
	call, ok := s.execCall(l)
	if !ok || at != s.cur || at < call.end || at > call.end && !s.toks[at-1].punct(",") {
		return false
	}
	if s.toks[at].first && !s.toks[at-1].punct(",") && !strings.HasPrefix(c.prefix, "@") {
		return false // a new line may be the next statement
	}
	o, db := c.object(call.parts, call.at)
	if o == nil || o.Kind != KindProc && o.Kind != KindSynonym {
		return false
	}
	d := c.detail(o, db)
	if d == nil {
		return c.prefix == ""
	}
	found := false
	n, names := s.execUsed(&call, at)
	for i := n; i < len(d.Params); i++ {
		p := &d.Params[i]
		m := matchLocal(c.prefix, p.Name)
		if m == 0 || names[strings.ToLower(p.Name)] || p.Name == "" {
			continue
		}
		c.out.Open = true
		if c.prefix == "" || c.prefix == "@" {
			m = 3000 - i // in their order
		}
		found = true
		c.push(Suggestion{Label: p.Name, Insert: p.Name + " = ", Kind: SugParameter, Detail: strings.TrimPrefix(p.text(), p.Name+" "), score: m + scoreLocal})
	}
	if found && c.prefix == "" {
		c.variables(plExpr) // a value can also stand here without a name
		return true
	}
	return false
}

// ParamDefaults reads the default values of the parameters from the
// definition of a procedure or function, by the name in small letters.
func ParamDefaults(def string) map[string]string {
	s := buildScript(def, Lex(def), -1)
	s.readVariables()
	out := map[string]string{}
	for i := range s.vars {
		v := &s.vars[i]
		key := strings.ToLower(v.name)
		if _, seen := out[key]; v.param && v.valueEnd > v.value && !seen {
			last := &s.toks[v.valueEnd-1]
			out[key] = def[s.toks[v.value].start : last.start+len(last.text)]
		}
	}
	return out
}

// ---- hover ----

// HoverAt describes the word at byte offset pos.
func HoverAt(src string, pos int, db string, cat *Catalog) HoverInfo {
	toks := Lex(src)
	i := sort.Search(len(toks), func(i int) bool { return toks[i].End > pos })
	if pos < 0 || i >= len(toks) || toks[i].Kind != Word && toks[i].Kind != QuotedIdent {
		return HoverInfo{}
	}
	t := toks[i]
	c := newAnalysis(src, toks, db, cat)
	c.useBefore(toks, t.Start)
	lo, hi := batchAround(src, toks, t.Start)
	c.s = buildScript(src, toks[lo:hi], -1)
	c.s.cur = sort.Search(len(c.s.toks), func(i int) bool { return c.s.toks[i].start >= t.Start })
	if c.s.cur >= len(c.s.toks) {
		return HoverInfo{}
	}
	out := c.hover()
	out.From, out.To, out.Need = t.Start, t.End, c.out.Need
	return out
}

// namesObject are the words before the name of an object.
var namesObject = []string{"TABLE", "VIEW", "PROC", "PROCEDURE", "FUNCTION", "TRIGGER", "REFERENCES", "UPDATE", "INTO", "EXEC", "EXECUTE", "ON", "FROM", "JOIN", "EXISTS", "SYNONYM"}

func (c *completer) hover() HoverInfo {
	s := c.s
	i := s.cur
	t := &s.toks[i]
	name := unquote(t.text)
	levels := s.levels()
	if strings.HasPrefix(t.text, "@") {
		return c.hoverVariable(levels[0], i)
	}
	quals, at := c.qualifiers()
	parts := append(quals[:len(quals):len(quals)], name)
	next := &tok{}
	if i+1 < len(s.toks) {
		next = &s.toks[i+1]
	}
	in := levels[len(levels)-1]
	inner := s.sourcesOf(in.lo, in.hi, i)
	scope := c.scope(levels, inner)

	if next.punct(".") { // a part before the last one
		for _, l := range scope {
			for k := range l {
				if l[k].matches(parts) {
					return c.hoverSource(&l[k])
				}
			}
		}
		return HoverInfo{}
	}
	if strings.HasPrefix(name, "#") {
		return c.hoverSource(&source{parts: parts, s: s, pos: at})
	}
	for k := range inner.sources {
		if x := &inner.sources[k]; !x.pseudo && (x.pos == at && len(x.parts) > 0 || x.aliasAt == i && i > 0) {
			return c.hoverSource(x)
		}
	}
	for _, e := range s.cteList() {
		if e.at == i {
			return c.hoverSource(&source{parts: parts, s: s, pos: i + 1})
		}
	}
	if next.punct("(") {
		if len(quals) == 0 && !(at > 0 && s.toks[at-1].is(notCalls...)) {
			if x, ok := c.called(i + 1); ok && x.Name != "" {
				return HoverInfo{Kind: SugFunction, Title: x.Name, Call: true, Params: x.Params, Returns: x.Returns}
			}
		}
	}
	if len(quals) == 0 && t.kind == Word && reserved[t.up] {
		return HoverInfo{}
	}
	if call, ok := s.execCall(levels[0]); ok && call.at == at {
		return c.hoverObject(c.object(parts, at))
	}
	var p *tok
	if at > 0 {
		p = &s.toks[at-1]
	}
	// After an operand it is a new name: SELECT a total.
	if p != nil && !p.is("AS") && (!s.operandEnd(at-1) || c.afterTop(at)) {
		if x := c.hoverColumn(scope, quals, name); x.Title != "" {
			return x
		}
	}
	if len(quals) > 0 && len(quals) < 3 || p != nil && p.is(namesObject...) {
		return c.hoverObject(c.object(parts, at))
	}
	return HoverInfo{}
}

func (c *completer) hoverColumn(scope [][]source, quals []string, name string) HoverInfo {
	for _, l := range scope {
		for k := range l {
			x := &l[k]
			if len(quals) > 0 && !x.matches(quals) || len(quals) == 0 && x.pseudo {
				continue
			}
			for _, col := range c.columnList(x) {
				if strings.EqualFold(col.Name, name) {
					of := strings.Join(x.parts, ".")
					if of == "" {
						of = x.alias
					}
					return HoverInfo{Kind: SugColumn, Title: col.Name, Of: of, Detail: col.Detail, Note: col.Note}
				}
			}
			if len(quals) > 0 {
				return HoverInfo{}
			}
		}
	}
	return HoverInfo{}
}

// hoverVariable describes a variable, or a parameter of the procedure
// being executed.
func (c *completer) hoverVariable(l level, i int) HoverInfo {
	s := c.s
	name := s.toks[i].text
	if call, ok := s.execCall(l); ok && i >= call.end && s.named(i, l.hi) && (i == call.end || s.toks[i-1].punct(",")) {
		if o, db := c.object(call.parts, call.at); o != nil {
			if d := c.detail(o, db); d != nil {
				for k := range d.Params {
					if p := &d.Params[k]; strings.EqualFold(p.Name, name) {
						return HoverInfo{Kind: SugParameter, Title: p.Name, Of: o.full, Detail: strings.TrimPrefix(p.text(), p.Name+" ")}
					}
				}
			}
		}
		return HoverInfo{}
	}
	s.readVariables()
	for k := len(s.vars) - 1; k >= 0; k-- {
		v := &s.vars[k]
		if !strings.EqualFold(v.name, name) || v.at != i && v.end > i {
			continue
		}
		out := HoverInfo{Kind: SugVariable, Title: v.name, Detail: v.typ}
		if v.param {
			out.Kind = SugParameter
		}
		if v.table > 0 {
			out.columns(s.columnDefs(v.table+1, min(s.toks[v.table].match, len(s.toks))))
		}
		return out
	}
	return HoverInfo{}
}

func (h *HoverInfo) columns(list []ColumnInfo) {
	for _, x := range list {
		switch {
		case x.Name == "":
		case len(h.Columns) == maxHoverColumns:
			h.More++
		default:
			h.Columns = append(h.Columns, ColumnInfo{Name: x.Name, Detail: x.Detail})
		}
	}
}

func (c *completer) hoverSource(x *source) HoverInfo {
	out := HoverInfo{Title: strings.Join(x.parts, "."), Alias: x.alias}
	cols, local := c.localColumns(x)
	if !local {
		if o, db := c.resolve(x); o != nil {
			alias := out.Alias
			out = c.hoverObject(o, db)
			out.Alias = alias
			return out
		}
		return HoverInfo{}
	}
	if x.list > 0 || x.defs > 0 {
		cols = c.columnList(x)
	}
	switch n := len(x.parts); {
	case n == 0:
		out.Kind, out.Title, out.Alias = SugDerived, x.alias, ""
	case strings.HasPrefix(x.parts[n-1], "#"):
		out.Kind, out.Title = SugTemp, x.parts[n-1]
	case strings.HasPrefix(x.parts[0], "@"):
		out.Kind = SugVariable
	case x.call:
		out.Kind = SugTableFunc
	default:
		out.Kind = SugCTE
	}
	if out.Alias == out.Title {
		out.Alias = ""
	}
	out.columns(cols)
	return out
}

func (c *completer) hoverObject(o *ObjectInfo, db string) HoverInfo {
	if o == nil {
		return HoverInfo{}
	}
	out := HoverInfo{Kind: kindSug[o.Kind], Title: o.full, Object: &ObjectRef{db, o.ID}}
	if d := c.detail(o, db); d != nil {
		out.Rows, out.Note, out.Of, out.Returns = d.Rows, d.Note, d.Base, d.Returns
		out.Params = paramTexts(d.Params)
		out.Call = len(d.Params) > 0 || o.Kind == KindProc || o.Kind == KindScalar || o.Kind == KindTableFunc
	}
	return out
}
