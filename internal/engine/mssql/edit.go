package mssql

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf16"

	"godbmanager/internal/engine"
)

// Edit Top 200 Rows (ADR-0017). Rows go to the browser as the grid shows
// them; changes come back as display values and become T-SQL literals here.
// Every UPDATE and DELETE names its row by a unique key and also compares
// the values the user saw, so a change made meanwhile is never overwritten.

const (
	editRows     = 200
	editMaxChars = 65535 // longer values are shown cut and cannot be edited
	editMaxBytes = 8000
)

type editColumn struct {
	engine.DataColumn
	base string // system type name
	cmp  bool   // its value can be compared in WHERE
	key  bool   // part of the row key
	max  bool   // varchar(max) and the like, also under an alias type
}

type editTable struct {
	db, schema, name string
	cols             []editColumn
	keyed            bool
	memory           bool // memory-optimized
}

func (t *editTable) target() string { return twoPart(t.schema, t.name) }

// changed is the target of a change. In a transaction a memory-optimized
// table can be reached only under SNAPSHOT.
func (t *editTable) changed() string {
	if t.memory {
		return t.target() + " WITH (SNAPSHOT)"
	}
	return t.target()
}

// dbSession opens a connection of its own in db: the script runs there
// exactly as it is shown, and closing it rolls back anything left open.
func (s *server) dbSession(ctx context.Context, db string) (*session, error) {
	x, err := s.Session(ctx)
	if err != nil {
		return nil, err
	}
	ses := x.(*session)
	if err := ses.UseDatabase(ctx, db); err != nil {
		ses.Close()
		return nil, err
	}
	return ses, nil
}

func (s *server) editTable(ctx context.Context, db string, id int64) (*editTable, error) {
	rows, err := s.query(ctx, db, `
SELECT sc.name, o.name, o.is_memory_optimized, X.name, `+typeColumns+`, X.max_length, X.precision, X.scale, X.is_nullable, X.is_identity, X.is_computed,
  CAST(X.generated_always_type AS int), CASE WHEN X.encryption_type IS NULL THEN 0 ELSE 1 END, X.is_masked,
  CASE WHEN X.default_object_id <> 0 THEN 1 ELSE 0 END, ISNULL(HAS_PERMS_BY_NAME(@p2, 'DATABASE', 'UNMASK'), 0),
  CASE WHEN EXISTS (SELECT 1 FROM {db}.sys.index_columns AS ic
    WHERE ic.object_id = X.object_id AND ic.column_id = X.column_id AND ic.key_ordinal > 0 AND ic.index_id = (
      SELECT TOP (1) i.index_id FROM {db}.sys.indexes AS i
      WHERE i.object_id = X.object_id AND i.is_unique = 1 AND i.has_filter = 0 AND i.is_disabled = 0 AND i.is_hypothetical = 0
      ORDER BY i.is_primary_key DESC, i.is_unique_constraint DESC, i.index_id)) THEN 1 ELSE 0 END
FROM {db}.sys.columns AS X
JOIN {db}.sys.tables AS o ON o.object_id = X.object_id
JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
`+typeJoin+`
WHERE X.object_id = @p1 AND X.is_column_set = 0 AND X.graph_type IS NULL
ORDER BY X.column_id`, id, db)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	t := &editTable{db: db}
	for rows.Next() {
		var c editColumn
		var tname string
		var udt, special, computed, masked bool
		var maxLen, prec, scale, generated, encrypted, hasDefault, unmask, key int
		if err := rows.Scan(&t.schema, &t.name, &t.memory, &c.Name, &tname, &udt, &special, &c.base, &maxLen, &prec, &scale, &c.Nullable, &c.Identity,
			&computed, &generated, &encrypted, &masked, &hasDefault, &unmask, &key); err != nil {
			return nil, serverError(err)
		}
		c.base = strings.ToLower(c.base)
		if special {
			c.base = strings.ToLower(tname)
		}
		if c.base == "sysname" { // an alias of nvarchar(128)
			c.base = "nvarchar"
		}
		c.Type = typeLabel(tname, udt, special, c.base, maxLen, prec, scale)
		c.key = key == 1
		c.max = maxLen == -1
		c.HasDefault = hasDefault == 1
		c.Text = isText(c.base)
		c.cmp = true
		switch {
		case c.Identity:
			c.ReadOnly = "Identity column: SQL Server gives the value."
		case computed:
			c.ReadOnly = "Computed column."
		case c.base == "timestamp" || c.base == "rowversion":
			c.ReadOnly = "SQL Server gives the value of a rowversion column."
		case generated != 0:
			c.ReadOnly = "SQL Server gives the value of this column (generated always)."
		case c.base == "hierarchyid":
			c.ReadOnly = "Columns of this type cannot be edited here."
		}
		switch {
		case encrypted == 1:
			c.ReadOnly, c.cmp = "Encrypted column (Always Encrypted).", false
		case masked && unmask == 0:
			c.ReadOnly, c.cmp = "Masked column: you do not see the real value.", false
		case c.base == "image" || c.base == "sql_variant" || !editable(c.base):
			c.cmp = false
			if c.ReadOnly == "" {
				c.ReadOnly = "Columns of this type cannot be edited here."
			}
		}
		t.cols = append(t.cols, c)
	}
	if err := rows.Err(); err != nil {
		return nil, serverError(err)
	}
	if t.name == "" {
		return nil, errors.New("the table no longer exists, or you do not have permission to see it")
	}
	for i := range t.cols {
		if t.cols[i].key {
			t.keyed = true
		}
	}
	for i := range t.cols {
		if t.cols[i].key && !t.cols[i].cmp {
			t.keyed = false
		}
	}
	for i := range t.cols {
		t.cols[i].Key = t.keyed && t.cols[i].key
	}
	return t, nil
}

