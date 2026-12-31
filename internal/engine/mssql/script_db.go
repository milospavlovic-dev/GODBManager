package mssql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"

	"godbmanager/internal/engine"
)

// The script of a whole database (ADR-0018): the database itself, then
// everything in it in an order that runs in an empty database. What cannot
// be scripted is listed, never left out silently.

// each runs a query and calls fn for every row. fn must not run queries:
// the catalog pool is small.
func (s *server) each(ctx context.Context, db, text string, args []any, fn func(scan func(...any) error) error) error {
	rows, err := s.query(ctx, db, text, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		if err := fn(rows.Scan); err != nil {
			return serverError(err)
		}
	}
	return serverErrorOrNil(rows.Err())
}

// ---- the database itself ----

// scriptDatabase writes Script Database as CREATE, DROP or both. CREATE is
// the database with everything in it.
func (s *server) scriptDatabase(ctx context.Context, db, kind string) (string, error) {
	switch kind {
	case engine.ScriptDrop:
		w := &scriptWriter{db: db, date: scriptNow().Format("1/2/2006 3:04:05 PM")}
		w.line("USE [master]")
		w.goSep()
		w.dropDatabase(db)
		return w.String(), nil
	case engine.ScriptCreate, engine.ScriptDropCreate:
		out, err := s.GenerateScript(ctx, db, engine.DatabaseScriptOptions{Create: true, Security: true, Drop: kind == engine.ScriptDropCreate}, nil)
		if err != nil {
			return "", err
		}
		return out.Text, nil
	}
	return "", fmt.Errorf("unknown script kind %q", kind)
}

func (w *scriptWriter) dropDatabase(name string) {
	w.header("Database", quoteName(name))
	w.line("DROP DATABASE " + quoteName(name))
	w.goSep()
}

// scriptCreateDatabase writes CREATE DATABASE and its options, under the
// name target. The returned tail must run last: a read-only database or
// filegroup accepts no more objects.
func (s *server) scriptCreateDatabase(ctx context.Context, w *scriptWriter, db, target string) (tail string, err error) {
	type file struct {
		name, path, group, gtype string
		typ, size, maxSize, grow int64
		pct, def, readOnly       bool
	}
	var files []file
	err = s.each(ctx, db, `
SELECT f.name, f.physical_name, ISNULL(g.name, N''), ISNULL(g.type, ''), f.type, f.size, f.max_size, f.growth, f.is_percent_growth,
  ISNULL(g.is_default, 0), ISNULL(fg.is_read_only, 0)
FROM {db}.sys.database_files AS f
LEFT JOIN {db}.sys.data_spaces AS g ON g.data_space_id = f.data_space_id AND f.type <> 1
LEFT JOIN {db}.sys.filegroups AS fg ON fg.data_space_id = g.data_space_id
WHERE f.type IN (0, 1, 2)
ORDER BY f.type, f.data_space_id, f.file_id`, nil, func(scan func(...any) error) error {
		var f file
		err := scan(&f.name, &f.path, &f.group, &f.gtype, &f.typ, &f.size, &f.maxSize, &f.grow, &f.pct, &f.def, &f.readOnly)
		files = append(files, f)
		return err
	})
	if err != nil {
		return "", err
	}
	if len(files) == 0 {
		return "", errors.New("you have no permission to see the files of the database")
	}
	filePath := func(f file) string {
		if target == db {
			return f.path
		}
		// Another name: files beside the old ones, that cannot collide.
		dir, base := f.path, ""
		if i := strings.LastIndexAny(f.path, `/\`); i >= 0 {
			dir, base = f.path[:i+1], f.path[i+1:]
		}
		ext := path.Ext(base)
		if f.typ == 2 {
			ext = ""
		}
		return dir + strings.Map(func(r rune) rune {
			if strings.ContainsRune(`\/:*?"<>|`, r) {
				return '_'
			}
			return r
		}, target+"_"+f.name) + ext
	}
	fileDef := func(f file) string {
		d := "( NAME = " + nstr(f.name) + ", FILENAME = " + nstr(filePath(f))
		if f.typ != 2 {
			d += " , SIZE = " + pages(f.size)
		}
		if f.maxSize == -1 {
			d += " , MAXSIZE = UNLIMITED"
		} else if f.maxSize > 0 {
			d += " , MAXSIZE = " + pages(f.maxSize)
		}
		switch {
		case f.typ == 2:
		case f.pct:
			d += fmt.Sprintf(" , FILEGROWTH = %d%%", f.grow)
		default:
			d += " , FILEGROWTH = " + pages(f.grow)
		}
		return d + " )"
	}
	name := quoteName(target)
	var data, logs []string
	group := ""
	var end scriptWriter
	defaultGroup := ""
	for _, f := range files {
		if f.typ == 1 {
			logs = append(logs, fileDef(f))
			continue
		}
		head := ""
		if f.group != group {
			group = f.group
			head = " FILEGROUP " + quoteName(f.group)
			switch {
			case f.group == "PRIMARY":
				head = " PRIMARY"
			case f.gtype == "FX":
				head += " CONTAINS MEMORY_OPTIMIZED_DATA"
			case f.gtype == "FD":
				head += " CONTAINS FILESTREAM"
			}
			head += " \n"
			if f.def && f.gtype == "FG" && f.group != "PRIMARY" {
				defaultGroup = f.group
			}
			if f.readOnly {
				end.line("ALTER DATABASE " + name + " MODIFY FILEGROUP " + quoteName(f.group) + " READ_ONLY")
				end.goSep()
			}
		}
		data = append(data, head+fileDef(f))
	}

	var o struct {
		collation, recovery, verify, cursor, access, snapshot string
		durability                                            string
		level, containment, target                            int
		on                                                    [20]bool
	}
	flags := []struct{ column, option string }{
		{"is_ansi_null_default_on", "ANSI_NULL_DEFAULT"}, {"is_ansi_nulls_on", "ANSI_NULLS"}, {"is_ansi_padding_on", "ANSI_PADDING"},
		{"is_ansi_warnings_on", "ANSI_WARNINGS"}, {"is_arithabort_on", "ARITHABORT"}, {"is_auto_close_on", "AUTO_CLOSE"},
		{"is_auto_shrink_on", "AUTO_SHRINK"}, {"is_auto_create_stats_on", "AUTO_CREATE_STATISTICS"}, {"is_auto_update_stats_on", "AUTO_UPDATE_STATISTICS"},
		{"is_auto_update_stats_async_on", "AUTO_UPDATE_STATISTICS_ASYNC"}, {"is_cursor_close_on_commit_on", "CURSOR_CLOSE_ON_COMMIT"},
		{"is_concat_null_yields_null_on", "CONCAT_NULL_YIELDS_NULL"}, {"is_numeric_roundabort_on", "NUMERIC_ROUNDABORT"},
		{"is_quoted_identifier_on", "QUOTED_IDENTIFIER"}, {"is_recursive_triggers_on", "RECURSIVE_TRIGGERS"},
		{"is_date_correlation_on", "DATE_CORRELATION_OPTIMIZATION"}, {"is_read_committed_snapshot_on", "READ_COMMITTED_SNAPSHOT"},
		{"is_memory_optimized_elevate_to_snapshot_on", "MEMORY_OPTIMIZED_ELEVATE_TO_SNAPSHOT"},
	}
	var forced, trustworthy, chaining, broker, queryStore, readOnly bool
	cols := ""
	dest := []any{&o.collation, &o.level, &o.containment, &o.recovery, &o.verify, &o.cursor, &o.access, &o.snapshot, &o.target, &o.durability,
		&forced, &trustworthy, &chaining, &broker, &queryStore, &readOnly}
	for i, f := range flags {
		cols += ", ISNULL(" + f.column + ", 0)"
		dest = append(dest, &o.on[i])
	}
	found := false
	err = s.each(ctx, "", `
SELECT ISNULL(collation_name, N''), compatibility_level, containment, recovery_model_desc, page_verify_option_desc,
  CASE WHEN is_local_cursor_default = 1 THEN 'LOCAL' ELSE 'GLOBAL' END, user_access_desc, snapshot_isolation_state_desc,
  ISNULL(target_recovery_time_in_seconds, 0), ISNULL(delayed_durability_desc, 'DISABLED'), is_parameterization_forced,
  is_trustworthy_on, is_db_chaining_on, is_broker_enabled, is_query_store_on, is_read_only`+cols+`
FROM sys.databases WHERE name = @p1`, []any{db}, func(scan func(...any) error) error { found = true; return scan(dest...) })
	if err != nil {
		return "", err
	}
	if !found {
		return "", errors.New("the database no longer exists")
	}

	w.header("Database", name)
	w.line("CREATE DATABASE " + name)
	if o.containment == 1 {
		w.line(" CONTAINMENT = PARTIAL")
	}
	w.line(" ON " + strings.Join(data, ", \n"))
	if len(logs) > 0 {
		w.line(" LOG ON \n" + strings.Join(logs, ", \n"))
	}
	if o.collation != "" {
		w.line(" COLLATE " + o.collation)
	}
	w.goSep()
	set := func(opt string) {
		w.line("ALTER DATABASE " + name + " SET " + opt)
		w.goSep()
	}
	set(fmt.Sprintf("COMPATIBILITY_LEVEL = %d", o.level))
	if defaultGroup != "" {
		w.line("ALTER DATABASE " + name + " MODIFY FILEGROUP " + quoteName(defaultGroup) + " DEFAULT")
		w.goSep()
	}
	for i, f := range flags {
		eq := " "
		if strings.HasPrefix(f.option, "MEMORY") {
			if !o.on[i] {
				continue
			}
			eq = " = "
		}
		set(f.option + eq + onOff(o.on[i]))
	}
	set("CURSOR_DEFAULT  " + o.cursor)
	set("PARAMETERIZATION " + map[bool]string{true: "FORCED", false: "SIMPLE"}[forced])
	set("ALLOW_SNAPSHOT_ISOLATION " + onOff(o.snapshot == "ON"))
	set("RECOVERY " + o.recovery)
	set("PAGE_VERIFY " + o.verify)
	set(fmt.Sprintf("TARGET_RECOVERY_TIME = %d SECONDS", o.target))
	set("DELAYED_DURABILITY = " + o.durability)
	set(map[bool]string{true: "ENABLE_BROKER", false: "DISABLE_BROKER"}[broker])
	if trustworthy { // these two need sysadmin, so only when they differ from the default
		set("TRUSTWORTHY ON")
	}
	if chaining {
		set("DB_CHAINING ON")
	}
	if !queryStore {
		set("QUERY_STORE = OFF") // SQL Server 2022 turns it on in new databases
	} else {
		err := s.each(ctx, db, `
SELECT desired_state_desc, stale_query_threshold_days, flush_interval_seconds, interval_length_minutes, max_storage_size_mb,
  query_capture_mode_desc, size_based_cleanup_mode_desc, max_plans_per_query, wait_stats_capture_mode_desc
FROM {db}.sys.database_query_store_options`, nil, func(scan func(...any) error) error {
			var state, capture, cleanup, waits string
			var stale, flush, interval, size, plans int64
			if err := scan(&state, &stale, &flush, &interval, &size, &capture, &cleanup, &plans, &waits); err != nil {
				return err
			}
			if capture == "CUSTOM" {
				capture = "AUTO"
			}
			if state != "OFF" {
				set(fmt.Sprintf("QUERY_STORE = ON (OPERATION_MODE = %s, CLEANUP_POLICY = (STALE_QUERY_THRESHOLD_DAYS = %d), DATA_FLUSH_INTERVAL_SECONDS = %d, INTERVAL_LENGTH_MINUTES = %d, MAX_STORAGE_SIZE_MB = %d, QUERY_CAPTURE_MODE = %s, SIZE_BASED_CLEANUP_MODE = %s, MAX_PLANS_PER_QUERY = %d, WAIT_STATS_CAPTURE_MODE = %s)",
					state, stale, flush, interval, size, capture, cleanup, plans, waits))
			}
			return nil
		})
		if err != nil {
			return "", err
		}
	}
	if readOnly {
		end.line("ALTER DATABASE " + name + " SET READ_ONLY")
		end.goSep()
	}
	if o.access != "MULTI_USER" {
		end.line("ALTER DATABASE " + name + " SET " + o.access)
		end.goSep()
	}
	return end.String(), nil
}

