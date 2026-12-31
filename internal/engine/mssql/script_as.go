package mssql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"godbmanager/internal/engine"
	"godbmanager/internal/lang/tsql"
)

// The Script As menu (ADR-0005): what each kind of object offers, and the
// scripts other than CREATE. Layout and <name, type,> placeholders are the
// ones SSMS writes; a placeholder left in place is a syntax error, so an
// unfinished UPDATE or DELETE cannot run.

var errObjectGone = errors.New("the object no longer exists, or you do not have permission to see it")

// scriptKinds are the menu items for an object node. System objects can be
// read, not changed.
func scriptKinds(kind string, system bool) []string {
	var k []string
	if system {
		if kind != "table" {
			k = append(k, engine.ScriptCreate)
		}
	} else {
		k = append(k, engine.ScriptCreate)
		if kind != "table" {
			k = append(k, engine.ScriptAlter)
		}
		k = append(k, engine.ScriptDrop, engine.ScriptDropCreate)
	}
	switch kind {
	case "table", "view":
		k = append(k, engine.ScriptSelect)
		if !system {
			k = append(k, engine.ScriptInsert, engine.ScriptUpdate, engine.ScriptDelete)
		}
	case "procedure":
		k = append(k, engine.ScriptExecute)
	case "function":
		k = append(k, engine.ScriptSelect)
	}
	return k
}

// scriptObject is the object a script is about.
type scriptObject struct {
	id                int64
	schema, name, typ string // typ is sys.objects.type
}

func (o scriptObject) target() string { return twoPart(o.schema, o.name) }

// class names the object: in the SSMS header comment, and in DDL.
func (o scriptObject) class() (header, ddl string) {
	switch o.typ {
	case "U":
		return "Table", "TABLE"
	case "V":
		return "View", "VIEW"
	case "P", "PC", "X":
		return "StoredProcedure", "PROCEDURE"
	case "FN", "IF", "TF", "FS", "FT":
		return "UserDefinedFunction", "FUNCTION"
	case "AF":
		return "UserDefinedAggregate", "AGGREGATE"
	case "TR":
		return "Trigger", "TRIGGER"
	}
	return "", ""
}

func (s *server) scriptObject(ctx context.Context, db string, id int64) (scriptObject, error) {
	o := scriptObject{id: id}
	err := s.meta.QueryRowContext(ctx, strings.ReplaceAll(`
SELECT sc.name, o.name, RTRIM(o.type)
FROM {db}.sys.all_objects AS o JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
WHERE o.object_id = @p1`, "{db}", quoteName(db)), id).Scan(&o.schema, &o.name, &o.typ)
	if errors.Is(err, sql.ErrNoRows) {
		return o, errObjectGone
	}
	if err != nil {
		return o, serverError(err)
	}
	if h, _ := o.class(); h == "" {
		return o, fmt.Errorf("scripting objects of type %s is not supported yet", o.typ)
	}
	return o, nil
}

// scriptAs writes one kind of script, starting with USE.
func (s *server) scriptAs(ctx context.Context, db string, id int64, kind string) (string, error) {
	o, err := s.scriptObject(ctx, db, id)
	if err != nil {
		return "", err
	}
	w := &scriptWriter{db: db, date: scriptNow().Format("1/2/2006 3:04:05 PM")}
	w.line("USE " + quoteName(db))
	w.goSep()
	switch kind {
	case engine.ScriptCreate:
		err = s.scriptCreate(ctx, w, db, o)
	case engine.ScriptAlter:
		if o.typ == "U" {
			return "", errors.New("a table has no ALTER script")
		}
		err = s.scriptAlter(ctx, w, db, o)
	case engine.ScriptDrop:
		err = s.scriptDrop(ctx, w, db, o)
	case engine.ScriptDropCreate:
		if err = s.scriptDrop(ctx, w, db, o); err == nil {
			err = s.scriptCreate(ctx, w, db, o)
		}
	case engine.ScriptSelect, engine.ScriptInsert, engine.ScriptUpdate, engine.ScriptDelete:
		if o.typ == "U" || o.typ == "V" {
			err = s.scriptDML(ctx, w, db, o, kind)
		} else if _, ddl := o.class(); kind == engine.ScriptSelect && (ddl == "FUNCTION" || ddl == "AGGREGATE") {
			err = s.scriptSelectFunction(ctx, w, db, o)
		} else {
			err = fmt.Errorf("this object has no %s script", strings.ToUpper(kind))
		}
	case engine.ScriptExecute:
		if _, ddl := o.class(); ddl != "PROCEDURE" {
			return "", errors.New("only stored procedures have an EXECUTE script")
		}
		err = s.scriptExecute(ctx, w, db, o)
	default:
		err = fmt.Errorf("unknown script kind %q", kind)
	}
	if err != nil {
		return "", err
	}
	return w.String(), nil
}

