package mssql

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"strings"
	"sync"

	"godbmanager/internal/engine"
	"godbmanager/internal/lang/tsql"
)

// The names for IntelliSense (ADR-0008 §3).
//
// The queries read uncommitted data with a short lock timeout: a tab with
// an open transaction and DDL in it must not stop the suggestions, and the
// table it has just created is worth suggesting. Both settings end with the
// batch, because a query with parameters runs in sp_executesql.
const namesPrefix = "SET TRANSACTION ISOLATION LEVEL READ UNCOMMITTED; SET LOCK_TIMEOUT 3000; "

// nameCache keeps the last object list of each database, shared by all
// tabs of the connection.
type nameCache struct {
	mu   sync.Mutex
	dbs  map[string]*engine.NameList // by exact name; "" is the system objects
	busy map[string]*sync.Mutex      // one load at a time for a database
}

// maxCachedDBs bounds the memory; the browser keeps its own copy anyway.
const maxCachedDBs = 32

func (n *nameCache) lock(db string) *sync.Mutex {
	n.mu.Lock()
	defer n.mu.Unlock()
	if n.busy == nil {
		n.busy, n.dbs = map[string]*sync.Mutex{}, map[string]*engine.NameList{}
	}
	m := n.busy[db]
	if m == nil {
		m = &sync.Mutex{}
		n.busy[db] = m
	}
	return m
}

func (n *nameCache) get(db string) *engine.NameList {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.dbs[db]
}

func (n *nameCache) put(db string, l *engine.NameList) {
	n.mu.Lock()
	defer n.mu.Unlock()
	if len(n.dbs) >= maxCachedDBs {
		clear(n.dbs)
	}
	n.dbs[db] = l
}

// DatabaseNames implements engine.NameSource.
func (s *server) DatabaseNames(ctx context.Context) ([]string, error) {
	out := []string{}
	err := s.each(ctx, "", namesPrefix+`
SELECT name FROM sys.databases WHERE state = @p1 AND HAS_DBACCESS(name) = 1 ORDER BY name`, []any{0}, func(scan func(...any) error) error {
		var n string
		if err := scan(&n); err != nil {
			return err
		}
		out = append(out, n)
		return nil
	})
	return out, err
}

// nameKinds maps sys.objects.type to the letters of engine.NameList.
const nameKinds = `CASE o.type WHEN 'U' THEN 'T' WHEN 'S' THEN 'T' WHEN 'V' THEN 'V' WHEN 'SN' THEN 'S'
  WHEN 'IF' THEN 'F' WHEN 'TF' THEN 'F' WHEN 'FT' THEN 'F' WHEN 'FN' THEN 'N' WHEN 'FS' THEN 'N' WHEN 'AF' THEN 'N' ELSE 'P' END`

const nameTypes = `'U','V','SN','IF','TF','FT','FN','FS','AF','P','PC','X','RF'`