// pages is a size in 8 KB pages as CREATE DATABASE takes it; numbers must
// fit in an int.
func pages(n int64) string {
	if n%128 == 0 && n > 0 {
		return fmt.Sprintf("%dMB", n/128)
	}
	return fmt.Sprintf("%dKB", n*8)
}

// ---- everything in it ----

// GenerateScript implements engine.DatabaseScripter.
func (s *server) GenerateScript(ctx context.Context, db string, opt engine.DatabaseScriptOptions, progress func(done, total int)) (*engine.DatabaseScript, error) {
	if db == "" {
		return nil, errors.New("no database")
	}
	target := opt.Name
	if target == "" {
		target = db
	}
	if len([]rune(target)) > 128 || strings.ContainsAny(target, "\r\n\x00") {
		return nil, errors.New("the new database name is not valid")
	}
	g := &dbScript{s: s, ctx: ctx, db: db, date: scriptNow().Format("1/2/2006 3:04:05 PM"), security: opt.Security, out: &engine.DatabaseScript{}}
	body, tail := g.writer(), ""
	if opt.Create {
		body.line("USE [master]")
		body.goSep()
		if opt.Drop {
			body.dropDatabase(target)
		}
		body.line("-- Do nothing when the database exists already.")
		body.line("IF DB_ID(" + nstr(target) + ") IS NOT NULL\nBEGIN\n    RAISERROR(N'The database already exists. Nothing is executed; ignore the errors that follow.', 16, 1);\n    SET NOEXEC ON;\nEND")
		body.goSep()
		var err error
		if tail, err = s.scriptCreateDatabase(ctx, body, db, target); err != nil {
			return nil, err
		}
	}
	body.line("USE " + quoteName(target))
	body.goSep()
	// Without this a failed USE would create everything in master.
	body.line("-- Stop here when the database could not be opened.")
	body.line("IF DB_NAME() <> " + nstr(target) + "\nBEGIN\n    RAISERROR(N'The database is not available. Nothing more is executed; ignore the errors that follow.', 16, 1);\n    SET NOEXEC ON;\nEND")
	body.goSep()
	if err := g.objects(body, progress); err != nil {
		return nil, err
	}
	if tail != "" {
		body.line("USE [master]")
		body.goSep()
		body.WriteString(tail)
	}
	body.line("SET NOEXEC OFF")
	body.goSep()
	top := g.writer()
	top.line("-- Script of the database " + commentText(quoteName(db)) + ", " + g.date + ". It contains the structure, not the rows.")
	if !opt.Security {
		top.line("-- Users, roles and permissions were left out.")
	}
	sort.Strings(g.out.Missing)
	if len(g.out.Missing) > 0 {
		top.line("--\n-- NOT IN THIS SCRIPT:")
		for _, m := range g.out.Missing {
			top.line("--   " + commentText(m))
		}
	}
	top.line("")
	g.out.Text = top.String() + body.String()
	return g.out, nil
}

type dbScript struct {
	s        *server
	ctx      context.Context
	db, date string
	security bool
	mu       sync.Mutex
	out      *engine.DatabaseScript
}

