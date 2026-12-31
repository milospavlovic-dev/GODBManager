package server

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

type countedServer struct {
	engine.Server
	closed atomic.Int32
}

func (c *countedServer) Close() error { c.closed.Add(1); return nil }

type idleSession struct{ engine.Session }

func (idleSession) Close() error { return nil }

// A tab that is closed from several places at once releases its pool once:
// another tab still uses it.
func TestCloseTabOnce(t *testing.T) {
	srv := &countedServer{}
	pool := &poolEntry{srv: srv, refs: 2, key: "k"}
	s := &Server{pools: &pools{m: map[string]*poolEntry{"k": pool}}}
	x := &tab{id: "t", session: idleSession{}, pool: pool}
	q := &querySocket{srv: s, tabs: map[string]*tab{"t": x}}
	var wg sync.WaitGroup
	var n atomic.Int32
	for range 20 {
		wg.Go(func() {
			if q.closeTab(x) {
				n.Add(1)
			}
		})
	}
	wg.Wait()
	time.Sleep(50 * time.Millisecond)
	s.pools.mu.Lock()
	defer s.pools.mu.Unlock()
	if n.Load() != 1 || pool.refs != 1 || srv.closed.Load() != 0 {
		t.Errorf("closed %d times, %d references, server closed %d times", n.Load(), pool.refs, srv.closed.Load())
	}
	// A new tab of the same name is not the one that was closed.
	y := &tab{id: "t", session: idleSession{}, pool: pool}
	q.tabs["t"] = y
	if q.closeTab(x) || q.tabs["t"] != y {
		t.Error("the new tab was closed for the old one")
	}
}

// Closing a tab while it connects ends the attempt, and so does another open.
func TestCloseWhileOpening(t *testing.T) {
	q := &querySocket{tabs: map[string]*tab{}}
	ended := make(chan string, 3)
	wait := func(name string) func(context.Context) {
		return func(ctx context.Context) { <-ctx.Done(); ended <- name }
	}
	expect := func(name string) {
		t.Helper()
		select {
		case got := <-ended:
			if got != name {
				t.Errorf("%s ended, not %s", got, name)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("%s goes on", name)
		}
	}
	q.begin(context.Background(), "t", wait("first"))
	q.begin(context.Background(), "t", wait("second"))
	expect("first")
	q.giveUp("t")
	expect("second")
	time.Sleep(20 * time.Millisecond)
	q.mu.Lock()
	defer q.mu.Unlock()
	if len(q.opening) != 0 {
		t.Error("attempts are kept")
	}
}
