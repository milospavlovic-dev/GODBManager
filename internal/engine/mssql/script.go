package mssql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// Script As CREATE like SSMS (ADR-0005), from the catalog views: modules
// from sys.sql_modules, tables from our own generator. Defaults follow the
// SSMS scripting options: USE [db], object headers, keys, defaults, foreign
// keys, checks, indexes, triggers and extended properties.

// scriptNow is the clock for "Script Date" (replaced in tests).
var scriptNow = time.Now

type scriptWriter struct {
	strings.Builder
	db, date string
}

func (w *scriptWriter) line(s string) { w.WriteString(s + "\n") }
func (w *scriptWriter) goSep()        { w.WriteString("GO\n\n") }
func (w *scriptWriter) header(kind, object string) {
	w.line(fmt.Sprintf("/****** Object:  %s %s    Script Date: %s ******/", kind, blockComment(object), w.date))
}

// blockComment keeps a name inside /* */, where both marks count: a name
// must not end the comment and become a part of the script.
func blockComment(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(commentText(s), "*/", "* /"), "/*", "/ *")
}

// twoPart is [schema].[name], or [name] for what has no schema.
func twoPart(schema, name string) string {
	if schema == "" {
		return quoteName(name)
	}
	return quoteName(schema) + "." + quoteName(name)
}

func nstr(s string) string { return "N'" + strings.ReplaceAll(s, "'", "''") + "'" }

func onOff(b bool) string {
	if b {
		return "ON"
	}
	return "OFF"
}

// ---- modules (views, procedures, functions, triggers) ----

func (s *server) scriptModule(ctx context.Context, w *scriptWriter, db string, id int64, kind, schema, name string, alter bool) error {
	def, ansiNulls, quotedID, err := s.module(ctx, db, id)
	if err != nil {
		return err
	}
	if def, err = moduleHeader(def, schema, name, alter); err != nil {
		return err
	}
	w.header(kind, twoPart(schema, name))
	w.line("SET ANSI_NULLS " + onOff(ansiNulls))
	w.goSep()
	w.line("SET QUOTED_IDENTIFIER " + onOff(quotedID))
	w.goSep()
	w.line(strings.TrimRight(def, " \t\r\n"))
	w.goSep()
	return nil
}

func (s *server) module(ctx context.Context, db string, id int64) (def string, ansiNulls, quotedID bool, err error) {
	rows, err := s.query(ctx, db, `SELECT definition, uses_ansi_nulls, uses_quoted_identifier FROM {db}.sys.all_sql_modules WHERE object_id = @p1`, id)
	if err != nil {
		return "", false, false, err
	}
	defer rows.Close()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return "", false, false, serverError(err)
		}
		return "", false, false, errors.New("the object has no T-SQL definition (it is a CLR or extended object), or you have no permission to see it")
	}
	var d sql.NullString
	if err := rows.Scan(&d, &ansiNulls, &quotedID); err != nil {
		return "", false, false, err
	}
	if !d.Valid {
		return "", false, false, errors.New("the object is encrypted (WITH ENCRYPTION), or you need VIEW DEFINITION permission to script it")
	}
	return d.String, ansiNulls, quotedID, nil
}

// ---- tables ----

type scriptColumn struct {
	id                           int
	name, tname, tschema         string
	userDefined, special         bool
	maxLen, prec, scale          int
	nullable, identity, computed bool
	rowguid, sparse              bool
	collation                    sql.NullString
	seed, incr                   sql.NullString
	identityNFR                  bool
	computedDef                  sql.NullString
	persisted                    bool
	xmlColl, xmlCollSchema       sql.NullString
	xmlDocument                  bool
	generated                    int // 1 = ROW START, 2 = ROW END (temporal tables)
	hidden                       bool
	mask                         sql.NullString // dynamic data masking function
}

type scriptIndex struct {
	id                                int
	name                              string
	typ                               int
	unique, pk, uq, padded, ignoreDup bool
	rowLocks, pageLocks, noRecompute  bool
	disabled, seqKey                  bool
	fill                              int
	filter                            sql.NullString
	space, spaceType                  string
	compression                       string
	keys, includes, partCols          []string
	xmlPrimary                        sql.NullString // secondary XML index: its primary index
	xmlSecondary                      sql.NullString // PATH, VALUE or PROPERTY
	delay                             int            // columnstore COMPRESSION_DELAY
	buckets                           int64          // hash index of a memory-optimized table
}

// majorVersion is that of SQL Server (14 = 2017). Only an answer is kept: a
// read that failed is an error now and is asked again the next time.
func (s *server) majorVersion(ctx context.Context) (int, error) {
	if v := s.major.Load(); v != 0 {
		return int(v), nil
	}
	var v sql.NullInt64
	if err := s.meta.QueryRowContext(ctx, `SELECT CAST(SERVERPROPERTY('ProductMajorVersion') AS int)`).Scan(&v); err != nil {
		return 0, serverError(err)
	}
	s.major.Store(v.Int64)
	return int(v.Int64), nil
}

func (s *server) scriptTable(ctx context.Context, w *scriptWriter, db string, id int64, schema, name string) error {
	table := twoPart(schema, name)
	if err := s.scriptTableCore(ctx, w, db, id, schema, name); err != nil {
		return err
	}
	if err := s.scriptDefaults(ctx, w, db, id, table); err != nil {
		return err
	}
	if err := s.scriptForeignKeys(ctx, w, db, id, table); err != nil {
		return err
	}
	if err := s.scriptChecks(ctx, w, db, id, table); err != nil {
		return err
	}
	if err := s.scriptTriggers(ctx, w, db, id, table, false); err != nil {
		return err
	}
	return s.scriptExtendedProperties(ctx, w, db, id, schema, "TABLE", name)
}

