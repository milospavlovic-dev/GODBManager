package mssql

import (
	"context"
	"database/sql"
	"fmt"

	"godbmanager/internal/engine"
)

// Server-level Object Explorer folders (Security, Server Objects, Always On
// High Availability, Management, SQL Server Agent) and the Security folder
// of a database. Like SSMS, the folders are always there and SQL Server's
// catalog views decide what is in them (ADR-0009); only SQL Server Agent
// is left out for a login that may not use it, as SSMS does.

// serverChildren lists the children of server-level nodes; ok is false for
// a kind it does not know.
func (s *server) serverChildren(ctx context.Context, ref engine.NodeRef) (nodes []engine.Node, ok bool, err error) {
	ok = true
	switch ref.Kind {
	case "server":
		nodes, err = s.serverFolders(ctx)
	case "security":
		nodes = []engine.Node{
			folder("logins", "Logins", "", 0),
			folder("serverroles", "Server Roles", "", 0),
			folder("credentials", "Credentials", "", 0),
			folder("audits", "Audits", "", 0),
			folder("auditspecs", "Server Audit Specifications", "", 0),
		}
	case "logins":
		nodes, err = s.principals(ctx, "", "login", `
SELECT CASE WHEN type IN ('S','U','G') AND name NOT LIKE N'##%' THEN principal_id ELSE 0 END, name, is_disabled, '' FROM sys.server_principals
WHERE type IN ('S','U','G','E','X','C','K') ORDER BY name`)
	case "serverroles":
		nodes, err = s.named(ctx, "", "serverrole", `
SELECT name, CAST(0 AS bit) FROM sys.server_principals WHERE type = 'R' ORDER BY name`)
	case "credentials":
		nodes, err = s.named(ctx, "", "credential", `SELECT name, CAST(0 AS bit) FROM sys.credentials ORDER BY name`)
	case "audits":
		nodes, err = s.named(ctx, "", "audit", `
SELECT name, CAST(1 - is_state_enabled AS bit) FROM sys.server_audits ORDER BY name`)
	case "auditspecs":
		nodes, err = s.named(ctx, "", "auditspec", `
SELECT name, CAST(1 - is_state_enabled AS bit) FROM sys.server_audit_specifications ORDER BY name`)

	case "serverobjects":
		nodes = []engine.Node{
			folder("backupdevices", "Backup Devices", "", 0),
			folder("linkedservers", "Linked Servers", "", 0),
			folder("servertriggers", "Triggers", "", 0),
		}
	case "backupdevices":
		nodes, err = s.named(ctx, "", "backupdevice", `SELECT name, CAST(0 AS bit) FROM sys.backup_devices ORDER BY name`)
	case "linkedservers":
		nodes, err = s.named(ctx, "", "linkedserver", `
SELECT name, CAST(0 AS bit) FROM sys.servers WHERE is_linked = 1 ORDER BY name`)
	case "servertriggers":
		nodes, err = s.named(ctx, "", "servertrigger", `
SELECT name, is_disabled FROM sys.server_triggers WHERE parent_class = 100 ORDER BY name`)

	case "alwayson":
		nodes = []engine.Node{folder("ags", "Availability Groups", "", 0)}
	case "ags":
		nodes, err = s.availabilityGroups(ctx)
	case "ag":
		nodes = []engine.Node{
			{Kind: "agreplicas", Label: "Availability Replicas", Name: ref.Name},
			{Kind: "agdatabases", Label: "Availability Databases", Name: ref.Name},
			{Kind: "aglisteners", Label: "Availability Group Listeners", Name: ref.Name},
		}
	case "agreplicas":
		nodes, err = s.agReplicas(ctx, ref.Name)
	case "agdatabases":
		nodes, err = s.named(ctx, "", "agdatabase", `
SELECT d.database_name, CAST(0 AS bit)
FROM sys.availability_databases_cluster AS d
JOIN sys.availability_groups AS g ON g.group_id = d.group_id
WHERE g.name = @p1 ORDER BY d.database_name`, ref.Name)
	case "aglisteners":
		nodes, err = s.named(ctx, "", "aglistener", `
SELECT l.dns_name, CAST(0 AS bit)
FROM sys.availability_group_listeners AS l
JOIN sys.availability_groups AS g ON g.group_id = l.group_id
WHERE g.name = @p1 ORDER BY l.dns_name`, ref.Name)

	case "management":
		nodes = []engine.Node{
			folder("xevents", "Extended Events", "", 0),
			{Kind: "dbmail", Label: "Database Mail", Leaf: true},
		}
		if f := s.Capabilities(ctx).Features; f.Maintenance && f.Agent {
			nodes = append([]engine.Node{folder("plans", "Maintenance Plans", "", 0)}, nodes...)
		}
	case "plans":
		var list []engine.PlanInfo
		list, err = s.Plans(ctx)
		for _, p := range list {
			nodes = append(nodes, engine.Node{Kind: "plan", Label: p.Name, Name: p.ID, Leaf: true, Disabled: p.Enabled == 0,
				Hint: fmt.Sprintf("%d of %d subplans enabled", p.Enabled, p.Total)})
		}
	case "xevents":
		nodes = []engine.Node{folder("xesessions", "Sessions", "", 0)}
	case "xesessions":
		// A stopped session is shown like a disabled object.
		nodes, err = s.named(ctx, "", "xesession", `
SELECT e.name, CAST(CASE WHEN x.name IS NULL THEN 1 ELSE 0 END AS bit)
FROM sys.server_event_sessions AS e
LEFT JOIN sys.dm_xe_sessions AS x ON x.name = e.name
ORDER BY e.name`)

	case "agent", "agent-running", "agent-stopped":
		nodes = []engine.Node{
			folder("jobs", "Jobs", "", 0),
			folder("alerts", "Alerts", "", 0),
			folder("operators", "Operators", "", 0),
		}
	case "jobs":
		nodes, err = s.jobs(ctx)
	case "alerts":
		nodes, err = s.named(ctx, "", "alert", `
SELECT name, CAST(1 - enabled AS bit) FROM msdb.dbo.sysalerts ORDER BY name`)
	case "operators":
		err = s.each(ctx, "", `
SELECT id, name, CAST(1 - enabled AS bit), COALESCE(email_address, N'') FROM msdb.dbo.sysoperators ORDER BY name`, nil, func(scan func(...any) error) error {
			n := engine.Node{Kind: "operator", Leaf: true}
			err := scan(&n.ID, &n.Name, &n.Disabled, &n.Hint)
			n.Label = n.Name
			nodes = append(nodes, n)
			return err
		})
	default:
		ok = false
	}
	return nodes, ok, err
}