func (g *dbScript) writer() *scriptWriter { return &scriptWriter{db: g.db, date: g.date} }

func (g *dbScript) missing(what string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.out.Missing = append(g.out.Missing, what)
}

func (g *dbScript) each(text string, fn func(scan func(...any) error) error) error {
	return g.s.each(g.ctx, g.db, text, nil, fn)
}

// statements reads rows of strings and writes line(row) for each, GO after it.
func (g *dbScript) statements(w *scriptWriter, n int, text string, stmt func(v []string) string) error {
	return g.each(text, func(scan func(...any) error) error {
		v := make([]string, n)
		dest := make([]any, n)
		for i := range v {
			dest[i] = &v[i]
		}
		if err := scan(dest...); err != nil {
			return err
		}
		if st := stmt(v); st != "" {
			w.line(st)
			w.goSep()
		}
		return nil
	})
}

// dbNode is one table or module, scripted in steps.
type dbNode struct {
	scriptObject
	history int64 // the history table, which must exist first
	core    string
	late    string // defaults and checks: they may call functions
	fks     string
	trig    string
	props   string
	failed  bool
}

func (g *dbScript) objects(w *scriptWriter, progress func(done, total int)) error {
	if err := g.listUnsupported(); err != nil {
		return err
	}
	steps := []func(*scriptWriter) error{}
	if g.security {
		steps = append(steps, g.principals)
	}
	steps = append(steps, g.schemas, g.fulltextCatalogs, g.xmlCollections, g.partitions, g.types, g.sequences, g.synonyms, g.tableTypes)
	for _, f := range steps {
		if err := f(w); err != nil {
			return err
		}
	}

	nodes, err := g.nodes()
	if err != nil {
		return err
	}
	if err := g.scriptNodes(nodes, progress); err != nil {
		return err
	}
	if err := g.fulltextIndexes(nodes); err != nil {
		return err
	}
	order, err := g.order(nodes)
	if err != nil {
		return err
	}
	g.out.Objects = 0
	for _, n := range order {
		w.WriteString(n.core)
		if !n.failed {
			g.out.Objects++
		}
	}
	for _, part := range []func(*dbNode) string{
		func(n *dbNode) string { return n.late },
		func(n *dbNode) string { return n.fks },
	} {
		for _, n := range order {
			w.WriteString(part(n))
		}
	}
	for _, n := range order {
		w.WriteString(n.trig)
	}
	if err := g.securityPolicies(w); err != nil {
		return err
	}
	for _, n := range order {
		w.WriteString(n.props)
	}
	if err := g.otherProperties(w); err != nil {
		return err
	}
	if g.security {
		if err := g.permissions(w); err != nil {
			return err
		}
	}
	return g.databaseTriggers(w) // last: they fire on DDL
}

func (g *dbScript) nodes() ([]*dbNode, error) {
	var out []*dbNode
	err := g.each(`
SELECT o.object_id, sc.name, o.name, RTRIM(o.type), ISNULL(t.history_table_id, 0)
FROM {db}.sys.objects AS o JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
LEFT JOIN {db}.sys.tables AS t ON t.object_id = o.object_id
WHERE o.is_ms_shipped = 0 AND o.type IN ('U', 'V', 'P', 'FN', 'IF', 'TF')
ORDER BY CASE o.type WHEN 'U' THEN 0 WHEN 'FN' THEN 1 WHEN 'IF' THEN 1 WHEN 'TF' THEN 1 WHEN 'V' THEN 2 ELSE 3 END, sc.name, o.name`,
		func(scan func(...any) error) error {
			n := &dbNode{}
			err := scan(&n.id, &n.schema, &n.name, &n.typ, &n.history)
			out = append(out, n)
			return err
		})
	return out, err
}

// scriptNodes writes the parts of every object, a few at a time.
func (g *dbScript) scriptNodes(nodes []*dbNode, progress func(done, total int)) error {
	ctx, cancel := context.WithCancel(g.ctx)
	defer cancel()
	work := make(chan *dbNode)
	var wg sync.WaitGroup
	var mu sync.Mutex
	done := 0
	for range 3 { // the catalog pool has 4 connections; one stays for Object Explorer
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range work {
				if err := g.scriptNode(ctx, n); err != nil {
					h, _ := n.class()
					n.core, n.late, n.fks, n.trig, n.props, n.failed = "", "", "", "", "", true
					g.missing(h + " " + n.target() + ": " + err.Error())
				}
				mu.Lock()
				done++
				if progress != nil {
					progress(done, len(nodes))
				}
				mu.Unlock()
			}
		}()
	}
feed:
	for _, n := range nodes {
		select {
		case work <- n:
		case <-ctx.Done():
			break feed
		}
	}
	close(work)
	wg.Wait()
	return g.ctx.Err()
}

func (g *dbScript) scriptNode(ctx context.Context, n *dbNode) error {
	s, db := g.s, g.db
	part := func(dst *string, f func(w *scriptWriter) error) error {
		w := g.writer()
		err := f(w)
		*dst = w.String()
		return err
	}
	header, ddl := n.class()
	target := n.target()
	var err error
	if n.typ == "U" {
		err = errors.Join(
			part(&n.core, func(w *scriptWriter) error {
				if err := s.scriptTableCore(ctx, w, db, n.id, n.schema, n.name); err != nil {
					return err
				}
				return s.scriptStatistics(ctx, w, db, n.id, target)
			}),
			part(&n.late, func(w *scriptWriter) error {
				if err := s.scriptDefaults(ctx, w, db, n.id, target); err != nil {
					return err
				}
				return s.scriptChecks(ctx, w, db, n.id, target)
			}),
			part(&n.fks, func(w *scriptWriter) error { return s.scriptForeignKeys(ctx, w, db, n.id, target) }))
	} else {
		err = part(&n.core, func(w *scriptWriter) error {
			if err := s.scriptModule(ctx, w, db, n.id, header, n.schema, n.name, false); err != nil {
				return err
			}
			if n.typ != "V" {
				return nil
			}
			if err := s.scriptIndexes(ctx, w, db, n.id, target); err != nil {
				return err
			}
			return s.scriptStatistics(ctx, w, db, n.id, target)
		})
	}
	if err != nil {
		return err
	}
	if n.typ == "U" || n.typ == "V" {
		// An encrypted trigger must not take the table with it.
		if err := part(&n.trig, func(w *scriptWriter) error { return s.scriptTriggers(ctx, w, db, n.id, target, n.typ == "V") }); err != nil {
			g.missing("Triggers of " + target + ": " + err.Error())
		}
	}
	return part(&n.props, func(w *scriptWriter) error {
		return s.scriptExtendedProperties(ctx, w, db, n.id, n.schema, ddl, n.name)
	})
}