// ---- CREATE, ALTER, DROP ----

func (s *server) scriptCreate(ctx context.Context, w *scriptWriter, db string, o scriptObject) error {
	if o.typ == "U" {
		return s.scriptTable(ctx, w, db, o.id, o.schema, o.name)
	}
	header, ddl := o.class()
	if err := s.scriptModule(ctx, w, db, o.id, header, o.schema, o.name, false); err != nil {
		return err
	}
	if o.typ == "V" {
		if err := s.scriptIndexes(ctx, w, db, o.id, o.target()); err != nil {
			return err
		}
		if err := s.scriptTriggers(ctx, w, db, o.id, o.target(), true); err != nil { // INSTEAD OF triggers
			return err
		}
	}
	if o.typ == "TR" {
		return nil // its properties are scripted with the table
	}
	return s.scriptExtendedProperties(ctx, w, db, o.id, o.schema, ddl, o.name)
}

func (s *server) scriptAlter(ctx context.Context, w *scriptWriter, db string, o scriptObject) error {
	header, _ := o.class()
	if err := s.scriptModule(ctx, w, db, o.id, header, o.schema, o.name, true); err != nil {
		return err
	}
	if o.typ != "V" {
		return nil
	}
	ix := &scriptWriter{db: db, date: w.date}
	if err := s.scriptIndexes(ctx, ix, db, o.id, o.target()); err != nil {
		return err
	}
	if ix.Len() > 0 {
		w.line("-- ALTER VIEW drops the indexes of the view. They are created again here.")
		w.WriteString(ix.String())
	}
	return nil
}

func (s *server) scriptDrop(ctx context.Context, w *scriptWriter, db string, o scriptObject) error {
	header, ddl := o.class()
	if o.typ == "U" {
		if err := s.beforeDropTable(ctx, w, db, o); err != nil {
			return err
		}
	}
	w.header(header, o.target())
	w.line("DROP " + ddl + " " + o.target())
	w.goSep()
	return nil
}

// beforeDropTable writes what DROP TABLE needs first: a temporal table must
// stop versioning, and foreign keys of other tables block the drop.
func (s *server) beforeDropTable(ctx context.Context, w *scriptWriter, db string, o scriptObject) error {
	var history sql.NullString
	err := s.meta.QueryRowContext(ctx, strings.ReplaceAll(`
SELECT QUOTENAME(hs.name) + N'.' + QUOTENAME(h.name)
FROM {db}.sys.tables AS t
LEFT JOIN {db}.sys.tables AS h ON h.object_id = t.history_table_id
LEFT JOIN {db}.sys.schemas AS hs ON hs.schema_id = h.schema_id
WHERE t.object_id = @p1`, "{db}", quoteName(db)), o.id).Scan(&history)
	if err != nil {
		return serverError(err)
	}
	if history.Valid {
		w.line("-- The history table " + commentText(history.String) + " is kept.")
		w.line("ALTER TABLE " + o.target() + " SET (SYSTEM_VERSIONING = OFF)")
		w.goSep()
	}
	rows, err := s.query(ctx, db, `
SELECT sc.name, t.name, fk.name
FROM {db}.sys.foreign_keys AS fk
JOIN {db}.sys.tables AS t ON t.object_id = fk.parent_object_id
JOIN {db}.sys.schemas AS sc ON sc.schema_id = t.schema_id
WHERE fk.referenced_object_id = @p1 AND fk.parent_object_id <> @p1
ORDER BY sc.name, t.name, fk.name`, o.id)
	if err != nil {
		return err
	}
	defer rows.Close()
	first := true
	for rows.Next() {
		var schema, table, fk string
		if err := rows.Scan(&schema, &table, &fk); err != nil {
			return serverError(err)
		}
		if first {
			w.line("-- DROP TABLE fails while these foreign keys reference the table:")
			first = false
		}
		w.line("--   ALTER TABLE " + commentText(twoPart(schema, table)) + " DROP CONSTRAINT " + commentText(quoteName(fk)))
	}
	return serverErrorOrNil(rows.Err())
}

