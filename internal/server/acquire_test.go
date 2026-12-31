package server

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"

	"godbmanager/internal/auth"
	"godbmanager/internal/engine"
	"godbmanager/internal/store"
)

// namelessEngine opens servers that cannot say who they are until told.
type namelessEngine struct {
	fail   atomic.Bool
	closed atomic.Int32
}

func (e *namelessEngine) Name() string { return "mssql" }
func (e *namelessEngine) Open(context.Context, engine.Profile) (engine.Server, error) {
	return &namelessServer{e: e}, nil
}

type namelessServer struct {
	engine.Server
	e *namelessEngine
}

func (s *namelessServer) Info(context.Context) (engine.ServerInfo, error) {
	if s.e.fail.Load() {
		return engine.ServerInfo{}, errors.New("the connection broke")
	}
	return engine.ServerInfo{ServerName: "SQL01"}, nil
}
func (s *namelessServer) Capabilities(context.Context) engine.Capabilities {
	return engine.Capabilities{}
}
func (s *namelessServer) Close() error { s.e.closed.Add(1); return nil }

// A connection without the name of its server would write an audit log that
// does not say where something was done.
func TestAcquireNeedsTheServerName(t *testing.T) {
	st, err := store.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	e := &namelessEngine{}
	e.fail.Store(true)
	reg := engine.NewRegistry(e)
	s := &Server{cfg: Config{Store: st, Engines: reg, Limiter: auth.NewLimiter(), Link: auth.NewOpenLink(func(string) {})}, pools: newPools(reg)}
	owner := auth.LocalOwner
	password := "x"
	p, err := st.SaveProfile(owner, store.Profile{Name: "a", Engine: "mssql", Server: "sql01", Auth: "sql", Login: "l"}, &password)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.acquire(t.Context(), "ip", owner, p.ID, &password); err == nil || e.closed.Load() != 1 || len(s.pools.m) != 0 {
		t.Fatalf("%v, closed %d, kept %d", err, e.closed.Load(), len(s.pools.m))
	}
	e.fail.Store(false)
	x, err := s.acquire(t.Context(), "ip", owner, p.ID, &password)
	if err != nil || x.info().ServerName != "SQL01" {
		t.Fatalf("%+v %v", x, err)
	}
}