// scriptStatistics writes the statistics that someone made. SQL Server makes
// those of indexes, and the automatic ones, itself.
func (s *server) scriptStatistics(ctx context.Context, w *scriptWriter, db string, id int64, target string) error {
	type stat struct {
		name, filter             string
		noRecompute, incremental bool
		cols                     []string
	}
	var stats []*stat
	last := -1
	err := s.each(ctx, db, `
SELECT st.stats_id, st.name, ISNULL(st.filter_definition, N''), st.no_recompute, ISNULL(st.is_incremental, 0), c.name
FROM {db}.sys.stats AS st
JOIN {db}.sys.stats_columns AS sc ON sc.object_id = st.object_id AND sc.stats_id = st.stats_id
JOIN {db}.sys.columns AS c ON c.object_id = sc.object_id AND c.column_id = sc.column_id
WHERE st.object_id = @p1 AND st.user_created = 1 AND st.is_temporary = 0
ORDER BY st.name, st.stats_id, sc.stats_column_id`, []any{id}, func(scan func(...any) error) error {
		var x stat
		var n int
		var col string
		if err := scan(&n, &x.name, &x.filter, &x.noRecompute, &x.incremental, &col); err != nil {
			return err
		}
		if n != last {
			last = n
			stats = append(stats, &x)
		}
		cur := stats[len(stats)-1]
		cur.cols = append(cur.cols, quoteName(col))
		return nil
	})
	if err != nil || len(stats) == 0 {
		return err
	}
	w.indexSettings() // for computed columns, filters and indexed views
	for _, x := range stats {
		text := "CREATE STATISTICS " + quoteName(x.name) + " ON " + target + "(" + strings.Join(x.cols, ", ") + ")"
		if x.filter != "" {
			text += "\nWHERE " + x.filter
		}
		var with []string
		if x.noRecompute {
			with = append(with, "NORECOMPUTE")
		}
		if x.incremental {
			with = append(with, "INCREMENTAL = ON")
		}
		if len(with) > 0 {
			text += "\nWITH " + strings.Join(with, ", ")
		}
		w.line(text)
		w.goSep()
	}
	return nil
}

// order puts every object after the ones it uses. Tables come first when
// nothing says otherwise. A cycle (procedures calling each other) is broken
// anywhere: SQL Server resolves those names when they run.
func (g *dbScript) order(nodes []*dbNode) ([]*dbNode, error) {
	byID := map[int64]*dbNode{}
	uses := map[int64][]int64{}
	for _, n := range nodes {
		byID[n.id] = n
		if n.history != 0 {
			uses[n.id] = append(uses[n.id], n.history)
		}
	}
	// A name without a schema has no referenced_id: look in the schema of
	// the object, then in dbo.
	err := g.each(`
SELECT DISTINCT d.referencing_id, COALESCE(d.referenced_id, own.object_id, dbo.object_id)
FROM {db}.sys.sql_expression_dependencies AS d
JOIN {db}.sys.objects AS o ON o.object_id = d.referencing_id
LEFT JOIN {db}.sys.objects AS own ON d.referenced_id IS NULL AND own.schema_id = o.schema_id AND own.name = d.referenced_entity_name
LEFT JOIN {db}.sys.objects AS dbo ON d.referenced_id IS NULL AND dbo.schema_id = 1 AND dbo.name = d.referenced_entity_name
WHERE d.referencing_class = 1 AND d.referenced_class = 1 AND d.referenced_server_name IS NULL AND d.referenced_database_name IS NULL
  AND COALESCE(d.referenced_id, own.object_id, dbo.object_id) IS NOT NULL
ORDER BY 1, 2`, func(scan func(...any) error) error {
		var a, b int64
		err := scan(&a, &b)
		uses[a] = append(uses[a], b)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]*dbNode, 0, len(nodes))
	seen := map[int64]bool{}
	var visit func(n *dbNode)
	visit = func(n *dbNode) {
		if seen[n.id] {
			return
		}
		seen[n.id] = true
		for _, id := range uses[n.id] {
			if m := byID[id]; m != nil {
				visit(m)
			}
		}
		out = append(out, n)
	}
	for _, n := range nodes {
		visit(n)
	}
	return out, nil
}

// ---- what is not a table or a module ----

func (g *dbScript) schemas(w *scriptWriter) error {
	return g.statements(w, 2, `
SELECT sc.name, ISNULL(p.name, N'dbo') FROM {db}.sys.schemas AS sc LEFT JOIN {db}.sys.database_principals AS p ON p.principal_id = sc.principal_id
WHERE sc.schema_id BETWEEN 5 AND 16383 ORDER BY sc.name`, func(v []string) string {
		if g.security && v[1] != "dbo" {
			return "CREATE SCHEMA " + quoteName(v[0]) + " AUTHORIZATION " + quoteName(v[1])
		}
		return "CREATE SCHEMA " + quoteName(v[0])
	})
}

func (g *dbScript) xmlCollections(w *scriptWriter) error {
	type coll struct{ schema, name string }
	var all []coll
	err := g.each(`
SELECT sc.name, x.name FROM {db}.sys.xml_schema_collections AS x JOIN {db}.sys.schemas AS sc ON sc.schema_id = x.schema_id
WHERE x.schema_id <> 4 ORDER BY sc.name, x.name`, func(scan func(...any) error) error {
		var c coll
		err := scan(&c.schema, &c.name)
		all = append(all, c)
		return err
	})
	if err != nil {
		return err
	}
	for _, c := range all {
		inner := "SELECT CAST(XML_SCHEMA_NAMESPACE(" + nstr(c.schema) + ", " + nstr(c.name) + ") AS nvarchar(max))"
		var text sql.NullString
		if err := g.each("EXEC {db}.sys.sp_executesql "+nstr(inner), func(scan func(...any) error) error { return scan(&text) }); err != nil {
			return err
		}
		if !text.Valid {
			g.missing("XML schema collection " + twoPart(c.schema, c.name) + ": no permission to see its definition")
			continue
		}
		w.header("XmlSchemaCollection", twoPart(c.schema, c.name))
		w.line("CREATE XML SCHEMA COLLECTION " + twoPart(c.schema, c.name) + " AS " + nstr(text.String))
		w.goSep()
	}
	return nil
}

func (g *dbScript) partitions(w *scriptWriter) error {
	type fn struct {
		scriptColumn
		right  bool
		values []string
	}
	var fns []*fn
	byID := map[int]*fn{}
	err := g.each(`
SELECT f.function_id, f.name, f.boundary_value_on_right, t.name, p.max_length, p.precision, p.scale, ISNULL(p.collation_name, N'')
FROM {db}.sys.partition_functions AS f
JOIN {db}.sys.partition_parameters AS p ON p.function_id = f.function_id AND p.parameter_id = 1
JOIN {db}.sys.types AS t ON t.user_type_id = p.system_type_id
ORDER BY f.name`, func(scan func(...any) error) error {
		f := &fn{}
		var coll string
		err := scan(&f.id, &f.name, &f.right, &f.tname, &f.maxLen, &f.prec, &f.scale, &coll)
		f.tschema = "sys"
		fns = append(fns, f)
		byID[f.id] = f
		return err
	})
	if err != nil {
		return err
	}
	if len(fns) == 0 {
		return nil
	}
	err = g.each(`
SELECT function_id, CASE
  WHEN value IS NULL THEN N'NULL'
  WHEN b.t IN ('date', 'datetime', 'smalldatetime', 'datetime2', 'datetimeoffset', 'time') THEN N'N''' + CONVERT(nvarchar(50), value, 126) + N''''
  WHEN b.t IN ('char', 'varchar', 'nchar', 'nvarchar', 'uniqueidentifier') THEN N'N''' + REPLACE(CONVERT(nvarchar(4000), value), N'''', N'''''') + N''''
  WHEN b.t IN ('binary', 'varbinary') THEN CONVERT(nvarchar(4000), CONVERT(varbinary(8000), value), 1)
  WHEN b.t IN ('float', 'real') THEN CONVERT(nvarchar(50), CONVERT(float, value), 3)
  WHEN b.t IN ('money', 'smallmoney') THEN CONVERT(nvarchar(50), CONVERT(money, value), 2)
  ELSE CONVERT(nvarchar(50), value) END
FROM {db}.sys.partition_range_values
CROSS APPLY (SELECT CAST(SQL_VARIANT_PROPERTY(value, 'BaseType') AS varchar(30)) AS t) AS b
ORDER BY function_id, boundary_id`, func(scan func(...any) error) error {
		var id int
		var v string
		err := scan(&id, &v)
		if f := byID[id]; f != nil {
			f.values = append(f.values, v)
		}
		return err
	})
	if err != nil {
		return err
	}
	for _, f := range fns {
		side := "LEFT"
		if f.right {
			side = "RIGHT"
		}
		w.line("CREATE PARTITION FUNCTION " + quoteName(f.name) + "(" + plainType(f.scriptColumn) + ") AS RANGE " + side + " FOR VALUES (" + strings.Join(f.values, ", ") + ")")
		w.goSep()
	}
	type scheme struct {
		name, fn string
		spaces   []string
	}
	var schemes []*scheme
	err = g.each(`
SELECT ps.name, f.name, ds.name FROM {db}.sys.partition_schemes AS ps
JOIN {db}.sys.partition_functions AS f ON f.function_id = ps.function_id
JOIN {db}.sys.destination_data_spaces AS d ON d.partition_scheme_id = ps.data_space_id
JOIN {db}.sys.data_spaces AS ds ON ds.data_space_id = d.data_space_id
ORDER BY ps.name, d.destination_id`, func(scan func(...any) error) error {
		var a, b, c string
		err := scan(&a, &b, &c)
		if n := len(schemes); n == 0 || schemes[n-1].name != a {
			schemes = append(schemes, &scheme{name: a, fn: b})
		}
		p := schemes[len(schemes)-1]
		p.spaces = append(p.spaces, quoteName(c))
		return err
	})
	for _, p := range schemes {
		w.line("CREATE PARTITION SCHEME " + quoteName(p.name) + " AS PARTITION " + quoteName(p.fn) + " TO (" + strings.Join(p.spaces, ", ") + ")")
		w.goSep()
	}
	return err
}

