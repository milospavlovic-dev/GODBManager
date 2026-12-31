package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestAGDeletePlan(t *testing.T) {
	group := func(cluster string) *engine.AvailabilityGroup {
		g := &engine.AvailabilityGroup{Name: "g]", Cluster: cluster, Server: "a", Role: "primary", Primary: "a"}
		for _, n := range []string{"a", "b", "c"} {
			g.Replicas = append(g.Replicas, engine.AvailabilityReplica{Name: n})
			g.Copies = append(g.Copies, engine.AvailabilityDatabase{Replica: n, Database: "d'"})
		}
		return g
	}
	onlyB := func(n string) bool { return n == "b" }
	for _, x := range []struct {
		cluster string
		copies  bool
		steps   string
	}{{"wsfc", false, "drop:a "}, {"wsfc", true, "drop:a copy:b "}, {"none", false, "drop:a peer:b "}, {"none", true, "drop:a peer:b copy:b "}} {
		p, err := agDeletePlan(group(x.cluster), []string{"lis"}, x.copies, onlyB)
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		for _, s := range p.Steps {
			got += s.Kind + ":" + s.Server + " "
			// The primary has the only good copy.
			if s.Server == "a" && strings.Contains(strings.Join(s.SQL, " "), "DROP DATABASE") {
				t.Error("a database of the primary would be deleted")
			}
		}
		if got != x.steps {
			t.Errorf("%+v: %s", x, got)
		}
		w := strings.Join(p.Warnings, "\n")
		if !strings.Contains(w, "connect to lis") || !strings.Contains(w, "connection to c") || strings.Contains(w, "stay, RESTORING") == x.copies || !strings.Contains(p.Script, "DROP AVAILABILITY GROUP [g]]];") {
			t.Errorf("%s\n%s", w, p.Script)
		}
	}
	if q := agDropCopy("d'"); q != "IF EXISTS (SELECT 1 FROM sys.databases WHERE name = N'd''' AND state = 1 AND replica_id IS NULL) DROP DATABASE [d']" {
		t.Error(q)
	}
	g := group("wsfc")
	g.Role = "secondary"
	for _, g := range []*engine.AvailabilityGroup{g, group("external")} {
		if _, err := agDeletePlan(g, nil, true, onlyB); err == nil {
			t.Errorf("%s %s was accepted", g.Role, g.Cluster)
		}
	}
}

func TestListenerSQL(t *testing.T) {
	wsfc := &engine.ListenerChoices{Primary: "W1", Cluster: "wsfc", Networks: []engine.ListenerAddress{{IP: "192.168.1.0", Mask: "255.255.255.0"}, {IP: "10.1.0.0", Mask: "255.255.0.0"}}}
	n := func(name string, port int, a ...string) engine.NewListener {
		l := engine.NewListener{Group: "g", Name: name, Port: port}
		for i := 0; i < len(a); i += 2 {
			l.Addresses = append(l.Addresses, engine.ListenerAddress{IP: a[i], Mask: a[i+1]})
		}
		return l
	}
	const m = "255.255.255.0"
	sql, _, err := listenerSQL(wsfc, n("sql-lis", 1433, "192.168.1.42", m, "10.1.2.3", "255.255.0.0"))
	if want := "ALTER AVAILABILITY GROUP [g] ADD LISTENER N'sql-lis' (WITH IP ((N'192.168.1.42', N'255.255.255.0'), (N'10.1.2.3', N'255.255.0.0')), PORT = 1433)"; err != nil || sql != want {
		t.Error(sql, err)
	}
	if sql, _, err := listenerSQL(wsfc, n("l", 1, "fd00::5", "")); err != nil || !strings.Contains(sql, "((N'fd00::5'))") {
		t.Error(sql, err)
	}
	for want, l := range map[string]engine.NewListener{
		"DNS name":        n("a.b", 1433, "192.168.1.42", m),
		"its own name":    n("w1", 1433, "192.168.1.42", m),
		"from 1 to 65535": n("l", 0, "192.168.1.42", m),
		"Give the":        n("l", 1433),
		"can have":        n("l", 1433, "192.168.1", m),
		"mask is not":     n("l", 1433, "192.168.1.42", "255.0.255.0"),
		"network itself":  n("l", 1433, "192.168.1.255", m),
		"no network":      n("l", 1433, "192.168.101.42", m),
		"there twice":     n("l", 1433, "192.168.1.42", m, "192.168.1.42", m),
		"one for each":    n("l", 1433, "192.168.1.42", m, "192.168.1.43", m),
	} {
		if _, _, err := listenerSQL(wsfc, l); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	for want, x := range map[string]*engine.ListenerChoices{"already": {Cluster: "wsfc", Exists: "old"}, "Pacemaker": {Cluster: "external"}} {
		if _, _, err := listenerSQL(x, n("l", 1433, "192.168.1.42", m)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestMaskBits(t *testing.T) {
	for mask, want := range map[string]int{"255.255.255.0": 24, "255.255.255.255": 32, "255.255.240.0": 20, "0.0.0.0": 0, "255.0.255.0": -1, "24": -1, "ffff::": -1} {
		if got := maskBits(mask); got != want {
			t.Errorf("%s: %d", mask, got)
		}
	}
}