func isText(base string) bool {
	switch base {
	case "char", "varchar", "text", "nchar", "nvarchar", "ntext", "xml":
		return true
	}
	return false
}

// editable lists the types a literal can be written for.
func editable(base string) bool {
	switch base {
	case "bit", "tinyint", "smallint", "int", "bigint", "decimal", "numeric", "money", "smallmoney", "float", "real",
		"date", "time", "datetime", "smalldatetime", "datetime2", "datetimeoffset", "uniqueidentifier",
		"binary", "varbinary", "timestamp", "rowversion", "hierarchyid":
		return true
	}
	return isText(base)
}

// selectExpr reads a column so that a huge value does not come whole.
func (c *editColumn) selectExpr() string {
	q := quoteName(c.Name)
	switch {
	case c.base == "xml" || c.base == "text" || c.base == "ntext" || c.max && isText(c.base):
		return fmt.Sprintf("LEFT(CAST(%s AS nvarchar(max)), %d) AS %s", q, editMaxChars+1, q)
	case c.base == "varbinary" && c.max || c.base == "image" || c.base == "geography" || c.base == "geometry":
		return fmt.Sprintf("SUBSTRING(CAST(%s AS varbinary(max)), 1, %d) AS %s", q, editMaxBytes+1, q)
	}
	return q
}

func tooLong(c *editColumn, v *string) bool {
	if v == nil {
		return false
	}
	if isText(c.base) {
		return len(*v) > editMaxChars && len(utf16.Encode([]rune(*v))) > editMaxChars
	}
	return strings.HasPrefix(*v, "0x") && len(*v) > 2+2*editMaxBytes
}

