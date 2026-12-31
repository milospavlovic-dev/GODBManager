package mssql

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestAvailabilityProblems(t *testing.T) {
	group := func() *engine.AvailabilityGroup {
		g := &engine.AvailabilityGroup{Server: "a", Role: "primary", Primary: "a", Replicas: []engine.AvailabilityReplica{
			{Name: "a", Known: true, Role: "primary", Sync: true, Connected: true}, {Name: "b", Known: true, Role: "secondary", Sync: true, Connected: true},
			{Name: "c", Known: true, Role: "secondary", Connected: true}}}
		for _, r := range g.Replicas {
			g.Copies = append(g.Copies, engine.AvailabilityDatabase{Replica: r.Name, Database: "db", Known: true, Joined: true, Primary: r.Name == "a",
				State: map[bool]string{true: "SYNCHRONIZED", false: "SYNCHRONIZING"}[r.Sync]})
		}
		return g
	}
	for name, x := range map[string]struct {
		change func(*engine.AvailabilityGroup)
		want   []string
	}{
		"well": {func(*engine.AvailabilityGroup) {}, nil},
		"async away": {func(g *engine.AvailabilityGroup) {
			g.Replicas[2].Connected = false
			g.Replicas[2].Error = "timeout\r\n"
		}, []string{"c is not connected: timeout"}},
		"sync away": {func(g *engine.AvailabilityGroup) { g.Replicas[1].Connected = false; g.Required = 1 },
			[]string{"b is not connected.", "No secondary is ready", "Commits wait"}},
		"paused": {func(g *engine.AvailabilityGroup) {
			g.Copies[1].Suspended = true
			g.Copies[1].Reason = "SUSPEND_FROM_USER"
		}, []string{"db on b was paused by a user.", "No secondary"}},
		"catching up":  {func(g *engine.AvailabilityGroup) { g.Copies[1].State = "SYNCHRONIZING" }, []string{"db on b is not synchronized (synchronizing)", "No secondary"}},
		"async paused": {func(g *engine.AvailabilityGroup) { g.Copies[2].Suspended = true }, []string{"db on c was paused. The"}},
		"resolving":    {func(g *engine.AvailabilityGroup) { g.Role, g.Primary = "resolving", "" }, []string{"does not know its role"}},
		"secondary sees itself": {func(g *engine.AvailabilityGroup) {
			g.Server, g.Role = "b", "secondary"
			for _, i := range []int{0, 2} {
				g.Replicas[i] = engine.AvailabilityReplica{Name: g.Replicas[i].Name}
				g.Copies[i] = engine.AvailabilityDatabase{Replica: g.Replicas[i].Name, Database: "db"}
			}
		}, nil},
	} {
		g := group()
		x.change(g)
		agProblems(g)
		if len(g.Problems) != len(x.want) {
			t.Errorf("%s: %q", name, g.Problems)
			continue
		}
		for i, w := range x.want {
			if !strings.Contains(g.Problems[i], w) {
				t.Errorf("%s: %q, want %q", name, g.Problems[i], w)
			}
		}
		if g.Copies[1].Stale != (name == "sync away") {
			t.Errorf("%s: stale %v", name, g.Copies[1].Stale)
		}
	}
}

// haViews are what three servers know: a is the primary, or gone.
func haViews(primary string, away ...string) (map[string]*engine.AvailabilityGroup, map[string]error) {
	views, silent := map[string]*engine.AvailabilityGroup{}, map[string]error{}
	gone := func(n string) bool { return slices.Contains(away, n) }
	for _, me := range []string{"a", "b", "c"} {
		if gone(me) {
			silent[me] = errors.New("no answer")
			continue
		}
		g := &engine.AvailabilityGroup{ID: "1", Seq: 1, Name: "g", Cluster: "none", Server: me, Primary: primary, Role: "secondary"}
		if me == primary {
			g.Role = "primary"
		}
		for _, r := range []string{"a", "b", "c"} {
			known := me == primary || r == me
			x := engine.AvailabilityReplica{Name: r, Sync: r != "c", Known: known, Connected: known && !gone(r) && (me == primary || !gone(primary))}
			d := engine.AvailabilityDatabase{Replica: r, Database: "db", Known: known, Joined: known, Primary: r == primary, LSN: map[string]string{"a": "900", "b": "900", "c": "80"}[r]}
			if known {
				x.Role = map[bool]string{true: "primary", false: "secondary"}[r == primary]
			}
			g.Replicas, g.Copies = append(g.Replicas, x), append(g.Copies, d)
		}
		views[me] = g
	}
	return views, silent
}

