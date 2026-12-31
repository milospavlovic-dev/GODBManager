package tsql

import "strings"

// JOIN suggestions (ADR-0008): after JOIN the tables that a foreign key
// connects with those already in the query, after ON the whole condition.

const scoreRelated = 200

// sourcesBefore returns the sources written before the token at.
func sourcesBefore(list []source, at int) []*source {
	var out []*source
	for i := range list {
		if x := &list[i]; !x.pseudo && x.pos < at && x.name() != "" {
			out = append(out, x)
		}
	}
	return out
}

// relatedTables offers the tables with a foreign key to or from the tables
// in the query.
func (c *completer) relatedTables(sources []source, at int, quals []string) {
	type rel struct {
		via  []string // the columns of the query that lead there
		used bool     // the table is in the query already
	}
	found := map[*ObjectInfo]*rel{}
	var order []*ObjectInfo
	inQuery := map[*ObjectInfo]bool{}
	left := sourcesBefore(sources, at)
	for _, x := range left {
		o, db := c.resolve(x)
		// A key connects tables of one database; names without a database
		// are of the current one.
		if o == nil || db == "" || !c.sameDatabase(db, quals) {
			continue
		}
		inQuery[o] = true
		d := c.objects(db)
		for _, k := range d.keys[o.ID] {
			other, cols := d.byID[k.To], k.Columns
			if k.From != o.ID {
				other, cols = d.byID[k.From], k.RefColumns
			}
			if len(quals) > 0 && !strings.EqualFold(other.Schema, schemaOf(quals)) {
				continue
			}
			r := found[other]
			if r == nil {
				r = &rel{}
				found[other] = r
				order = append(order, other)
			}
			via := x.name() + "." + strings.Join(cols, ", ")
			if !contains(r.via, via) {
				r.via = append(r.via, via)
			}
		}
	}
	c.related = map[*ObjectInfo]bool{}
	for _, o := range order {
		label, insert := o.full, o.quoted
		if len(quals) > 0 {
			label, insert = o.Name, QuoteIfNeeded(o.Name)
		}
		score := match(c.prefix, o.Name)
		if score == 0 {
			continue // the full list may still have it, by its schema
		}
		score += scoreRelated
		if inQuery[o] {
			score -= scoreRelated / 2
		}
		c.related[o] = true
		c.push(Suggestion{Label: label, Insert: insert, Kind: kindSug[o.Kind], Detail: "FK: " + strings.Join(found[o].via, "; "), score: score})
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func schemaOf(quals []string) string {
	if s := quals[len(quals)-1]; s != "" {
		return s
	}
	return "dbo"
}

// sameDatabase reports whether a name with these qualifiers is in db.
func (c *completer) sameDatabase(db string, quals []string) bool {
	if len(quals) == 2 {
		return strings.EqualFold(quals[0], db)
	}
	return len(quals) < 2 && strings.EqualFold(c.db, db)
}

// condition is what joins two tables: pairs of columns.
type condition struct {
	right, left string      // how the tables are written
	pairs       [][2]string // right column, left column
	detail      string
}

// text writes the condition with the table first on the left side; bare
// leaves out that table's name in the first pair ("c." is typed already).
func (x *condition) text(first string, bare bool, quote func(string) string) string {
	a, b, flip := x.right, x.left, false
	if first != "" && !strings.EqualFold(first, a) {
		a, b, flip = b, a, true
	}
	var parts []string
	for i, p := range x.pairs {
		ca, cb := p[0], p[1]
		if flip {
			ca, cb = cb, ca
		}
		s := quote(ca) + " = " + quote(b) + "." + quote(cb)
		if !bare || i > 0 {
			s = quote(a) + "." + s
		}
		parts = append(parts, s)
	}
	return strings.Join(parts, " AND ")
}

// joinConditions offers the conditions between the table just joined and
// the ones before it: from foreign keys, or without any from column names.
func (c *completer) joinConditions(sources []source, at int, quals []string) {
	list := sourcesBefore(sources, at)
	if len(list) < 2 || len(quals) > 1 {
		return
	}
	right := list[len(list)-1]
	var conds []condition
	ro, rdb := c.resolve(right)
	for i := len(list) - 2; i >= 0 && ro != nil && rdb != ""; i-- { // the nearest first
		lo, ldb := c.resolve(list[i])
		if lo == nil || !strings.EqualFold(ldb, rdb) {
			continue
		}
		for _, k := range c.objects(rdb).keys[ro.ID] {
			x := condition{right: right.name(), left: list[i].name(), detail: k.Name}
			if k.From == ro.ID && k.To == lo.ID {
				conds = append(conds, x.with(k.Columns, k.RefColumns))
			}
			if k.To == ro.ID && k.From == lo.ID {
				conds = append(conds, x.with(k.RefColumns, k.Columns))
			}
		}
	}
	if len(conds) == 0 {
		for i := len(list) - 2; i >= 0; i-- {
			conds = append(conds, c.guess(right, list[i])...)
		}
	}
	plain := func(s string) string { return s }
	for i := range conds {
		x := &conds[i]
		first := ""
		if len(quals) == 1 {
			if first = quals[0]; !strings.EqualFold(first, x.right) && !strings.EqualFold(first, x.left) {
				continue
			}
		}
		label := x.text(first, len(quals) == 1, plain)
		if s := match(c.prefix, label); s > 0 {
			// Above every column, in the order found.
			c.push(Suggestion{Label: label, Insert: x.text(first, len(quals) == 1, QuoteIfNeeded), Kind: SugJoin, Detail: x.detail, score: s + 2000 - i})
		}
	}
}

func (x condition) with(right, left []string) condition {
	for i := range right {
		x.pairs = append(x.pairs, [2]string{right[i], left[i]})
	}
	return x
}

// guess finds a condition by names, for tables without a foreign key: the
// whole primary key of one table in the other (CustomerID, or Id as
// CustomerId), else columns with the same name that ends in "id".
func (c *completer) guess(right, left *source) []condition {
	rc, lc := c.columnList(right), c.columnList(left)
	base := condition{right: right.name(), left: left.name(), detail: "guess, no foreign key"}
	find := func(list []ColumnInfo, name string) string {
		for _, x := range list {
			if strings.EqualFold(x.Name, name) {
				return x.Name
			}
		}
		return ""
	}
	// key matches the primary key of a table with columns of the other.
	key := func(t *source, cols, other []ColumnInfo) (own, ref []string) {
		var pk []string
		for _, x := range cols {
			if x.PK {
				pk = append(pk, x.Name)
			}
		}
		for _, n := range pk {
			m := ""
			if !strings.EqualFold(n, "id") {
				m = find(other, n)
			} else if len(pk) == 1 && len(t.parts) > 0 {
				table := t.parts[len(t.parts)-1]
				for _, name := range []string{table, strings.TrimSuffix(table, "s")} {
					if m == "" {
						m = find(other, name+"id")
					}
					if m == "" {
						m = find(other, name+"_id")
					}
				}
			}
			if m == "" {
				return nil, nil
			}
			own, ref = append(own, n), append(ref, m)
		}
		return own, ref
	}
	if own, ref := key(right, rc, lc); len(own) > 0 {
		return []condition{base.with(own, ref)}
	}
	if own, ref := key(left, lc, rc); len(own) > 0 {
		return []condition{base.with(ref, own)}
	}
	var out []condition
	for _, x := range rc {
		if low := strings.ToLower(x.Name); len(low) > 2 && strings.HasSuffix(low, "id") && low != "rowguid" {
			if m := find(lc, x.Name); m != "" {
				out = append(out, base.with([]string{x.Name}, []string{m}))
			}
		}
	}
	return out
}