// EditRows implements engine.DataEditor.
func (s *server) EditRows(ctx context.Context, ref engine.NodeRef) (engine.TableData, error) {
	db := ref.DB
	d := engine.TableData{Columns: []engine.DataColumn{}, Rows: [][]*string{}, Long: [][2]int{}, Limit: editRows}
	id, err := s.currentID(ctx, ref)
	if err != nil {
		return d, err
	}
	d.ID = id
	t, err := s.editTable(ctx, db, id)
	if err != nil {
		return d, err
	}
	d.Schema, d.Name, d.Keyed = t.schema, t.name, t.keyed
	var list, order []string
	for i := range t.cols {
		c := &t.cols[i]
		d.Columns = append(d.Columns, c.DataColumn)
		list = append(list, c.selectExpr())
		if c.Key {
			order = append(order, quoteName(c.Name))
		}
	}
	q := fmt.Sprintf("SELECT TOP (%d) %s FROM %s", editRows, strings.Join(list, ", "), t.target())
	if len(order) > 0 {
		q += " ORDER BY " + strings.Join(order, ", ")
	}
	ses, err := s.dbSession(ctx, db)
	if err != nil {
		return d, err
	}
	defer ses.Close()
	var perms int
	if err := ses.conn.QueryRowContext(ctx, `SELECT CASE WHEN 1 IN (HAS_PERMS_BY_NAME(@p1, 'OBJECT', 'UPDATE', NULL, NULL),
  HAS_PERMS_BY_NAME(@p1, 'OBJECT', 'INSERT', NULL, NULL), HAS_PERMS_BY_NAME(@p1, 'OBJECT', 'DELETE', NULL, NULL)) THEN 1 ELSE 0 END`, t.target()).Scan(&perms); err == nil {
		d.NoPermission = perms == 0
	}
	rows, err := ses.conn.QueryContext(ctx, q)
	if err != nil {
		return d, serverError(err)
	}
	defer rows.Close()
	types, err := rows.ColumnTypes()
	if err != nil {
		return d, serverError(err)
	}
	formats := make([]colFormat, len(types))
	vals, ptrs := make([]any, len(types)), make([]any, len(types))
	for i, ct := range types {
		formats[i] = newColFormat(ct)
		formats[i].full = true
		ptrs[i] = &vals[i]
	}
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return d, serverError(err)
		}
		row := make([]*string, len(vals))
		for i, v := range vals {
			row[i] = formats[i].format(v)
			if tooLong(&t.cols[i], row[i]) {
				d.Long = append(d.Long, [2]int{len(d.Rows), i})
			}
		}
		d.Rows = append(d.Rows, row)
	}
	return d, serverError(rows.Err())
}

// ---- literals ----

var (
	reInt      = regexp.MustCompile(`^[+-]?\d+$`)
	reDecimal  = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)$`)
	reFloat    = regexp.MustCompile(`^[+-]?(\d+(\.\d*)?|\.\d+)([eE][+-]?\d+)?$`)
	reHex      = regexp.MustCompile(`^0[xX]([0-9a-fA-F]{2})*$`)
	reGUID     = regexp.MustCompile(`^[0-9a-fA-F]{8}-([0-9a-fA-F]{4}-){3}[0-9a-fA-F]{12}$`)
	reDate     = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	reTime     = regexp.MustCompile(`^\d{1,2}:\d{2}(:\d{2}(\.\d{1,7})?)?$`)
	reDateTime = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})(?:[ T](\d{2}:\d{2})(:\d{2}(?:\.\d{1,7})?)?)?$`)
	reOffset   = regexp.MustCompile(`^(\d{4}-\d{2}-\d{2})[ T](\d{2}:\d{2})(:\d{2}(?:\.\d{1,7})?)? ?([+-]\d{2}:\d{2}|Z)$`)
)