func TestAvailabilityWhole(t *testing.T) {
	has := func(g *engine.AvailabilityGroup, s string) bool {
		return strings.Contains(strings.Join(g.Problems, "\n"), s)
	}
	v, s := haViews("a")
	if g := agWhole(v, s, "b"); strings.Join(g.Asked, "") != "abc" || !g.Whole || g.Role != "secondary" || g.Server != "b" || g.Headless || len(g.Problems) != 0 {
		t.Errorf("well: %+v", g)
	}
	v, s = haViews("a", "c")
	if g := agWhole(v, s, "a"); g.Replicas[2].Down != "silent" || g.Role != "primary" {
		t.Errorf("secondary away: %+v", g)
	}
	// Asked at the dashboard of the primary that is gone.
	v, s = haViews("a", "a")
	if g := agWhole(v, s, "a"); g.Whole || !g.Headless || g.Replicas[0].Down != "silent" || g.Replicas[0].Role != "primary" || !g.Replicas[2].Known || g.Role != "" || !has(g, "primary a does not answer") {
		t.Errorf("primary away: %+v", g)
	}
	// The others have not noticed it yet.
	v, s = haViews("a", "a")
	v["b"].Replicas[1].Connected = true
	if g := agWhole(v, s, "b"); g.Headless || !has(g, "a does not answer.") {
		t.Errorf("just gone: %+v", g)
	}
	// The primary is not connected here, but works.
	v, _ = haViews("a")
	delete(v, "a")
	if g := agWhole(v, nil, "b"); g.Headless || g.Whole || g.Replicas[0].Down != "" {
		t.Errorf("not connected here: %+v", g)
	}
	v, _ = haViews("a")
	v["b"].Role = "resolving"
	if g := agWhole(v, nil, "a"); g.Replicas[1].Role != "resolving" || !has(g, "b has not found its role") {
		t.Errorf("resolving: %+v", g)
	}
	v, _ = haViews("b")
	v["b"].Seq = 2
	v["a"].Role = "primary"
	for _, asked := range []string{"a", "b", "c"} {
		v, _ := haViews("b")
		v["b"].Seq = 2
		v["a"].Role = "primary"
		if g := agWhole(v, nil, asked); g.Old != "a" || g.Primary != "b" || g.Replicas[0].Role != "primary" || !has(g, "two primaries") {
			t.Errorf("two primaries from %s: %+v", asked, g)
		}
	}
	if _, _, err := rejoinPlan(v, "b", true); err == nil {
		t.Error("the new primary may not be rejoined")
	}
	p, now, err := rejoinPlan(v, "a", true)
	if err != nil || now != "b" || len(p.Steps) != 4 || p.Steps[0].Kind != foSave || !strings.Contains(p.Script, "N'db_before_rejoin_1.bak'") {
		t.Errorf("%+v %v", p, err)
	}
	if p, _, _ = rejoinPlan(v, "a", false); len(p.Steps) != 3 || len(p.Warnings) != 2 {
		t.Errorf("%+v", p)
	}
	v["b"].Seq = 1
	if _, _, err := rejoinPlan(v, "a", true); err == nil {
		t.Error("nobody knows which is the new one")
	}
}

