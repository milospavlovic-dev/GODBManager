package mssql

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	"godbmanager/internal/engine"
)

// Object Explorer for SQL Server: the SSMS tree, labels as SSMS shows them.
// Catalog views only show what the login may see, so permissions need no
// handling here (ADR-0009). Queries in a database use three-part names
// ([db].sys.objects), so the metadata pool never changes database.

// quoteName quotes an identifier like QUOTENAME.
func quoteName(s string) string { return "[" + strings.ReplaceAll(s, "]", "]]") + "]" }

func folder(kind, label, db string, id int64) engine.Node {
	return engine.Node{Kind: kind, Label: label, DB: db, ID: id}
}

// Children implements engine.Explorer.
func (s *server) Children(ctx context.Context, ref engine.NodeRef) ([]engine.Node, error) {
	nodes, err := s.children(ctx, ref)
	return withActions(nodes), err
}

// currentID is the id the object of ref has now.
func (s *server) currentID(ctx context.Context, ref engine.NodeRef) (int64, error) {
	if ref.DB == "" || ref.ID == 0 || ref.Object == "" {
		return ref.ID, nil
	}
	var id sql.NullInt64
	err := s.meta.QueryRowContext(ctx, strings.ReplaceAll(
		`SELECT COALESCE((SELECT object_id FROM {db}.sys.all_objects WHERE object_id = @p1), OBJECT_ID(@p2))`, "{db}", quoteName(ref.DB)),
		ref.ID, quoteName(ref.DB)+"."+twoPart(ref.Schema, ref.Object)).Scan(&id)
	if err != nil {
		return 0, serverError(err)
	}
	if !id.Valid {
		return 0, errObjectGone
	}
	return id.Int64, nil
}

func (s *server) children(ctx context.Context, ref engine.NodeRef) ([]engine.Node, error) {
	id, err := s.currentID(ctx, ref)
	if err != nil {
		return nil, err
	}
	ref.ID = id
	db := ref.DB
	needDB := func() error {
		if db == "" {
			return fmt.Errorf("no database for %s", ref.Kind)
		}
		return nil
	}
	if nodes, ok, err := s.serverChildren(ctx, ref); ok {
		return nodes, err
	}
	switch ref.Kind {
	case "databases":
		dbs, err := s.databases(ctx, false)
		return append([]engine.Node{folder("sysdatabases", "System Databases", "", 0)}, dbs...), err
	case "sysdatabases":
		return s.databases(ctx, true)
	}
	if err := needDB(); err != nil {
		return nil, err
	}
	if nodes, ok, err := s.dbSecurityChildren(ctx, ref); ok {
		return nodes, err
	}
	switch ref.Kind {
	case "database":
		// Like SSMS, a database the login cannot enter fails on expand;
		// the error (916) comes from SQL Server itself.
		rows, err := s.query(ctx, db, `SELECT TOP (0) 1 FROM {db}.sys.objects`)
		if err != nil {
			return nil, err
		}
		if _, err := collectNodes(rows, func() (engine.Node, error) { return engine.Node{}, nil }); err != nil {
			return nil, err
		}
		return []engine.Node{
			folder("diagrams", "Database Diagrams", db, 0),
			folder("tables", "Tables", db, 0),
			folder("views", "Views", db, 0),
			folder("programmability", "Programmability", db, 0),
			folder("dbsecurity", "Security", db, 0),
		}, nil
	case "diagrams":
		return s.diagrams(ctx, db)
	case "tables":
		return s.objects(ctx, db, "table", false, folder("systables", "System Tables", db, 0), "U")
	case "systables":
		return s.objects(ctx, db, "table", true, engine.Node{}, "U")
	case "views":
		return s.objects(ctx, db, "view", false, folder("sysviews", "System Views", db, 0), "V")
	case "sysviews":
		return s.objects(ctx, db, "view", true, engine.Node{}, "V")
	case "programmability":
		return []engine.Node{
			folder("procedures", "Stored Procedures", db, 0),
			folder("functions", "Functions", db, 0),
		}, nil
	case "procedures":
		return s.objects(ctx, db, "procedure", false, folder("sysprocedures", "System Stored Procedures", db, 0), "P", "PC")
	case "sysprocedures":
		return s.objects(ctx, db, "procedure", true, engine.Node{}, "P", "PC", "X")
	case "functions":
		return []engine.Node{
			folder("tvfunctions", "Table-valued Functions", db, 0),
			folder("scalarfunctions", "Scalar-valued Functions", db, 0),
			folder("aggfunctions", "Aggregate Functions", db, 0),
		}, nil
	case "tvfunctions":
		return s.objects(ctx, db, "function", false, engine.Node{}, "TF", "IF", "FT")
	case "scalarfunctions":
		return s.objects(ctx, db, "function", false, engine.Node{}, "FN", "FS")
	case "aggfunctions":
		return s.objects(ctx, db, "function", false, engine.Node{}, "AF")
	case "table":
		return []engine.Node{
			folder("columns", "Columns", db, id),
			folder("keys", "Keys", db, id),
			folder("constraints", "Constraints", db, id),
			folder("triggers", "Triggers", db, id),
			folder("indexes", "Indexes", db, id),
			folder("statistics", "Statistics", db, id),
		}, nil
	case "view":
		return []engine.Node{
			folder("columns", "Columns", db, id),
			folder("triggers", "Triggers", db, id),
			folder("indexes", "Indexes", db, id),
			folder("statistics", "Statistics", db, id),
		}, nil
	case "procedure", "function":
		return []engine.Node{folder("parameters", "Parameters", db, id)}, nil
	case "columns":
		return s.columns(ctx, db, id)
	case "keys":
		return s.keys(ctx, db, id)
	case "constraints":
		return s.constraints(ctx, db, id)
	case "triggers":
		return s.triggers(ctx, db, id)
	case "indexes":
		return s.indexes(ctx, db, id)
	case "statistics":
		return s.statistics(ctx, db, id)
	case "parameters":
		return s.parameters(ctx, db, id)
	}
	return nil, fmt.Errorf("unknown node kind %q", ref.Kind)
}