// scriptTableCore writes CREATE TABLE with its keys, and the indexes. It
// refuses a table with a part it cannot write, rather than change the table.
func (s *server) scriptTableCore(ctx context.Context, w *scriptWriter, db string, id int64, schema, name string) error {
	table := twoPart(schema, name)
	var unsupported sql.NullString
	if err := s.meta.QueryRowContext(ctx, strings.ReplaceAll(`
SELECT CASE
  WHEN t.is_filetable = 1 THEN 'FileTable'
  WHEN EXISTS (SELECT * FROM {db}.sys.columns AS c WHERE c.object_id = t.object_id AND c.encryption_type IS NOT NULL) THEN 'Always Encrypted columns'
  WHEN EXISTS (SELECT * FROM {db}.sys.columns AS c WHERE c.object_id = t.object_id AND c.is_column_set = 1) THEN 'a column set'
  WHEN EXISTS (SELECT * FROM {db}.sys.columns AS c WHERE c.object_id = t.object_id AND c.is_filestream = 1) THEN 'FILESTREAM columns'
  WHEN EXISTS (SELECT * FROM {db}.sys.columns AS c WHERE c.object_id = t.object_id AND c.graph_type IS NOT NULL) THEN 'graph columns'
  WHEN EXISTS (SELECT * FROM {db}.sys.columns AS c WHERE c.object_id = t.object_id AND c.rule_object_id <> 0) THEN 'bound rules'
  WHEN EXISTS (SELECT * FROM {db}.sys.columns AS c JOIN {db}.sys.objects AS d ON d.object_id = c.default_object_id
    WHERE c.object_id = t.object_id AND d.parent_object_id = 0) THEN 'bound default objects'
  END
FROM {db}.sys.tables AS t WHERE t.object_id = @p1`, "{db}", quoteName(db)), id).Scan(&unsupported); err != nil {
		return serverError(err)
	}
	if unsupported.Valid {
		return errors.New("scripting a table with " + unsupported.String + " is not supported yet")
	}
	var durability, escalation string
	var ansiNulls, memOpt bool
	var temporal int
	var lobSpace, dbCollation, histSchema, histName, periodStart, periodEnd sql.NullString
	var retention, retentionUnit sql.NullInt64
	if err := s.meta.QueryRowContext(ctx, strings.ReplaceAll(`
SELECT t.uses_ansi_nulls, t.is_memory_optimized, t.temporal_type, lds.name, CAST(DATABASEPROPERTYEX(@p2, 'Collation') AS nvarchar(128)),
  hs.name, ht.name, pcs.name, pce.name, t.history_retention_period, t.history_retention_period_unit,
  t.durability_desc, t.lock_escalation_desc
FROM {db}.sys.tables AS t
LEFT JOIN {db}.sys.data_spaces AS lds ON lds.data_space_id = t.lob_data_space_id AND t.lob_data_space_id <> 0
LEFT JOIN {db}.sys.tables AS ht ON ht.object_id = t.history_table_id
LEFT JOIN {db}.sys.schemas AS hs ON hs.schema_id = ht.schema_id
LEFT JOIN {db}.sys.periods AS p ON p.object_id = t.object_id
LEFT JOIN {db}.sys.columns AS pcs ON pcs.object_id = p.object_id AND pcs.column_id = p.start_column_id
LEFT JOIN {db}.sys.columns AS pce ON pce.object_id = p.object_id AND pce.column_id = p.end_column_id
WHERE t.object_id = @p1`, "{db}", quoteName(db)), id, db).Scan(&ansiNulls, &memOpt, &temporal, &lobSpace, &dbCollation,
		&histSchema, &histName, &periodStart, &periodEnd, &retention, &retentionUnit, &durability, &escalation); err != nil {
		return serverError(err)
	}
	cols, err := s.tableColumns(ctx, db, id)
	if err != nil {
		return err
	}
	idx, err := s.tableIndexes(ctx, db, id)
	if err != nil {
		return err
	}
	major, err := s.majorVersion(ctx)
	if err != nil {
		return err
	}
	seqKey := major >= 15
	if memOpt {
		for i := range cols { // memory-optimized tables have no other place for these
			cols[i].sparse = false
		}
	}

	w.header("Table", table)
	w.line("SET ANSI_NULLS " + onOff(ansiNulls))
	w.goSep()
	w.line("SET QUOTED_IDENTIFIER ON")
	w.goSep()

	w.line("CREATE TABLE " + table + "(")
	var parts []string
	for _, c := range cols {
		parts = append(parts, "\t"+columnDef(c, dbCollation.String))
	}
	for _, ix := range idx {
		switch {
		case memOpt && (ix.pk || ix.uq):
			kind := "UNIQUE "
			if ix.pk {
				kind = "PRIMARY KEY "
			}
			parts = append(parts, " CONSTRAINT "+quoteName(ix.name)+"  "+kind+inlineIndex(ix))
		case memOpt:
			unique := ""
			if ix.unique {
				unique = "UNIQUE "
			}
			parts = append(parts, "INDEX "+quoteName(ix.name)+" "+unique+inlineIndex(ix))
		case ix.pk || ix.uq:
			parts = append(parts, " "+constraintDef(ix, seqKey))
		}
	}
	tableSpace := "[PRIMARY]"
	for _, ix := range idx {
		if ix.typ == 1 || ix.typ == 5 { // the clustered index holds the table
			tableSpace = dataSpace(ix)
		}
	}
	var with []string
	if !hasClustered(idx) && !memOpt {
		sp, compression, err := s.heapSpace(ctx, db, id)
		if err != nil {
			return err
		}
		tableSpace = sp
		if compression != "NONE" {
			with = append(with, "DATA_COMPRESSION = "+compression)
		}
	}
	if periodStart.Valid {
		parts = append(parts, "\tPERIOD FOR SYSTEM_TIME ("+quoteName(periodStart.String)+", "+quoteName(periodEnd.String)+")")
	}
	w.WriteString(strings.Join(parts, ",\n") + "\n")
	end := ") ON " + tableSpace
	if memOpt {
		end = ")"
		with = append(with, "MEMORY_OPTIMIZED = ON", "DURABILITY = "+durability)
	} else if lobSpace.Valid {
		end += " TEXTIMAGE_ON " + quoteName(lobSpace.String)
	}
	w.line(end)
	if temporal == 2 && histName.Valid {
		opt := "HISTORY_TABLE = " + twoPart(histSchema.String, histName.String)
		if retention.Valid && retention.Int64 > 0 {
			unit := map[int64]string{3: "DAYS", 4: "WEEKS", 5: "MONTHS", 6: "YEARS"}[retentionUnit.Int64]
			if unit != "" {
				opt += fmt.Sprintf(", HISTORY_RETENTION_PERIOD = %d %s", retention.Int64, unit)
			}
		}
		with = append(with, "SYSTEM_VERSIONING = ON ("+opt+")")
	}
	if len(with) > 0 {
		w.line("WITH\n(\n" + strings.Join(with, ",\n") + "\n)")
	}
	w.goSep()

	if escalation != "TABLE" && !memOpt {
		w.line("ALTER TABLE " + table + " SET (LOCK_ESCALATION = " + escalation + ")")
		w.goSep()
	}
	if !memOpt {
		return s.writeIndexes(ctx, w, idx, table)
	}
	return nil
}