// commentText keeps a name on its comment line.
func commentText(s string) string {
	return strings.Map(func(r rune) rune {
		if r == '\n' || r == '\r' {
			return ' '
		}
		return r
	}, s)
}

// moduleHeader fixes the start of a module's text. sys.sql_modules keeps
// the name the module was created with, so after sp_rename the text would
// create or alter another object. With alter, CREATE [OR ALTER] is ALTER.
func moduleHeader(def, schema, name string, alter bool) (string, error) {
	var sig []tsql.Token
	for _, t := range tsql.Lex(def) {
		switch t.Kind {
		case tsql.Whitespace, tsql.Newline, tsql.LineComment, tsql.BlockComment:
			continue
		}
		if sig = append(sig, t); len(sig) == 12 {
			break
		}
	}
	word := func(i int, words ...string) bool {
		if i >= len(sig) || sig[i].Kind != tsql.Word {
			return false
		}
		for _, x := range words {
			if strings.EqualFold(sig[i].Text(def), x) {
				return true
			}
		}
		return false
	}
	bad := errors.New("the start of the object's definition was not understood")
	if !word(0, "CREATE") {
		return "", bad
	}
	i := 1
	if word(1, "OR") && word(2, "ALTER") {
		i = 3
	}
	if !word(i, "PROCEDURE", "PROC", "VIEW", "FUNCTION", "TRIGGER") {
		return "", bad
	}
	verb := def[sig[0].Start:sig[i-1].End]
	if alter {
		verb = "ALTER"
	}
	var parts []string
	first := i + 1
	last := first
	for j := first; j < len(sig); j += 2 {
		if sig[j].Kind != tsql.Word && sig[j].Kind != tsql.QuotedIdent {
			return "", bad
		}
		parts = append(parts, unquoteName(sig[j].Text(def)))
		last = j
		if j+1 >= len(sig) || sig[j+1].Text(def) != "." {
			break
		}
		if j+2 >= len(sig) {
			return "", bad
		}
	}
	if len(parts) == 0 {
		return "", bad
	}
	target := def[sig[first].Start:sig[last].End]
	if n := len(parts); schema == "" {
		if parts[n-1] != name {
			target = quoteName(name)
		}
	} else if n != 2 || parts[1] != name || parts[0] != schema {
		target = twoPart(schema, name)
	}
	return def[:sig[0].Start] + verb + def[sig[i-1].End:sig[first].Start] + target + def[sig[last].End:], nil
}

func unquoteName(s string) string {
	if len(s) >= 2 {
		switch {
		case s[0] == '[' && s[len(s)-1] == ']':
			return strings.ReplaceAll(s[1:len(s)-1], "]]", "]")
		case s[0] == '"' && s[len(s)-1] == '"':
			return strings.ReplaceAll(s[1:len(s)-1], `""`, `"`)
		}
	}
	return s
}

// ---- SELECT, INSERT, UPDATE, DELETE, EXECUTE ----

// plainType is a type as SSMS writes it in placeholders and DECLARE:
// nvarchar(50), decimal(18, 2), [dbo].[Name].
func plainType(c scriptColumn) string {
	t := sqlType(c)
	if c.userDefined || (c.special && c.tschema != "sys") {
		return t
	}
	return strings.Replace(t, quoteName(c.tname), c.tname, 1)
}

func placeholder(name, typ string) string { return "<" + name + ", " + typ + ",>" }

func (s *server) scriptDML(ctx context.Context, w *scriptWriter, db string, o scriptObject, kind string) error {
	cols, err := s.tableColumns(ctx, db, o.id)
	if err != nil {
		return err
	}
	var all, names, values, sets []string
	for _, c := range cols {
		q := quoteName(c.name)
		all = append(all, q)
		if c.identity || c.computed || c.generated != 0 || c.tname == "timestamp" {
			continue // the server fills these
		}
		p := placeholder(c.name, plainType(c))
		names = append(names, q)
		values = append(values, p)
		sets = append(sets, q+" = "+p)
	}
	target := o.target()
	switch kind {
	case engine.ScriptSelect:
		if len(all) == 0 {
			all = []string{"*"}
		}
		w.line("SELECT " + strings.Join(all, "\n      ,") + "\n  FROM " + target + "\n")
	case engine.ScriptInsert:
		if len(names) == 0 {
			w.line("INSERT INTO " + target + " DEFAULT VALUES")
			break
		}
		w.line("INSERT INTO " + target + "\n           (" + strings.Join(names, "\n           ,") + ")\n     VALUES\n           (" +
			strings.Join(values, "\n           ,") + ")")
	case engine.ScriptUpdate:
		if len(sets) == 0 {
			return errors.New("the object has no columns that can be updated")
		}
		w.line("UPDATE " + target + "\n   SET " + strings.Join(sets, "\n      ,") + "\n WHERE <Search Conditions,,>")
	case engine.ScriptDelete:
		w.line("DELETE FROM " + target + "\n      WHERE <Search Conditions,,>")
	}
	w.goSep()
	return nil
}