func (g *dbScript) types(w *scriptWriter) error {
	return g.each(`
SELECT sc.name, t.name, b.name, t.max_length, t.precision, t.scale, t.is_nullable
FROM {db}.sys.types AS t JOIN {db}.sys.schemas AS sc ON sc.schema_id = t.schema_id
JOIN {db}.sys.types AS b ON b.user_type_id = t.system_type_id
WHERE t.is_user_defined = 1 AND t.is_table_type = 0 AND t.is_assembly_type = 0
ORDER BY sc.name, t.name`, func(scan func(...any) error) error {
		var schema, name string
		c := scriptColumn{tschema: "sys"}
		if err := scan(&schema, &name, &c.tname, &c.maxLen, &c.prec, &c.scale, &c.nullable); err != nil {
			return err
		}
		null := " NOT NULL"
		if c.nullable {
			null = " NULL"
		}
		w.header("UserDefinedDataType", twoPart(schema, name))
		w.line("CREATE TYPE " + twoPart(schema, name) + " FROM " + sqlType(c) + null)
		w.goSep()
		return nil
	})
}

func (g *dbScript) sequences(w *scriptWriter) error {
	return g.each(`
SELECT sc.name, q.name, t.name, ts.name, t.is_user_defined, q.precision, CAST(q.start_value AS nvarchar(50)), CAST(q.increment AS nvarchar(50)),
  CAST(q.minimum_value AS nvarchar(50)), CAST(q.maximum_value AS nvarchar(50)), q.is_cycling, q.is_cached, ISNULL(q.cache_size, 0)
FROM {db}.sys.sequences AS q JOIN {db}.sys.schemas AS sc ON sc.schema_id = q.schema_id
JOIN {db}.sys.types AS t ON t.user_type_id = q.user_type_id JOIN {db}.sys.schemas AS ts ON ts.schema_id = t.schema_id
WHERE q.is_ms_shipped = 0 ORDER BY sc.name, q.name`, func(scan func(...any) error) error {
		var schema, name, start, incr, lo, hi string
		var cycle, cached bool
		var cache int
		var c scriptColumn
		if err := scan(&schema, &name, &c.tname, &c.tschema, &c.userDefined, &c.prec, &start, &incr, &lo, &hi, &cycle, &cached, &cache); err != nil {
			return err
		}
		end := " NO CACHE"
		if cached {
			end = " CACHE "
			if cache > 0 {
				end += fmt.Sprintf(" %d", cache)
			}
		}
		if cycle {
			end = " CYCLE \n" + end
		}
		w.header("Sequence", twoPart(schema, name))
		w.line("CREATE SEQUENCE " + twoPart(schema, name) + " \n AS " + sqlType(c) + "\n START WITH " + start + "\n INCREMENT BY " + incr +
			"\n MINVALUE " + lo + "\n MAXVALUE " + hi + "\n" + end)
		w.goSep()
		return nil
	})
}

func (g *dbScript) synonyms(w *scriptWriter) error {
	return g.statements(w, 3, `
SELECT sc.name, y.name, y.base_object_name FROM {db}.sys.synonyms AS y JOIN {db}.sys.schemas AS sc ON sc.schema_id = y.schema_id
WHERE y.is_ms_shipped = 0 ORDER BY sc.name, y.name`, func(v []string) string {
		return "CREATE SYNONYM " + twoPart(v[0], v[1]) + " FOR " + v[2]
	})
}

func (g *dbScript) tableTypes(w *scriptWriter) error {
	type tt struct {
		id           int64
		schema, name string
		memory       bool
	}
	var all []tt
	err := g.each(`
SELECT t.type_table_object_id, sc.name, t.name, t.is_memory_optimized
FROM {db}.sys.table_types AS t JOIN {db}.sys.schemas AS sc ON sc.schema_id = t.schema_id
WHERE t.is_user_defined = 1 ORDER BY sc.name, t.name`, func(scan func(...any) error) error {
		var t tt
		err := scan(&t.id, &t.schema, &t.name, &t.memory)
		all = append(all, t)
		return err
	})
	if err != nil {
		return err
	}
	for _, t := range all {
		cols, err := g.s.tableColumns(g.ctx, g.db, t.id)
		if err != nil {
			return err
		}
		idx, err := g.s.tableIndexes(g.ctx, g.db, t.id)
		if err != nil {
			return err
		}
		defs := map[string]string{}
		var checks []string
		err = g.s.each(g.ctx, g.db, `
SELECT c.name, d.definition FROM {db}.sys.default_constraints AS d
JOIN {db}.sys.all_columns AS c ON c.object_id = d.parent_object_id AND c.column_id = d.parent_column_id WHERE d.parent_object_id = @p1
UNION ALL SELECT NULL, definition FROM {db}.sys.check_constraints WHERE parent_object_id = @p1`, []any{t.id}, func(scan func(...any) error) error {
			var col sql.NullString
			var def string
			err := scan(&col, &def)
			if col.Valid {
				defs[col.String] = def
			} else {
				checks = append(checks, "\tCHECK ("+def+")")
			}
			return err
		})
		if err != nil {
			return err
		}
		collation, err := g.collation()
		if err != nil {
			return err
		}
		var parts []string
		for _, c := range cols {
			d := "\t" + columnDef(c, collation)
			if def, ok := defs[c.name]; ok {
				d += " DEFAULT " + def
			}
			parts = append(parts, d)
		}
		for _, ix := range idx {
			switch {
			case ix.pk || ix.uq:
				kind := "\tUNIQUE "
				if ix.pk {
					kind = "\tPRIMARY KEY "
				}
				parts = append(parts, kind+inlineIndex(ix))
			default:
				unique := ""
				if ix.unique {
					unique = "UNIQUE "
				}
				parts = append(parts, "\tINDEX "+quoteName(ix.name)+" "+unique+inlineIndex(ix))
			}
		}
		parts = append(parts, checks...)
		w.header("UserDefinedTableType", twoPart(t.schema, t.name))
		end := ")"
		if t.memory {
			end = ")\nWITH ( MEMORY_OPTIMIZED = ON )"
		}
		w.line("CREATE TYPE " + twoPart(t.schema, t.name) + " AS TABLE(\n" + strings.Join(parts, ",\n") + "\n" + end)
		w.goSep()
	}
	return nil
}