// scriptIndexes writes the indexes of an indexed view.
func (s *server) scriptIndexes(ctx context.Context, w *scriptWriter, db string, id int64, target string) error {
	idx, err := s.tableIndexes(ctx, db, id)
	if err != nil || len(idx) == 0 {
		return err
	}
	w.indexSettings()
	for i := range idx { // the unique clustered index must come first
		if idx[i].typ == 1 {
			idx[0], idx[i] = idx[i], idx[0]
			break
		}
	}
	return s.writeIndexes(ctx, w, idx, target)
}

// indexSettings are the SET options that XML indexes and indexed views need.
func (w *scriptWriter) indexSettings() {
	w.line("SET ARITHABORT ON\nSET CONCAT_NULL_YIELDS_NULL ON\nSET QUOTED_IDENTIFIER ON\nSET ANSI_NULLS ON\nSET ANSI_PADDING ON\nSET ANSI_WARNINGS ON\nSET NUMERIC_ROUNDABORT OFF")
	w.goSep()
}

// writeIndexes writes the indexes that are not constraints of the table.
func (s *server) writeIndexes(ctx context.Context, w *scriptWriter, idx []scriptIndex, table string) error {
	major, err := s.majorVersion(ctx)
	if err != nil {
		return err
	}
	seqKey := major >= 15
	for _, ix := range idx {
		if ix.pk || ix.uq {
			continue
		}
		if ix.typ == 3 {
			w.indexSettings()
		}
		w.header("Index", quoteName(ix.name))
		w.line(indexDef(ix, table, seqKey))
		w.goSep()
		if ix.disabled {
			w.line("ALTER INDEX " + quoteName(ix.name) + " ON " + table + " DISABLE")
			w.goSep()
		}
	}
	return nil
}

func hasClustered(idx []scriptIndex) bool {
	for _, ix := range idx {
		if ix.typ == 1 || ix.typ == 5 {
			return true
		}
	}
	return false
}

// heapSpace is the filegroup (or partition scheme and column) of a heap,
// and its compression.
func (s *server) heapSpace(ctx context.Context, db string, id int64) (space, compression string, err error) {
	var ix scriptIndex
	var col sql.NullString
	err = s.meta.QueryRowContext(ctx, strings.ReplaceAll(`
SELECT ds.name, ds.type, c.name,
  ISNULL((SELECT TOP (1) data_compression_desc FROM {db}.sys.partitions AS p WHERE p.object_id = i.object_id AND p.index_id = 0 ORDER BY p.partition_number), N'NONE')
FROM {db}.sys.indexes AS i JOIN {db}.sys.data_spaces AS ds ON ds.data_space_id = i.data_space_id
LEFT JOIN {db}.sys.index_columns AS ic ON ic.object_id = i.object_id AND ic.index_id = i.index_id AND ic.partition_ordinal = 1
LEFT JOIN {db}.sys.columns AS c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
WHERE i.object_id = @p1 AND i.index_id = 0`, "{db}", quoteName(db)), id).Scan(&ix.space, &ix.spaceType, &col, &compression)
	if err != nil {
		return "", "", serverError(err)
	}
	if col.Valid {
		ix.partCols = []string{quoteName(col.String)}
	}
	return dataSpace(ix), compression, nil
}