// query runs a catalog query; {db} is replaced by the quoted database name.
func (s *server) query(ctx context.Context, db, text string, args ...any) (*sql.Rows, error) {
	if db != "" {
		text = strings.ReplaceAll(text, "{db}", quoteName(db))
	}
	rows, err := s.meta.QueryContext(ctx, text, args...)
	if err != nil {
		return nil, serverError(err)
	}
	return rows, nil
}

// serverError formats SQL Server errors as SSMS shows them.
func serverError(err error) error {
	if m, ok := sqlError(err); ok {
		return fmt.Errorf("%s (Microsoft SQL Server, Error: %d)", m.Text, m.Number)
	}
	return err
}

func collectNodes(rows *sql.Rows, scan func() (engine.Node, error)) ([]engine.Node, error) {
	defer rows.Close()
	out := []engine.Node{}
	for rows.Next() {
		n, err := scan()
		if err != nil {
			return nil, err
		}
		out = append(out, n)
	}
	if err := rows.Err(); err != nil {
		return nil, serverError(err)
	}
	return out, nil
}

func (s *server) databases(ctx context.Context, system bool) ([]engine.Node, error) {
	sys := 0
	if system {
		sys = 1
	}
	rows, err := s.query(ctx, "", `
SELECT name, state_desc, user_access_desc, is_read_only
FROM sys.databases
WHERE CASE WHEN database_id <= 4 THEN 1 ELSE 0 END = @p1
ORDER BY name`, sys)
	if err != nil {
		return nil, err
	}
	return collectNodes(rows, func() (engine.Node, error) {
		var name, state, access string
		var ro bool
		if err := rows.Scan(&name, &state, &access, &ro); err != nil {
			return engine.Node{}, err
		}
		return engine.Node{Kind: "database", Label: name + dbSuffix(state, access, ro), Name: name, DB: name, Leaf: state != "ONLINE"}, nil
	})
}

