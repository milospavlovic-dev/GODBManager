package server

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"godbmanager/internal/auth"
	"godbmanager/internal/engine"
	"godbmanager/internal/store"
)

func TestFinishWaitsForChanges(t *testing.T) {
	s := &Server{log: slog.New(slog.DiscardHandler)}
	done, err := s.changes.begin("ag.failover g")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Millisecond)
	defer cancel()
	if err := s.Finish(ctx); err == nil || !strings.Contains(err.Error(), "ag.failover g") {
		t.Fatalf("it did not wait: %v", err)
	}
	if _, err := s.changes.begin("x"); !errors.Is(err, errClosing) {
		t.Fatalf("a new change began: %v", err)
	}
	ended := make(chan error)
	go func() { ended <- s.Finish(t.Context()) }()
	time.Sleep(10 * time.Millisecond)
	done()
	if err := <-ended; err != nil {
		t.Fatal(err)
	}
}

func TestGuard(t *testing.T) {
	s := &Server{log: slog.New(slog.DiscardHandler)}
	got := ""
	s.guard("x", func() { var m map[string]int; m["a"] = 1 }, func(text string) { got = text })
	if !strings.Contains(got, "Internal error") {
		t.Errorf("%q", got)
	}
	s.guard("x", func() { panic("y") }, nil)
}

// refusingEngine refuses every login.
type refusingEngine struct{ tries atomic.Int32 }

func (e *refusingEngine) Name() string { return "mssql" }
func (e *refusingEngine) Open(context.Context, engine.Profile) (engine.Server, error) {
	e.tries.Add(1)
	time.Sleep(20 * time.Millisecond)
	return nil, engine.ErrLoginRefused
}

func TestRefusedPasswordIsTriedOnce(t *testing.T) {
	st, err := store.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	e := &refusingEngine{}
	reg := engine.NewRegistry(e)
	s := &Server{cfg: Config{Store: st, Engines: reg, Limiter: auth.NewLimiter(), Link: auth.NewOpenLink(func(string) {})}, pools: newPools(reg)}
	pw := "old"
	in := store.Profile{Name: "a", Engine: "mssql", Server: "sql01", Auth: "sql", Login: "l", RememberPassword: true, Environment: store.EnvProd}
	p, err := st.SaveProfile(auth.LocalOwner, in, &pw)
	if err != nil {
		t.Fatal(err)
	}
	errs := make(chan error)
	for range 10 {
		go func() { _, err := s.acquire(t.Context(), "ip", auth.LocalOwner, p.ID, nil); errs <- err }()
	}
	for range 10 {
		if err := <-errs; !errors.Is(err, engine.ErrLoginRefused) {
			t.Error(err)
		}
	}
	if n := e.tries.Load(); n != 1 {
		t.Errorf("tried %d times", n)
	}
	// Later it is tried again only when it was locked, not when it was wrong.
	for _, x := range []struct {
		err  error
		want int32
	}{{engine.ErrLoginRefused, 1}, {errors.Join(engine.ErrLoginRefused, engine.ErrRefusedForNow), 2}} {
		for k, r := range s.pools.refused {
			s.pools.refused[k] = refusal{r.made, x.err, time.Now().Add(-refusedFor)}
		}
		s.acquire(t.Context(), "ip", auth.LocalOwner, p.ID, nil)
		if n := e.tries.Load(); n != x.want {
			t.Errorf("%v: %d tries later, not %d", x.err, n, x.want)
		}
	}
	e.tries.Store(1)
	pw = "new"
	in.ID = p.ID
	if _, err := st.SaveProfile(auth.LocalOwner, in, &pw); err != nil {
		t.Fatal(err)
	}
	s.acquire(t.Context(), "ip", auth.LocalOwner, p.ID, nil)
	if n := e.tries.Load(); n != 2 {
		t.Errorf("a new password was not tried: %d", n)
	}

	// The question before dangerous statements outlives the saved connection.
	pool := &poolEntry{}
	if env := s.environment(auth.LocalOwner, p.ID, pool); env != store.EnvProd {
		t.Fatal(env)
	}
	if err := st.DeleteProfile(auth.LocalOwner.ID, p.ID); err != nil {
		t.Fatal(err)
	}
	if env := s.environment(auth.LocalOwner, p.ID, pool); env != store.EnvProd {
		t.Errorf("environment %q after the connection was deleted", env)
	}
}

func TestAllowedDomains(t *testing.T) {
	a, err := ParseAllowList(`sql01.corp.lan;sql02.eu.corp.lan,1500;short\PROD`, &refusingEngine{})
	if err != nil {
		t.Fatal(err)
	}
	a.AllowDomains("other.lan; .Third.Lan ")
	for d, want := range map[string]bool{"corp.lan": true, "CORP.LAN": true, "eu.corp.lan": true, "other.lan": true, "third.lan": true,
		"evil.example": false, "": false, "xcorp.lan": false, "sql01.corp.lan": false, "short": false} {
		if a.hasDomain(d) != want {
			t.Errorf("%q: %v", d, !want)
		}
	}
}
