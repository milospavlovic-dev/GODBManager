//go:build integration

package mssql

import (
	"context"
	"sync"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// TestFailover moves the group to the other synchronous server and back,
// while a client writes: every confirmed row must be on the new primary.
func TestFailover(t *testing.T) {
	all := openHA(t)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	peers := map[string]engine.Server{}
	for n, s := range all {
		peers[n] = s
	}
	for range 2 {
		from, g := haPrimary(t, ctx, all)
		to := ""
		for _, r := range g.Replicas {
			if r.Sync && r.Name != from {
				to = r.Name
			}
		}
		p, err := all[from].FailoverPlan(ctx, haGroup, to, peers)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := all[from].Failover(ctx, haGroup, to, p.Script+" ", peers, func(int, int) {}); err == nil {
			t.Fatal("a script that was not the plan was accepted")
		}
		var wg sync.WaitGroup
		last := make([]int, 4)
		for i := range last {
			wg.Go(func() {
				for {
					id := 0
					if all[from].db.QueryRowContext(ctx, "INSERT ha_sales.dbo.t OUTPUT INSERTED.id DEFAULT VALUES").Scan(&id) != nil {
						return
					}
					last[i] = id
				}
			})
		}
		time.Sleep(time.Second)
		r, err := all[from].Failover(ctx, haGroup, to, p.Script, peers, func(int, int) {})
		wg.Wait()
		if err != nil || r.Primary != to || len(r.Left) != 0 {
			t.Fatalf("%+v %v", r, err)
		}
		for _, id := range last {
			n := 0
			if err := all[to].db.QueryRowContext(ctx, "SELECT COUNT(*) FROM ha_sales.dbo.t WHERE id = @p1", id).Scan(&n); err != nil || id == 0 || n != 1 {
				t.Errorf("row %d: %d %v", id, n, err)
			}
		}
		if now, g := haPrimary(t, ctx, all); now != to || g.Required != 0 {
			t.Fatalf("%s %+v", now, g)
		}
	}

	// The target does not take over: the old primary comes back.
	from, g := haPrimary(t, ctx, all)
	s := all[from]
	to := g.Replicas[0]
	if to.Name == from {
		to = g.Replicas[1]
	}
	if err := s.agExec(ctx, agSQL(haGroup, "OFFLINE")); err != nil {
		t.Fatal(err)
	}
	t.Log(s.goBack(ctx, g, all[to.Name], nil, context.DeadlineExceeded))
	if role, err := s.agRole(ctx, haGroup); role != "primary" || err != nil {
		t.Fatal(role, err)
	}
	for n, peer := range all {
		if n != from {
			if err := s.follow(ctx, haGroup, n, peer, 30*time.Second); err != nil {
				t.Errorf("%s: %v", n, err)
			}
		}
	}
	haPrimary(t, ctx, all)
}
