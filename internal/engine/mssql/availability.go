package mssql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"godbmanager/internal/engine"
)

var errNoGroup = errors.New("This availability group is no longer on the server.")

var agHealth = map[string]string{"HEALTHY": "healthy", "PARTIALLY_HEALTHY": "partial", "NOT_HEALTHY": "bad"}

// Availability implements engine.AvailabilityKeeper.
func (s *server) Availability(ctx context.Context, group string) (*engine.AvailabilityGroup, error) {
	var g *engine.AvailabilityGroup
	var id string
	err := s.each(ctx, "", `
SELECT CONVERT(varchar(36), g.group_id), g.name, g.cluster_type_desc, @@SERVERNAME, COALESCE(LOWER(l.role_desc), ''), COALESCE(gs.primary_replica, N''),
       COALESCE(gs.synchronization_health_desc, ''), g.automated_backup_preference_desc, COALESCE(g.required_synchronized_secondaries_to_commit, 0), COALESCE(g.sequence_number, 0)
  FROM sys.availability_groups AS g
  LEFT JOIN sys.dm_hadr_availability_group_states AS gs ON gs.group_id = g.group_id
  LEFT JOIN sys.dm_hadr_availability_replica_states AS l ON l.group_id = g.group_id AND l.is_local = 1
 WHERE g.name = @p1`, []any{group}, func(scan func(...any) error) error {
		g = &engine.AvailabilityGroup{Replicas: []engine.AvailabilityReplica{}, Copies: []engine.AvailabilityDatabase{}}
		err := scan(&id, &g.Name, &g.Cluster, &g.Server, &g.Role, &g.Primary, &g.Health, &g.Backup, &g.Required, &g.Seq)
		g.Health, g.ID, g.Whole = agHealth[g.Health], id, g.Role == "primary"
		if g.Whole && g.Primary == "" {
			g.Primary = g.Server // just after a failover the cluster does not say it yet
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if g == nil {
		return nil, errNoGroup
	}
	err = s.each(ctx, "", `
SELECT r.replica_server_name, CAST(CASE WHEN rs.replica_id IS NULL THEN 0 ELSE 1 END AS bit), COALESCE(LOWER(rs.role_desc), ''),
       CAST(CASE WHEN r.availability_mode = 1 THEN 1 ELSE 0 END AS bit), CAST(CASE WHEN r.failover_mode = 0 THEN 1 ELSE 0 END AS bit),
       CAST(COALESCE(rs.connected_state, 0) AS bit), COALESCE(rs.synchronization_health_desc, ''), COALESCE(LOWER(r.secondary_role_allow_connections_desc), ''),
       COALESCE(r.backup_priority, 0), COALESCE(rs.last_connect_error_description, N'')
  FROM sys.availability_replicas AS r
  LEFT JOIN sys.dm_hadr_availability_replica_states AS rs ON rs.replica_id = r.replica_id
 WHERE r.group_id = CONVERT(uniqueidentifier, @p1)
 ORDER BY r.replica_server_name`, []any{id}, func(scan func(...any) error) error {
		var r engine.AvailabilityReplica
		err := scan(&r.Name, &r.Known, &r.Role, &r.Sync, &r.Automatic, &r.Connected, &r.Health, &r.Read, &r.Priority, &r.Error)
		r.Health = agHealth[r.Health]
		g.Replicas = append(g.Replicas, r)
		return err
	})
	if err != nil {
		return nil, err
	}
	// secondary_lag_seconds is 0 for a replica that is away, so the last
	// commits are compared, as SSMS does.
	err = s.each(ctx, "", `
SELECT r.replica_server_name, d.database_name, CAST(CASE WHEN ds.replica_id IS NULL THEN 0 ELSE 1 END AS bit), COALESCE(ds.is_primary_replica, 0),
       COALESCE(c.is_database_joined, 0), COALESCE(ds.synchronization_state_desc, ''), COALESCE(ds.synchronization_health_desc, ''),
       COALESCE(ds.is_suspended, 0), COALESCE(ds.suspend_reason_desc, ''), COALESCE(c.is_failover_ready, 0),
       ds.log_send_queue_size, ds.redo_queue_size, ds.redo_rate,
       CASE WHEN ds.is_primary_replica = 0 AND p.last_commit_time IS NOT NULL AND ds.last_commit_time IS NOT NULL
            THEN CASE WHEN ds.last_commit_time >= p.last_commit_time THEN 0 ELSE DATEDIFF_BIG(millisecond, ds.last_commit_time, p.last_commit_time) END END,
       COALESCE(CONVERT(varchar(19), ds.last_commit_time, 120), ''), COALESCE(CONVERT(varchar(30), ds.last_hardened_lsn), '')
  FROM sys.availability_databases_cluster AS d
  JOIN sys.availability_replicas AS r ON r.group_id = d.group_id
  LEFT JOIN sys.dm_hadr_database_replica_states AS ds ON ds.replica_id = r.replica_id AND ds.group_database_id = d.group_database_id
  LEFT JOIN sys.dm_hadr_database_replica_cluster_states AS c ON c.replica_id = r.replica_id AND c.group_database_id = d.group_database_id
  LEFT JOIN sys.dm_hadr_database_replica_states AS p ON p.group_database_id = d.group_database_id AND p.is_primary_replica = 1
 WHERE d.group_id = CONVERT(uniqueidentifier, @p1)
 ORDER BY d.database_name, r.replica_server_name`, []any{id}, func(scan func(...any) error) error {
		var d engine.AvailabilityDatabase
		err := scan(&d.Replica, &d.Database, &d.Known, &d.Primary, &d.Joined, &d.State, &d.Health, &d.Suspended, &d.Reason, &d.Ready,
			&d.SendKB, &d.RedoKB, &d.RedoRate, &d.BehindMs, &d.Commit, &d.LSN)
		d.Health = agHealth[d.Health]
		g.Copies = append(g.Copies, d)
		return err
	})
	if err != nil {
		return nil, err
	}
	agProblems(g)
	return g, nil
}

// agPeer is another server of a group, with the role it says it has.
type agPeer struct {
	*server
	role string
}

// agPeers picks the servers that are in the group, by its id: a server
// elsewhere can have the same name, and a group of the same name. One that
// does not answer in time is left out.
func agPeers(ctx context.Context, id string, peers map[string]engine.Server) map[string]agPeer {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	var mu sync.Mutex
	var wg sync.WaitGroup
	out := map[string]agPeer{}
	for name, p := range peers {
		s, ok := p.(*server)
		if !ok {
			continue
		}
		wg.Go(func() {
			role, found := "", false
			err := s.each(ctx, "", `
SELECT COALESCE(LOWER(rs.role_desc), '') FROM sys.availability_groups AS g
  LEFT JOIN sys.dm_hadr_availability_replica_states AS rs ON rs.group_id = g.group_id AND rs.is_local = 1
 WHERE g.group_id = CONVERT(uniqueidentifier, @p1)`, []any{id}, func(scan func(...any) error) error {
				found = true
				return scan(&role)
			})
			if err == nil && found {
				mu.Lock()
				out[name] = agPeer{s, role}
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return out
}

const (
	agPatience = 4 * time.Second  // how long the dashboard waits for a server
	agAskLimit = 30 * time.Second // how long the question itself may take
)

// agSlow is a server that is there, but gave no state of the group in time.
type agSlow struct{}

func (agSlow) Error() string { return "it answers, but too slowly to read the state of the group" }

// agAsk asks one server. A question that takes too long goes on without the
// one who asked: were it canceled, a slow server would never get to the end
// of compiling the queries, and would seem to be away for good. Meanwhile
// the server is not asked again.
func (s *server) agAsk(ctx context.Context, group string) (*engine.AvailabilityGroup, error) {
	type answer struct {
		g   *engine.AvailabilityGroup
		err error
	}
	late := func() error {
		pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 1500*time.Millisecond)
		defer cancel()
		if s.Ping(pctx) == nil {
			return agSlow{}
		}
		return context.DeadlineExceeded
	}
	if _, busy := s.asking.LoadOrStore(group, true); busy {
		// Another one may be about to have its answer.
		for {
			select {
			case <-ctx.Done():
				return nil, late()
			case <-time.After(50 * time.Millisecond):
			}
			if _, busy = s.asking.LoadOrStore(group, true); !busy {
				break
			}
		}
	}
	done := make(chan answer, 1)
	go func() {
		defer s.asking.Delete(group)
		actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agAskLimit)
		defer cancel()
		g, err := s.Availability(actx, group)
		done <- answer{g, err}
	}()
	select {
	case a := <-done:
		return a.g, a.err
	case <-ctx.Done():
		return nil, late()
	}
}

// agViews asks every server at once what it knows of the group. The ones
// that do not answer in time are in silent.
func agViews(ctx context.Context, group, id string, servers map[string]engine.Server) (views map[string]*engine.AvailabilityGroup, silent map[string]error) {
	ctx, cancel := context.WithTimeout(ctx, agPatience)
	defer cancel()
	views, silent = map[string]*engine.AvailabilityGroup{}, map[string]error{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	for name, p := range servers {
		s, ok := p.(*server)
		if !ok {
			continue
		}
		wg.Go(func() {
			g, err := s.agAsk(ctx, group)
			mu.Lock()
			defer mu.Unlock()
			if err == nil && g.ID == id {
				views[name] = g
			} else if err != nil && !errors.Is(err, errNoGroup) {
				silent[name] = err
			}
		})
	}
	wg.Wait()
	return views, silent
}

// agPrimaries gives the newest primary, and one that a failover left behind.
func agPrimaries(views map[string]*engine.AvailabilityGroup) (now, old string) {
	for name, g := range views {
		if g.Role != "primary" {
			continue
		}
		switch {
		case now == "":
			now = name
		case g.Seq > views[now].Seq:
			now, old = name, now
		default:
			old = name
		}
	}
	return now, old
}

// AvailabilityView implements engine.AvailabilityKeeper.
func (s *server) AvailabilityView(ctx context.Context, group, id, name string, peers map[string]engine.Server) (*engine.AvailabilityGroup, error) {
	if id == "" {
		own, err := s.Availability(ctx, group)
		if err != nil {
			return nil, err
		}
		id = own.ID
	}
	all := maps.Clone(peers)
	if all == nil {
		all = map[string]engine.Server{}
	}
	all[name] = s
	views, silent := agViews(ctx, group, id, all)
	if len(views) == 0 {
		if err := silent[name]; err != nil {
			return nil, err
		}
		return nil, errNoGroup
	}
	return agWhole(views, silent, name), nil
}

// agWhole puts together what the servers know. asked is the server whose
// dashboard it is.
func agWhole(views map[string]*engine.AvailabilityGroup, silent map[string]error, asked string) *engine.AvailabilityGroup {
	now, old := agPrimaries(views)
	names := slices.Sorted(maps.Keys(views))
	base := now
	if base == "" {
		if base = asked; views[asked] == nil {
			base = names[0]
		}
	}
	g := views[base]
	g.Asked = names
	say := func(f string, a ...any) { g.Problems = append(g.Problems, fmt.Sprintf(f, a...)) }
	view := func(name string) *engine.AvailabilityGroup {
		for n, v := range views {
			if strings.EqualFold(n, name) {
				return v
			}
		}
		return nil
	}
	if now == "" {
		cut := true // no server has a connection to a primary
		for _, n := range names {
			if n != base {
				agMerge(g, views[n], n)
			}
			for _, r := range views[n].Replicas {
				if strings.EqualFold(r.Name, n) && r.Connected && views[n].Role == "secondary" {
					cut = false
				}
			}
		}
		if g.Headless = cut; cut {
			g.Health, g.Problems = "bad", []string{}
			who := "The primary"
			if g.Primary != "" {
				who += " " + g.Primary
			}
			if g.Cluster == "external" {
				say("%s does not answer, and the other servers have lost it too. Pacemaker should make another server the primary by itself, in about a minute. If it does not, see what it says: sudo pcs status", who)
			} else {
				say("%s does not answer, and the other servers have lost it too. The databases cannot be changed until it comes back, or until another server takes over: use Fail Over.", who)
			}
		}
	}
	for i := range g.Replicas {
		r := &g.Replicas[i]
		v := view(r.Name)
		var why error
		for n, err := range silent {
			if strings.EqualFold(n, r.Name) {
				why = err
			}
		}
		isSilent := why != nil
		// It is there, and the primary knows how it is.
		if _, isError := sqlError(why); isSilent && now != "" && r.Known && (isError || errors.Is(why, agSlow{})) {
			isSilent = false
			say("GODBManager cannot read the state of the group from %s: %s. What is here comes from the primary.", r.Name, strings.TrimSuffix(why.Error(), "."))
		}
		switch {
		case isSilent:
			r.Down = "silent"
			if !g.Headless && (now == "" || r.Connected) {
				say("%s does not answer.", r.Name)
			}
		case v == nil && (now != "" && r.Known && !r.Connected || g.Headless && strings.EqualFold(r.Name, g.Primary)):
			r.Down = "lost"
		case v != nil && now != "" && v.Role == "resolving":
			r.Role = v.Role
			say("%s has not found its role after a failover yet.", r.Name)
		case old != "" && strings.EqualFold(r.Name, old):
			r.Role = "primary"
			g.Old = r.Name
		}
		if r.Down != "" {
			r.Health = "bad"
			if r.Role == "" && strings.EqualFold(r.Name, g.Primary) {
				r.Role = "primary"
			}
		}
	}
	if g.Old != "" {
		g.Health = "bad"
		g.Problems = append([]string{fmt.Sprintf("There are two primaries. %s took over in the last failover, but %s still takes changes too, and they will be lost. Keep applications away from it and use Rejoin.", now, g.Old)}, g.Problems...)
	}
	if g.Whole = now != ""; g.Whole {
		agReady(g)
	} else {
		g.Next = []string{}
	}
	g.Server, g.Role = asked, ""
	if v := view(asked); v == g {
		g.Role = map[bool]string{true: "primary", false: "secondary"}[now != "" && strings.EqualFold(now, asked)]
	} else if v != nil {
		g.Role = v.Role
	}
	return g
}

// agMerge adds to g what the server name knows of itself.
func agMerge(g, o *engine.AvailabilityGroup, name string) {
	for i, r := range o.Replicas {
		if strings.EqualFold(r.Name, name) && i < len(g.Replicas) && g.Replicas[i].Name == r.Name && !g.Replicas[i].Known {
			g.Replicas[i] = r
		}
	}
	for i, d := range o.Copies {
		if strings.EqualFold(d.Replica, name) && i < len(g.Copies) && g.Copies[i].Replica == d.Replica && g.Copies[i].Database == d.Database && !g.Copies[i].Known {
			g.Copies[i] = d
		}
	}
	for _, p := range o.Problems {
		if !slices.Contains(g.Problems, p) {
			g.Problems = append(g.Problems, p)
		}
	}
}

var suspendReasons = map[string]string{
	"SUSPEND_FROM_USER": "by a user", "SUSPEND_FROM_PARTNER": "after a forced failover", "SUSPEND_FROM_REDO": "after an error in redo",
	"SUSPEND_FROM_CAPTURE": "after an error in reading the log", "SUSPEND_FROM_APPLY": "after an error in writing the log",
	"SUSPEND_FROM_RESTART": "before the database was started again", "SUSPEND_FROM_UNDO": "after an error in undo",
	"SUSPEND_FROM_REVALIDATION": "when it was compared with the primary", "SUSPEND_FROM_XRF_UPDATE": "for a common point in the log that was not found",
}

// agProblems says in words what is wrong, and marks the numbers that are
// old: SQL Server goes on showing them for a replica that is away.
func agProblems(g *engine.AvailabilityGroup) {
	g.Problems = []string{}
	say := func(f string, a ...any) { g.Problems = append(g.Problems, fmt.Sprintf(f, a...)) }
	switch {
	case g.Role == "resolving":
		say("%s does not know its role now: the group has no primary that it can see, and its databases are not available here.", g.Server)
	case g.Role == "":
		say("%s is not joined to the group, or its state cannot be read.", g.Server)
	case g.Primary == "":
		say("No server is the primary.")
	}
	away := map[string]bool{}
	sync := map[string]bool{}
	ready := 0
	for _, r := range g.Replicas {
		sync[r.Name] = r.Sync
		if r.Known && !r.Connected {
			away[r.Name] = true
			text := oneLine(strings.TrimSpace(r.Error))
			if text != "" {
				text = ": " + text
			}
			say("%s is not connected%s", r.Name, cmpText(text, "."))
		}
	}
	behind := map[string]bool{}
	for i := range g.Copies {
		d := &g.Copies[i]
		d.Stale = away[d.Replica]
		if !d.Known || d.Primary {
			continue
		}
		switch {
		case d.Stale:
			behind[d.Replica] = true
		case !d.Joined:
			behind[d.Replica] = true
			say("%s on %s has not joined the group yet.", d.Database, d.Replica)
		case d.Suspended:
			behind[d.Replica] = true
			why := suspendReasons[d.Reason]
			if why != "" {
				why = " " + why
			}
			say("%s on %s was paused%s. The primary keeps its log until this copy goes on or is removed.", d.Database, d.Replica, why)
		case d.State != "SYNCHRONIZED" && (sync[d.Replica] || d.State != "SYNCHRONIZING"):
			behind[d.Replica] = true
			say("%s on %s is not synchronized (%s).", d.Database, d.Replica, strings.ToLower(d.State))
		}
	}
	if g.Role != "primary" {
		return
	}
	for _, r := range g.Replicas {
		if r.Role == "secondary" && r.Sync && !behind[r.Name] && !away[r.Name] {
			ready++
		}
	}
	if len(g.Copies) == 0 {
		say("The group has no databases.")
	} else if len(g.Replicas) > 1 && ready == 0 {
		say("No secondary is ready to take over without loss of data.")
	}
	if g.Required > ready {
		say("Commits wait: the group asks for %d synchronized secondaries, and %d are ready.", g.Required, ready)
	}
}

func cmpText(s, other string) string {
	if s == "" {
		return other
	}
	return s
}