func (g *dbScript) collation() (string, error) {
	var c sql.NullString
	err := g.s.meta.QueryRowContext(g.ctx, `SELECT CAST(DATABASEPROPERTYEX(@p1, 'Collation') AS nvarchar(128))`, g.db).Scan(&c)
	return c.String, serverErrorOrNil(err)
}

func (g *dbScript) fulltextCatalogs(w *scriptWriter) error {
	return g.statements(w, 4, `
SELECT c.name, CASE WHEN c.is_accent_sensitivity_on = 1 THEN 'ON' ELSE 'OFF' END, CASE WHEN c.is_default = 1 THEN 'Y' ELSE '' END, ISNULL(p.name, N'dbo')
FROM {db}.sys.fulltext_catalogs AS c LEFT JOIN {db}.sys.database_principals AS p ON p.principal_id = c.principal_id
ORDER BY c.name`, func(v []string) string {
		d := "CREATE FULLTEXT CATALOG " + quoteName(v[0]) + " WITH ACCENT_SENSITIVITY = " + v[1]
		if v[2] != "" {
			d += "\nAS DEFAULT"
		}
		if g.security && v[3] != "dbo" {
			d += "\nAUTHORIZATION " + quoteName(v[3])
		}
		return d
	})
}

// fulltextIndexes adds each full-text index to its table or view: a module
// with CONTAINS or FREETEXT cannot be created without it.
func (g *dbScript) fulltextIndexes(nodes []*dbNode) error {
	byName := map[string]*dbNode{}
	for _, n := range nodes {
		byName[n.target()] = n
	}
	return g.statements(g.writer(), 7, `
SELECT sc.name, o.name, k.name, ISNULL(c.name, N''), f.change_tracking_state_desc,
  CASE WHEN f.stoplist_id IS NULL THEN N'OFF' WHEN f.stoplist_id = 0 THEN N'SYSTEM' ELSE N'SYSTEM' END,
  STUFF((SELECT N', ' + QUOTENAME(cl.name) + ISNULL(N' TYPE COLUMN ' + QUOTENAME(tc.name), N'') + N' LANGUAGE ' + CAST(x.language_id AS nvarchar(10))
      + CASE WHEN x.statistical_semantics = 1 THEN N' STATISTICAL_SEMANTICS' ELSE N'' END
    FROM {db}.sys.fulltext_index_columns AS x
    JOIN {db}.sys.columns AS cl ON cl.object_id = x.object_id AND cl.column_id = x.column_id
    LEFT JOIN {db}.sys.columns AS tc ON tc.object_id = x.object_id AND tc.column_id = x.type_column_id
    WHERE x.object_id = f.object_id ORDER BY x.column_id FOR XML PATH(''), TYPE).value('.', 'nvarchar(max)'), 1, 2, N'')
FROM {db}.sys.fulltext_indexes AS f
JOIN {db}.sys.objects AS o ON o.object_id = f.object_id JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
JOIN {db}.sys.indexes AS k ON k.object_id = f.object_id AND k.index_id = f.unique_index_id
LEFT JOIN {db}.sys.fulltext_catalogs AS c ON c.fulltext_catalog_id = f.fulltext_catalog_id
ORDER BY sc.name, o.name`, func(v []string) string {
		d := "CREATE FULLTEXT INDEX ON " + twoPart(v[0], v[1]) + "(" + v[6] + ")\nKEY INDEX " + quoteName(v[2])
		if v[3] != "" {
			d += " ON " + quoteName(v[3])
		}
		if n := byName[twoPart(v[0], v[1])]; n != nil && !n.failed {
			n.core += d + "\nWITH CHANGE_TRACKING " + v[4] + ", STOPLIST " + v[5] + "\nGO\n\n"
		}
		return ""
	})
}

func (g *dbScript) securityPolicies(w *scriptWriter) error {
	type policy struct {
		schema, name                 string
		enabled, schemaBinding, repl bool
		preds                        []string
	}
	var all []*policy
	byID := map[int64]*policy{}
	err := g.each(`
SELECT p.object_id, sc.name, p.name, p.is_enabled, p.is_schema_bound, p.is_not_for_replication
FROM {db}.sys.security_policies AS p JOIN {db}.sys.schemas AS sc ON sc.schema_id = p.schema_id
WHERE p.is_ms_shipped = 0 ORDER BY sc.name, p.name`, func(scan func(...any) error) error {
		p := &policy{}
		var id int64
		err := scan(&id, &p.schema, &p.name, &p.enabled, &p.schemaBinding, &p.repl)
		all = append(all, p)
		byID[id] = p
		return err
	})
	if err != nil {
		return err
	}
	err = g.each(`
SELECT p.object_id, p.predicate_type_desc, p.predicate_definition, sc.name, o.name, ISNULL(p.operation_desc, N'')
FROM {db}.sys.security_predicates AS p JOIN {db}.sys.objects AS o ON o.object_id = p.target_object_id
JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
ORDER BY p.object_id, p.security_predicate_id`, func(scan func(...any) error) error {
		var id int64
		var kind, def, schema, table, op string
		if err := scan(&id, &kind, &def, &schema, &table, &op); err != nil {
			return err
		}
		if strings.HasPrefix(def, "(") && strings.HasSuffix(def, ")") { // the catalog adds these, ADD PREDICATE refuses them
			def = def[1 : len(def)-1]
		}
		if p := byID[id]; p != nil {
			p.preds = append(p.preds, strings.TrimRight("ADD "+kind+" PREDICATE "+def+" ON "+twoPart(schema, table)+" "+op, " "))
		}
		return nil
	})
	for _, p := range all {
		w.header("SecurityPolicy", twoPart(p.schema, p.name))
		d := "CREATE SECURITY POLICY " + twoPart(p.schema, p.name) + " \n" + strings.Join(p.preds, ",\n") +
			"\nWITH (STATE = " + onOff(p.enabled) + ", SCHEMABINDING = " + onOff(p.schemaBinding) + ")"
		if p.repl {
			d += "\nNOT FOR REPLICATION"
		}
		w.line(d)
		w.goSep()
	}
	return err
}

func (g *dbScript) databaseTriggers(w *scriptWriter) error {
	type trig struct {
		id       int64
		name     string
		disabled bool
	}
	var all []trig
	err := g.each(`SELECT object_id, name, is_disabled FROM {db}.sys.triggers WHERE parent_class = 0 AND is_ms_shipped = 0 ORDER BY name`,
		func(scan func(...any) error) error {
			var t trig
			err := scan(&t.id, &t.name, &t.disabled)
			all = append(all, t)
			return err
		})
	if err != nil {
		return err
	}
	for _, t := range all {
		part := g.writer()
		if err := g.s.scriptModule(g.ctx, part, g.db, t.id, "DdlTrigger", "", t.name, false); err != nil {
			g.missing("Database trigger " + quoteName(t.name) + ": " + err.Error())
			continue
		}
		w.WriteString(part.String())
		if t.disabled {
			w.line("DISABLE TRIGGER " + quoteName(t.name) + " ON DATABASE")
			w.goSep()
		}
	}
	return g.statements(w, 3, `
SELECT ep.name, ISNULL(CAST(ep.value AS nvarchar(max)), N''), t.name FROM {db}.sys.extended_properties AS ep
JOIN {db}.sys.triggers AS t ON t.object_id = ep.major_id
WHERE ep.class = 1 AND t.parent_class = 0 ORDER BY t.name, ep.name`, func(v []string) string {
		return "EXEC sys.sp_addextendedproperty @name=" + nstr(v[0]) + ", @value=" + nstr(v[1]) + ", @level0type=N'TRIGGER',@level0name=" + nstr(v[2])
	})
}

