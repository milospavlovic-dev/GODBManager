package mssql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"godbmanager/internal/engine"
)

// Database diagrams (ADR-0015): the tables and foreign keys come from the
// catalog views; saved diagrams live in dbo.godbm_diagrams in the database
// itself, so they travel with its backups.

const diagramTable = "godbm_diagrams"

// storeName is the three-part name of the store for OBJECT_ID.
func storeName(db string) string { return quoteName(db) + ".[dbo]." + quoteName(diagramTable) }

func (s *server) hasDiagramStore(ctx context.Context, db string) (bool, error) {
	var id sql.NullInt64
	if err := s.meta.QueryRowContext(ctx, `SELECT OBJECT_ID(@p1, N'U')`, storeName(db)).Scan(&id); err != nil {
		return false, serverError(err)
	}
	return id.Valid, nil
}

// diagrams lists the saved diagrams for Object Explorer; without a store
// the folder is empty.
func (s *server) diagrams(ctx context.Context, db string) ([]engine.Node, error) {
	ok, err := s.hasDiagramStore(ctx, db)
	if err != nil || !ok {
		return []engine.Node{}, err
	}
	rows, err := s.query(ctx, db, `SELECT diagram_id, name FROM {db}.dbo.`+diagramTable+` ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return collectNodes(rows, func() (engine.Node, error) {
		n := engine.Node{Kind: "diagram", DB: db, Leaf: true}
		if err := rows.Scan(&n.ID, &n.Name); err != nil {
			return n, err
		}
		n.Label = n.Name
		return n, nil
	})
}

// DiagramTables implements engine.Diagrammer.
func (s *server) DiagramTables(ctx context.Context, db string) ([]engine.TableName, error) {
	rows, err := s.query(ctx, db, `
SELECT sc.name, t.name FROM {db}.sys.tables AS t
JOIN {db}.sys.schemas AS sc ON sc.schema_id = t.schema_id
WHERE t.is_ms_shipped = 0 AND t.name <> N'`+diagramTable+`'
ORDER BY sc.name, t.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []engine.TableName{}
	for rows.Next() {
		var n engine.TableName
		if err := rows.Scan(&n.Schema, &n.Name); err != nil {
			return nil, serverError(err)
		}
		out = append(out, n)
	}
	return out, serverError(rows.Err())
}

// resolve finds the object ids of tables by name; names not found are
// returned as missing.
func (s *server) resolve(ctx context.Context, db string, names []engine.TableName) (map[int64]engine.TableName, []engine.TableName, error) {
	ids := map[int64]engine.TableName{}
	found := map[engine.TableName]bool{}
	const chunk = 500 // two parameters a table, under the 2100 limit
	for start := 0; start < len(names); start += chunk {
		part := names[start:min(start+chunk, len(names))]
		var where []string
		var args []any
		for i, n := range part {
			where = append(where, fmt.Sprintf("(sc.name = @p%d AND t.name = @p%d)", 2*i+1, 2*i+2))
			args = append(args, n.Schema, n.Name)
		}
		rows, err := s.query(ctx, db, `
SELECT t.object_id, sc.name, t.name FROM {db}.sys.tables AS t
JOIN {db}.sys.schemas AS sc ON sc.schema_id = t.schema_id
WHERE `+strings.Join(where, " OR "), args...)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var id int64
			var n engine.TableName
			if err := rows.Scan(&id, &n.Schema, &n.Name); err != nil {
				rows.Close()
				return nil, nil, serverError(err)
			}
			ids[id], found[n] = n, true
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, nil, serverError(err)
		}
	}
	var missing []engine.TableName
	for _, n := range names {
		if !found[n] {
			missing = append(missing, n)
		}
	}
	return ids, missing, nil
}

// idList is a list of object ids for IN (...); ids are numbers from the
// catalog, never user text.
func idList(ids map[int64]engine.TableName) string {
	parts := make([]string, 0, len(ids))
	for id := range ids {
		parts = append(parts, strconv.FormatInt(id, 10))
	}
	return strings.Join(parts, ",")
}

