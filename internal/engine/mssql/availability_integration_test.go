//go:build integration

package mssql

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

const haGroup = "godbm_ag"

// openHA opens the three servers of deploy/dev/ha.
func openHA(t *testing.T) map[string]*server {
	t.Helper()
	host := os.Getenv("GODBM_HA_HOST")
	if host == "" {
		t.Skip("GODBM_HA_HOST not set")
	}
	out := map[string]*server{}
	for name, port := range map[string]string{"godbm-ha1": "14331", "godbm-ha2": "14332", "godbm-ha3": "14333"} {
		u := url.URL{Scheme: "sqlserver", User: url.UserPassword(os.Getenv("GODBM_HA_LOGIN"), os.Getenv("GODBM_HA_PASSWORD")), Host: host + ":" + port,
			RawQuery: "encrypt=true&trustServerCertificate=true"}
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		srv, err := New().Open(ctx, engine.Profile{Engine: "mssql", DSN: u.String()})
		cancel()
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		t.Cleanup(func() { srv.Close() })
		out[name] = srv.(*server)
	}
	return out
}

// haPrimary waits until the group is well and says who the primary is.
func haPrimary(t *testing.T, ctx context.Context, all map[string]*server) (string, *engine.AvailabilityGroup) {
	t.Helper()
	var last *engine.AvailabilityGroup
	for range 60 {
		for name, s := range all {
			g, err := s.Availability(ctx, haGroup)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			if g.Role == "primary" {
				if last = g; len(g.Problems) == 0 {
					return name, g
				}
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	t.Fatalf("the group is not well: %+v", last)
	return "", nil
}

func TestAvailabilityView(t *testing.T) {
	all := openHA(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	primary, g := haPrimary(t, ctx, all)
	if len(g.Replicas) != 3 || g.Replicas[0].Name != "godbm-ha1" || !g.Whole || len(g.Copies) != 6 || g.Health != "healthy" || g.Cluster != "none" || g.Primary != primary {
		t.Fatalf("%+v", g)
	}
	second := ""
	for _, r := range g.Replicas {
		if !r.Known || !r.Connected {
			t.Errorf("%+v", r)
		}
		if r.Sync && r.Name != primary {
			second = r.Name
		}
	}
	s, err := all[second].Availability(ctx, haGroup)
	if err != nil || s.Role != "secondary" || s.Primary != primary || len(s.Problems) != 0 {
		t.Fatalf("from the secondary: %+v %v", s, err)
	}
	known := 0
	for _, r := range s.Replicas {
		if r.Known {
			known++
		}
	}
	if known != 1 {
		t.Errorf("a secondary knows %d replicas", known)
	}

	// With the primary among the peers a secondary shows all, in the same order.
	peers := map[string]engine.Server{}
	for n, p := range all {
		if n != second {
			peers[n] = p
		}
	}
	w, err := all[second].AvailabilityView(ctx, haGroup, "", second, peers)
	if err != nil || !w.Whole || w.Server != second || w.Role != "secondary" || w.Primary != primary || len(w.Problems) != 0 {
		t.Fatalf("whole view: %+v %v", w, err)
	}
	for i, r := range w.Replicas {
		if !r.Known || r.Name != g.Replicas[i].Name || r.Role != g.Replicas[i].Role {
			t.Errorf("whole view: %+v", r)
		}
	}
	// Without it, two secondaries know two servers.
	delete(peers, primary)
	if w, err = all[second].AvailabilityView(ctx, haGroup, "", second, peers); err != nil || w.Whole {
		t.Fatalf("%+v %v", w, err)
	}
	for i, r := range w.Replicas {
		if r.Known != (r.Name != primary) || w.Copies[i].Known != r.Known {
			t.Errorf("two secondaries: %+v", r)
		}
	}
	// A server of another group is not a peer.
	if in := agPeers(ctx, "00000000-0000-0000-0000-000000000000", peers); len(in) != 0 {
		t.Errorf("%v", in)
	}

	exec := func(name, q string) {
		t.Helper()
		if _, err := all[name].meta.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %s: %v", name, q, err)
		}
	}
	defer all[second].meta.ExecContext(context.WithoutCancel(ctx), "ALTER DATABASE ha_sales SET HADR RESUME")
	exec(second, "ALTER DATABASE ha_sales SET HADR SUSPEND")
	time.Sleep(time.Second)
	exec(primary, "INSERT ha_sales.dbo.t DEFAULT VALUES")
	time.Sleep(time.Second)
	g, err = all[primary].Availability(ctx, haGroup)
	if err != nil || !strings.Contains(strings.Join(g.Problems, "\n"), "ha_sales on "+second+" was paused by a user") {
		t.Errorf("paused: %v %v", g, err)
	}
	for _, d := range g.Copies {
		if d.Replica == second && d.Database == "ha_sales" && (!d.Suspended || d.Ready || d.BehindMs == nil || *d.BehindMs <= 0) {
			t.Errorf("paused copy: %+v", d)
		}
	}
	if _, err := all[primary].Availability(ctx, "not there"); err != errNoGroup {
		t.Error(err)
	}
}

// TestAGAskGoesOn: a question nobody waits for any more goes to its end, and
// the server is not taken for one that is away.
func TestAGAskGoesOn(t *testing.T) {
	s := openHA(t)["godbm-ha1"]
	ctx, cancel := context.WithTimeout(context.Background(), time.Millisecond)
	defer cancel()
	if _, err := s.agAsk(ctx, haGroup); !errors.Is(err, agSlow{}) {
		t.Fatal(err)
	}
	ctx, cancel = context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	if g, err := s.agAsk(ctx, haGroup); err != nil || g.Name != haGroup {
		t.Fatal(g, err)
	}
	for range 40 {
		if _, busy := s.asking.Load(haGroup); !busy {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Error("still asking")
}

// TestAvailabilityHistory: only the servers that were asked are in Read, and
// a group without a Windows cluster has no failback to know of.
func TestAvailabilityHistory(t *testing.T) {
	all := openHA(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	primary, g := haPrimary(t, ctx, all)
	peers := map[string]engine.Server{}
	for n, p := range all {
		if n != primary {
			peers[n] = p
		}
	}
	for want, with := range map[int]map[string]engine.Server{1: nil, 3: peers} {
		past, err := all[primary].AvailabilityHistory(ctx, haGroup, g.ID, primary, with)
		if err != nil || len(past.Read) != want || past.Failback != nil {
			t.Errorf("with %d servers: %+v %v", want, past, err)
		}
	}
}
