package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func failoverGroup() *engine.AvailabilityGroup {
	g := &engine.AvailabilityGroup{Name: "a]g", Cluster: "none", Server: "a", Role: "primary", Primary: "a", Replicas: []engine.AvailabilityReplica{
		{Name: "a", Known: true, Sync: true, Connected: true}, {Name: "b", Known: true, Sync: true, Connected: true}, {Name: "c", Known: true, Connected: true}}}
	for _, r := range g.Replicas {
		g.Copies = append(g.Copies, engine.AvailabilityDatabase{Replica: r.Name, Database: "db", Known: true, Joined: true, Primary: r.Name == "a", Ready: r.Sync})
	}
	return g
}

func TestFailoverPlan(t *testing.T) {
	all := func(string) bool { return true }
	p, err := failoverPlan(failoverGroup(), "b", all)
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, s := range p.Steps {
		got += s.Kind + ":" + s.Server + " "
	}
	if got != "wait:a offline:a promote:b unwait:b demote:a demote:c resume:a resume:c " {
		t.Error(got)
	}
	if !strings.Contains(p.Script, "ALTER AVAILABILITY GROUP [a]]g] SET (REQUIRED_SYNCHRONIZED_SECONDARIES_TO_COMMIT = 0);") || len(p.Warnings) != 1 {
		t.Errorf("%s %q", p.Script, p.Warnings)
	}
	if p.Targets[1].Why != "it commits asynchronously" {
		t.Errorf("%+v", p.Targets)
	}
	// Without a connection to c its steps are left out, with a warning.
	p, err = failoverPlan(failoverGroup(), "b", func(n string) bool { return n == "b" })
	if err != nil || strings.Contains(p.Script, "On c") || len(p.Warnings) != 2 {
		t.Errorf("%v %+v", err, p)
	}
	g := failoverGroup()
	g.Required = 1
	if p, err = failoverPlan(g, "b", all); err != nil || strings.Contains(p.Script, "REQUIRED") {
		t.Errorf("%v %+v", err, p)
	}
	g = failoverGroup()
	g.Cluster = "wsfc"
	if p, err = failoverPlan(g, "b", all); err != nil || len(p.Steps) != 1 || p.Steps[0].Server != "b" || p.Steps[0].SQL[0] != "ALTER AVAILABILITY GROUP [a]]g] FAILOVER" {
		t.Errorf("%v %+v", err, p)
	}
	for name, x := range map[string]struct {
		target string
		change func(*engine.AvailabilityGroup)
		want   string
	}{
		"asynchronous":    {"c", func(*engine.AvailabilityGroup) {}, "commits asynchronously"},
		"not synchronous": {"b", func(g *engine.AvailabilityGroup) { g.Replicas[0].Sync = false }, "the primary commits asynchronously"},
		"paused":          {"b", func(g *engine.AvailabilityGroup) { g.Copies[1].Suspended = true }, "db is not synchronized"},
		"not ready":       {"b", func(g *engine.AvailabilityGroup) { g.Copies[1].Ready = false }, "db is not synchronized"},
		"away":            {"b", func(g *engine.AvailabilityGroup) { g.Replicas[1].Connected = false }, "no connection"},
		"other lags":      {"b", func(g *engine.AvailabilityGroup) { g.Replicas[2].Sync = true }, "c is synchronous and not synchronized"},
		"secondary":       {"b", func(g *engine.AvailabilityGroup) { g.Role, g.Server = "secondary", "b" }, "from a, the primary"},
		"resolving":       {"b", func(g *engine.AvailabilityGroup) { g.Role, g.Primary = "resolving", "" }, "not the primary"},
		"unsafe name":     {"b", func(g *engine.AvailabilityGroup) { g.Cluster = "external" }, "not safe in a script"},
		"unknown":         {"x", func(*engine.AvailabilityGroup) {}, "not a secondary"},
		"itself":          {"a", func(*engine.AvailabilityGroup) {}, "not a secondary"},
		"empty":           {"b", func(g *engine.AvailabilityGroup) { g.Copies = nil }, "no databases"},
	} {
		g := failoverGroup()
		x.change(g)
		if _, err := failoverPlan(g, x.target, all); err == nil || !strings.Contains(err.Error(), x.want) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, err := failoverPlan(failoverGroup(), "b", func(string) bool { return false }); err == nil || !strings.Contains(err.Error(), "connect to it") {
		t.Error(err)
	}
}

func TestFailoverRisk(t *testing.T) {
	all := func(string) bool { return true }
	for _, cluster := range []string{"wsfc", "external"} {
		g := failoverGroup()
		g.Cluster, g.Name = cluster, "ag"
		if p, err := failoverPlan(g, "b", all); err != nil || p.Risk {
			t.Errorf("%s: all well: %v %+v", cluster, err, p)
		}
		g.Replicas[2].Connected = false
		if p, err := failoverPlan(g, "b", all); err != nil || !p.Risk || !strings.Contains(p.Warnings[0], "c is not available. After this failover only a can") {
			t.Errorf("%s: c away: %v %+v", cluster, err, p)
		}
		if _, err := failoverPlan(g, "c", all); err == nil {
			t.Errorf("%s: a failover to a server that is away", cluster)
		}
		g.Replicas[2].Connected, g.Replicas[2].Sync = true, true // its database is not ready
		if p, err := failoverPlan(g, "b", all); err != nil || !p.Risk || !strings.Contains(p.Warnings[0], "c is not synchronized") {
			t.Errorf("%s: c behind: %v %+v", cluster, err, p)
		}
	}
}
