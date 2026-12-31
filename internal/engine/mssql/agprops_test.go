package mssql

import (
	"slices"
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func agTestProps(cluster string) *engine.AvailabilityProps {
	p := &engine.AvailabilityProps{ID: "1", Name: "g", Cluster: cluster, Primary: "a", Backup: "secondary", Required: 1}
	for _, n := range []string{"a", "b'c", "d"} {
		p.Replicas = append(p.Replicas, engine.ReplicaProps{Name: n, Sync: true, Automatic: cluster == "wsfc", Read: "all", Priority: 50, Timeout: 10})
	}
	return p
}

func TestAgChanges(t *testing.T) {
	const mod = "ALTER AVAILABILITY GROUP [g] MODIFY REPLICA ON "
	for _, x := range []struct {
		name, cluster string
		change        func(p *engine.AvailabilityProps)
		sql           []string
		warn          string
	}{
		{"to asynchronous", "wsfc", func(p *engine.AvailabilityProps) {
			p.Required, p.Replicas[1].Sync, p.Replicas[1].Automatic = 0, false, false
		}, []string{"ALTER AVAILABILITY GROUP [g] SET (REQUIRED_SYNCHRONIZED_SECONDARIES_TO_COMMIT = 0)", mod + "N'b''c' WITH (FAILOVER_MODE = MANUAL)", mod + "N'b''c' WITH (AVAILABILITY_MODE = ASYNCHRONOUS_COMMIT)"}, "only d can take over by itself"},
		{"primary by hand", "wsfc", func(p *engine.AvailabilityProps) { p.Replicas[0].Automatic = false }, []string{mod + "N'a' WITH (FAILOVER_MODE = MANUAL)"}, "no server can take over by itself"},
		{"the rest", "external", func(p *engine.AvailabilityProps) {
			p.Backup, p.Replicas[2].Read, p.Replicas[2].Priority, p.Replicas[2].Timeout = "primary", "read_only", 0, 7
		}, []string{mod + "N'd' WITH (SECONDARY_ROLE (ALLOW_CONNECTIONS = READ_ONLY))", mod + "N'd' WITH (BACKUP_PRIORITY = 0)", mod + "N'd' WITH (SESSION_TIMEOUT = 7)", "ALTER AVAILABILITY GROUP [g] SET (AUTOMATED_BACKUP_PREFERENCE = PRIMARY)"}, "under 10 seconds"},
		{"two are left", "external", func(p *engine.AvailabilityProps) { p.Replicas[2].Sync = false }, []string{mod + "N'd' WITH (AVAILABILITY_MODE = ASYNCHRONOUS_COMMIT)"}, "With only two synchronous"},
		{"wait for all", "none", func(p *engine.AvailabilityProps) { p.Required = 2 }, []string{"ALTER AVAILABILITY GROUP [g] SET (REQUIRED_SYNCHRONIZED_SECONDARIES_TO_COMMIT = 2)"}, "wait for all"},
	} {
		want := agTestProps(x.cluster)
		x.change(want)
		sql, warn, err := agChanges(agTestProps(x.cluster), want)
		if err != nil || !slices.Equal(sql, x.sql) || !strings.Contains(strings.Join(warn, "\n"), x.warn) {
			t.Errorf("%s: %v\n%s\n%s", x.name, err, strings.Join(sql, "\n"), warn)
		}
	}
	// Back again: synchronous first, then automatic.
	now := agTestProps("wsfc")
	now.Replicas[1].Sync, now.Replicas[1].Automatic = false, false
	if sql, warn, err := agChanges(now, agTestProps("wsfc")); err != nil || len(warn) != 0 || len(sql) != 2 || !strings.Contains(sql[0], "SYNCHRONOUS") || !strings.Contains(sql[1], "AUTOMATIC") {
		t.Errorf("%v %q %q", err, sql, warn)
	}
	for want, f := range map[string]func(p *engine.AvailabilityProps){
		"Nothing was changed":  func(p *engine.AvailabilityProps) {},
		"Pacemaker decides":    func(p *engine.AvailabilityProps) { p.Required = 2 },
		"Windows cluster only": func(p *engine.AvailabilityProps) { p.Replicas[1].Automatic = true },
		"0 to 100":             func(p *engine.AvailabilityProps) { p.Replicas[1].Priority = 101 },
		"5 to 3600":            func(p *engine.AvailabilityProps) { p.Replicas[1].Timeout = 1 },
		"lets in":              func(p *engine.AvailabilityProps) { p.Replicas[1].Read = "ALL); DROP" },
		"backups should run":   func(p *engine.AvailabilityProps) { p.Backup = "x" },
		"other servers":        func(p *engine.AvailabilityProps) { p.Replicas[1].Name = "z" },
	} {
		p := agTestProps("external")
		f(p)
		if _, _, err := agChanges(agTestProps("external"), p); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	p := agTestProps("wsfc")
	p.Replicas[1].Sync = false
	if _, _, err := agChanges(agTestProps("wsfc"), p); err == nil || !strings.Contains(err.Error(), "needs synchronous") {
		t.Error(err)
	}
}