// dbSuffix is the state SSMS shows after a database name.
func dbSuffix(state, access string, readOnly bool) string {
	var parts []string
	switch state {
	case "ONLINE":
	case "RESTORING":
		parts = append(parts, "Restoring...")
	case "RECOVERING":
		parts = append(parts, "Recovering...")
	case "RECOVERY_PENDING":
		parts = append(parts, "Recovery Pending")
	default: // OFFLINE, SUSPECT, EMERGENCY, ...
		parts = append(parts, titleWord(state))
	}
	switch access {
	case "SINGLE_USER":
		parts = append(parts, "Single User")
	case "RESTRICTED_USER":
		parts = append(parts, "Restricted User")
	}
	if readOnly {
		parts = append(parts, "Read-Only")
	}
	if len(parts) == 0 {
		return ""
	}
	return " (" + strings.Join(parts, ", ") + ")"
}

func titleWord(s string) string {
	s = strings.ToLower(strings.ReplaceAll(s, "_", " "))
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// objects lists schema-scoped objects of the given types; first, when set,
// is a folder put before them (System Tables, ...).
func (s *server) objects(ctx context.Context, db, kind string, system bool, first engine.Node, types ...string) ([]engine.Node, error) {
	sys := 0
	if system {
		sys = 1
	}
	in := make([]string, len(types))
	for i, t := range types {
		in[i] = "'" + t + "'" // fixed type codes from the switch above, never user input
	}
	rows, err := s.query(ctx, db, `
SELECT o.object_id, sc.name, o.name
FROM {db}.sys.all_objects AS o
JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
WHERE o.type IN (`+strings.Join(in, ",")+`) AND o.is_ms_shipped = @p1
ORDER BY sc.name, o.name`, sys)
	if err != nil {
		return nil, err
	}
	nodes, err := collectNodes(rows, func() (engine.Node, error) {
		var n engine.Node
		if err := rows.Scan(&n.ID, &n.Schema, &n.Name); err != nil {
			return n, err
		}
		n.Kind, n.DB, n.Label = kind, db, n.Schema+"."+n.Name
		return n, nil
	})
	if err != nil || first.Kind == "" {
		return nodes, err
	}
	return append([]engine.Node{first}, nodes...), nil
}

// typeLabel formats a column or parameter type as SSMS does: int,
// nvarchar(50), decimal(19,4), varchar(max), and alias types as
// Name(nvarchar(50)).
func typeLabel(name string, userDefined, special bool, base string, maxLen, prec, scale int) string {
	if special { // table types, CLR types (geography, hierarchyid, ...)
		return name
	}
	b := base
	switch base {
	case "varchar", "char", "varbinary", "binary":
		b += "(" + lenText(maxLen, 1) + ")"
	case "nvarchar", "nchar":
		b += "(" + lenText(maxLen, 2) + ")"
	case "decimal", "numeric":
		b += "(" + strconv.Itoa(prec) + "," + strconv.Itoa(scale) + ")"
	case "datetime2", "time", "datetimeoffset":
		b += "(" + strconv.Itoa(scale) + ")"
	}
	if userDefined {
		return name + "(" + b + ")"
	}
	return b
}

func lenText(maxLen, unit int) string {
	if maxLen == -1 {
		return "max"
	}
	return strconv.Itoa(maxLen / unit)
}

const typeColumns = `t.name, t.is_user_defined, CAST(CASE WHEN t.is_table_type = 1 OR t.is_assembly_type = 1 THEN 1 ELSE 0 END AS bit),
  ISNULL(bt.name, t.name)`

const typeJoin = `JOIN {db}.sys.types AS t ON t.user_type_id = X.user_type_id
LEFT JOIN {db}.sys.types AS bt ON t.is_user_defined = 1 AND t.is_table_type = 0 AND t.is_assembly_type = 0
  AND bt.user_type_id = t.system_type_id`

func (s *server) columns(ctx context.Context, db string, id int64) ([]engine.Node, error) {
	rows, err := s.query(ctx, db, `
SELECT X.name, `+typeColumns+`, X.max_length, X.precision, X.scale, X.is_nullable, X.is_computed,
  CAST(CASE WHEN EXISTS (SELECT 1 FROM {db}.sys.index_columns AS ic
      JOIN {db}.sys.indexes AS i ON i.object_id = ic.object_id AND i.index_id = ic.index_id
      WHERE i.is_primary_key = 1 AND ic.object_id = X.object_id AND ic.column_id = X.column_id) THEN 1 ELSE 0 END AS bit),
  CAST(CASE WHEN EXISTS (SELECT 1 FROM {db}.sys.foreign_key_columns AS f
      WHERE f.parent_object_id = X.object_id AND f.parent_column_id = X.column_id) THEN 1 ELSE 0 END AS bit)
FROM {db}.sys.all_columns AS X
`+typeJoin+`
WHERE X.object_id = @p1
ORDER BY X.column_id`, id)
	if err != nil {
		return nil, err
	}
	return collectNodes(rows, func() (engine.Node, error) {
		var name, tname, base string
		var udt, special, nullable, computed, pk, fk bool
		var maxLen, prec, scale int
		if err := rows.Scan(&name, &tname, &udt, &special, &base, &maxLen, &prec, &scale, &nullable, &computed, &pk, &fk); err != nil {
			return engine.Node{}, err
		}
		var parts []string
		if pk {
			parts = append(parts, "PK")
		}
		if fk {
			parts = append(parts, "FK")
		}
		if computed {
			parts = append(parts, "Computed")
		}
		parts = append(parts, typeLabel(tname, udt, special, base, maxLen, prec, scale))
		if nullable {
			parts = append(parts, "null")
		} else {
			parts = append(parts, "not null")
		}
		kind := "column"
		if pk {
			kind = "column-pk"
		} else if fk {
			kind = "column-fk"
		}
		return engine.Node{Kind: kind, Name: name, Label: name + " (" + strings.Join(parts, ", ") + ")", DB: db, ID: id, Leaf: true}, nil
	})
}

func (s *server) keys(ctx context.Context, db string, id int64) ([]engine.Node, error) {
	rows, err := s.query(ctx, db, `
SELECT name, type, CAST(0 AS bit), CASE type WHEN 'PK' THEN 0 ELSE 1 END AS ord
FROM {db}.sys.key_constraints WHERE parent_object_id = @p1
UNION ALL
SELECT name, 'F', is_disabled, 2 FROM {db}.sys.foreign_keys WHERE parent_object_id = @p1
ORDER BY ord, name`, id) // PK, UQ, then FK, like SSMS
	if err != nil {
		return nil, err
	}
	return collectNodes(rows, func() (engine.Node, error) {
		var name, typ string
		var disabled bool
		var ord int
		if err := rows.Scan(&name, &typ, &disabled, &ord); err != nil {
			return engine.Node{}, err
		}
		kind := map[string]string{"PK": "key-pk", "UQ": "key-uq", "F": "key-fk"}[strings.TrimSpace(typ)]
		return engine.Node{Kind: kind, Name: name, Label: name, DB: db, ID: id, Leaf: true, Disabled: disabled}, nil
	})
}

func (s *server) constraints(ctx context.Context, db string, id int64) ([]engine.Node, error) {
	rows, err := s.query(ctx, db, `
SELECT name, 'constraint-check', is_disabled FROM {db}.sys.check_constraints WHERE parent_object_id = @p1
UNION ALL
SELECT name, 'constraint-default', 0 FROM {db}.sys.default_constraints WHERE parent_object_id = @p1
ORDER BY 1`, id)
	if err != nil {
		return nil, err
	}
	return collectNodes(rows, func() (engine.Node, error) {
		n := engine.Node{DB: db, ID: id, Leaf: true}
		if err := rows.Scan(&n.Name, &n.Kind, &n.Disabled); err != nil {
			return n, err
		}
		n.Label = n.Name
		return n, nil
	})
}

func (s *server) triggers(ctx context.Context, db string, id int64) ([]engine.Node, error) {
	rows, err := s.query(ctx, db, `SELECT name, is_disabled FROM {db}.sys.triggers WHERE parent_id = @p1 ORDER BY name`, id)
	if err != nil {
		return nil, err
	}
	return collectNodes(rows, func() (engine.Node, error) {
		n := engine.Node{Kind: "trigger", DB: db, ID: id, Leaf: true}
		if err := rows.Scan(&n.Name, &n.Disabled); err != nil {
			return n, err
		}
		n.Label = n.Name
		return n, nil
	})
}

func (s *server) indexes(ctx context.Context, db string, id int64) ([]engine.Node, error) {
	rows, err := s.query(ctx, db, `
SELECT i.name, i.type, i.is_unique, i.is_primary_key, i.is_disabled,
  CAST(CASE WHEN x.using_xml_index_id IS NULL AND i.type = 3 THEN 1 ELSE 0 END AS bit)
FROM {db}.sys.indexes AS i
LEFT JOIN {db}.sys.xml_indexes AS x ON x.object_id = i.object_id AND x.index_id = i.index_id
WHERE i.object_id = @p1 AND i.index_id > 0 AND i.is_hypothetical = 0
ORDER BY i.name`, id)
	if err != nil {
		return nil, err
	}
	return collectNodes(rows, func() (engine.Node, error) {
		var name string
		var typ int
		var unique, pk, disabled, primaryXML bool
		if err := rows.Scan(&name, &typ, &unique, &pk, &disabled, &primaryXML); err != nil {
			return engine.Node{}, err
		}
		return engine.Node{Kind: "index", Name: name, Label: name + " (" + indexLabel(typ, unique, pk, primaryXML) + ")", DB: db, ID: id, Leaf: true, Disabled: disabled}, nil
	})
}

// indexLabel is the SSMS description of an index type.
func indexLabel(typ int, unique, pk, primaryXML bool) string {
	u := "Non-Unique, "
	if unique {
		u = "Unique, "
	}
	switch typ {
	case 1:
		if pk {
			return "Clustered"
		}
		return u + "Clustered"
	case 2:
		if pk {
			return "Non-Clustered"
		}
		return u + "Non-Clustered"
	case 3:
		if primaryXML {
			return "Primary XML"
		}
		return "XML"
	case 4:
		return "Spatial"
	case 5:
		return "Clustered Columnstore"
	case 6:
		return "Non-Clustered Columnstore"
	case 7:
		return u + "Non-Clustered Hash"
	}
	return "Index"
}

func (s *server) statistics(ctx context.Context, db string, id int64) ([]engine.Node, error) {
	rows, err := s.query(ctx, db, `SELECT name FROM {db}.sys.stats WHERE object_id = @p1 ORDER BY name`, id)
	if err != nil {
		return nil, err
	}
	return collectNodes(rows, func() (engine.Node, error) {
		n := engine.Node{Kind: "statistic", DB: db, ID: id, Leaf: true}
		if err := rows.Scan(&n.Name); err != nil {
			return n, err
		}
		n.Label = n.Name
		return n, nil
	})
}

func (s *server) parameters(ctx context.Context, db string, id int64) ([]engine.Node, error) {
	rows, err := s.query(ctx, db, `
SELECT X.parameter_id, X.name, `+typeColumns+`, X.max_length, X.precision, X.scale, X.is_output, X.has_default_value
FROM {db}.sys.all_parameters AS X
`+typeJoin+`
WHERE X.object_id = @p1
ORDER BY X.parameter_id`, id)
	if err != nil {
		return nil, err
	}
	return collectNodes(rows, func() (engine.Node, error) {
		var pid, maxLen, prec, scale int
		var name, tname, base string
		var udt, special, output, hasDefault bool
		if err := rows.Scan(&pid, &name, &tname, &udt, &special, &base, &maxLen, &prec, &scale, &output, &hasDefault); err != nil {
			return engine.Node{}, err
		}
		typ := typeLabel(tname, udt, special, base, maxLen, prec, scale)
		n := engine.Node{Kind: "parameter", Name: name, DB: db, ID: id, Leaf: true}
		if pid == 0 { // the return value of a scalar function
			n.Kind, n.Label = "returns", "Returns "+typ
			return n, nil
		}
		dir, def := "Input", "No default"
		if output {
			dir = "Input/Output"
		}
		if hasDefault {
			def = "Default"
		}
		n.Label = name + " (" + typ + ", " + dir + ", " + def + ")"
		return n, nil
	})
}