// sqlType is a column type as SSMS scripts it: [int], [nvarchar](50),
// [decimal](18, 2), [dbo].[Name], [xml](CONTENT [s].[coll]).
func sqlType(c scriptColumn) string {
	if c.userDefined || (c.special && c.tschema != "sys") {
		return twoPart(c.tschema, c.tname)
	}
	t := quoteName(c.tname)
	switch c.tname {
	case "varchar", "char", "varbinary", "binary":
		return t + "(" + lenText(c.maxLen, 1) + ")"
	case "nvarchar", "nchar":
		return t + "(" + lenText(c.maxLen, 2) + ")"
	case "decimal", "numeric":
		return fmt.Sprintf("%s(%d, %d)", t, c.prec, c.scale)
	case "datetime2", "time", "datetimeoffset":
		return fmt.Sprintf("%s(%d)", t, c.scale)
	case "float":
		if c.prec != 53 {
			return fmt.Sprintf("%s(%d)", t, c.prec)
		}
	case "xml":
		if c.xmlColl.Valid {
			kind := "CONTENT"
			if c.xmlDocument {
				kind = "DOCUMENT"
			}
			return t + "(" + kind + " " + twoPart(c.xmlCollSchema.String, c.xmlColl.String) + ")"
		}
	}
	return t
}

func columnDef(c scriptColumn, dbCollation string) string {
	if c.computed {
		d := quoteName(c.name) + "  AS " + c.computedDef.String
		if c.persisted {
			d += " PERSISTED"
			if !c.nullable {
				d += " NOT NULL"
			}
		}
		return d
	}
	d := quoteName(c.name) + " " + sqlType(c)
	if c.collation.Valid && c.collation.String != dbCollation {
		d += " COLLATE " + c.collation.String
	}
	if c.mask.Valid {
		d += " MASKED WITH (FUNCTION = " + nstr(c.mask.String)[1:] + ")"
	}
	if c.identity {
		d += " IDENTITY(" + c.seed.String + "," + c.incr.String + ")"
		if c.identityNFR {
			d += " NOT FOR REPLICATION"
		}
	}
	if c.generated == 1 || c.generated == 2 {
		d += " GENERATED ALWAYS AS ROW " + map[int]string{1: "START", 2: "END"}[c.generated]
		if c.hidden {
			d += " HIDDEN"
		}
	}
	if c.rowguid {
		d += " ROWGUIDCOL "
	}
	if c.sparse {
		d += " SPARSE "
	}
	if c.nullable {
		return d + " NULL"
	}
	return d + " NOT NULL"
}