// otherProperties are the extended properties of what is not an object with
// columns; those are scripted with the object.
func (g *dbScript) otherProperties(w *scriptWriter) error {
	return g.statements(w, 6, `
SELECT ep.name, ISNULL(CAST(ep.value AS nvarchar(max)), N''), x.k0, x.n0, x.k1, x.n1
FROM {db}.sys.extended_properties AS ep
CROSS APPLY (
  SELECT N'' AS k0, N'' AS n0, N'' AS k1, N'' AS n1 WHERE ep.class = 0
  UNION ALL SELECT N'SCHEMA', name, N'', N'' FROM {db}.sys.schemas WHERE ep.class = 3 AND schema_id = ep.major_id
  UNION ALL SELECT N'SCHEMA', sc.name, N'TYPE', t.name FROM {db}.sys.types AS t JOIN {db}.sys.schemas AS sc ON sc.schema_id = t.schema_id
    WHERE ep.class = 6 AND t.user_type_id = ep.major_id
  UNION ALL SELECT N'SCHEMA', sc.name, N'XML SCHEMA COLLECTION', c.name FROM {db}.sys.xml_schema_collections AS c
    JOIN {db}.sys.schemas AS sc ON sc.schema_id = c.schema_id WHERE ep.class = 10 AND c.xml_collection_id = ep.major_id
  UNION ALL SELECT CASE WHEN type = 'PS' THEN N'PARTITION SCHEME' ELSE N'FILEGROUP' END, name, N'', N'' FROM {db}.sys.data_spaces
    WHERE ep.class = 20 AND data_space_id = ep.major_id
  UNION ALL SELECT N'PARTITION FUNCTION', name, N'', N'' FROM {db}.sys.partition_functions WHERE ep.class = 21 AND function_id = ep.major_id
  UNION ALL SELECT N'SCHEMA', sc.name, CASE o.type WHEN 'SN' THEN N'SYNONYM' ELSE N'SEQUENCE' END, o.name FROM {db}.sys.objects AS o
    JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id WHERE ep.class = 1 AND o.type IN ('SN', 'SO') AND o.object_id = ep.major_id
) AS x
ORDER BY ep.class, x.n0, x.n1, ep.name`, func(v []string) string {
		d := "EXEC sys.sp_addextendedproperty @name=" + nstr(v[0]) + ", @value=" + nstr(v[1])
		for i, l := range []string{"0", "1"} {
			if k := v[2+2*i]; k != "" {
				d += ", @level" + l + "type=" + nstr(k) + ",@level" + l + "name=" + nstr(v[3+2*i])
			}
		}
		return d
	})
}

// ---- security ----

func (g *dbScript) principals(w *scriptWriter) error {
	err := g.statements(w, 3, `
SELECT r.name, ISNULL(o.name, N'dbo'), RTRIM(r.type) FROM {db}.sys.database_principals AS r
LEFT JOIN {db}.sys.database_principals AS o ON o.principal_id = r.owning_principal_id
WHERE r.type IN ('R', 'A') AND r.is_fixed_role = 0 AND r.principal_id > 4 ORDER BY r.name`, func(v []string) string {
		if v[2] == "A" {
			g.missing("Application role " + quoteName(v[0]) + ": its password cannot be read")
			return ""
		}
		return "CREATE ROLE " + quoteName(v[0]) // the owner is set below, it may be a user
	})
	if err != nil {
		return err
	}
	err = g.statements(w, 5, `
SELECT u.name, RTRIM(u.type), CAST(u.authentication_type AS nvarchar(5)), ISNULL(l.name, N''), ISNULL(u.default_schema_name, N'')
FROM {db}.sys.database_principals AS u LEFT JOIN sys.server_principals AS l ON l.sid = u.sid
WHERE u.type NOT IN ('R', 'A') AND u.principal_id > 4 ORDER BY u.name`, func(v []string) string {
		d := "CREATE USER " + quoteName(v[0])
		switch {
		case v[1] == "C" || v[1] == "K":
			g.missing("User " + quoteName(v[0]) + ": it is mapped to a certificate or a key")
			return ""
		case v[1] == "E" || v[1] == "X":
			d += " FROM EXTERNAL PROVIDER"
		case v[2] == "2":
			g.missing("User " + quoteName(v[0]) + ": a contained user with a password, which cannot be read")
			return ""
		case v[3] != "":
			d += " FOR LOGIN " + quoteName(v[3])
		case v[1] == "U" || v[1] == "G": // a Windows account is its own login
			d += " FOR LOGIN " + quoteName(v[0])
		case v[2] == "1":
			g.missing("The login of user " + quoteName(v[0]) + ": it is gone, or you may not see it. The script gives the user to a login of the same name")
			d += " FOR LOGIN " + quoteName(v[0])
		default:
			d += " WITHOUT LOGIN"
		}
		if v[4] != "" {
			d += " WITH DEFAULT_SCHEMA=" + quoteName(v[4])
		}
		return d
	})
	if err != nil {
		return err
	}
	err = g.statements(w, 2, `
SELECT r.name, o.name FROM {db}.sys.database_principals AS r
JOIN {db}.sys.database_principals AS o ON o.principal_id = r.owning_principal_id
WHERE r.type = 'R' AND r.is_fixed_role = 0 AND r.principal_id > 4 AND o.principal_id <> 1 ORDER BY r.name`, func(v []string) string {
		return "ALTER AUTHORIZATION ON ROLE::" + quoteName(v[0]) + " TO " + quoteName(v[1])
	})
	if err != nil {
		return err
	}
	return g.statements(w, 2, `
SELECT r.name, m.name FROM {db}.sys.database_role_members AS x
JOIN {db}.sys.database_principals AS r ON r.principal_id = x.role_principal_id
JOIN {db}.sys.database_principals AS m ON m.principal_id = x.member_principal_id
WHERE m.principal_id > 1 ORDER BY r.name, m.name`, func(v []string) string {
		return "ALTER ROLE " + quoteName(v[0]) + " ADD MEMBER " + quoteName(v[1])
	})
}