// serverFolders is what SSMS shows under a server.
func (s *server) serverFolders(ctx context.Context) ([]engine.Node, error) {
	nodes := []engine.Node{
		folder("databases", "Databases", "", 0),
		folder("security", "Security", "", 0),
		folder("serverobjects", "Server Objects", "", 0),
		folder("alwayson", "Always On High Availability", "", 0),
		folder("management", "Management", "", 0),
	}
	if !s.Capabilities(ctx).Features.Agent {
		return nodes, nil
	}
	return append(nodes, s.agentNode(ctx)), nil
}

// agentNode is the SQL Server Agent node with the service state as SSMS
// shows it: the icon says running or stopped, and "Agent XPs disabled"
// is added to the label. The state comes from sys.dm_server_services,
// which needs VIEW SERVER STATE; without it the state stays unknown.
func (s *server) agentNode(ctx context.Context) engine.Node {
	n := folder("agent", "SQL Server Agent", "", 0)
	var xps sql.NullInt64
	err := s.meta.QueryRowContext(ctx, `SELECT CAST(value_in_use AS int) FROM sys.configurations WHERE name = 'Agent XPs'`).Scan(&xps)
	if err == nil && xps.Valid && xps.Int64 == 0 {
		n.Label += " (Agent XPs disabled)"
	}
	var state sql.NullString
	err = s.meta.QueryRowContext(ctx, `
SELECT TOP (1) status_desc FROM sys.dm_server_services WHERE servicename LIKE N'SQL Server Agent%'`).Scan(&state)
	switch {
	case err != nil || !state.Valid:
		n.Hint = "Service state unknown (needs VIEW SERVER STATE)"
	case state.String == "Running":
		n.Kind, n.Hint = "agent-running", "Running"
	default:
		n.Kind, n.Hint = "agent-stopped", state.String // Stopped, Start Pending, ...
	}
	return n
}

