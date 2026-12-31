package mssql

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"godbmanager/internal/engine"
)

// Groups that a cluster looks after, and what a cluster does not see
// (ADR-0024).

// agReady marks the servers that can take over without loss, and the ones
// that are stuck. g is the state as the primary sees it.
func agReady(g *engine.AvailabilityGroup) {
	g.Next = []string{}
	primaryOK := false
	for _, r := range g.Replicas {
		if strings.EqualFold(r.Name, g.Primary) {
			primaryOK = r.Sync && (g.Cluster != "wsfc" || r.Automatic)
		}
	}
	for i := range g.Replicas {
		r := &g.Replicas[i]
		if strings.EqualFold(r.Name, g.Primary) || r.Down != "" || r.Role == "primary" {
			continue
		}
		copies := ownCopies(g, r.Name)
		ready := len(copies) > 0
		for _, d := range copies {
			ready = ready && d.Known && d.Ready && !d.Stale && !d.Suspended
			// Connected, not paused, and still nothing arrives: SQL Server can
			// stay so for good after a change of roles.
			if r.Connected && d.Known && d.Joined && !d.Suspended && d.State == "NOT SYNCHRONIZING" {
				r.Stuck = true
			}
		}
		r.Stuck = r.Stuck || r.Role == "resolving"
		if primaryOK && ready && r.Connected && r.Sync && r.Role == "secondary" && (g.Cluster != "wsfc" || r.Automatic) {
			g.Next = append(g.Next, r.Name)
		}
	}
}

// shellName is a name that needs no quotes in a shell or in XPath.
var shellName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

// pacemakerScript moves the group with the tools of the cluster. The name of
// the resource is only known there, so the script looks it up.
func pacemakerScript(group, target string) (string, error) {
	if !shellName.MatchString(group) || !shellName.MatchString(target) {
		return "", errors.New("Pacemaker manages this group, and its name or that of the server has characters that are not safe in a script. Move it by hand: pcs resource move.")
	}
	return fmt.Sprintf(`# Failover of %[1]s to %[2]s. Run it in a shell on any server of the cluster.

# 1. Find the resource of the group.
RES=$(sudo cibadmin --query --node-path --xpath "//nvpair[@name='ag_name' and @value='%[1]s']" | grep -oP "/(clone|master)\[@id='\K[^']+" | head -n 1)
echo "Resource: ${RES:?not found in this cluster}"

# 2. Move the primary, and wait for the cluster to finish.
ROLE=--master; pcs resource move --help | grep -q -e --promoted && ROLE=--promoted
sudo pcs resource move "$RES" %[2]s $ROLE
sudo crm_resource --wait --timeout=180s

# 3. Take back the preference for %[2]s, so that the cluster is free to choose again.
sudo pcs resource clear "$RES"
sudo pcs status
`, group, target), nil
}

// agBecame is the text of the error log about a replica that became the primary.
const agBecame = "to 'PRIMARY_NORMAL'"

// AvailabilityHistory implements engine.AvailabilityKeeper.
func (s *server) AvailabilityHistory(ctx context.Context, group, id, name string, peers map[string]engine.Server) (*engine.AvailabilityPast, error) {
	all := maps.Clone(peers)
	if all == nil {
		all = map[string]engine.Server{}
	}
	all[name] = s
	in := agPeers(ctx, id, all)
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	out, read := []engine.AvailabilityChange{}, []string{}
	var failback *bool
	var failed error // of the current log, which is always there
	var mu sync.Mutex
	var wg sync.WaitGroup
	wg.Go(func() { failback = s.agFailback(ctx, id) })
	for n, p := range in {
		wg.Go(func() {
			// The log starts anew with each start of the server. A number
			// that does not exist is an error, and the end.
			for log := range 3 {
				err := p.each(ctx, "", "DECLARE @n int = @p1; EXEC master.sys.xp_readerrorlog @n, 1, @p2, N'PRIMARY_NORMAL'", []any{log, "'" + group + "'"}, func(scan func(...any) error) error {
					var at time.Time
					var who, text string
					err := scan(&at, &who, &text)
					if err == nil && strings.Contains(text, agBecame) {
						mu.Lock()
						out = append(out, engine.AvailabilityChange{Server: n, At: at.Format("2006-01-02 15:04:05")})
						mu.Unlock()
					}
					return err
				})
				if err != nil {
					if log == 0 {
						mu.Lock()
						failed = fmt.Errorf("%s: %w", n, err)
						mu.Unlock()
					}
					return
				}
				if log == 0 {
					mu.Lock()
					read = append(read, n)
					mu.Unlock()
				}
			}
		})
	}
	wg.Wait()
	slices.Sort(read)
	slices.SortFunc(out, func(a, b engine.AvailabilityChange) int { return strings.Compare(b.At+b.Server, a.At+a.Server) })
	if len(out) == 0 && failed != nil {
		return nil, failed
	}
	return &engine.AvailabilityPast{Changes: out[:min(len(out), 10)], Read: read, Failback: failback}, nil
}

