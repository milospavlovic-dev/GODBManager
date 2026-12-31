package mssql

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"unicode/utf8"

	"godbmanager/internal/engine"
)

const (
	searchMax      = 300 // hits that are returned
	searchParallel = 3   // databases at a time; the catalog pool has 4 connections
)

// searchKinds is the node kind and the folder of the tree for each object
// type; a synonym has no place in the tree.
var searchKinds = map[string][2]string{
	"U": {"table", "tables"}, "V": {"view", "views"},
	"P": {"procedure", "procedures"}, "PC": {"procedure", "procedures"},
	"TF": {"function", "tvfunctions"}, "IF": {"function", "tvfunctions"}, "FT": {"function", "tvfunctions"},
	"FN": {"function", "scalarfunctions"}, "FS": {"function", "scalarfunctions"}, "AF": {"function", "aggfunctions"},
	"SN": {"synonym", ""}, "TR": {"trigger", ""}, "TA": {"trigger", ""},
}

// Search implements engine.Searcher.
func (s *server) Search(ctx context.Context, req engine.SearchRequest) (*engine.SearchResult, error) {
	out := &engine.SearchResult{Hits: []engine.SearchHit{}}
	if strings.TrimSpace(req.Text) == "" {
		return out, nil
	}
	dbs := []string{req.DB}
	if req.DB == "" {
		var err error
		if dbs, err = s.DatabaseNames(ctx); err != nil {
			return nil, err
		}
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	var firstErr error
	sem := make(chan struct{}, searchParallel)
	for _, db := range dbs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			hits, more, err := s.searchDatabase(ctx, db, req)
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if firstErr == nil {
					firstErr = err
				}
				out.Failed = append(out.Failed, db)
				return
			}
			out.Hits = append(out.Hits, hits...)
			out.More = out.More || more
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(out.Failed) == len(dbs) && firstErr != nil {
		return nil, firstErr
	}
	sort.Strings(out.Failed)
	sort.SliceStable(out.Hits, func(i, j int) bool {
		a, b := &out.Hits[i], &out.Hits[j]
		if a.Rank != b.Rank {
			return a.Rank < b.Rank
		}
		if x, y := strings.ToLower(a.Node.Name), strings.ToLower(b.Node.Name); x != y {
			return x < y
		}
		if a.Node.Schema != b.Node.Schema {
			return a.Node.Schema < b.Node.Schema
		}
		return a.Node.DB < b.Node.DB
	})
	if len(out.Hits) > searchMax {
		out.Hits, out.More = out.Hits[:searchMax], true
	}
	return out, nil
}

// searchNames compares names without regard to case and accents: sifra
// finds Šifra, in a database of any collation.
const searchNames = "COLLATE Latin1_General_100_CI_AI"

