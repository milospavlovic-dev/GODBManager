package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func agTestHosts() map[string]*agHost {
	win := func(name string) *agHost {
		return &agHost{name: name, real: name, machine: name, domain: "home.lab", netbios: "HOME", cluster: "WC", quorum: "NORMAL_QUORUM", platform: "Windows",
			major: 17, edition: 3, hadr: true, account: `HOME\svc`, system: `NT AUTHORITY\SYSTEM`}
	}
	return map[string]*agHost{"W1": win("W1"), "W2": win("W2")}
}

func agTestNew() engine.NewAvailability {
	return engine.NewAvailability{Name: "ag]1", Databases: []string{"a", "b"}, Replicas: []engine.NewReplica{
		{Name: "W1", Host: "W1.home.lab", Sync: true, Automatic: true, Read: "no"}, {Name: "W2", Host: "W2.home.lab", Sync: true, Automatic: true, Read: "all"}}}
}

var agTestDBs = []engine.AvailabilityCandidate{{Name: "a"}, {Name: "b", Full: true, Backup: true}, {Name: "c", Why: "It is read-only."}}

func TestAGCreatePlan(t *testing.T) {
	p, err := agCreatePlan(agTestNew(), agTestHosts(), agTestDBs)
	if err != nil {
		t.Fatal(err)
	}
	kinds := ""
	for _, s := range p.Steps {
		kinds += s.Kind + ":" + s.Server + " "
	}
	if kinds != "prepare:W1 prepare:W2 backup:W1 create:W1 join:W2 add:W1 wait:W1 " {
		t.Error(kinds)
	}
	for _, want := range []string{
		"CREATE ENDPOINT [Hadr_endpoint] STATE = STARTED AS TCP (LISTENER_PORT = 5022)", `CREATE LOGIN [HOME\svc] FROM WINDOWS`, `TO [NT AUTHORITY\SYSTEM]`,
		"ALTER DATABASE [b] SET RECOVERY FULL;\nBACKUP DATABASE [b] TO DISK = N'b_before_ag.bak' WITH CHECKSUM;",
		"CREATE AVAILABILITY GROUP [ag]]1] WITH (CLUSTER_TYPE = WSFC, DB_FAILOVER = ON", "N'TCP://W2.home.lab:5022', AVAILABILITY_MODE = SYNCHRONOUS_COMMIT, FAILOVER_MODE = AUTOMATIC",
		"ALTER AVAILABILITY GROUP [ag]]1] JOIN;\n", "ADD DATABASE [a];",
	} {
		if !strings.Contains(p.Script, want) {
			t.Errorf("no %q in\n%s", want, p.Script)
		}
	}
	if strings.Contains(p.Script, "BACKUP DATABASE [a]") {
		t.Error("a was backed up already")
	}
	if w := strings.Join(p.Warnings, "\n"); !strings.Contains(w, "W1 (5022), W2 (5022)") || strings.Contains(w, "No server takes over") {
		t.Error(w)
	}
}

func TestAGCreatePlanRefuses(t *testing.T) {
	for want, change := range map[string]func(*engine.NewAvailability, map[string]*agHost){
		"a name":              func(n *engine.NewAvailability, _ map[string]*agHost) { n.Name = " " },
		"one more server":     func(n *engine.NewAvailability, _ map[string]*agHost) { n.Replicas = n.Replicas[:1] },
		"one database":        func(n *engine.NewAvailability, _ map[string]*agHost) { n.Databases = nil },
		"read-only":           func(n *engine.NewAvailability, _ map[string]*agHost) { n.Databases = []string{"c"} },
		"no longer":           func(n *engine.NewAvailability, _ map[string]*agHost) { n.Databases = []string{"x"} },
		"chosen twice":        func(n *engine.NewAvailability, _ map[string]*agHost) { n.Replicas[1].Name = "W1" },
		"without a port":      func(n *engine.NewAvailability, _ map[string]*agHost) { n.Replicas[1].Host = "w2:5022'" },
		"needs synchronous":   func(n *engine.NewAvailability, _ map[string]*agHost) { n.Replicas[1].Sync = false },
		"not in the same":     func(_ *engine.NewAvailability, x map[string]*agHost) { x["W2"].cluster = "other" },
		"not enabled":         func(_ *engine.NewAvailability, x map[string]*agHost) { x["W2"].hadr = false },
		"older":               func(_ *engine.NewAvailability, x map[string]*agHost) { x["W2"].major = 16 },
		"cannot recognize":    func(_ *engine.NewAvailability, x map[string]*agHost) { x["W2"].account = `.\svc` },
		"needs a Windows clu": func(_ *engine.NewAvailability, x map[string]*agHost) { x["W1"].cluster, x["W2"].cluster = "", "" },
	} {
		n, x := agTestNew(), agTestHosts()
		change(&n, x)
		if _, err := agCreatePlan(n, x, agTestDBs); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
}

func TestAGFirewall(t *testing.T) {
	const rule = "New-NetFirewallRule -DisplayName \"SQL Server Always On\" -Direction Inbound -Protocol TCP -LocalPort "
	x := agTestHosts()
	for want, port := range map[string]int{
		"on each server: " + rule + "5022 -Action Allow":                               5022,
		"on W1: " + rule + "5022 -Action Allow; on W2: " + rule + "6052 -Action Allow": 6052,
	} {
		x["W2"].endpoint, x["W2"].port = "e", port
		p, err := agCreatePlan(agTestNew(), x, agTestDBs)
		if err != nil {
			t.Fatal(err)
		}
		if got := strings.Join(p.Warnings, "\n"); !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
}

func TestAGAccount(t *testing.T) {
	for account, want := range map[string]string{`HOME\svc`: `HOME\svc`, `HOME\gmsa$`: `HOME\gmsa$`, `NT Service\MSSQLSERVER`: `HOME\W1$`, "LocalSystem": `HOME\W1$`,
		`NT AUTHORITY\NetworkService`: `HOME\W1$`, `NT AUTHORITY\LocalService`: "", `W1\svc`: "", `.\svc`: "", "svc@home.lab": "", "": ""} {
		x := agTestHosts()["W1"]
		x.account = account
		if got, err := x.agAccount(); got != want || (err == nil) != (want != "") {
			t.Errorf("%s: %q %v", account, got, err)
		}
	}
}