// stringLiteral writes a string constant that survives being copied. A
// backslash before a line break is a line continuation in T-SQL and would
// vanish, so the constant is split there; a carriage return is written as
// CHAR(13), because editors and browsers change line ends.
func stringLiteral(s string, unicode bool) string {
	n, typ, char := "", "varchar(max)", "CHAR(13)"
	if unicode {
		n, typ, char = "N", "nvarchar(max)", "NCHAR(13)"
	}
	s = strings.ReplaceAll(s, "'", "''")
	if !strings.Contains(s, "\\\n") && !strings.Contains(s, "\r") {
		return n + "'" + s + "'"
	}
	s = strings.ReplaceAll(s, "\\\n", "\\' + "+n+"'\n")
	s = strings.ReplaceAll(s, "\r", "' + "+char+" + "+n+"'")
	return "(CAST(" + n + "'' AS " + typ + ") + " + n + "'" + s + "')"
}

func ascii(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

// literal writes v as a constant of the column's type. It accepts only
// forms that mean the same under every language and DATEFORMAT setting.
func (c *editColumn) literal(v *string) (string, error) {
	if v == nil {
		return "NULL", nil
	}
	if isText(c.base) {
		// N'...' against a varchar column would keep an index from being used.
		plain := (c.base == "char" || c.base == "varchar" || c.base == "text") && ascii(*v)
		return stringLiteral(*v, !plain), nil
	}
	s := strings.TrimSpace(*v)
	bad := func(want string) (string, error) {
		return "", fmt.Errorf("Column %s: %q is not a valid %s value. %s", c.Name, *v, c.Type, want)
	}
	switch c.base {
	case "bit":
		switch strings.ToLower(s) {
		case "1", "true":
			return "1", nil
		case "0", "false":
			return "0", nil
		}
		return bad("Use 1 or 0, or True or False.")
	case "tinyint", "smallint", "int", "bigint":
		if !reInt.MatchString(s) {
			return bad("Use a whole number.")
		}
		return s, nil
	case "decimal", "numeric", "money", "smallmoney":
		if !reDecimal.MatchString(s) {
			return bad("Use digits with a decimal point, such as 1234.50.")
		}
		return s, nil
	case "float", "real":
		if !reFloat.MatchString(s) {
			return bad("Use a number such as 1.5 or 2E-3.")
		}
		if !strings.ContainsAny(s, "eE") {
			s += "E0"
		}
		if c.base == "real" {
			return "CAST(" + s + " AS real)", nil
		}
		return s, nil
	case "date":
		if !reDate.MatchString(s) {
			return bad("Use yyyy-MM-dd.")
		}
		return "'" + s + "'", nil
	case "time":
		if !reTime.MatchString(s) {
			return bad("Use hh:mm:ss.")
		}
		return "'" + s + "'", nil
	case "datetime", "smalldatetime", "datetime2":
		m := reDateTime.FindStringSubmatch(s)
		if m == nil {
			return bad("Use yyyy-MM-dd hh:mm:ss.")
		}
		if m[2] == "" {
			m[2] = "00:00"
		}
		if m[3] == "" {
			m[3] = ":00"
		}
		return "'" + m[1] + "T" + m[2] + m[3] + "'", nil
	case "datetimeoffset":
		m := reOffset.FindStringSubmatch(s)
		if m == nil {
			return bad("Use yyyy-MM-dd hh:mm:ss +hh:mm.")
		}
		if m[3] == "" {
			m[3] = ":00"
		}
		return "'" + m[1] + "T" + m[2] + m[3] + m[4] + "'", nil
	case "uniqueidentifier":
		if !reGUID.MatchString(s) {
			return bad("Use the form xxxxxxxx-xxxx-xxxx-xxxx-xxxxxxxxxxxx.")
		}
		return "'" + s + "'", nil
	case "binary", "varbinary", "timestamp", "rowversion":
		if !reHex.MatchString(s) {
			return bad("Use hexadecimal, such as 0x1F2E.")
		}
		return s, nil
	case "hierarchyid":
		if !reHex.MatchString(s) {
			return bad("")
		}
		return "CAST(" + s + " AS hierarchyid)", nil
	}
	return "", fmt.Errorf("Column %s: type %s cannot be edited here.", c.Name, c.Type)
}

// equals compares the column with the value the user saw. exact also
// tells apart letter case and accents, whatever the column's collation.
func (c *editColumn) equals(v *string, exact bool) (string, error) {
	q := quoteName(c.Name)
	if v == nil {
		return q + " IS NULL", nil
	}
	lit, err := c.literal(v)
	if err != nil {
		return "", err
	}
	if c.base == "xml" || c.base == "text" || c.base == "ntext" {
		q = "CAST(" + q + " AS nvarchar(max))"
	}
	if exact && isText(c.base) {
		lit += " COLLATE Latin1_General_100_BIN2"
	}
	return q + " = " + lit, nil
}

// ---- script ----

// changedError is the number the script throws when a row is not as the
// user saw it.
const changedError = 51000

type changeLines struct{ index, first, last int }

// buildChanges writes the script without the USE header, and which lines
// belong to which change. Deletes come first and inserts last, so a new
// row can take the key of a deleted one.
func buildChanges(t *editTable, changes []engine.DataChange) (string, []changeLines, error) {
	if len(changes) == 0 {
		return "", nil, errors.New("there are no changes to save")
	}
	var b strings.Builder
	var lines []changeLines
	line := 1
	write := func(s string) {
		b.WriteString(s)
		line += strings.Count(s, "\n")
	}
	write("SET XACT_ABORT ON;\nBEGIN TRANSACTION;\n")
	for _, kind := range []string{engine.ChangeDelete, engine.ChangeUpdate, engine.ChangeInsert} {
		for i, ch := range changes {
			if ch.Kind != kind {
				continue
			}
			text, err := buildChange(t, ch)
			if err != nil {
				return "", nil, &engine.ChangeError{Index: i, Msg: err.Error()}
			}
			write("\n")
			first := line
			write(text)
			lines = append(lines, changeLines{index: i, first: first, last: line})
			write("\n")
		}
	}
	if len(lines) != len(changes) {
		return "", nil, errors.New("unknown kind of change")
	}
	write("\nCOMMIT TRANSACTION;")
	return b.String(), lines, nil
}

func buildChange(t *editTable, ch engine.DataChange) (string, error) {
	set := map[int]*string{}
	for name, v := range ch.Set {
		i := t.column(name)
		if i < 0 {
			return "", fmt.Errorf("The table no longer has the column %s.", name)
		}
		if t.cols[i].ReadOnly != "" {
			return "", fmt.Errorf("Column %s cannot be changed. %s", name, t.cols[i].ReadOnly)
		}
		set[i] = v
	}
	if ch.Kind == engine.ChangeInsert {
		var names, vals []string
		for i := range t.cols {
			if v, ok := set[i]; ok {
				lit, err := t.cols[i].literal(v)
				if err != nil {
					return "", err
				}
				names, vals = append(names, quoteName(t.cols[i].Name)), append(vals, lit)
			}
		}
		if len(names) == 0 {
			return "INSERT INTO " + t.changed() + " DEFAULT VALUES;", nil
		}
		return "INSERT INTO " + t.changed() + " (" + strings.Join(names, ", ") + ")\nVALUES (" + strings.Join(vals, ", ") + ");", nil
	}

	if !t.keyed {
		return "", errors.New("The table has no usable unique key, so its rows cannot be changed here.")
	}
	if len(ch.Old) != len(t.cols) {
		return "", errors.New("The columns of the table have changed. Refresh the rows.")
	}
	where, rowName, err := t.where(ch, set)
	if err != nil {
		return "", err
	}
	stmt := "DELETE FROM " + t.changed()
	if ch.Kind == engine.ChangeUpdate {
		var sets []string
		for i := range t.cols {
			if v, ok := set[i]; ok {
				lit, err := t.cols[i].literal(v)
				if err != nil {
					return "", err
				}
				sets = append(sets, quoteName(t.cols[i].Name)+" = "+lit)
			}
		}
		if len(sets) == 0 {
			return "", errors.New("There is nothing to change in the row.")
		}
		stmt = "UPDATE " + t.changed() + "\nSET " + strings.Join(sets, ",\n    ")
	}
	msg := stringLiteral("The row "+rowName+" was changed or deleted by someone else since it was read. Nothing was saved.", true)
	return stmt + "\nWHERE " + where + ";\nIF @@ROWCOUNT <> 1 THROW " + strconv.Itoa(changedError) + ", " + msg + ", 1;", nil
}

// where names the row by its key and adds what the user saw: the
// rowversion alone if there is one, otherwise every value that can be
// compared and was not cut.
func (t *editTable) where(ch engine.DataChange, set map[int]*string) (where, rowName string, err error) {
	long := map[int]bool{}
	for _, i := range ch.Long {
		long[i] = true
	}
	version := -1
	for i := range t.cols {
		if b := t.cols[i].base; (b == "timestamp" || b == "rowversion") && t.cols[i].cmp {
			version = i
		}
	}
	var key, seen, names []string
	for i := range t.cols {
		c := &t.cols[i]
		_, edited := set[i]
		if edited && long[i] {
			return "", "", fmt.Errorf("Column %s: the value is too long to edit here.", c.Name)
		}
		if !c.Key && (!c.cmp || long[i] || version >= 0 && i != version) {
			continue
		}
		p, err := c.equals(ch.Old[i], edited && version < 0)
		if err != nil {
			return "", "", err
		}
		if c.Key {
			key = append(key, p)
			v := "NULL"
			if ch.Old[i] != nil {
				if v = strings.Join(strings.Fields(*ch.Old[i]), " "); len([]rune(v)) > 60 {
					v = string([]rune(v)[:60]) + "..."
				}
			}
			if len(names) < 4 {
				names = append(names, c.Name+" = "+v)
			}
		} else {
			seen = append(seen, p)
		}
	}
	return strings.Join(append(key, seen...), "\n  AND "), "(" + strings.Join(names, ", ") + ")", nil
}

func (t *editTable) column(name string) int {
	for i := range t.cols {
		if t.cols[i].Name == name {
			return i
		}
	}
	return -1
}

// changeScript is the script as shown: the header and the body that runs.
func (s *server) changeScript(ctx context.Context, db string, id int64, changes []engine.DataChange) (header, body string, lines []changeLines, err error) {
	t, err := s.editTable(ctx, db, id)
	if err != nil {
		return "", "", nil, err
	}
	body, lines, err = buildChanges(t, changes)
	return "USE " + quoteName(db) + "\nGO\n", body, lines, err
}

// ChangeScript implements engine.DataEditor.
func (s *server) ChangeScript(ctx context.Context, db string, id int64, changes []engine.DataChange) (string, error) {
	header, body, _, err := s.changeScript(ctx, db, id, changes)
	if err != nil {
		return "", err
	}
	return header + body, nil
}

// ApplyChanges implements engine.DataEditor.
func (s *server) ApplyChanges(ctx context.Context, db string, id int64, changes []engine.DataChange, script string) error {
	header, body, lines, err := s.changeScript(ctx, db, id, changes)
	if err != nil {
		return err
	}
	if header+body != script {
		return errors.New("The table has changed since the script was made, so nothing was run. Review the script again.")
	}
	ses, err := s.dbSession(ctx, db)
	if err != nil {
		return err
	}
	defer ses.Close()
	_, err = ses.conn.ExecContext(ctx, body)
	m, ok := sqlError(err)
	if !ok {
		return err
	}
	text := m.Text
	if m.Number != changedError {
		text = serverError(err).Error()
	}
	out := &engine.ChangeError{Index: -1, Msg: text}
	if m.Proc == "" { // inside a trigger the line is the trigger's
		for _, l := range lines {
			if m.Line >= l.first && m.Line <= l.last {
				out.Index = l.index
			}
		}
	}
	return out
}

var _ engine.DataEditor = (*server)(nil)