var likeEscape = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`, `[`, `\[`)

// searchDatabase looks in the names of objects and columns, or in the
// source of modules. Rank: 0 the name itself, 1 it starts so, 2 it is in
// it, 3 a column, 4 the source.
func (s *server) searchDatabase(ctx context.Context, db string, req engine.SearchRequest) (hits []engine.SearchHit, more bool, err error) {
	const objects = `FROM {db}.sys.objects AS o
JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
LEFT JOIN {db}.sys.objects AS p ON p.object_id = o.parent_object_id AND o.type IN ('TR','TA')
`
	const cols = "o.object_id, sc.name, o.name, RTRIM(o.type), ISNULL(p.object_id, 0), ISNULL(p.name, N''), ISNULL(RTRIM(p.type), '')"
	const types = "o.is_ms_shipped = 0 AND o.type IN ('U','V','P','PC','TF','IF','FT','FN','FS','AF','SN','TR','TA')"
	const top = "SELECT TOP (301) "
	args := []any{}
	arg := func(v string) string {
		args = append(args, v)
		return "@p" + strconv.Itoa(len(args))
	}
	like := func(col, word string) string {
		return col + " " + searchNames + " LIKE N'%' + " + arg(likeEscape.Replace(word)) + ` + N'%' ESCAPE N'\'`
	}
	text := strings.TrimSpace(req.Text)
	var q string
	if req.Source {
		p := arg(likeEscape.Replace(text))
		plain := arg(text)
		q = top + cols + `, 4, N'', SUBSTRING(m.definition, CASE WHEN x.at > 200 THEN x.at - 200 ELSE 1 END, 500), CASE WHEN x.at > 200 THEN 200 ELSE x.at - 1 END
` + objects + `JOIN {db}.sys.sql_modules AS m ON m.object_id = o.object_id
CROSS APPLY (SELECT CAST(CHARINDEX(` + plain + ` COLLATE Latin1_General_100_CI_AS, m.definition COLLATE Latin1_General_100_CI_AS) AS int) AS at) AS x
WHERE ` + types + ` AND m.definition COLLATE Latin1_General_100_CI_AS LIKE N'%' + ` + p + ` + N'%' ESCAPE N'\'
ORDER BY o.name`
	} else {
		name := "o.name"
		if strings.Contains(text, ".") { // Sales.Order, [Sales].[Order]
			text = strings.NewReplacer("[", "", "]", "").Replace(text)
			name = "(sc.name + N'.' + o.name)"
		}
		words := strings.Fields(text)
		if len(words) > 6 {
			words = words[:6]
		}
		all := func(col string) string {
			var c []string
			for _, w := range words {
				c = append(c, like(col, w))
			}
			return strings.Join(c, " AND ")
		}
		whole, start := arg(text), arg(likeEscape.Replace(text))
		q = top + `* FROM (SELECT ` + cols + ` AS ptype, CASE WHEN ` + name + ` ` + searchNames + ` = ` + whole + ` THEN 0
  WHEN ` + name + ` ` + searchNames + ` LIKE ` + start + ` + N'%' ESCAPE N'\' THEN 1 ELSE 2 END AS rank, N'' AS cname, N'' AS code, 0 AS at
` + objects + `WHERE ` + types + ` AND ` + all(name)
		q = strings.Replace(q, cols, "o.object_id, sc.name AS sname, o.name, RTRIM(o.type) AS type, ISNULL(p.object_id, 0) AS pid, ISNULL(p.name, N'') AS pname, ISNULL(RTRIM(p.type), '')", 1)
		if !strings.Contains(text, ".") {
			q += `
UNION ALL
SELECT o.object_id, sc.name, o.name, RTRIM(o.type), 0, N'', '', 3, c.name, N'', 0
FROM {db}.sys.columns AS c JOIN {db}.sys.objects AS o ON o.object_id = c.object_id
JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
WHERE o.is_ms_shipped = 0 AND o.type IN ('U','V') AND ` + all("c.name")
		}
		q += ") AS f ORDER BY rank, name"
	}
	// Someone's open transaction with DDL must not hold the search.
	rows, err := s.query(ctx, db, namesPrefix+q, args...)
	if err != nil {
		return nil, false, err
	}
	defer rows.Close()
	system := db == "master" || db == "model" || db == "msdb" || db == "tempdb"
	for rows.Next() {
		var id, pid int64
		var schema, name, typ, pname, ptype, column, code string
		var rank, at int
		if err := rows.Scan(&id, &schema, &name, &typ, &pid, &pname, &ptype, &rank, &column, &code, &at); err != nil {
			return nil, false, err
		}
		if len(hits) == searchMax {
			more = true
			break
		}
		k := searchKinds[typ]
		h := engine.SearchHit{Rank: rank, Column: column, Node: engine.Node{Kind: k[0], Label: schema + "." + name, Schema: schema, Name: name, DB: db, ID: id, Leaf: true}}
		if code != "" {
			h.Source = sourceLine(code, at)
		}
		path := []engine.NodeRef{{Kind: "databases"}}
		if system {
			path = append(path, engine.NodeRef{Kind: "sysdatabases"})
		}
		path = append(path, engine.NodeRef{Kind: "database", Name: db})
		object := func(kind [2]string, id int64) {
			if kind[0] == "procedure" || kind[0] == "function" {
				path = append(path, engine.NodeRef{Kind: "programmability"})
			}
			if kind[0] == "function" {
				path = append(path, engine.NodeRef{Kind: "functions"})
			}
			path = append(path, engine.NodeRef{Kind: kind[1]}, engine.NodeRef{Kind: kind[0], ID: id})
		}
		switch {
		case k[0] == "synonym":
			path = nil
		case k[0] == "trigger":
			h.Node.ID = pid // as in the tree
			h.Node.Label = name
			h.Parent = schema + "." + pname
			object(searchKinds[ptype], pid)
			path = append(path, engine.NodeRef{Kind: "triggers"}, engine.NodeRef{Kind: "trigger", Name: name})
		default:
			object(k, id)
			if column != "" {
				path = append(path, engine.NodeRef{Kind: "columns"}, engine.NodeRef{Kind: "column", Name: column})
			}
		}
		h.Path = path
		hits = append(hits, h)
	}
	if err := rows.Err(); err != nil {
		return nil, false, serverError(err)
	}
	nodes := make([]engine.Node, len(hits))
	for i := range hits {
		nodes[i] = hits[i].Node
	}
	for i, n := range withActions(nodes) {
		if n.Kind == "synonym" {
			n.Copy = quoteName(n.Schema) + "." + quoteName(n.Name)
		}
		hits[i].Node = n
	}
	return hits, more, nil
}

var spaces = regexp.MustCompile(`\s+`)

// sourceLine is the line of a piece of source that has the match at the
// character at, cut to what a list can show.
func sourceLine(code string, at int) string {
	r := []rune(code)
	at = max(0, min(at, len(r)))
	from, to := at, at
	for from > 0 && r[from-1] != '\n' && at-from < 60 {
		from--
	}
	for to < len(r) && r[to] != '\n' && r[to] != '\r' && to-at < 140 {
		to++
	}
	s := string(r[from:to])
	if !utf8.ValidString(s) {
		s = strings.ToValidUTF8(s, "")
	}
	return strings.TrimSpace(spaces.ReplaceAllString(s, " "))
}
