package mssql

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"godbmanager/internal/engine"
)

// A planned failover (ADR-0024). A Windows cluster has one command for it.
// Without a cluster SQL Server only knows a forced failover, and these steps
// make it one that loses nothing: commits first wait for every synchronous
// secondary, then the old primary stops, and only then the target takes over.

const (
	foWait    = "wait"
	foOffline = "offline"
	foPromote = "promote"
	foUnwait  = "unwait"
	foDemote  = "demote"
	foResume  = "resume"
	foCluster = "cluster"
)

func agSQL(group, what string) string {
	return "ALTER AVAILABILITY GROUP " + quoteName(group) + " " + what
}

func requiredSQL(group string, n int) string {
	return agSQL(group, fmt.Sprintf("SET (REQUIRED_SYNCHRONIZED_SECONDARIES_TO_COMMIT = %d)", n))
}

// failoverPlan makes the plan from the state of the group on its primary.
func failoverPlan(g *engine.AvailabilityGroup, target string, connected func(string) bool) (p *engine.FailoverPlan, err error) {
	if g.Role != "primary" {
		if g.Primary != "" && g.Role == "secondary" {
			return nil, fmt.Errorf("%s is a secondary. Start the failover from %s, the primary.", g.Server, g.Primary)
		}
		return nil, fmt.Errorf("%s is not the primary of this group now.", g.Server)
	}
	if len(g.Copies) == 0 {
		return nil, errors.New("The group has no databases.")
	}
	p = &engine.FailoverPlan{Primary: g.Server, Targets: []engine.FailoverTarget{}, Steps: []engine.FailoverStep{}, Warnings: []string{}}
	p.Cluster = g.Cluster == "external"
	none := g.Cluster == "none"
	behind := map[string]string{} // the first database that is not ready
	for _, d := range g.Copies {
		if !d.Primary && (!d.Known || !d.Ready || d.Stale || d.Suspended) && behind[d.Replica] == "" {
			behind[d.Replica] = d.Database
		}
	}
	primarySync := false
	syncs := 0
	lagging := "" // a synchronous secondary that commits would wait for
	for _, r := range g.Replicas {
		if strings.EqualFold(r.Name, g.Server) { // the group can have it in other letters
			primarySync = r.Sync
		} else if r.Sync {
			syncs++
			if lagging == "" && (!r.Connected || behind[r.Name] != "") {
				lagging = r.Name
			}
		}
	}
	for _, r := range g.Replicas {
		if strings.EqualFold(r.Name, g.Server) { // the group can have it in other letters
			continue
		}
		why := ""
		switch {
		case !primarySync:
			why = "the primary commits asynchronously"
		case !r.Sync:
			why = "it commits asynchronously"
		case !r.Connected:
			why = "the primary has no connection to it"
		case behind[r.Name] != "":
			why = behind[r.Name] + " is not synchronized"
		case none && lagging != "":
			why = lagging + " is synchronous and not synchronized: commits would wait for it"
		case g.Cluster != "external" && !connected(r.Name):
			why = "connect to it in Object Explorer first, as sysadmin"
		}
		p.Targets = append(p.Targets, engine.FailoverTarget{Name: r.Name, Why: why})
	}
	if target == "" {
		return p, nil
	}
	found := false
	for _, t := range p.Targets {
		if t.Name == target {
			if found = true; t.Why != "" {
				return nil, fmt.Errorf("%s cannot take over without loss of data: %s.", target, t.Why)
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("%s is not a secondary of this group.", target)
	}
	if w := failoverRisk(g, target, behind); w != "" {
		p.Risk = true
		p.Warnings = append(p.Warnings, w)
	}
	if g.Cluster == "external" {
		// SQL Server refuses to do it, and it would work against the cluster.
		p.ByHand = true
		p.Script, err = pacemakerScript(g.Name, target)
		return p, err
	}
	step := func(kind, server, text string, sql ...string) {
		p.Steps = append(p.Steps, engine.FailoverStep{Kind: kind, Server: server, Text: text, SQL: sql})
	}
	if !none {
		step(foCluster, target, "Take over as the primary", agSQL(g.Name, "FAILOVER"))
	} else {
		raise := g.Required < syncs
		if raise {
			step(foWait, g.Server, "Let every commit wait for all synchronous secondaries", requiredSQL(g.Name, syncs))
		}
		step(foOffline, g.Server, "Stop being the primary. The databases are not available until the next step ends", agSQL(g.Name, "OFFLINE"))
		step(foPromote, target, "Take over as the primary. Nothing is lost, in spite of the name of the command", agSQL(g.Name, "FORCE_FAILOVER_ALLOW_DATA_LOSS"))
		if raise {
			step(foUnwait, target, "Put back how many secondaries a commit waits for", requiredSQL(g.Name, g.Required))
		}
		var dbs []string
		for _, d := range g.Copies {
			if d.Primary {
				dbs = append(dbs, "ALTER DATABASE "+quoteName(d.Database)+" SET HADR RESUME")
			}
		}
		var others []string
		for _, r := range g.Replicas {
			switch {
			case r.Name == target:
			case strings.EqualFold(r.Name, g.Server) || connected(r.Name):
				others = append(others, r.Name)
			default:
				p.Warnings = append(p.Warnings, fmt.Sprintf("There is no sysadmin connection to %s, so it will stop receiving changes until you run the last steps on it. Connect to it in Object Explorer to have them done.", r.Name))
			}
		}
		for _, name := range others {
			step(foDemote, name, "Follow the new primary", agSQL(g.Name, "SET (ROLE = SECONDARY)"))
		}
		for _, name := range others {
			step(foResume, name, "Go on receiving changes, once SQL Server has paused the databases", dbs...)
		}
		p.Warnings = append(p.Warnings, "Without a cluster nothing sends the applications to the new primary: change their connection strings, or the DNS name they use.")
	}
	var w strings.Builder
	fmt.Fprintf(&w, "-- Failover of %s from %s to %s. Each part runs on its own server.\n", oneLine(g.Name), oneLine(g.Server), oneLine(target))
	for i, s := range p.Steps {
		fmt.Fprintf(&w, "\n-- %d. On %s: %s.\n%s;\n", i+1, oneLine(s.Server), s.Text, strings.Join(s.SQL, ";\n"))
	}
	p.Script = w.String()
	return p, nil
}

// failoverRisk warns when a server that is not part of the failover is away
// or behind: the group has less in reserve than it should, and the failover
// itself is one more thing that can go wrong.
func failoverRisk(g *engine.AvailabilityGroup, target string, behind map[string]string) string {
	var weak []string
	spare := []string{g.Server}
	for _, r := range g.Replicas {
		switch {
		case strings.EqualFold(r.Name, g.Server) || r.Name == target:
		case !r.Connected:
			weak = append(weak, r.Name+" is not available")
		case r.Sync && behind[r.Name] != "":
			weak = append(weak, r.Name+" is not synchronized")
		case r.Sync:
			spare = append(spare, r.Name)
		}
	}
	if len(weak) == 0 {
		return ""
	}
	return fmt.Sprintf("%s. After this failover only %s can take over without loss, once it follows %s. In production bring all servers back first, unless this cannot wait.", strings.Join(weak, ", "), strings.Join(spare, " or "), target)
}

func peerOf(peers map[string]agPeer, name string) *server {
	for n, p := range peers {
		if strings.EqualFold(n, name) {
			return p.server
		}
	}
	return nil
}

// FailoverPlan implements engine.AvailabilityKeeper.
func (s *server) FailoverPlan(ctx context.Context, group, target string, peers map[string]engine.Server) (*engine.FailoverPlan, error) {
	g, err := s.Availability(ctx, group)
	if err != nil {
		return nil, err
	}
	in := agPeers(ctx, g.ID, peers)
	return failoverPlan(g, target, func(name string) bool { return peerOf(in, name) != nil })
}

func (s *server) agExec(ctx context.Context, sql string) error {
	_, err := s.meta.ExecContext(ctx, sql)
	return serverErrorOrNil(firstError(err))
}

// agRetry repeats a command for a while. A server that has just stopped
// being the primary refuses ROLE = SECONDARY (error 41104) until it has
// found the new one, which takes a moment that differs each time.
func (s *server) agRetry(ctx context.Context, sql string, limit time.Duration) error {
	for end := time.Now().Add(limit); ; {
		err := s.agExec(ctx, sql)
		if err == nil || ctx.Err() != nil || time.Now().After(end) {
			return err
		}
		time.Sleep(300 * time.Millisecond)
	}
}

const agRetryFor = 30 * time.Second

func (s *server) agRole(ctx context.Context, group string) (string, error) {
	role := ""
	err := s.each(ctx, "", `
SELECT COALESCE(LOWER(rs.role_desc), '') FROM sys.availability_groups AS g
  JOIN sys.dm_hadr_availability_replica_states AS rs ON rs.group_id = g.group_id AND rs.is_local = 1 WHERE g.name = @p1`, []any{group},
		func(scan func(...any) error) error { return scan(&role) })
	return role, err
}

// Failover implements engine.AvailabilityKeeper.
func (s *server) Failover(ctx context.Context, group, target, script string, peers map[string]engine.Server, progress func(done, total int)) (*engine.FailoverResult, error) {
	g, err := s.Availability(ctx, group)
	if err != nil {
		return nil, err
	}
	in := agPeers(ctx, g.ID, peers)
	p, err := failoverPlan(g, target, func(name string) bool { return peerOf(in, name) != nil })
	if err != nil {
		return nil, err
	}
	if target == "" || p.Script != script {
		return nil, errors.New("The group has changed, and the steps with it. Look at them again.")
	}
	if p.ByHand {
		return nil, errors.New("Pacemaker manages this group. Run the script on a server of the cluster.")
	}
	to := peerOf(in, target)
	on := func(name string) *server {
		if strings.EqualFold(name, g.Server) {
			return s
		}
		return peerOf(in, name)
	}
	unwait := func(why error) error {
		if err := s.agExec(ctx, requiredSQL(group, g.Required)); err != nil {
			return fmt.Errorf("%w\n%s is still the primary, but commits may wait for its secondaries. Run on it: %s", why, g.Server, requiredSQL(group, g.Required))
		}
		return fmt.Errorf("%w\nNothing has changed: %s is still the primary.", why, g.Server)
	}
	out := &engine.FailoverResult{Primary: target, Left: []string{}, Failed: []int{}}
	left := func(i int, err error) {
		st := p.Steps[i]
		out.Failed = append(out.Failed, i)
		out.Left = append(out.Left, fmt.Sprintf("On %s: %s\n%s", st.Server, err, strings.Join(st.SQL, ";\n")))
	}
	for i, st := range p.Steps {
		progress(i, len(p.Steps))
		switch st.Kind {
		case foCluster:
			if err := to.agExec(ctx, st.SQL[0]); err != nil {
				return nil, fmt.Errorf("%w\nLook at the dashboard to see who the primary is.", err)
			}
			if !to.becomes(ctx, group, "primary", 30*time.Second) {
				return nil, fmt.Errorf("The cluster accepted the failover, but %s is not the primary after 30 seconds. Look at the dashboard and at the log of the cluster.", target)
			}
		case foWait:
			if err := s.agExec(ctx, st.SQL[0]); err != nil {
				return nil, unwait(err)
			}
			// Read again: from now on a commit that is confirmed is on the
			// target too, if the target is ready now.
			now, err := s.Availability(ctx, group)
			if err == nil {
				now.Required = g.Required
				_, err = failoverPlan(now, target, func(name string) bool { return peerOf(in, name) != nil })
			}
			if err != nil {
				return nil, unwait(err)
			}
		case foOffline:
			if err := s.agExec(ctx, st.SQL[0]); err != nil {
				// The answer may be lost and the command done.
				role, rerr := s.agRole(ctx, group)
				if rerr != nil {
					return nil, fmt.Errorf("%w\nThe role of %s cannot be read (%s). %s was not changed. Look at both servers before anything else.", err, g.Server, rerr, target)
				}
				if role == "primary" {
					return nil, unwait(err)
				}
			}
		case foPromote:
			if err := to.agExec(ctx, st.SQL[0]); err != nil && !to.becomes(ctx, group, "primary", 5*time.Second) {
				return nil, s.goBack(ctx, g, to, p, err)
			}
		case foUnwait, foDemote:
			if err := on(st.Server).agRetry(ctx, st.SQL[0], agRetryFor); err != nil {
				left(i, err)
			}
		case foResume:
			if err := to.follow(ctx, group, st.Server, on(st.Server), 30*time.Second); err != nil {
				left(i, err)
			}
		}
	}
	progress(len(p.Steps), len(p.Steps))
	return out, nil
}

// becomes waits until the server has the role.
func (s *server) becomes(ctx context.Context, group, role string, limit time.Duration) bool {
	for end := time.Now().Add(limit); ; time.Sleep(300 * time.Millisecond) {
		if now, err := s.agRole(ctx, group); err == nil && now == role {
			return true
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return false
		}
	}
}

// goBack makes the old primary the primary again after the target did not
// take over. Only when the target says that it is not the primary: two
// primaries would each take their own changes.
func (s *server) goBack(ctx context.Context, g *engine.AvailabilityGroup, to *server, p *engine.FailoverPlan, why error) error {
	role, err := to.agRole(ctx, g.Name)
	if err != nil || role == "primary" {
		return fmt.Errorf("%w\nThe group has no primary now, or its role on the target cannot be read. %s was not made the primary again, because there could be two. See which role each server has first.", why, g.Server)
	}
	back := agSQL(g.Name, "FORCE_FAILOVER_ALLOW_DATA_LOSS")
	if err := s.agExec(ctx, back); err != nil {
		return fmt.Errorf("%w\nThe group has no primary now: %s could not take its role back (%s). Run on it: %s", why, g.Server, err, back)
	}
	note := ""
	if err := s.agExec(ctx, requiredSQL(g.Name, g.Required)); err != nil {
		note = "\nRun on it: " + requiredSQL(g.Name, g.Required)
	}
	return fmt.Errorf("%w\n%s is the primary again and nothing is lost. The databases on the secondaries may be paused: see the dashboard.%s", why, g.Server, note)
}

// follow resumes the databases of a secondary of s and waits until they
// receive changes. SQL Server pauses them a moment after the failover, and a
// RESUME that comes before that does nothing. What a user paused stays so.
func (s *server) follow(ctx context.Context, group, name string, peer *server, limit time.Duration) error {
	var last error
	wsfc := false
	again := time.Now().Add(7 * time.Second)
	for end := time.Now().Add(limit); ; time.Sleep(500 * time.Millisecond) {
		var paused []string
		err := peer.each(ctx, "", `
SELECT d.database_name FROM sys.availability_groups AS g
  JOIN sys.dm_hadr_availability_group_states AS gs ON gs.group_id = g.group_id
  JOIN sys.dm_hadr_database_replica_states AS ds ON ds.group_id = g.group_id AND ds.is_local = 1
  JOIN sys.availability_databases_cluster AS d ON d.group_database_id = ds.group_database_id
 WHERE g.name = @p1 AND gs.primary_replica <> @@SERVERNAME AND ds.is_suspended = 1 AND ds.suspend_reason_desc = 'SUSPEND_FROM_PARTNER'`, []any{group},
			func(scan func(...any) error) error {
				db := ""
				err := scan(&db)
				paused = append(paused, db)
				return err
			})
		for _, db := range paused {
			if e := peer.agExec(ctx, "ALTER DATABASE "+quoteName(db)+" SET HADR RESUME"); e != nil {
				err = e
			}
		}
		if err == nil {
			var g *engine.AvailabilityGroup
			if g, err = s.Availability(ctx, group); err == nil {
				wsfc = g.Cluster == "wsfc"
				if err = following(g, name); err == nil {
					return nil
				}
			}
		}
		last = err
		// A server that went on before it heard of the new primary stays
		// behind for good, until it is told its role again.
		if !wsfc && len(paused) == 0 && time.Now().After(again) {
			if role, err := peer.agRole(ctx, group); err == nil && role != "primary" {
				peer.agExec(ctx, agSQL(group, "SET (ROLE = SECONDARY)"))
			}
			again = time.Now().Add(7 * time.Second)
		}
		if ctx.Err() != nil || time.Now().After(end) {
			return last
		}
	}
}

// following says whether the primary sees name receive all databases.
func following(g *engine.AvailabilityGroup, name string) error {
	for _, d := range g.Copies {
		if !strings.EqualFold(d.Replica, name) || d.Suspended && d.Reason == "SUSPEND_FROM_USER" {
			continue
		}
		if !d.Known || d.Suspended || d.Stale || d.State != "SYNCHRONIZED" && d.State != "SYNCHRONIZING" {
			return fmt.Errorf("%s does not receive changes yet.", d.Database)
		}
	}
	return nil
}