// ObjectNames implements engine.NameSource.
func (s *server) ObjectNames(ctx context.Context, db, have string) (*engine.NameList, error) {
	m := s.names.lock(db)
	m.Lock()
	defer m.Unlock()
	version := "system" // it cannot change while the server runs
	from := `sys.system_objects AS o JOIN sys.schemas AS sc ON sc.schema_id = o.schema_id`
	if db != "" {
		from = `{db}.sys.objects AS o JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id`
		// The version is read before the list: a change in between is
		// found by the next check.
		var n, sum, schemas sql.NullInt64
		var last sql.NullString
		rows, err := s.query(ctx, db, namesPrefix+`
SELECT COUNT_BIG(*), MAX(CONVERT(varchar(30), modify_date, 126)), CHECKSUM_AGG(CHECKSUM(object_id, name, schema_id, modify_date)),
  (SELECT CHECKSUM_AGG(CHECKSUM(schema_id, name)) FROM {db}.sys.schemas)
FROM {db}.sys.objects WHERE type IN ('F',`+nameTypes+`) AND object_id <> @p1`, 0)
		if err != nil {
			return nil, err
		}
		if rows.Next() {
			err = rows.Scan(&n, &last, &sum, &schemas)
		}
		rows.Close()
		if err = errors.Join(err, rows.Err()); err != nil {
			return nil, serverError(err)
		}
		version = strings.Join([]string{strconv.FormatInt(n.Int64, 10), last.String, strconv.FormatInt(sum.Int64, 10), strconv.FormatInt(schemas.Int64, 10)}, "/")
	}
	if have == version {
		return &engine.NameList{Version: version, Same: true}, nil
	}
	if l := s.names.get(db); l != nil && l.Version == version {
		return l, nil
	}

	l := &engine.NameList{Version: version}
	index := map[string]int{}
	var kinds strings.Builder
	schema := func(name string) int {
		i, ok := index[name]
		if !ok {
			i = len(l.Schemas)
			index[name] = i
			l.Schemas = append(l.Schemas, name)
		}
		return i
	}
	if db != "" { // empty schemas too, without those of the fixed roles
		err := s.each(ctx, db, namesPrefix+`
SELECT name FROM {db}.sys.schemas WHERE schema_id NOT IN (2, 3, 4) AND schema_id < 16384 AND schema_id <> @p1 ORDER BY name`, []any{0}, func(scan func(...any) error) error {
			var n string
			err := scan(&n)
			schema(n)
			return err
		})
		if err != nil {
			return nil, err
		}
	}
	err := s.each(ctx, db, namesPrefix+`
SELECT o.object_id, sc.name, o.name, `+nameKinds+` FROM `+from+`
WHERE o.type IN (`+nameTypes+`) AND o.object_id <> @p1
ORDER BY sc.name, o.name`, []any{0}, func(scan func(...any) error) error {
		var id int64
		var sn, name, kind string
		if err := scan(&id, &sn, &name, &kind); err != nil {
			return err
		}
		l.IDs = append(l.IDs, id)
		l.Names = append(l.Names, name)
		l.SchemaIx = append(l.SchemaIx, schema(sn))
		kinds.WriteString(kind)
		return nil
	})
	if err != nil {
		return nil, err
	}
	l.Kinds = kinds.String()
	if db != "" {
		if l.Keys, err = s.nameKeys(ctx, db); err != nil {
			return nil, err
		}
	}
	s.names.put(db, l)
	return l, nil
}

func (s *server) nameKeys(ctx context.Context, db string) ([]engine.NameKey, error) {
	var out []engine.NameKey
	last := int64(0)
	err := s.each(ctx, db, namesPrefix+`
SELECT k.object_id, k.name, k.parent_object_id, k.referenced_object_id, a.name, b.name
FROM {db}.sys.foreign_keys AS k
JOIN {db}.sys.foreign_key_columns AS f ON f.constraint_object_id = k.object_id
JOIN {db}.sys.columns AS a ON a.object_id = f.parent_object_id AND a.column_id = f.parent_column_id
JOIN {db}.sys.columns AS b ON b.object_id = f.referenced_object_id AND b.column_id = f.referenced_column_id
WHERE k.object_id <> @p1
ORDER BY k.name, k.object_id, f.constraint_column_id`, []any{0}, func(scan func(...any) error) error {
		var id int64
		var k engine.NameKey
		var col, ref string
		if err := scan(&id, &k.Name, &k.From, &k.To, &col, &ref); err != nil {
			return err
		}
		if id != last {
			out, last = append(out, k), id
		}
		x := &out[len(out)-1]
		x.Columns, x.RefColumns = append(x.Columns, col), append(x.RefColumns, ref)
		return nil
	})
	return out, err
}

// maxColumnObjects bounds one ColumnNames or ObjectInfo call.
const maxColumnObjects = 200

// nameIDs writes object ids for IN (...): numbers, never user text.
func nameIDs(ids []int64) (string, error) {
	if len(ids) == 0 || len(ids) > maxColumnObjects {
		return "", errors.New("too many objects")
	}
	list := make([]string, len(ids))
	for i, id := range ids {
		list[i] = strconv.FormatInt(id, 10)
	}
	return strings.Join(list, ","), nil
}

// synonym is a synonym with the object it stands for, in this or another
// database of the server.
type synonym struct {
	id, target int64
	name       string // the name of the base object, as it is defined
}

// synonyms finds those among the objects, by the database of the base.
func (s *server) synonyms(ctx context.Context, db, ids string) (map[string][]synonym, error) {
	out := map[string][]synonym{}
	err := s.each(ctx, db, namesPrefix+`
SELECT object_id, base_object_name, ISNULL(PARSENAME(base_object_name, 3), @p1),
  OBJECT_ID(QUOTENAME(ISNULL(PARSENAME(base_object_name, 3), @p1)) + '.' + ISNULL(QUOTENAME(PARSENAME(base_object_name, 2)), '') + '.' + QUOTENAME(PARSENAME(base_object_name, 1)))
FROM {db}.sys.synonyms WHERE PARSENAME(base_object_name, 4) IS NULL AND object_id IN (`+ids+`)`, []any{db}, func(scan func(...any) error) error {
		var x synonym
		var in sql.NullString
		var target sql.NullInt64
		err := scan(&x.id, &x.name, &in, &target)
		x.target = target.Int64
		out[in.String] = append(out[in.String], x)
		return err
	})
	return out, err
}