type scriptParam struct {
	scriptColumn
	output, cursor bool
}

func (s *server) scriptParams(ctx context.Context, db string, id int64) ([]scriptParam, error) {
	rows, err := s.query(ctx, db, `
SELECT p.parameter_id, p.name, ISNULL(t.name, N''), ISNULL(ts.name, N'sys'), ISNULL(t.is_user_defined, 0),
  CAST(CASE WHEN t.is_assembly_type = 1 OR t.is_table_type = 1 THEN 1 ELSE 0 END AS bit),
  p.max_length, p.precision, p.scale, p.is_output, p.is_cursor_ref, xsc.name, xs.name, p.is_xml_document
FROM {db}.sys.all_parameters AS p
LEFT JOIN {db}.sys.types AS t ON t.user_type_id = p.user_type_id
LEFT JOIN {db}.sys.schemas AS ts ON ts.schema_id = t.schema_id
LEFT JOIN {db}.sys.xml_schema_collections AS xsc ON p.xml_collection_id <> 0 AND xsc.xml_collection_id = p.xml_collection_id
LEFT JOIN {db}.sys.schemas AS xs ON xs.schema_id = xsc.schema_id
WHERE p.object_id = @p1 AND p.parameter_id > 0
ORDER BY p.parameter_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scriptParam
	for rows.Next() {
		var p scriptParam
		if err := rows.Scan(&p.id, &p.name, &p.tname, &p.tschema, &p.userDefined, &p.special, &p.maxLen, &p.prec, &p.scale,
			&p.output, &p.cursor, &p.xmlColl, &p.xmlCollSchema, &p.xmlDocument); err != nil {
			return nil, serverError(err)
		}
		out = append(out, p)
	}
	return out, serverErrorOrNil(rows.Err())
}

func (p scriptParam) typeText() string {
	if p.cursor || p.tname == "" {
		return "cursor"
	}
	return plainType(p.scriptColumn)
}

func (s *server) scriptSelectFunction(ctx context.Context, w *scriptWriter, db string, o scriptObject) error {
	params, err := s.scriptParams(ctx, db, o.id)
	if err != nil {
		return err
	}
	var args []string
	for _, p := range params {
		args = append(args, placeholder(p.name, p.typeText()))
	}
	call := o.target() + "()"
	if len(args) > 0 {
		call = o.target() + " (\n   " + strings.Join(args, "\n  ,") + ")"
	}
	if o.typ == "TF" || o.typ == "IF" || o.typ == "FT" {
		w.line("SELECT * FROM " + call)
	} else {
		w.line("SELECT " + call)
	}
	w.goSep()
	return nil
}

func (s *server) scriptExecute(ctx context.Context, w *scriptWriter, db string, o scriptObject) error {
	params, err := s.scriptParams(ctx, db, o.id)
	if err != nil {
		return err
	}
	// A parameter may be called @RC too.
	rc := "@RC"
	for taken := true; taken; {
		taken = false
		for _, p := range params {
			if strings.EqualFold(p.name, rc) {
				rc, taken = rc+"_", true
			}
		}
	}
	w.line("DECLARE " + rc + " int")
	var args []string
	for _, p := range params {
		w.line("DECLARE " + p.name + " " + p.typeText())
		a := p.name
		if p.output {
			a += " OUTPUT"
		}
		args = append(args, a)
	}
	if len(params) > 0 {
		w.line("\n-- TODO: Set parameter values here.")
	}
	w.line("\nEXECUTE " + rc + " = " + o.target())
	if len(args) > 0 {
		w.line("   " + strings.Join(args, "\n  ,"))
	}
	w.goSep()
	return nil
}