// In a cluster of Windows SQL Server refuses to be told who follows.
func TestForcePlanInWindowsCluster(t *testing.T) {
	v, s := haViews("a", "a")
	for cluster, demotes := range map[string]bool{"none": true, "wsfc": false} {
		for _, g := range v {
			g.Cluster = cluster
		}
		p, err := forcePlan(v, s, "b")
		if err != nil {
			t.Fatal(err)
		}
		if strings.Contains(p.Script, "SET (ROLE = SECONDARY)") != demotes || !strings.Contains(p.Script, "SET HADR RESUME") {
			t.Errorf("%s:\n%s", cluster, p.Script)
		}
	}
}

func TestForcePlan(t *testing.T) {
	v, s := haViews("a", "a")
	p, err := forcePlan(v, s, "")
	if err != nil || len(p.Targets) != 2 || p.Targets[0].Name != "b" || !strings.Contains(p.Targets[1].Note, "is behind") {
		t.Fatalf("%+v %v", p, err)
	}
	v["b"].Required = 1
	v["b"].Copies[1].Suspended = true
	if p, err = forcePlan(v, s, "b"); err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, x := range p.Steps {
		got += x.Kind + ":" + x.Server + " "
	}
	if got != "promote:b lower:b unwait:b demote:c resume:c " {
		t.Error(got)
	}
	// The group can have the names in other letters than the servers.
	for _, g := range v {
		for i := range g.Replicas {
			g.Replicas[i].Name = strings.ToUpper(g.Replicas[i].Name)
			g.Replicas[i].Sync = true
		}
	}
	if p, err = forcePlan(v, s, "b"); err != nil || slices.ContainsFunc(p.Steps, func(x engine.FailoverStep) bool { return x.Kind == foLower }) {
		t.Errorf("c is synchronous and answers, so nothing is lowered: %+v %v", p, err)
	}
	if p, err = forcePlan(v, s, "c"); err != nil || !strings.Contains(strings.Join(p.Warnings, "\n"), "Another server has more data than c") {
		t.Errorf("%+v %v", p, err)
	}
	if p, _ = forcePlan(v, nil, "b"); !strings.Contains(strings.Join(p.Warnings, "\n"), "Make sure of it first") {
		t.Errorf("%+v", p)
	}
	v["b"].Replicas[1].Connected = true
	if _, err = forcePlan(v, s, "b"); err == nil || !strings.Contains(err.Error(), "still has a connection") {
		t.Error(err)
	}
	v, s = haViews("a")
	if _, err = forcePlan(v, s, "b"); err == nil || !strings.Contains(err.Error(), "a is the primary and answers") {
		t.Error(err)
	}
	if !lsnBehind("80", "900") || lsnBehind("900", "900") {
		t.Error("lsn")
	}
}

// A server that is only slow is not away.
func TestAGWholeSlow(t *testing.T) {
	whole := func(connected bool, why error) *engine.AvailabilityGroup {
		g := &engine.AvailabilityGroup{Name: "ag", Cluster: "wsfc", Role: "primary", Server: "a", Primary: "a", Replicas: []engine.AvailabilityReplica{
			{Name: "a", Known: true, Connected: true, Role: "primary"}, {Name: "b", Known: true, Connected: connected, Role: "secondary"}}}
		return agWhole(map[string]*engine.AvailabilityGroup{"a": g}, map[string]error{"b": why}, "a")
	}
	for i, x := range []struct {
		connected bool
		why       error
		down      string
	}{{true, agSlow{}, ""}, {false, agSlow{}, "lost"}, {true, context.DeadlineExceeded, "silent"}, {false, context.DeadlineExceeded, "silent"}} {
		g := whole(x.connected, x.why)
		if g.Replicas[1].Down != x.down || strings.Contains(strings.Join(g.Problems, " "), "cannot read") != errors.Is(x.why, agSlow{}) {
			t.Errorf("%d: %q %q", i, g.Replicas[1].Down, g.Problems)
		}
	}
}