func targets(list []synonym) string {
	out := []string{"0"} // no object has this id
	for _, x := range list {
		out = append(out, strconv.FormatInt(x.target, 10))
	}
	return strings.Join(out, ",")
}

// ColumnNames implements engine.NameSource. A synonym gives the columns of
// the object it stands for.
func (s *server) ColumnNames(ctx context.Context, db string, ids []int64) (map[int64][]engine.NameColumn, error) {
	list, err := nameIDs(ids)
	if err != nil {
		return nil, err
	}
	out := map[int64][]engine.NameColumn{}
	for _, id := range ids {
		out[id] = []engine.NameColumn{}
	}
	add := func(id int64, c engine.NameColumn) { out[id] = append(out[id], c) }
	if db == "" {
		return out, s.nameColumns(ctx, "master", list, add)
	}
	synonyms, err := s.synonyms(ctx, db, list)
	if err != nil {
		return nil, err
	}
	if err := s.nameColumns(ctx, db, list, add); err != nil {
		return nil, err
	}
	for in, bases := range synonyms {
		found := map[int64][]engine.NameColumn{}
		if err := s.nameColumns(ctx, in, targets(bases), func(id int64, c engine.NameColumn) { found[id] = append(found[id], c) }); err != nil {
			continue // no access to that database: no columns
		}
		for _, b := range bases {
			out[b.id] = append(out[b.id], found[b.target]...)
		}
	}
	return out, nil
}

// ObjectInfo implements engine.NameSource. A synonym gives what is known
// about the object it stands for.
func (s *server) ObjectInfo(ctx context.Context, db string, ids []int64) (map[int64]*engine.NameInfo, error) {
	list, err := nameIDs(ids)
	if err != nil {
		return nil, err
	}
	in := db
	if in == "" {
		in = "master"
	}
	out, err := s.objectInfo(ctx, in, list)
	if err != nil {
		return nil, err
	}
	for _, id := range ids {
		if out[id] == nil {
			out[id] = &engine.NameInfo{} // dropped, or no right to see it
		}
	}
	if db == "" {
		return out, nil
	}
	synonyms, err := s.synonyms(ctx, db, list)
	if err != nil {
		return nil, err
	}
	for in, bases := range synonyms {
		found, err := s.objectInfo(ctx, in, targets(bases))
		for _, b := range bases {
			x := engine.NameInfo{Note: out[b.id].Note}
			if f := found[b.target]; err == nil && f != nil {
				own := x.Note
				if x = *f; own != "" {
					x.Note = own
				}
			}
			x.Base = b.name
			out[b.id] = &x
		}
	}
	return out, nil
}

func (s *server) objectInfo(ctx context.Context, db, ids string) (map[int64]*engine.NameInfo, error) {
	out := map[int64]*engine.NameInfo{}
	err := s.each(ctx, db, namesPrefix+`
SELECT o.object_id,
  CASE WHEN o.type IN ('U', 'S') THEN (SELECT SUM(p.rows) FROM {db}.sys.partitions AS p WHERE p.object_id = o.object_id AND p.index_id IN (0, 1)) END,
  (SELECT CONVERT(nvarchar(2000), e.value) FROM {db}.sys.extended_properties AS e
    WHERE e.class = 1 AND e.major_id = o.object_id AND e.minor_id = 0 AND e.name = 'MS_Description')
FROM {db}.sys.all_objects AS o WHERE o.object_id IN (`+ids+`) AND o.object_id <> @p1`, []any{0}, func(scan func(...any) error) error {
		var id int64
		var rows sql.NullInt64
		var note sql.NullString
		err := scan(&id, &rows, &note)
		x := &engine.NameInfo{Note: note.String}
		if rows.Valid {
			x.Rows = &rows.Int64
		}
		out[id] = x
		return err
	})
	if err != nil {
		return nil, err
	}
	params := 0
	err = s.each(ctx, db, namesPrefix+`
SELECT X.object_id, X.parameter_id, X.name, `+typeColumns+`, X.max_length, X.precision, X.scale, X.is_output
FROM {db}.sys.all_parameters AS X
`+typeJoin+`
WHERE X.object_id IN (`+ids+`) AND X.object_id <> @p1
ORDER BY X.object_id, X.parameter_id`, []any{0}, func(scan func(...any) error) error {
		var id int64
		var n, maxLen, prec, scale int
		var name, tname, base string
		var udt, special, output bool
		if err := scan(&id, &n, &name, &tname, &udt, &special, &base, &maxLen, &prec, &scale, &output); err != nil {
			return err
		}
		x := out[id]
		if x == nil {
			return nil
		}
		typ := typeLabel(tname, udt, special, base, maxLen, prec, scale)
		if n == 0 {
			x.Returns = typ
			return nil
		}
		params++
		x.Params = append(x.Params, engine.NameParam{Name: name, Type: typ, Output: output})
		return nil
	})
	if err != nil || params == 0 {
		return out, err
	}
	// The catalog has no default values of T-SQL parameters
	// (has_default_value is for CLR only); the definition does.
	err = s.each(ctx, db, namesPrefix+`
SELECT object_id, definition FROM {db}.sys.all_sql_modules
WHERE object_id IN (`+ids+`) AND object_id <> @p1 AND definition IS NOT NULL`, []any{0}, func(scan func(...any) error) error {
		var id int64
		var def string
		if err := scan(&id, &def); err != nil {
			return err
		}
		if x := out[id]; x != nil && len(x.Params) > 0 {
			values := tsql.ParamDefaults(def)
			for i := range x.Params {
				if v, ok := values[strings.ToLower(x.Params[i].Name)]; ok {
					x.Params[i].Default = &v
				}
			}
		}
		return nil
	})
	return out, err
}

