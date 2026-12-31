package mssql

import (
	"slices"
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestPacemakerPlan(t *testing.T) {
	g := failoverGroup()
	g.Cluster, g.Name = "external", "ag1"
	// No connection to the target is needed: the cluster does it.
	p, err := failoverPlan(g, "b", func(string) bool { return false })
	if err != nil || !p.ByHand || len(p.Steps) != 0 || !strings.Contains(p.Script, "@value='ag1'") || !strings.Contains(p.Script, `resource move "$RES" b $ROLE`) {
		t.Fatalf("%v %+v", err, p)
	}
	for _, bad := range []string{"a b", "a'b", "$(x)", "-x", "", "a\nb"} {
		if _, err := pacemakerScript(bad, "b"); err == nil {
			t.Errorf("group %q", bad)
		}
		if _, err := pacemakerScript("g", bad); err == nil {
			t.Errorf("server %q", bad)
		}
	}
}

func TestAvailabilityReady(t *testing.T) {
	whole := func(cluster string, change func(a, b *engine.AvailabilityReplica, d *engine.AvailabilityDatabase)) *engine.AvailabilityGroup {
		views, silent := haViews("a")
		g := views["a"]
		g.Cluster = cluster
		for i := range g.Copies {
			g.Copies[i].State, g.Copies[i].Ready = "SYNCHRONIZED", g.Copies[i].Replica != "c"
		}
		change(&g.Replicas[0], &g.Replicas[1], &g.Copies[1])
		return agWhole(views, silent, "a")
	}
	type (
		rep = *engine.AvailabilityReplica
		db  = *engine.AvailabilityDatabase
	)
	for name, x := range map[string]struct {
		cluster string
		change  func(a, b rep, d db)
		next    []string
		stuck   bool
	}{
		"ready":          {"external", func(a, b rep, d db) {}, []string{"b"}, false},
		"not ready":      {"external", func(a, b rep, d db) { d.Ready = false }, []string{}, false},
		"primary async":  {"external", func(a, b rep, d db) { a.Sync = false }, []string{}, false},
		"stuck":          {"external", func(a, b rep, d db) { d.Ready, d.State = false, "NOT SYNCHRONIZING" }, []string{}, true},
		"paused by user": {"external", func(a, b rep, d db) { d.Ready, d.State, d.Suspended = false, "NOT SYNCHRONIZING", true }, []string{}, false},
		"away":           {"external", func(a, b rep, d db) { b.Connected, d.State = false, "NOT SYNCHRONIZING" }, []string{}, false},
		"wsfc by hand":   {"wsfc", func(a, b rep, d db) { a.Automatic = true }, []string{}, false},
		"wsfc automatic": {"wsfc", func(a, b rep, d db) { a.Automatic, b.Automatic = true, true }, []string{"b"}, false},
		"wsfc one-sided": {"wsfc", func(a, b rep, d db) { b.Automatic = true }, []string{}, false},
	} {
		g := whole(x.cluster, x.change)
		if !slices.Equal(g.Next, x.next) || g.Replicas[1].Stuck != x.stuck {
			t.Errorf("%s: next %v, stuck %v", name, g.Next, g.Replicas[1].Stuck)
		}
		_, err := repairPlan(g, "b", true)
		if (err == nil) != x.stuck {
			t.Errorf("%s: repair %v", name, err)
		}
	}
	g := whole("external", func(a, b rep, d db) { d.State = "NOT SYNCHRONIZING" })
	if p, err := repairPlan(g, "b", true); err != nil || p.Steps[0].SQL[0] != "ALTER AVAILABILITY GROUP [g] SET (ROLE = SECONDARY)" || p.Steps[0].Server != "b" {
		t.Errorf("%v %+v", err, p)
	}
	for name, connected := range map[string]bool{"a": true, "b": false, "x": true} {
		if _, err := repairPlan(g, name, connected); err == nil {
			t.Errorf("repair of %s was allowed", name)
		}
	}
}

func TestRepairPlanWindows(t *testing.T) {
	g := &engine.AvailabilityGroup{Whole: true, Name: "g", Cluster: "wsfc", Primary: "a", Replicas: []engine.AvailabilityReplica{{Name: "b", Role: "secondary", Stuck: true}}}
	if _, err := repairPlan(g, "b", true); err == nil || !strings.Contains(err.Error(), "Windows cluster") {
		t.Error(err)
	}
	g.Cluster = "external"
	if _, err := repairPlan(g, "b", true); err != nil {
		t.Error(err)
	}
}