func (g *dbScript) permissions(w *scriptWriter) error {
	err := g.statements(w, 3, `
SELECT sc.name, o.name, p.name FROM {db}.sys.objects AS o JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
JOIN {db}.sys.database_principals AS p ON p.principal_id = o.principal_id
WHERE o.is_ms_shipped = 0 AND o.parent_object_id = 0 ORDER BY sc.name, o.name`, func(v []string) string {
		return "ALTER AUTHORIZATION ON OBJECT::" + twoPart(v[0], v[1]) + " TO " + quoteName(v[2])
	})
	if err != nil {
		return err
	}
	return g.statements(w, 6, `
SELECT RTRIM(p.state), p.permission_name, gr.name, CASE WHEN p.grantor_principal_id = 1 THEN N'' ELSE ISNULL(gt.name, N'') END, p.class_desc,
  ISNULL(CASE p.class
    WHEN 0 THEN N' '
    WHEN 1 THEN (SELECT N' ON ' + QUOTENAME(sc.name) + N'.' + QUOTENAME(o.name) + ISNULL(N' (' + QUOTENAME(c.name) + N')', N'')
      FROM {db}.sys.all_objects AS o JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
      LEFT JOIN {db}.sys.all_columns AS c ON c.object_id = o.object_id AND c.column_id = p.minor_id AND p.minor_id > 0
      WHERE o.object_id = p.major_id)
    WHEN 3 THEN (SELECT N' ON SCHEMA::' + QUOTENAME(name) FROM {db}.sys.schemas WHERE schema_id = p.major_id)
    WHEN 4 THEN (SELECT CASE WHEN type = 'R' THEN N' ON ROLE::' ELSE N' ON USER::' END + QUOTENAME(name) FROM {db}.sys.database_principals WHERE principal_id = p.major_id)
    WHEN 6 THEN (SELECT N' ON TYPE::' + QUOTENAME(sc.name) + N'.' + QUOTENAME(t.name) FROM {db}.sys.types AS t
      JOIN {db}.sys.schemas AS sc ON sc.schema_id = t.schema_id WHERE t.user_type_id = p.major_id)
    WHEN 10 THEN (SELECT N' ON XML SCHEMA COLLECTION::' + QUOTENAME(sc.name) + N'.' + QUOTENAME(x.name) FROM {db}.sys.xml_schema_collections AS x
      JOIN {db}.sys.schemas AS sc ON sc.schema_id = x.schema_id WHERE x.xml_collection_id = p.major_id)
    WHEN 23 THEN (SELECT N' ON FULLTEXT CATALOG::' + QUOTENAME(name) FROM {db}.sys.fulltext_catalogs WHERE fulltext_catalog_id = p.major_id)
  END, N'')
FROM {db}.sys.database_permissions AS p
JOIN {db}.sys.database_principals AS gr ON gr.principal_id = p.grantee_principal_id
LEFT JOIN {db}.sys.database_principals AS gt ON gt.principal_id = p.grantor_principal_id
WHERE p.major_id >= 0 AND p.grantee_principal_id <> 1
ORDER BY p.class, p.major_id, gr.name, p.permission_name, p.minor_id`, func(v []string) string {
		if v[5] == "" {
			g.missing("Permission " + v[1] + " of " + quoteName(v[2]) + " on a securable of the class " + v[4])
			return ""
		}
		verb, end := "GRANT", ""
		switch v[0] {
		case "D":
			verb = "DENY"
		case "R":
			verb = "REVOKE"
		case "W":
			end = " WITH GRANT OPTION"
		}
		if v[3] != "" {
			end += " AS " + quoteName(v[3])
		}
		return verb + " " + v[1] + strings.TrimRight(v[5], " ") + " TO " + quoteName(v[2]) + end
	})
}

// ---- what is not supported ----

// listUnsupported finds everything this script leaves out.
func (g *dbScript) listUnsupported() error {
	return g.s.each(g.ctx, g.db, `
SELECT CASE RTRIM(o.type)
    WHEN 'PC' THEN N'CLR procedure' WHEN 'FS' THEN N'CLR function' WHEN 'FT' THEN N'CLR function' WHEN 'AF' THEN N'CLR aggregate'
    WHEN 'TA' THEN N'CLR trigger' WHEN 'SQ' THEN N'Service Broker queue' WHEN 'R' THEN N'Rule' WHEN 'D' THEN N'Default object'
    WHEN 'ET' THEN N'External table' WHEN 'RF' THEN N'Replication filter procedure' ELSE LOWER(REPLACE(o.type_desc, N'_', N' ')) COLLATE DATABASE_DEFAULT END
  + N' ' + QUOTENAME(sc.name) + N'.' + QUOTENAME(o.name) COLLATE DATABASE_DEFAULT
FROM {db}.sys.objects AS o JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
WHERE o.is_ms_shipped = 0 AND o.type NOT IN ('U', 'V', 'P', 'FN', 'IF', 'TF', 'TR', 'PK', 'UQ', 'F', 'C', 'SN', 'SO', 'SP', 'TT', 'IT', 'S', 'ST')
  AND NOT (o.type = 'D' AND o.parent_object_id <> 0)
UNION ALL SELECT N'Assembly ' + QUOTENAME(name) FROM {db}.sys.assemblies WHERE is_user_defined = 1
UNION ALL SELECT N'CLR type ' + QUOTENAME(name) FROM {db}.sys.types WHERE is_assembly_type = 1 AND is_user_defined = 1
UNION ALL SELECT N'Certificate ' + QUOTENAME(name) FROM {db}.sys.certificates WHERE name NOT LIKE N'##%'
UNION ALL SELECT N'Symmetric key ' + QUOTENAME(name) FROM {db}.sys.symmetric_keys
UNION ALL SELECT N'Asymmetric key ' + QUOTENAME(name) FROM {db}.sys.asymmetric_keys
UNION ALL SELECT N'Column master key ' + QUOTENAME(name) FROM {db}.sys.column_master_keys
UNION ALL SELECT N'Column encryption key ' + QUOTENAME(name) FROM {db}.sys.column_encryption_keys
UNION ALL SELECT N'External data source ' + QUOTENAME(name) FROM {db}.sys.external_data_sources
UNION ALL SELECT N'Database scoped credential ' + QUOTENAME(name) FROM {db}.sys.database_scoped_credentials
UNION ALL SELECT N'Service Broker service ' + QUOTENAME(name) COLLATE DATABASE_DEFAULT FROM {db}.sys.services WHERE service_id > 65535
UNION ALL SELECT N'Service Broker contract ' + QUOTENAME(name) COLLATE DATABASE_DEFAULT FROM {db}.sys.service_contracts WHERE service_contract_id > 65535
UNION ALL SELECT N'Service Broker message type ' + QUOTENAME(name) COLLATE DATABASE_DEFAULT FROM {db}.sys.service_message_types WHERE message_type_id > 65535
UNION ALL SELECT N'Event notification ' + QUOTENAME(name) FROM {db}.sys.event_notifications
UNION ALL SELECT N'Plan guide ' + QUOTENAME(name) FROM {db}.sys.plan_guides
UNION ALL SELECT N'Database audit specification ' + QUOTENAME(name) FROM {db}.sys.database_audit_specifications
UNION ALL SELECT N'Database scoped configuration ' + name FROM {db}.sys.database_scoped_configurations WHERE is_value_default = 0
UNION ALL SELECT N'Full-text stoplist ' + QUOTENAME(name) + N' (the system stoplist is used)' FROM {db}.sys.fulltext_stoplists
UNION ALL SELECT N'Search property list ' + QUOTENAME(name) FROM {db}.sys.registered_search_property_lists
UNION ALL SELECT N'Numbered procedure ' + QUOTENAME(OBJECT_NAME(object_id, DB_ID(@p1))) + N';' + CAST(procedure_number AS nvarchar(10)) FROM {db}.sys.numbered_procedures
UNION ALL SELECT N'Change tracking on the database' FROM sys.change_tracking_databases WHERE database_id = DB_ID(@p1)
UNION ALL SELECT N'Change data capture on the database' FROM sys.databases WHERE database_id = DB_ID(@p1) AND is_cdc_enabled = 1
UNION ALL SELECT N'Transparent data encryption' FROM sys.databases WHERE database_id = DB_ID(@p1) AND is_encrypted = 1
UNION ALL SELECT N'Index ' + QUOTENAME(i.name) + N' on ' + QUOTENAME(OBJECT_SCHEMA_NAME(i.object_id, DB_ID(@p1))) + N'.' + QUOTENAME(OBJECT_NAME(i.object_id, DB_ID(@p1))) + N': ' + LOWER(i.type_desc) COLLATE DATABASE_DEFAULT
  FROM {db}.sys.indexes AS i WHERE i.type NOT IN (0, 1, 2, 3, 5, 6, 7) AND i.is_hypothetical = 0
UNION ALL SELECT N'Compression that differs between partitions of ' + QUOTENAME(OBJECT_SCHEMA_NAME(object_id, DB_ID(@p1))) + N'.' + QUOTENAME(OBJECT_NAME(object_id, DB_ID(@p1)))
  FROM {db}.sys.partitions WHERE OBJECTPROPERTYEX(object_id, 'IsMSShipped') = 0 OR object_id > 255
  GROUP BY object_id, index_id HAVING COUNT(DISTINCT data_compression) > 1`, []any{g.db},
		func(scan func(...any) error) error {
			var what sql.NullString
			err := scan(&what)
			g.missing(what.String)
			return err
		})
}
