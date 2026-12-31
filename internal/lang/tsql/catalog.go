package tsql

import "strings"

// Catalog is what IntelliSense knows about one server. It is filled little
// by little: Complete reports what it needed and did not have (Need), the
// caller loads that and asks again (ADR-0008 §3).
type Catalog struct {
	Databases []string // nil until loaded
	dbs       map[string]*DB
	system    *DB // sys and INFORMATION_SCHEMA, the same in every database
}

// ObjectKind groups objects by where they can be written.
type ObjectKind byte

const (
	KindTable     ObjectKind = 'T'
	KindView      ObjectKind = 'V'
	KindSynonym   ObjectKind = 'S'
	KindTableFunc ObjectKind = 'F'
	KindScalar    ObjectKind = 'N' // scalar and aggregate functions
	KindProc      ObjectKind = 'P'
)

// ColumnInfo is one column; Detail is shown next to the name.
type ColumnInfo struct {
	Name   string `json:"name"`
	Detail string `json:"detail"`
	PK     bool   `json:"pk,omitempty"`
	Note   string `json:"note,omitempty"`   // the description, for hover
	Auto   string `json:"auto,omitempty"`   // the server writes it: identity, computed, rowversion, period
	Hidden bool   `json:"hidden,omitempty"` // SELECT * leaves it out
}

// ObjectInfo is one object of a database.
type ObjectInfo struct {
	Schema, Name string
	Kind         ObjectKind
	ID           int64
	full, quoted string // schema.name, as shown and as written
	columns      []ColumnInfo
	loaded       bool
	detail       *ObjectDetail // nil until loaded (hint.go)
}

// DB is the list of objects of one database.
type DB struct {
	Schemas []string
	Objects []*ObjectInfo
	byName  map[string][]*ObjectInfo // lower-case name
	byID    map[int64]*ObjectInfo
	keys    map[int64][]*ForeignKey // by both tables
}

// ForeignKey says that Columns of the table From refer to RefColumns of To.
type ForeignKey struct {
	Name       string   `json:"name"`
	From       int64    `json:"from"`
	To         int64    `json:"to"`
	Columns    []string `json:"columns"`
	RefColumns []string `json:"refColumns"`
}

// Objects is the compact form in which an object list travels: parallel
// slices, one byte of Kinds for each object.
type Objects struct {
	Schemas  []string `json:"schemas"`
	Names    []string `json:"names"`
	SchemaIx []int    `json:"schemaIx"`
	Kinds    string   `json:"kinds"`
	IDs      []int64  `json:"ids"`

	Keys []ForeignKey `json:"keys"`
}

// SetObjects replaces the object list of a database; an empty name is the
// system objects. Columns are read again when they are needed.
func (c *Catalog) SetObjects(db string, o Objects) {
	d := &DB{Schemas: o.Schemas, byName: map[string][]*ObjectInfo{}, byID: map[int64]*ObjectInfo{}}
	n := min(len(o.Names), len(o.SchemaIx), len(o.Kinds), len(o.IDs))
	list := make([]ObjectInfo, n)
	for i := range list {
		if o.SchemaIx[i] < 0 || o.SchemaIx[i] >= len(o.Schemas) {
			continue
		}
		ob := &list[i]
		*ob = ObjectInfo{Schema: o.Schemas[o.SchemaIx[i]], Name: o.Names[i], Kind: ObjectKind(o.Kinds[i]), ID: o.IDs[i]}
		ob.full = ob.Schema + "." + ob.Name
		ob.quoted = QuoteIfNeeded(ob.Schema) + "." + QuoteIfNeeded(ob.Name)
		d.Objects = append(d.Objects, ob)
		key := strings.ToLower(ob.Name)
		d.byName[key] = append(d.byName[key], ob)
		d.byID[ob.ID] = ob
	}
	d.keys = map[int64][]*ForeignKey{}
	for i := range o.Keys {
		k := &o.Keys[i]
		if d.byID[k.From] == nil || d.byID[k.To] == nil || len(k.Columns) == 0 || len(k.Columns) != len(k.RefColumns) {
			continue
		}
		d.keys[k.From] = append(d.keys[k.From], k)
		if k.To != k.From {
			d.keys[k.To] = append(d.keys[k.To], k)
		}
	}
	if db == "" {
		c.system = d
		return
	}
	if c.dbs == nil {
		c.dbs = map[string]*DB{}
	}
	c.dbs[strings.ToLower(db)] = d
}

// SetColumns stores the columns of an object.
func (c *Catalog) SetColumns(db string, id int64, cols []ColumnInfo) {
	d := c.system
	if db != "" {
		d = c.dbs[strings.ToLower(db)]
	}
	if d == nil {
		return
	}
	if o := d.byID[id]; o != nil {
		o.columns, o.loaded = cols, true
	}
}

// SetInfo stores what is known about an object beyond its columns.
func (c *Catalog) SetInfo(db string, id int64, info ObjectDetail) {
	d := c.system
	if db != "" {
		d = c.dbs[strings.ToLower(db)]
	}
	if d != nil && d.byID[id] != nil {
		d.byID[id].detail = &info
	}
}

func isSystemSchema(s string) bool {
	return strings.EqualFold(s, "sys") || strings.EqualFold(s, "INFORMATION_SCHEMA")
}

// find looks an object up by schema and name. Without a schema it prefers
// dbo, then takes the only object with that name.
func (d *DB) find(schema, name string) *ObjectInfo {
	list := d.byName[strings.ToLower(name)]
	if schema != "" {
		for _, o := range list {
			if strings.EqualFold(o.Schema, schema) {
				return o
			}
		}
		return nil
	}
	for _, o := range list {
		if strings.EqualFold(o.Schema, "dbo") {
			return o
		}
	}
	if len(list) == 1 {
		return list[0]
	}
	return nil
}

func (d *DB) hasSchema(s string) bool {
	for _, x := range d.Schemas {
		if strings.EqualFold(x, s) {
			return true
		}
	}
	return false
}