func (s *server) tableColumns(ctx context.Context, db string, id int64) ([]scriptColumn, error) {
	rows, err := s.query(ctx, db, `
SELECT c.column_id, c.name, t.name, ts.name, t.is_user_defined,
  CAST(CASE WHEN t.is_assembly_type = 1 OR t.is_table_type = 1 THEN 1 ELSE 0 END AS bit),
  c.max_length, c.precision, c.scale, c.is_nullable, c.is_identity, c.is_computed, c.is_rowguidcol, c.is_sparse,
  c.collation_name,
  CAST(ic.seed_value AS nvarchar(40)), CAST(ic.increment_value AS nvarchar(40)), ISNULL(ic.is_not_for_replication, 0),
  cc.definition, ISNULL(cc.is_persisted, 0),
  xsc.name, xs.name, c.is_xml_document, c.generated_always_type, c.is_hidden, mc.masking_function
FROM {db}.sys.all_columns AS c
JOIN {db}.sys.types AS t ON t.user_type_id = c.user_type_id
JOIN {db}.sys.schemas AS ts ON ts.schema_id = t.schema_id
LEFT JOIN {db}.sys.identity_columns AS ic ON ic.object_id = c.object_id AND ic.column_id = c.column_id
LEFT JOIN {db}.sys.masked_columns AS mc ON mc.object_id = c.object_id AND mc.column_id = c.column_id AND mc.is_masked = 1
LEFT JOIN {db}.sys.computed_columns AS cc ON cc.object_id = c.object_id AND cc.column_id = c.column_id
LEFT JOIN {db}.sys.xml_schema_collections AS xsc ON c.xml_collection_id <> 0 AND xsc.xml_collection_id = c.xml_collection_id
LEFT JOIN {db}.sys.schemas AS xs ON xs.schema_id = xsc.schema_id
WHERE c.object_id = @p1
ORDER BY c.column_id`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []scriptColumn
	for rows.Next() {
		var c scriptColumn
		if err := rows.Scan(&c.id, &c.name, &c.tname, &c.tschema, &c.userDefined, &c.special, &c.maxLen, &c.prec, &c.scale,
			&c.nullable, &c.identity, &c.computed, &c.rowguid, &c.sparse, &c.collation, &c.seed, &c.incr, &c.identityNFR,
			&c.computedDef, &c.persisted, &c.xmlColl, &c.xmlCollSchema, &c.xmlDocument, &c.generated, &c.hidden, &c.mask); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, serverErrorOrNil(rows.Err())
}

func serverErrorOrNil(err error) error {
	if err == nil {
		return nil
	}
	return serverError(err)
}

func (s *server) tableIndexes(ctx context.Context, db string, id int64) ([]scriptIndex, error) {
	major, err := s.majorVersion(ctx)
	if err != nil {
		return nil, err
	}
	seq := "CAST(0 AS bit)"
	if major >= 15 {
		seq = "i.optimize_for_sequential_key"
	}
	rows, err := s.query(ctx, db, `
SELECT i.index_id, i.name, i.type, i.is_unique, i.is_primary_key, i.is_unique_constraint, i.is_padded, i.ignore_dup_key,
  i.allow_row_locks, i.allow_page_locks, ISNULL(st.no_recompute, 0), i.is_disabled, `+seq+`, i.fill_factor, i.filter_definition,
  ISNULL(ds.name, N''), ISNULL(ds.type, ''), ISNULL(p.data_compression_desc, N'NONE'), px.name, x.secondary_type_desc,
  ISNULL(i.compression_delay, 0), ISNULL(hi.bucket_count, 0)
FROM {db}.sys.indexes AS i
LEFT JOIN {db}.sys.xml_indexes AS x ON x.object_id = i.object_id AND x.index_id = i.index_id
LEFT JOIN {db}.sys.indexes AS px ON px.object_id = x.object_id AND px.index_id = x.using_xml_index_id
LEFT JOIN {db}.sys.hash_indexes AS hi ON hi.object_id = i.object_id AND hi.index_id = i.index_id
LEFT JOIN {db}.sys.data_spaces AS ds ON ds.data_space_id = i.data_space_id
LEFT JOIN {db}.sys.stats AS st ON st.object_id = i.object_id AND st.stats_id = i.index_id
OUTER APPLY (SELECT TOP (1) data_compression_desc FROM {db}.sys.partitions AS p
             WHERE p.object_id = i.object_id AND p.index_id = i.index_id ORDER BY p.partition_number) AS p
WHERE i.object_id = @p1 AND i.index_id > 0 AND i.is_hypothetical = 0
ORDER BY CASE WHEN i.is_primary_key = 1 THEN 0 WHEN i.is_unique_constraint = 1 THEN 1 WHEN i.type <> 3 THEN 2
  WHEN x.using_xml_index_id IS NULL THEN 3 ELSE 4 END, i.name`, id) // primary XML indexes before secondary ones
	if err != nil {
		return nil, err
	}
	var out []scriptIndex
	byID := map[int]int{}
	for rows.Next() {
		var ix scriptIndex
		if err := rows.Scan(&ix.id, &ix.name, &ix.typ, &ix.unique, &ix.pk, &ix.uq, &ix.padded, &ix.ignoreDup, &ix.rowLocks, &ix.pageLocks,
			&ix.noRecompute, &ix.disabled, &ix.seqKey, &ix.fill, &ix.filter, &ix.space, &ix.spaceType, &ix.compression,
			&ix.xmlPrimary, &ix.xmlSecondary, &ix.delay, &ix.buckets); err != nil {
			rows.Close()
			return nil, err
		}
		byID[ix.id] = len(out)
		out = append(out, ix)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, serverError(err)
	}
	crow, err := s.query(ctx, db, `
SELECT ic.index_id, c.name, ic.is_descending_key, ic.is_included_column, ic.key_ordinal, ic.partition_ordinal, ic.index_column_id
FROM {db}.sys.index_columns AS ic JOIN {db}.sys.all_columns AS c ON c.object_id = ic.object_id AND c.column_id = ic.column_id
WHERE ic.object_id = @p1`, id)
	if err != nil {
		return nil, err
	}
	type icol struct {
		name             string
		desc, incl       bool
		key, part, colID int
	}
	cols := map[int][]icol{}
	for crow.Next() {
		var ixID int
		var c icol
		if err := crow.Scan(&ixID, &c.name, &c.desc, &c.incl, &c.key, &c.part, &c.colID); err != nil {
			crow.Close()
			return nil, err
		}
		cols[ixID] = append(cols[ixID], c)
	}
	crow.Close()
	if err := crow.Err(); err != nil {
		return nil, serverError(err)
	}
	for ixID, cs := range cols {
		i, ok := byID[ixID]
		if !ok {
			continue
		}
		sort.Slice(cs, func(a, b int) bool {
			if cs[a].key != cs[b].key {
				return cs[a].key < cs[b].key
			}
			return cs[a].colID < cs[b].colID
		})
		ix := &out[i]
		parts := map[int]string{}
		for _, c := range cs {
			switch {
			case ix.typ == 6: // the catalog calls all columns of a columnstore index included
				ix.keys = append(ix.keys, quoteName(c.name))
			case c.incl:
				ix.includes = append(ix.includes, quoteName(c.name))
			case c.key > 0:
				dir := " ASC"
				if c.desc {
					dir = " DESC"
				}
				if ix.typ == 5 || ix.typ == 7 {
					dir = ""
				}
				ix.keys = append(ix.keys, quoteName(c.name)+dir)
			case ix.typ == 3 || ix.typ == 4: // XML and spatial columns have key_ordinal 0
				ix.keys = append(ix.keys, quoteName(c.name))
			}
			if c.part > 0 {
				parts[c.part] = quoteName(c.name)
			}
		}
		for p := 1; p <= len(parts); p++ {
			ix.partCols = append(ix.partCols, parts[p])
		}
	}
	return out, nil
}

func dataSpace(ix scriptIndex) string {
	if ix.spaceType == "PS" && len(ix.partCols) > 0 {
		return quoteName(ix.space) + "(" + strings.Join(ix.partCols, ", ") + ")"
	}
	return quoteName(ix.space)
}

// withOptions is the WITH (...) list SSMS writes for an index or key.
func withOptions(ix scriptIndex, constraint, seqKey bool) string {
	opts := []string{"PAD_INDEX = " + onOff(ix.padded), "STATISTICS_NORECOMPUTE = " + onOff(ix.noRecompute)}
	if !constraint {
		opts = append(opts, "SORT_IN_TEMPDB = OFF")
	}
	if ix.unique || constraint {
		opts = append(opts, "IGNORE_DUP_KEY = "+onOff(ix.ignoreDup))
	}
	if !constraint {
		opts = append(opts, "DROP_EXISTING = OFF", "ONLINE = OFF")
	}
	opts = append(opts, "ALLOW_ROW_LOCKS = "+onOff(ix.rowLocks), "ALLOW_PAGE_LOCKS = "+onOff(ix.pageLocks))
	if ix.fill != 0 && ix.fill != 100 {
		opts = append(opts, fmt.Sprintf("FILLFACTOR = %d", ix.fill))
	}
	if seqKey {
		opts = append(opts, "OPTIMIZE_FOR_SEQUENTIAL_KEY = "+onOff(ix.seqKey))
	}
	if ix.compression != "" && ix.compression != "NONE" {
		opts = append(opts, "DATA_COMPRESSION = "+ix.compression)
	}
	return "WITH (" + strings.Join(opts, ", ") + ")"
}

func clusteredWord(typ int) string {
	if typ == 1 {
		return "CLUSTERED"
	}
	return "NONCLUSTERED"
}

func keyList(keys []string) string { return "(\n\t" + strings.Join(keys, ",\n\t") + "\n)" }

func constraintDef(ix scriptIndex, seqKey bool) string {
	kind := "UNIQUE "
	if ix.pk {
		kind = "PRIMARY KEY "
	}
	return "CONSTRAINT " + quoteName(ix.name) + " " + kind + clusteredWord(ix.typ) + " \n" + keyList(ix.keys) +
		withOptions(ix, true, seqKey) + " ON " + dataSpace(ix)
}

func columnstoreOptions(ix scriptIndex) string {
	opt := fmt.Sprintf("WITH (DROP_EXISTING = OFF, COMPRESSION_DELAY = %d", ix.delay)
	if ix.compression == "COLUMNSTORE_ARCHIVE" {
		opt += ", DATA_COMPRESSION = COLUMNSTORE_ARCHIVE"
	}
	return opt + ")"
}

// inlineIndex is an index or key inside CREATE TABLE of a memory-optimized
// table or CREATE TYPE AS TABLE.
func inlineIndex(ix scriptIndex) string {
	switch ix.typ {
	case 5:
		return "CLUSTERED COLUMNSTORE"
	case 7:
		return "NONCLUSTERED HASH \n" + keyList(ix.keys) + fmt.Sprintf("WITH ( BUCKET_COUNT = %d)", ix.buckets)
	}
	d := clusteredWord(ix.typ) + " \n" + keyList(ix.keys)
	if len(ix.includes) > 0 {
		d += "\nINCLUDE(" + strings.Join(ix.includes, ",") + ") "
	}
	if ix.filter.Valid {
		d += "\nWHERE " + ix.filter.String
	}
	if ix.ignoreDup {
		d += "WITH (IGNORE_DUP_KEY = ON)"
	}
	return d
}

func indexDef(ix scriptIndex, table string, seqKey bool) string {
	switch ix.typ {
	case 5:
		return "CREATE CLUSTERED COLUMNSTORE INDEX " + quoteName(ix.name) + " ON " + table +
			" " + columnstoreOptions(ix) + " ON " + dataSpace(ix)
	case 6:
		d := "CREATE NONCLUSTERED COLUMNSTORE INDEX " + quoteName(ix.name) + " ON " + table + "\n" + keyList(ix.keys)
		if ix.filter.Valid {
			d += "\nWHERE " + ix.filter.String
		}
		return d + "\n" + columnstoreOptions(ix) + " ON " + dataSpace(ix)
	case 3:
		opts := fmt.Sprintf("WITH (PAD_INDEX = %s, STATISTICS_NORECOMPUTE = %s, SORT_IN_TEMPDB = OFF, DROP_EXISTING = OFF, ONLINE = OFF, ALLOW_ROW_LOCKS = %s, ALLOW_PAGE_LOCKS = %s)",
			onOff(ix.padded), onOff(ix.noRecompute), onOff(ix.rowLocks), onOff(ix.pageLocks))
		if !ix.xmlPrimary.Valid {
			return "CREATE PRIMARY XML INDEX " + quoteName(ix.name) + " ON " + table + "\n" + keyList(ix.keys) + opts
		}
		return "CREATE XML INDEX " + quoteName(ix.name) + " ON " + table + "\n" + keyList(ix.keys) +
			"\nUSING XML INDEX " + quoteName(ix.xmlPrimary.String) + " FOR " + ix.xmlSecondary.String + " " + opts
	case 1, 2:
	default:
		return "-- " + commentText(quoteName(ix.name)) + ": " + indexLabel(ix.typ, ix.unique, false, false) + " indexes are not scripted yet."
	}
	unique := ""
	if ix.unique {
		unique = "UNIQUE "
	}
	d := "CREATE " + unique + clusteredWord(ix.typ) + " INDEX " + quoteName(ix.name) + " ON " + table + "\n" + keyList(ix.keys)
	if len(ix.includes) > 0 {
		d += "\nINCLUDE(" + strings.Join(ix.includes, ",") + ") "
	}
	if ix.filter.Valid {
		d += "\nWHERE " + ix.filter.String
	}
	return d + "\n" + withOptions(ix, false, seqKey) + " ON " + dataSpace(ix)
}

func (s *server) scriptDefaults(ctx context.Context, w *scriptWriter, db string, id int64, table string) error {
	rows, err := s.query(ctx, db, `
SELECT dc.name, dc.definition, c.name FROM {db}.sys.default_constraints AS dc
JOIN {db}.sys.columns AS c ON c.object_id = dc.parent_object_id AND c.column_id = dc.parent_column_id
WHERE dc.parent_object_id = @p1 ORDER BY c.column_id`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name, def, col string
		if err := rows.Scan(&name, &def, &col); err != nil {
			return err
		}
		w.line("ALTER TABLE " + table + " ADD  CONSTRAINT " + quoteName(name) + "  DEFAULT " + def + " FOR " + quoteName(col))
		w.goSep()
	}
	return serverErrorOrNil(rows.Err())
}

func (s *server) scriptForeignKeys(ctx context.Context, w *scriptWriter, db string, id int64, table string) error {
	rows, err := s.query(ctx, db, `
SELECT fk.object_id, fk.name, rs.name, ro.name, fk.is_not_trusted, fk.is_disabled, fk.is_not_for_replication,
  fk.delete_referential_action_desc, fk.update_referential_action_desc
FROM {db}.sys.foreign_keys AS fk
JOIN {db}.sys.objects AS ro ON ro.object_id = fk.referenced_object_id
JOIN {db}.sys.schemas AS rs ON rs.schema_id = ro.schema_id
WHERE fk.parent_object_id = @p1 ORDER BY fk.name`, id)
	if err != nil {
		return err
	}
	type fk struct {
		id                        int64
		name, rschema, rtable     string
		notTrusted, disabled, nfr bool
		onDelete, onUpdate        string
		cols, rcols               []string
	}
	var fks []fk
	for rows.Next() {
		var f fk
		if err := rows.Scan(&f.id, &f.name, &f.rschema, &f.rtable, &f.notTrusted, &f.disabled, &f.nfr, &f.onDelete, &f.onUpdate); err != nil {
			rows.Close()
			return err
		}
		fks = append(fks, f)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return serverError(err)
	}
	for i := range fks {
		cr, err := s.query(ctx, db, `
SELECT pc.name, rc.name FROM {db}.sys.foreign_key_columns AS k
JOIN {db}.sys.columns AS pc ON pc.object_id = k.parent_object_id AND pc.column_id = k.parent_column_id
JOIN {db}.sys.columns AS rc ON rc.object_id = k.referenced_object_id AND rc.column_id = k.referenced_column_id
WHERE k.constraint_object_id = @p1 ORDER BY k.constraint_column_id`, fks[i].id)
		if err != nil {
			return err
		}
		for cr.Next() {
			var p, r string
			if err := cr.Scan(&p, &r); err != nil {
				cr.Close()
				return err
			}
			fks[i].cols = append(fks[i].cols, quoteName(p))
			fks[i].rcols = append(fks[i].rcols, quoteName(r))
		}
		cr.Close()
		if err := cr.Err(); err != nil {
			return serverError(err)
		}
	}
	for _, f := range fks {
		check := "CHECK"
		if f.notTrusted {
			check = "NOCHECK"
		}
		w.line("ALTER TABLE " + table + "  WITH " + check + " ADD  CONSTRAINT " + quoteName(f.name) + " FOREIGN KEY(" + strings.Join(f.cols, ", ") + ")")
		w.line("REFERENCES " + twoPart(f.rschema, f.rtable) + " (" + strings.Join(f.rcols, ", ") + ")")
		if f.onUpdate != "NO_ACTION" {
			w.line("ON UPDATE " + strings.ReplaceAll(f.onUpdate, "_", " "))
		}
		if f.onDelete != "NO_ACTION" {
			w.line("ON DELETE " + strings.ReplaceAll(f.onDelete, "_", " "))
		}
		if f.nfr {
			w.line("NOT FOR REPLICATION ")
		}
		w.goSep()
		state := "CHECK"
		if f.disabled {
			state = "NOCHECK"
		}
		w.line("ALTER TABLE " + table + " " + state + " CONSTRAINT " + quoteName(f.name))
		w.goSep()
	}
	return nil
}

func (s *server) scriptChecks(ctx context.Context, w *scriptWriter, db string, id int64, table string) error {
	rows, err := s.query(ctx, db, `
SELECT name, definition, is_not_trusted, is_disabled, is_not_for_replication
FROM {db}.sys.check_constraints WHERE parent_object_id = @p1 ORDER BY name`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var name, def string
		var notTrusted, disabled, nfr bool
		if err := rows.Scan(&name, &def, &notTrusted, &disabled, &nfr); err != nil {
			return err
		}
		check, state, repl := "CHECK", "CHECK", ""
		if notTrusted {
			check = "NOCHECK"
		}
		if disabled {
			state = "NOCHECK"
		}
		if nfr {
			repl = "NOT FOR REPLICATION "
		}
		w.line("ALTER TABLE " + table + "  WITH " + check + " ADD  CONSTRAINT " + quoteName(name) + " CHECK  " + repl + "(" + def + ")")
		w.goSep()
		w.line("ALTER TABLE " + table + " " + state + " CONSTRAINT " + quoteName(name))
		w.goSep()
	}
	return serverErrorOrNil(rows.Err())
}

func (s *server) scriptTriggers(ctx context.Context, w *scriptWriter, db string, id int64, table string, view bool) error {
	rows, err := s.query(ctx, db, `
SELECT tr.object_id, sc.name, tr.name, tr.is_disabled FROM {db}.sys.triggers AS tr
JOIN {db}.sys.objects AS o ON o.object_id = tr.object_id JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
WHERE tr.parent_id = @p1 ORDER BY tr.name`, id)
	if err != nil {
		return err
	}
	type trig struct {
		id           int64
		schema, name string
		disabled     bool
	}
	var trs []trig
	for rows.Next() {
		var t trig
		if err := rows.Scan(&t.id, &t.schema, &t.name, &t.disabled); err != nil {
			rows.Close()
			return err
		}
		trs = append(trs, t)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return serverError(err)
	}
	for _, t := range trs {
		if err := s.scriptModule(ctx, w, db, t.id, "Trigger", t.schema, t.name, false); err != nil {
			return err
		}
		state := "ENABLE"
		if t.disabled {
			state = "DISABLE"
		}
		if view { // ALTER TABLE does not take a view
			w.line(state + " TRIGGER " + twoPart(t.schema, t.name) + " ON " + table)
		} else {
			w.line("ALTER TABLE " + table + " " + state + " TRIGGER " + quoteName(t.name))
		}
		w.goSep()
	}
	return s.each(ctx, db, `
SELECT QUOTENAME(OBJECT_SCHEMA_NAME(tr.object_id, DB_ID(@p2))) + N'.' + QUOTENAME(tr.name), e.type_desc, CASE WHEN e.is_first = 1 THEN N'First' ELSE N'Last' END
FROM {db}.sys.triggers AS tr JOIN {db}.sys.trigger_events AS e ON e.object_id = tr.object_id
WHERE tr.parent_id = @p1 AND (e.is_first = 1 OR e.is_last = 1) ORDER BY 1, 2`, []any{id, db}, func(scan func(...any) error) error {
		var name, event, order string
		if err := scan(&name, &event, &order); err != nil {
			return err
		}
		w.line("EXEC sp_settriggerorder @triggername=" + nstr(name) + ", @order=" + nstr(order) + ", @stmttype=" + nstr(event))
		w.goSep()
		return nil
	})
}

// scriptExtendedProperties writes the properties of the object (level1 is
// TABLE, VIEW, PROCEDURE ...), its columns, parameters, indexes, constraints
// and triggers.
func (s *server) scriptExtendedProperties(ctx context.Context, w *scriptWriter, db string, id int64, schema, level1, name string) error {
	rows, err := s.query(ctx, db, `
SELECT ep.name, CAST(ep.value AS nvarchar(max)), N'', N'', 0 AS ord, 0 AS sub
FROM {db}.sys.extended_properties AS ep WHERE ep.class = 1 AND ep.major_id = @p1 AND ep.minor_id = 0
UNION ALL
SELECT ep.name, CAST(ep.value AS nvarchar(max)), N'COLUMN', c.name, 1, c.column_id
FROM {db}.sys.extended_properties AS ep JOIN {db}.sys.columns AS c ON c.object_id = ep.major_id AND c.column_id = ep.minor_id
WHERE ep.class = 1 AND ep.major_id = @p1 AND ep.minor_id > 0
UNION ALL
SELECT ep.name, CAST(ep.value AS nvarchar(max)), N'INDEX', i.name, 2, i.index_id
FROM {db}.sys.extended_properties AS ep JOIN {db}.sys.indexes AS i ON i.object_id = ep.major_id AND i.index_id = ep.minor_id
WHERE ep.class = 7 AND ep.major_id = @p1
UNION ALL
SELECT ep.name, CAST(ep.value AS nvarchar(max)), N'PARAMETER', p.name, 2, p.parameter_id
FROM {db}.sys.extended_properties AS ep JOIN {db}.sys.parameters AS p ON p.object_id = ep.major_id AND p.parameter_id = ep.minor_id
WHERE ep.class = 2 AND ep.major_id = @p1
UNION ALL
SELECT ep.name, CAST(ep.value AS nvarchar(max)), CASE WHEN o.type = 'TR' THEN N'TRIGGER' ELSE N'CONSTRAINT' END, o.name, 3, 0
FROM {db}.sys.extended_properties AS ep JOIN {db}.sys.objects AS o ON o.object_id = ep.major_id
WHERE ep.class = 1 AND ep.minor_id = 0 AND o.parent_object_id = @p1
ORDER BY ord, sub, 1`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var pname, kind, child string
		var value sql.NullString
		var ord, sub int
		if err := rows.Scan(&pname, &value, &kind, &child, &ord, &sub); err != nil {
			return err
		}
		stmt := "EXEC sys.sp_addextendedproperty @name=" + nstr(pname) + ", @value=" + nstr(value.String) +
			" , @level0type=N'SCHEMA',@level0name=" + nstr(schema) + ", @level1type=" + nstr(level1) + ",@level1name=" + nstr(name)
		if kind != "" {
			stmt += ", @level2type=" + nstr(kind) + ",@level2name=" + nstr(child)
		}
		w.line(stmt)
		w.goSep()
	}
	return serverErrorOrNil(rows.Err())
}