// RelatedTables implements engine.Diagrammer.
func (s *server) RelatedTables(ctx context.Context, db string, t engine.TableName) ([]engine.TableName, error) {
	ids, _, err := s.resolve(ctx, db, []engine.TableName{t})
	if err != nil || len(ids) == 0 {
		return []engine.TableName{}, err
	}
	var id int64
	for k := range ids {
		id = k
	}
	rows, err := s.query(ctx, db, `
SELECT DISTINCT sc.name, t.name
FROM {db}.sys.foreign_keys AS f
JOIN {db}.sys.tables AS t ON t.object_id = CASE WHEN f.parent_object_id = @p1 THEN f.referenced_object_id ELSE f.parent_object_id END
JOIN {db}.sys.schemas AS sc ON sc.schema_id = t.schema_id
WHERE f.parent_object_id = @p1 OR f.referenced_object_id = @p1`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []engine.TableName{}
	for rows.Next() {
		var n engine.TableName
		if err := rows.Scan(&n.Schema, &n.Name); err != nil {
			return nil, serverError(err)
		}
		out = append(out, n)
	}
	return out, serverError(rows.Err())
}

// DiagramModel implements engine.Diagrammer.
func (s *server) DiagramModel(ctx context.Context, db string, names []engine.TableName) (engine.DiagramModel, error) {
	m := engine.DiagramModel{Tables: []engine.DiagramTable{}, Relations: []engine.DiagramRelation{}}
	ids, missing, err := s.resolve(ctx, db, names)
	m.Missing = missing
	if err != nil || len(ids) == 0 {
		return m, err
	}
	in := idList(ids)
	rows, err := s.query(ctx, db, `
SELECT X.object_id, X.name, `+typeColumns+`, X.max_length, X.precision, X.scale, X.is_nullable, X.is_identity,
  CAST(CASE WHEN EXISTS (SELECT 1 FROM {db}.sys.index_columns AS ic
      JOIN {db}.sys.indexes AS i ON i.object_id = ic.object_id AND i.index_id = ic.index_id
      WHERE i.is_primary_key = 1 AND ic.object_id = X.object_id AND ic.column_id = X.column_id) THEN 1 ELSE 0 END AS bit),
  CAST(CASE WHEN EXISTS (SELECT 1 FROM {db}.sys.foreign_key_columns AS f
      WHERE f.parent_object_id = X.object_id AND f.parent_column_id = X.column_id) THEN 1 ELSE 0 END AS bit)
FROM {db}.sys.columns AS X
`+typeJoin+`
WHERE X.object_id IN (`+in+`)
ORDER BY X.object_id, X.column_id`)
	if err != nil {
		return m, err
	}
	tables := map[int64]*engine.DiagramTable{}
	var order []int64
	for rows.Next() {
		var id int64
		var c engine.DiagramColumn
		var tname, base string
		var udt, special bool
		var maxLen, prec, scale int
		if err := rows.Scan(&id, &c.Name, &tname, &udt, &special, &base, &maxLen, &prec, &scale, &c.Nullable, &c.Identity, &c.PK, &c.FK); err != nil {
			rows.Close()
			return m, serverError(err)
		}
		c.Type = typeLabel(tname, udt, special, base, maxLen, prec, scale)
		t := tables[id]
		if t == nil {
			t = &engine.DiagramTable{TableName: ids[id]}
			tables[id] = t
			order = append(order, id)
		}
		t.Columns = append(t.Columns, c)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return m, serverError(err)
	}
	// Keep the order the caller gave.
	for _, n := range names {
		for _, id := range order {
			if ids[id] == n {
				m.Tables = append(m.Tables, *tables[id])
			}
		}
	}

	rows, err = s.query(ctx, db, `
SELECT f.object_id, f.name, f.parent_object_id, f.referenced_object_id, f.is_disabled, pc.name, rc.name
FROM {db}.sys.foreign_keys AS f
JOIN {db}.sys.foreign_key_columns AS fc ON fc.constraint_object_id = f.object_id
JOIN {db}.sys.columns AS pc ON pc.object_id = fc.parent_object_id AND pc.column_id = fc.parent_column_id
JOIN {db}.sys.columns AS rc ON rc.object_id = fc.referenced_object_id AND rc.column_id = fc.referenced_column_id
WHERE f.parent_object_id IN (`+in+`) AND f.referenced_object_id IN (`+in+`)
ORDER BY f.name, fc.constraint_column_id`)
	if err != nil {
		return m, err
	}
	defer rows.Close()
	rels := map[int64]int{}
	for rows.Next() {
		var fid, from, to int64
		var name, pc, rc string
		var disabled bool
		if err := rows.Scan(&fid, &name, &from, &to, &disabled, &pc, &rc); err != nil {
			return m, serverError(err)
		}
		i, ok := rels[fid]
		if !ok {
			i = len(m.Relations)
			rels[fid] = i
			m.Relations = append(m.Relations, engine.DiagramRelation{Name: name, From: ids[from], To: ids[to], Disabled: disabled})
		}
		m.Relations[i].FromColumns = append(m.Relations[i].FromColumns, pc)
		m.Relations[i].ToColumns = append(m.Relations[i].ToColumns, rc)
	}
	return m, serverError(rows.Err())
}

// LoadDiagram implements engine.Diagrammer.
func (s *server) LoadDiagram(ctx context.Context, db string, id int64) (engine.Diagram, error) {
	d := engine.Diagram{ID: id}
	rows, err := s.query(ctx, db, `SELECT name, definition FROM {db}.dbo.`+diagramTable+` WHERE diagram_id = @p1`, id)
	if err != nil {
		return d, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return d, serverError(err)
		}
		return d, errors.New("the diagram no longer exists")
	}
	if err := rows.Scan(&d.Name, &d.Definition); err != nil {
		return d, serverError(err)
	}
	return d, nil
}