// dbSecurity is the Security folder of a database.
func (s *server) dbSecurityChildren(ctx context.Context, ref engine.NodeRef) (nodes []engine.Node, ok bool, err error) {
	db := ref.DB
	ok = true
	switch ref.Kind {
	case "dbsecurity":
		nodes = []engine.Node{
			folder("users", "Users", db, 0),
			folder("roles", "Roles", db, 0),
			folder("schemas", "Schemas", db, 0),
		}
	case "users":
		// Like SSMS, a user without CONNECT (guest, usually) is shown
		// disabled; dbo always may connect.
		nodes, err = s.principals(ctx, db, "user", `
SELECT CASE WHEN dp.type IN ('S','U','G') AND dp.principal_id > 4 AND dp.name NOT LIKE N'##%' THEN dp.principal_id ELSE 0 END, dp.name, CAST(CASE WHEN dp.principal_id = 1 OR EXISTS (
    SELECT 1 FROM {db}.sys.database_permissions AS p
    WHERE p.grantee_principal_id = dp.principal_id AND p.class = 0 AND p.type = 'CO' AND p.state IN ('G','W'))
  THEN 0 ELSE 1 END AS bit),
  CASE WHEN dp.type = 'S' AND dp.authentication_type = 1 AND dp.principal_id > 4
        AND NOT EXISTS (SELECT 1 FROM sys.server_principals AS l WHERE l.sid = dp.sid)
       THEN 'Its login is not on this server. Edit it to choose one.' ELSE '' END
FROM {db}.sys.database_principals AS dp
WHERE dp.type IN ('S','U','G','E','X','C','K')
ORDER BY dp.name`)
	case "roles":
		nodes = []engine.Node{
			folder("databaseroles", "Database Roles", db, 0),
			folder("approles", "Application Roles", db, 0),
		}
	case "databaseroles":
		nodes, err = s.named(ctx, db, "dbrole", `
SELECT name, CAST(0 AS bit) FROM {db}.sys.database_principals WHERE type = 'R' ORDER BY name`)
	case "approles":
		nodes, err = s.named(ctx, db, "approle", `
SELECT name, CAST(0 AS bit) FROM {db}.sys.database_principals WHERE type = 'A' ORDER BY name`)
	case "schemas":
		nodes, err = s.named(ctx, db, "schema", `SELECT name, CAST(0 AS bit) FROM {db}.sys.schemas ORDER BY name`)
	default:
		ok = false
	}
	return nodes, ok, err
}

// named lists leaf nodes from a query that returns (name, disabled).
func (s *server) named(ctx context.Context, db, kind, text string, args ...any) ([]engine.Node, error) {
	rows, err := s.query(ctx, db, text, args...)
	if err != nil {
		return nil, err
	}
	return collectNodes(rows, func() (engine.Node, error) {
		n := engine.Node{Kind: kind, DB: db, Leaf: true}
		if err := rows.Scan(&n.Name, &n.Disabled); err != nil {
			return n, err
		}
		n.Label = n.Name
		return n, nil
	})
}

