package mssql

import (
	"context"
	"database/sql"
	"errors"
	"slices"
	"strings"

	"godbmanager/internal/engine"
	"godbmanager/internal/lang/tsql"
)

// Capabilities implements engine.Server (ADR-0006 §3.3): what SQL Server
// can do in GODBManager, then what this instance's version and edition
// have, then what the login may see.
func (s *server) Capabilities(ctx context.Context) engine.Capabilities {
	c := engine.Capabilities{
		Engine:    "mssql",
		Languages: []engine.Language{{ID: "tsql", Name: "T-SQL", BatchSeparator: "GO"}},
		Features: engine.Features{
			Databases: true, Schemas: true, Transactions: "sql", Cancel: true,
			Explorer: true, Search: true, Scripting: true, Plans: true, Parse: true, Diagrams: true, DataEdit: true, Completion: true,
		},
		TabKinds:    []string{engine.TabQuery, engine.TabTableData},
		ResultKinds: []string{engine.ResultTable, engine.ResultMessage},
		RootActions: []string{engine.ActNewQuery},
		Options:     optionList(), OptionPresets: optionPresets,
	}
	var engineEdition, major int
	var hadr, sysadmin, serverState, agentPerm, kill sql.NullInt64
	err := s.meta.QueryRowContext(ctx, `SELECT
		CAST(SERVERPROPERTY('EngineEdition') AS int),
		CAST(SERVERPROPERTY('ProductMajorVersion') AS int),
		CAST(SERVERPROPERTY('IsHadrEnabled') AS int),
		IS_SRVROLEMEMBER('sysadmin'),
		HAS_PERMS_BY_NAME(NULL, NULL, 'VIEW SERVER STATE'),
		HAS_PERMS_BY_NAME('msdb.dbo.sp_help_job', 'OBJECT', 'EXECUTE'),
		HAS_PERMS_BY_NAME(NULL, NULL, 'ALTER ANY CONNECTION')`).
		Scan(&engineEdition, &major, &hadr, &sysadmin, &serverState, &agentPerm, &kill)
	if err != nil {
		return c // the checks failed: report the optional features as missing
	}
	// EngineEdition: 2 Standard, 3 Enterprise/Developer, 4 Express,
	// 5 Azure SQL Database, 8 Azure SQL Managed Instance.
	agentEdition := engineEdition == 2 || engineEdition == 3 || engineEdition == 8
	c.Features.ServerAdmin = sysadmin.Int64 == 1
	c.Features.Maintenance = c.Features.ServerAdmin
	c.Features.OnlineIndex = engineEdition == 3 || engineEdition == 5 || engineEdition == 8
	c.Features.Activity = serverState.Int64 == 1
	c.Features.Kill = kill.Int64 == 1
	c.Features.Agent = agentEdition && agentPerm.Int64 == 1
	c.Features.QueryStore = major >= 13 || engineEdition == 5 || engineEdition == 8
	c.Features.AlwaysOn = hadr.Int64 == 1
	if c.Features.Activity {
		c.TabKinds = append(c.TabKinds, engine.TabActivity)
		c.RootActions = append(c.RootActions, engine.ActActivity)
	}
	if c.Features.Maintenance {
		c.RootActions = append(c.RootActions, engine.ActBackup, engine.ActCheckDB, engine.ActIndexes, engine.ActCleanup)
	}
	return c
}

// Split implements engine.Splitter with the SSMS batch rules (GO, GO n).
func (s *server) Split(script string) ([]engine.Batch, error) {
	batches, err := tsql.Split(script)
	var se *tsql.SplitError
	if errors.As(err, &se) {
		return nil, &engine.ScriptError{Line: se.Line, Msg: "A fatal scripting error occurred. " + se.Msg}
	}
	if err != nil {
		return nil, err
	}
	out := make([]engine.Batch, len(batches))
	for i, b := range batches {
		out[i] = engine.Batch{Text: b.Text, StartLine: b.StartLine, Repeat: b.Repeat}
	}
	return out, nil
}

// Risks implements engine.RiskFinder. A script with a bad GO line has none:
// it will not run.
func (s *server) Risks(script string) []engine.Risk {
	risks, err := tsql.Risks(script)
	if err != nil {
		return nil
	}
	out := make([]engine.Risk, len(risks))
	for i, r := range risks {
		out[i] = engine.Risk(r)
	}
	return out
}

// Script implements engine.Scripter.
func (s *server) Script(ctx context.Context, ref engine.NodeRef, kind string) (string, error) {
	if ref.Kind == "database" && ref.DB != "" {
		return s.scriptDatabase(ctx, ref.DB, kind)
	}
	if ref.DB == "" || ref.ID == 0 {
		return "", errors.New("no object to script")
	}
	id, err := s.currentID(ctx, ref)
	if err != nil {
		return "", err
	}
	ref.ID = id
	switch kind {
	case engine.ScriptSelectTop:
		return s.scriptSelectTop(ctx, ref.DB, ref.ID)
	case engine.ScriptIndexList:
		return s.scriptIndexList(ctx, ref.DB, ref.ID)
	}
	return s.scriptAs(ctx, ref.DB, ref.ID, kind)
}