// SaveDiagram implements engine.Diagrammer.
func (s *server) SaveDiagram(ctx context.Context, db string, d engine.Diagram) (int64, error) {
	if strings.TrimSpace(d.Name) == "" {
		return 0, errors.New("the diagram needs a name")
	}
	ok, err := s.hasDiagramStore(ctx, db)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, engine.ErrNoDiagramStore
	}
	table := quoteName(db) + ".dbo." + diagramTable
	if d.ID == 0 {
		var id int64
		err := s.meta.QueryRowContext(ctx, `INSERT INTO `+table+` (name, definition) OUTPUT inserted.diagram_id VALUES (@p1, @p2)`, d.Name, d.Definition).Scan(&id)
		return id, serverError(err)
	}
	res, err := s.meta.ExecContext(ctx, `UPDATE `+table+` SET name = @p1, definition = @p2, modified_by = ORIGINAL_LOGIN(), modified_at = SYSDATETIME()
WHERE diagram_id = @p3`, d.Name, d.Definition, d.ID)
	if err != nil {
		return 0, serverError(err)
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return 0, errors.New("the diagram no longer exists")
	}
	return d.ID, nil
}

// DeleteDiagram implements engine.Diagrammer.
func (s *server) DeleteDiagram(ctx context.Context, db string, id int64) error {
	_, err := s.meta.ExecContext(ctx, `DELETE FROM `+quoteName(db)+`.dbo.`+diagramTable+` WHERE diagram_id = @p1`, id)
	return serverError(err)
}

// DiagramStoreScript implements engine.Diagrammer: exactly what
// CreateDiagramStore runs, shown before it runs (ADR-0007).
func (s *server) DiagramStoreScript(db string) string {
	q := quoteName(db)
	return `SET XACT_ABORT ON;
BEGIN TRANSACTION;
CREATE TABLE ` + q + `.[dbo].[godbm_diagrams] (
    [diagram_id]  int IDENTITY(1,1) NOT NULL CONSTRAINT [PK_godbm_diagrams] PRIMARY KEY CLUSTERED,
    [name]        nvarchar(128) NOT NULL CONSTRAINT [UQ_godbm_diagrams_name] UNIQUE,
    [definition]  nvarchar(max) NOT NULL,
    [created_by]  sysname NOT NULL CONSTRAINT [DF_godbm_diagrams_created_by] DEFAULT (ORIGINAL_LOGIN()),
    [created_at]  datetime2(0) NOT NULL CONSTRAINT [DF_godbm_diagrams_created_at] DEFAULT (SYSDATETIME()),
    [modified_by] sysname NOT NULL CONSTRAINT [DF_godbm_diagrams_modified_by] DEFAULT (ORIGINAL_LOGIN()),
    [modified_at] datetime2(0) NOT NULL CONSTRAINT [DF_godbm_diagrams_modified_at] DEFAULT (SYSDATETIME())
);
EXEC ` + q + `.sys.sp_addextendedproperty
    @name = N'microsoft_database_tools_support', @value = 1,
    @level0type = N'SCHEMA', @level0name = N'dbo',
    @level1type = N'TABLE', @level1name = N'godbm_diagrams';
COMMIT TRANSACTION;`
}

// CreateDiagramStore implements engine.Diagrammer.
func (s *server) CreateDiagramStore(ctx context.Context, db string) error {
	_, err := s.meta.ExecContext(ctx, s.DiagramStoreScript(db))
	return serverError(err)
}
