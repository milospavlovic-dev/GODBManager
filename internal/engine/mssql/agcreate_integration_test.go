//go:build integration

package mssql

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// TestCreateAvailability makes a second group on the servers of the first,
// with a database that is SIMPLE and was never backed up.
func TestCreateAvailability(t *testing.T) {
	all := openHA(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	const group, db = "godbm_new", "godbm_new_db"
	s := all["godbm-ha2"]
	peers := map[string]engine.Server{"godbm-ha1": all["godbm-ha1"], "godbm-ha3": all["godbm-ha3"]}
	clean := func() {
		ctx, cancel := context.WithTimeout(context.Background(), 40*time.Second)
		defer cancel()
		for _, name := range []string{"godbm-ha2", "godbm-ha1", "godbm-ha3"} {
			all[name].agExec(ctx, "IF EXISTS (SELECT 1 FROM sys.availability_groups WHERE name = N'"+group+"') DROP AVAILABILITY GROUP "+group)
		}
		for name, o := range all {
			if err := o.agRetry(ctx, "IF DB_ID(N'"+db+"') IS NOT NULL DROP DATABASE "+db, 20*time.Second); err != nil {
				t.Errorf("%s: %v", name, err)
			}
			o.agExec(ctx, "EXEC msdb.dbo.sp_delete_database_backuphistory N'"+db+"'")
		}
	}
	clean()
	defer clean()
	if err := s.agExec(ctx, "CREATE DATABASE "+db); err != nil {
		t.Fatal(err)
	}
	if err := s.agExec(ctx, "ALTER DATABASE "+db+" SET RECOVERY SIMPLE"); err != nil {
		t.Fatal(err)
	}
	c, err := s.AvailabilityChoices(ctx, peers)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Servers) != 3 || c.Servers[0].Name != "godbm-ha2" || c.Servers[0].Why+c.Servers[1].Why+c.Servers[2].Why != "" || c.Cluster != "" {
		t.Fatalf("%+v", c)
	}
	for _, d := range c.Databases {
		if d.Name == db && (!d.Full || !d.Backup || d.Why != "") || d.Name == "ha_sales" && d.Why == "" {
			t.Errorf("%+v", d)
		}
	}
	n := engine.NewAvailability{Name: group, Databases: []string{db}}
	for i, x := range c.Servers {
		n.Replicas = append(n.Replicas, engine.NewReplica{Name: x.Name, Host: x.Host, Sync: i < 2, Read: "no"})
	}
	taken := n
	taken.Name = haGroup
	if _, err := s.AvailabilityCreatePlan(ctx, taken, peers); err == nil || !strings.Contains(err.Error(), "already") {
		t.Error(err)
	}
	p, err := s.AvailabilityCreatePlan(ctx, n, peers)
	if err != nil {
		t.Fatal(err)
	}
	steps := []int{}
	progress := func(done, _ int) { steps = append(steps, done) }
	if _, err := s.CreateAvailability(ctx, n, p.Script+" ", peers, progress); err == nil || len(steps) > 0 {
		t.Fatal("another script was accepted")
	}
	r, err := s.CreateAvailability(ctx, n, p.Script, peers, progress)
	if err != nil || len(r.Left) > 0 || r.Primary != "godbm-ha2" {
		t.Fatalf("%v %+v\n%s", err, r, p.Script)
	}
	if !slices.IsSorted(steps) || steps[len(steps)-1] != len(p.Steps) {
		t.Error(steps)
	}
	g, err := s.Availability(ctx, group)
	if err != nil || g.Role != "primary" || len(g.Copies) != 3 || g.Health != "healthy" || g.Backup != "secondary" {
		t.Errorf("%v %+v", err, g)
	}

	// A listener without a cluster has an address of the primary.
	ip := ""
	if err := s.meta.QueryRowContext(ctx, "SELECT local_net_address FROM sys.dm_exec_connections WHERE session_id = @@SPID").Scan(&ip); err != nil {
		t.Fatal(err)
	}
	l := engine.NewListener{Group: group, Name: "godbm-lis", Port: 14999, Addresses: []engine.ListenerAddress{{IP: ip, Mask: "255.255.0.0"}}}
	script, _, err := s.ListenerScript(ctx, l)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AddListener(ctx, l, script+" "); err == nil {
		t.Error("another script was accepted")
	}
	if err := s.AddListener(ctx, l, script); err != nil {
		t.Errorf("%v\n%s", err, script)
	}
	if x, err := s.ListenerChoices(ctx, group); err != nil || x.Exists != "godbm-lis" {
		t.Errorf("%v %+v", err, x)
	}

	if name, err := s.listenerHere(ctx, ""); err != nil || name != "godbm-lis" {
		t.Errorf("the connection is not seen as the listener: %q, %v", name, err)
	}
	if i, err := s.Info(ctx); err != nil || i.Listener != "" {
		t.Errorf("without a cluster the address does not move: %+v, %v", i, err)
	}

	if _, err := all["godbm-ha1"].AvailabilityDeletePlan(ctx, group, true, peers); err == nil {
		t.Error("deleted from a secondary")
	}
	p, err = s.AvailabilityDeletePlan(ctx, group, true, peers)
	if err != nil || !strings.Contains(strings.Join(p.Warnings, " "), "godbm-lis") {
		t.Fatal(err, p)
	}
	if _, err := s.DeleteAvailability(ctx, group, true, p.Script+" ", peers, progress); err == nil {
		t.Fatal("another script was accepted")
	}
	if r, err := s.DeleteAvailability(ctx, group, true, p.Script, peers, progress); err != nil || len(r.Left) > 0 {
		t.Fatalf("%v %+v\n%s", err, r, p.Script)
	}
	for name, o := range all {
		state, err := o.lines(ctx, "", "SELECT state_desc + N' ' + user_access_desc FROM sys.databases WHERE name = @p1", db)
		if want := map[bool]string{true: "ONLINE MULTI_USER"}[name == "godbm-ha2"]; err != nil || state != want {
			t.Errorf("%s: %q %v", name, state, err)
		}
		if g, err := o.lines(ctx, ",", "SELECT name FROM sys.availability_groups WHERE name <> @p1", haGroup); err != nil || g != "" {
			t.Errorf("%s still has %s %v", name, g, err)
		}
	}
}