// scriptSelectTop writes Select Top 1000 Rows in the SSMS layout.
func (s *server) scriptSelectTop(ctx context.Context, db string, id int64) (string, error) {
	rows, err := s.query(ctx, db, `
SELECT sc.name, o.name, c.name
FROM {db}.sys.all_objects AS o
JOIN {db}.sys.schemas AS sc ON sc.schema_id = o.schema_id
LEFT JOIN {db}.sys.all_columns AS c ON c.object_id = o.object_id
WHERE o.object_id = @p1
ORDER BY c.column_id`, id)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	var schema, name string
	var cols []string
	for rows.Next() {
		var col sql.NullString
		if err := rows.Scan(&schema, &name, &col); err != nil {
			return "", serverError(err)
		}
		if col.Valid {
			cols = append(cols, quoteName(col.String))
		}
	}
	if err := rows.Err(); err != nil {
		return "", serverError(err)
	}
	if name == "" {
		return "", errObjectGone
	}
	list := "*"
	if len(cols) > 0 {
		list = strings.Join(cols, "\n      ,")
	}
	return "SELECT TOP (1000) " + list + "\n  FROM " + quoteName(db) + "." + quoteName(schema) + "." + quoteName(name), nil
}

// objectTypes names object nodes in menus, as SSMS does.
var objectTypes = map[string]string{"table": "Table", "view": "View", "procedure": "Stored Procedure", "function": "Function"}

// withActions adds the menu facts to nodes: the type word, what Copy name
// copies, and the actions SSMS offers on that kind of node.
func withActions(nodes []engine.Node) []engine.Node {
	for i := range nodes {
		n := &nodes[i]
		switch n.Kind {
		case "database":
			n.Copy = quoteName(n.Name)
			n.Actions = []string{engine.ActCopyName}
			if n.Leaf && !slices.Contains([]string{"master", "model", "msdb", "tempdb"}, n.Name) {
				n.Actions = []string{engine.ActCopyName, engine.ActDropDB}
			}
			if !n.Leaf { // an offline database gets no New Query
				n.Actions = []string{engine.ActNewQuery, engine.ActBackup, engine.ActCheckDB, engine.ActIndexes, engine.ActCopyName}
				switch n.Name {
				case "tempdb":
					n.Actions = []string{engine.ActNewQuery, engine.ActCheckDB, engine.ActCopyName}
				case "master", "model", "msdb":
				default:
					n.Type = "Database"
					n.Actions = []string{engine.ActNewQuery, engine.ActScriptAs, engine.ActScriptAll, engine.ActBackup, engine.ActRestore, engine.ActCheckDB, engine.ActIndexes, engine.ActCopyName, engine.ActDropDB}
					n.Scripts = []string{engine.ScriptCreate, engine.ScriptDrop, engine.ScriptDropCreate}
				}
			}
		case "table", "view", "procedure", "function":
			n.Type = objectTypes[n.Kind]
			n.Copy = quoteName(n.Schema) + "." + quoteName(n.Name)
			n.Actions = []string{engine.ActScriptAs, engine.ActCopyName}
			if n.Kind == "table" || n.Kind == "view" {
				n.Actions = []string{engine.ActScriptAs, engine.ActIndexList, engine.ActCopyName}
			}
			n.Scripts = scriptKinds(n.Kind, n.ID < 0) // system objects have negative ids
			if n.Kind == "table" || n.Kind == "view" {
				n.Actions = append([]string{engine.ActSelectTop}, n.Actions...)
			}
			if n.Kind == "table" {
				n.Actions = append([]string{engine.ActEditTop}, n.Actions...)
				n.Actions[0], n.Actions[1] = n.Actions[1], n.Actions[0] // after Select Top, as in SSMS
			}
		case "databases":
			n.Actions = []string{engine.ActRestore}
		case "dbmail":
			n.Actions = []string{engine.ActMail}
		case "plans":
			n.Actions = []string{engine.ActPlanNew}
		case "plan":
			n.Actions = []string{engine.ActPlanOpen, engine.ActPlanDelete}
		case "ags":
			n.Actions = []string{engine.ActAGNew}
		case "ag":
			n.Copy = quoteName(n.Name)
			n.Actions = []string{engine.ActAGDashboard, engine.ActAGFailover, engine.ActAGProps, engine.ActAGListener, engine.ActCopyName, engine.ActAGDelete}
		case "aglisteners":
			n.Actions = []string{engine.ActAGListener}
		case "operators":
			n.Actions = []string{engine.ActOperatorNew}
		case "operator":
			n.Copy = n.Name
			n.Actions = []string{engine.ActOperatorOpen, engine.ActOperatorDel, engine.ActCopyName}
		case "indexes":
			n.Actions = []string{engine.ActIndexList}
		case "diagrams":
			n.Actions = []string{engine.ActDiagramNew}
		case "diagram":
			n.Copy = n.Name
			n.Actions = []string{engine.ActDiagramOpen, engine.ActDiagramDelete, engine.ActCopyName}
		case "jobs":
			n.Actions = []string{engine.ActJobNew}
		case "job", "job-idle", "job-failed", "job-canceled": // jobNode gave it the others
			n.Copy = n.Label
			n.Actions = append(slices.Clone(n.Actions), engine.ActCopyName)
		case "logins":
			n.Actions = []string{engine.ActLoginNew}
		case "users":
			n.Actions = []string{engine.ActUserNew}
		case "login", "user":
			n.Copy = quoteName(n.Name)
			if n.ID > 0 { // not one of SQL Server's own
				n.Actions = map[string][]string{"login": {engine.ActLoginOpen, engine.ActLoginDel}, "user": {engine.ActUserOpen, engine.ActUserDel}}[n.Kind]
			}
			n.Actions = append(slices.Clone(n.Actions), engine.ActCopyName)
		case "serverrole", "credential", "linkedserver", "dbrole", "approle", "schema",
			"column", "column-pk", "column-fk":
			n.Copy = quoteName(n.Name) // principals and schemas are written quoted
			n.Actions = []string{engine.ActCopyName}
		default:
			if n.Leaf && n.Name != "" { // columns, keys, indexes, parameters ...
				n.Copy = n.Name
				n.Actions = []string{engine.ActCopyName}
			}
		}
	}
	return nodes
}