func (s *server) nameColumns(ctx context.Context, db, ids string, fn func(id int64, c engine.NameColumn)) error {
	major, err := s.majorVersion(ctx)
	if err != nil {
		return err
	}
	period := "CAST(0 AS int), CAST(0 AS bit)"
	if major >= 13 {
		period = "ISNULL(CAST(X.generated_always_type AS int), 0), ISNULL(X.is_hidden, 0)"
	}
	return s.each(ctx, db, namesPrefix+`
SELECT X.object_id, X.name, `+typeColumns+`, X.max_length, X.precision, X.scale, X.is_nullable, X.is_computed, X.is_identity,
  CAST(CASE WHEN EXISTS (SELECT 1 FROM {db}.sys.index_columns AS ic
      JOIN {db}.sys.indexes AS i ON i.object_id = ic.object_id AND i.index_id = ic.index_id
      WHERE i.is_primary_key = 1 AND ic.object_id = X.object_id AND ic.column_id = X.column_id) THEN 1 ELSE 0 END AS bit),
  CAST(CASE WHEN EXISTS (SELECT 1 FROM {db}.sys.foreign_key_columns AS f
      WHERE f.parent_object_id = X.object_id AND f.parent_column_id = X.column_id) THEN 1 ELSE 0 END AS bit),
  (SELECT CONVERT(nvarchar(2000), e.value) FROM {db}.sys.extended_properties AS e
    WHERE e.class = 1 AND e.major_id = X.object_id AND e.minor_id = X.column_id AND e.name = 'MS_Description'), `+period+`
FROM {db}.sys.all_columns AS X
`+typeJoin+`
WHERE X.object_id IN (`+ids+`) AND X.object_id <> @p1
ORDER BY X.object_id, X.column_id`, []any{0}, func(scan func(...any) error) error {
		var id int64
		var name, tname, base string
		var udt, special, nullable, computed, identity, pk, fk bool
		var maxLen, prec, scale, generated int
		var hidden bool
		var note sql.NullString
		if err := scan(&id, &name, &tname, &udt, &special, &base, &maxLen, &prec, &scale, &nullable, &computed, &identity, &pk, &fk, &note, &generated, &hidden); err != nil {
			return err
		}
		var parts []string
		for _, f := range []struct {
			on   bool
			text string
		}{{pk, "PK"}, {fk, "FK"}, {computed, "computed"}, {identity, "identity"}} {
			if f.on {
				parts = append(parts, f.text)
			}
		}
		parts = append(parts, typeLabel(tname, udt, special, base, maxLen, prec, scale))
		if nullable {
			parts = append(parts, "null")
		} else {
			parts = append(parts, "not null")
		}
		auto := ""
		switch {
		case computed:
			auto = "computed"
		case identity:
			auto = "identity"
		case base == "timestamp":
			auto = "rowversion"
		case generated > 0:
			auto = "period"
		}
		fn(id, engine.NameColumn{Name: name, Detail: strings.Join(parts, ", "), PK: pk, Note: note.String, Auto: auto, Hidden: hidden})
		return nil
	})
}