// agFailback reads from the registry whether the Windows cluster takes the
// group back to the server it prefers; SQL Server has no view of that. Every
// node has the same copy of these settings. The name of the group is read
// too: without it the key could not be read, and nothing is known.
func (s *server) agFailback(ctx context.Context, id string) *bool {
	var on *bool
	err := s.each(ctx, "", `
DECLARE @key nvarchar(200), @name nvarchar(300), @back int;
SELECT @key = N'Cluster\Groups\' + REPLACE(REPLACE(resource_group_id, N'{', N''), N'}', N'')
  FROM sys.availability_groups WHERE group_id = CONVERT(uniqueidentifier, @p1) AND cluster_type = 0;
IF @key IS NOT NULL
BEGIN
    EXEC master.dbo.xp_regread N'HKEY_LOCAL_MACHINE', @key, N'Name', @name OUTPUT, N'no_output';
    EXEC master.dbo.xp_regread N'HKEY_LOCAL_MACHINE', @key, N'AutoFailbackType', @back OUTPUT, N'no_output';
END
SELECT CAST(CASE WHEN @name IS NULL THEN 0 ELSE 1 END AS bit), CAST(CASE WHEN @back = 1 THEN 1 ELSE 0 END AS bit)`, []any{id}, func(scan func(...any) error) error {
		var known, back bool
		err := scan(&known, &back)
		if err == nil && known {
			on = &back
		}
		return err
	})
	if err != nil {
		return nil
	}
	return on
}

func repairPlan(g *engine.AvailabilityGroup, name string, connected bool) (*engine.FailoverPlan, error) {
	if !g.Whole {
		return nil, errors.New("The primary does not answer here. Connect to it in Object Explorer first.")
	}
	i := slices.IndexFunc(g.Replicas, func(r engine.AvailabilityReplica) bool { return strings.EqualFold(r.Name, name) })
	switch {
	case g.Cluster == "wsfc": // the roles are up to Windows; not tried there
		return nil, errors.New("A Windows cluster gives the servers their roles itself. Look at Failover Cluster Manager and at the error log of the server.")
	case i < 0:
		return nil, fmt.Errorf("%s is not in this group.", name)
	case strings.EqualFold(name, g.Primary) || g.Replicas[i].Role == "primary":
		return nil, fmt.Errorf("%s is a primary. This is only for secondaries.", name)
	case !g.Replicas[i].Stuck:
		return nil, fmt.Errorf("%s is not stuck any more. Nothing has to be done.", name)
	case !connected:
		return nil, fmt.Errorf("Connect to %s in Object Explorer first, as sysadmin.", name)
	}
	p := &engine.FailoverPlan{Primary: g.Primary, Targets: []engine.FailoverTarget{}, Warnings: []string{}, Steps: []engine.FailoverStep{
		{Kind: foDemote, Server: g.Replicas[i].Name, Text: "Hear its role again, and connect to the primary anew", SQL: []string{agSQL(g.Name, "SET (ROLE = SECONDARY)")}},
	}}
	p.Script = agScript(p, fmt.Sprintf("Repair of %s in %s.", oneLine(name), oneLine(g.Name)))
	return p, nil
}

func (s *server) repairPlan(ctx context.Context, group, id, name string, servers map[string]engine.Server) (*engine.FailoverPlan, map[string]*engine.AvailabilityGroup, error) {
	views, silent := agViews(ctx, group, id, servers)
	if len(views) == 0 {
		return nil, nil, errNoGroup
	}
	_, connected := views[name]
	p, err := repairPlan(agWhole(views, silent, slices.Sorted(maps.Keys(views))[0]), name, connected)
	return p, views, err
}

// RepairPlan implements engine.AvailabilityRescuer.
func (s *server) RepairPlan(ctx context.Context, group, id, name string, servers map[string]engine.Server) (*engine.FailoverPlan, error) {
	p, _, err := s.repairPlan(ctx, group, id, name, servers)
	return p, err
}

// Repair implements engine.AvailabilityRescuer.
func (s *server) Repair(ctx context.Context, group, id, name, script string, servers map[string]engine.Server, progress func(done, total int)) (*engine.FailoverResult, error) {
	p, _, err := s.repairPlan(ctx, group, id, name, servers)
	if err != nil {
		return nil, err
	}
	if p.Script != script {
		return nil, errors.New("The group has changed, and the steps with it. Look at them again.")
	}
	primary, _ := servers[p.Primary].(*server)
	peer, _ := servers[name].(*server)
	if primary == nil || peer == nil {
		return nil, errNoGroup
	}
	progress(0, 1)
	if err := peer.agRetry(ctx, p.Steps[0].SQL[0], agRetryFor); err != nil {
		return nil, err
	}
	if err := primary.follow(ctx, group, name, peer, 40*time.Second); err != nil {
		return nil, fmt.Errorf("The command was accepted, but %s still does not follow %s: %s See its error log.", name, p.Primary, err)
	}
	progress(1, 1)
	return &engine.FailoverResult{Primary: p.Primary, Left: []string{}, Failed: []int{}}, nil
}