// availabilityGroups labels each group with the local replica's role, as
// SSMS does: "AG1 (Primary)". The role comes from a DMV that needs VIEW
// SERVER STATE; without it the groups are listed by name only.
func (s *server) availabilityGroups(ctx context.Context) ([]engine.Node, error) {
	scan := func(rows *sql.Rows) ([]engine.Node, error) {
		return collectNodes(rows, func() (engine.Node, error) {
			var name string
			var role sql.NullString
			if err := rows.Scan(&name, &role); err != nil {
				return engine.Node{}, err
			}
			return engine.Node{Kind: "ag", Name: name, Label: name + roleSuffix(role.String)}, nil
		})
	}
	rows, err := s.query(ctx, "", `
SELECT g.name, rs.role_desc
FROM sys.availability_groups AS g
LEFT JOIN sys.dm_hadr_availability_replica_states AS rs ON rs.group_id = g.group_id AND rs.is_local = 1
ORDER BY g.name`)
	if err == nil {
		var nodes []engine.Node
		if nodes, err = scan(rows); err == nil {
			return nodes, nil
		}
	}
	rows, err = s.query(ctx, "", `SELECT name, CAST(NULL AS nvarchar(60)) FROM sys.availability_groups ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return scan(rows)
}

func (s *server) agReplicas(ctx context.Context, ag string) ([]engine.Node, error) {
	scan := func(rows *sql.Rows) ([]engine.Node, error) {
		return collectNodes(rows, func() (engine.Node, error) {
			var name string
			var role sql.NullString
			var away bool
			if err := rows.Scan(&name, &role, &away); err != nil {
				return engine.Node{}, err
			}
			label := name + roleSuffix(role.String)
			if away {
				label += " – not connected"
			}
			return engine.Node{Kind: "agreplica", Name: name, Label: label, Leaf: true}, nil
		})
	}
	rows, err := s.query(ctx, "", `
SELECT r.replica_server_name, rs.role_desc, CAST(CASE WHEN rs.connected_state = 0 THEN 1 ELSE 0 END AS bit)
FROM sys.availability_replicas AS r
JOIN sys.availability_groups AS g ON g.group_id = r.group_id
LEFT JOIN sys.dm_hadr_availability_replica_states AS rs ON rs.replica_id = r.replica_id
WHERE g.name = @p1
ORDER BY r.replica_server_name`, ag)
	if err == nil {
		var nodes []engine.Node
		if nodes, err = scan(rows); err == nil {
			return nodes, nil
		}
	}
	rows, err = s.query(ctx, "", `
SELECT r.replica_server_name, CAST(NULL AS nvarchar(60)), CAST(0 AS bit)
FROM sys.availability_replicas AS r
JOIN sys.availability_groups AS g ON g.group_id = r.group_id
WHERE g.name = @p1
ORDER BY r.replica_server_name`, ag)
	if err != nil {
		return nil, err
	}
	return scan(rows)
}

func roleSuffix(role string) string {
	switch role {
	case "PRIMARY":
		return " (Primary)"
	case "SECONDARY":
		return " (Secondary)"
	case "RESOLVING":
		return " (Resolving)"
	}
	return ""
}

// principals lists logins or users: id (0 for those that are not changed),
// name, disabled and a tooltip.
func (s *server) principals(ctx context.Context, db, kind, text string) ([]engine.Node, error) {
	out := []engine.Node{}
	err := s.each(ctx, db, text, nil, func(scan func(...any) error) error {
		n := engine.Node{Kind: kind, DB: db, Leaf: true}
		err := scan(&n.ID, &n.Name, &n.Disabled, &n.Hint)
		n.Label = n.Name
		if n.Hint != "" {
			n.Label += " (no login)"
		}
		out = append(out, n)
		return err
	})
	return out, err
}

// Last run outcomes in msdb.dbo.sysjobservers.
const (
	jobFailed   = 0
	jobCanceled = 3
)

// jobNode shows how a job is doing: red when its last run failed, dimmed when
// it has not run yet or is disabled, grey when it runs only by hand, and
// green when it is scheduled and went well. known is false when the login may
// not see runs and schedules.
func jobNode(id, name string, enabled, scheduled, known, plan bool, outcome sql.NullInt64, last string) engine.Node {
	n := engine.Node{Kind: "job-idle", Label: name, Name: id, Leaf: true, Disabled: !enabled, Actions: []string{engine.ActJobHistory, engine.ActJobStart, engine.ActJobStop}}
	if !plan { // that is changed in the plan
		change := engine.ActJobDisable
		if !enabled {
			change = engine.ActJobEnable
		}
		n.Actions = append(n.Actions, change, engine.ActJobOpen, engine.ActJobDelete)
	}
	if !known {
		return n
	}
	how := "Has not run yet"
	switch {
	case !outcome.Valid:
		n.Disabled = true
	case outcome.Int64 == jobFailed:
		n.Kind, how = "job-failed", "Failed"
	case outcome.Int64 == jobCanceled:
		n.Kind, how = "job-canceled", "Cancelled"
	default:
		how = "Succeeded"
		if scheduled {
			n.Kind = "job"
		}
	}
	if outcome.Valid && last != "" {
		how += " " + last
	}
	switch {
	case !enabled:
		how += ". Disabled"
	case scheduled:
		how += ". Scheduled"
	default:
		how += ". Not scheduled"
	}
	if plan {
		how += ". Part of a maintenance plan"
	}
	n.Hint = how
	return n
}

// jobs lists Agent jobs. sysjobs_view shows a non-sysadmin only the jobs SQL
// Server lets it see. The other tables may be closed to the login; then the
// jobs come without what is in them.
func (s *server) jobs(ctx context.Context) ([]engine.Node, error) {
	scan := func(rows *sql.Rows, known bool) ([]engine.Node, error) {
		return collectNodes(rows, func() (engine.Node, error) {
			var id, name, last string
			var outcome sql.NullInt64
			var enabled, scheduled, plan bool
			err := rows.Scan(&id, &name, &enabled, &scheduled, &outcome, &last, &plan)
			return jobNode(id, name, enabled, scheduled, known, plan, outcome, last), err
		})
	}
	rows, err := s.query(ctx, "", `
SELECT LOWER(CONVERT(varchar(36), j.job_id)), j.name, CAST(j.enabled AS bit),
       -- A schedule that can still start the job.
       CAST(CASE WHEN EXISTS (SELECT 1 FROM msdb.dbo.sysjobschedules AS x
                                JOIN msdb.dbo.sysschedules AS c ON c.schedule_id = x.schedule_id
                               WHERE x.job_id = j.job_id AND c.enabled = 1
                                 AND CASE c.freq_type WHEN 1 THEN c.active_start_date ELSE c.active_end_date END >= CONVERT(int, CONVERT(char(8), GETDATE(), 112))) THEN 1 ELSE 0 END AS bit),
       r.last_run_outcome,
       COALESCE(CONVERT(varchar(16), msdb.dbo.agent_datetime(r.last_run_date, r.last_run_time), 120), ''),
       CAST(CASE WHEN EXISTS (SELECT 1 FROM msdb.dbo.syscategories AS g WHERE g.category_id = j.category_id AND g.name = @p1) THEN 1 ELSE 0 END AS bit)
FROM msdb.dbo.sysjobs_view AS j
OUTER APPLY (SELECT TOP (1) js.last_run_outcome, js.last_run_date, js.last_run_time FROM msdb.dbo.sysjobservers AS js
              WHERE js.job_id = j.job_id AND js.last_run_date > 0 ORDER BY js.last_run_date DESC, js.last_run_time DESC) AS r
ORDER BY j.name`, planCategory)
	if err == nil {
		var nodes []engine.Node
		if nodes, err = scan(rows, true); err == nil {
			return nodes, nil
		}
	}
	rows, err = s.query(ctx, "", `
SELECT LOWER(CONVERT(varchar(36), job_id)), name, CAST(enabled AS bit), CAST(0 AS bit), CAST(NULL AS int), '', CAST(0 AS bit) FROM msdb.dbo.sysjobs_view ORDER BY name`)
	if err != nil {
		return nil, err
	}
	return scan(rows, false)
}
