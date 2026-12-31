package server

import (
	"bufio"
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"godbmanager/internal/engine"
	"godbmanager/internal/ws"
)

// listenerServer is a connection through a listener that can move.
type listenerServer struct {
	engine.Server
	at   atomic.Value
	down atomic.Bool
}

func (s *listenerServer) Info(context.Context) (engine.ServerInfo, error) {
	if s.down.Load() {
		return engine.ServerInfo{}, errors.New("away")
	}
	return engine.ServerInfo{ServerName: s.at.Load().(string), Listener: "AWL"}, nil
}

func poolAt(name, listener string, srv engine.Server) *poolEntry {
	e := &poolEntry{srv: srv, refs: 1}
	e.caps.Features.Maintenance = true
	e.at.Store(&engine.ServerInfo{ServerName: name, Listener: listener})
	return e
}

// listenerSocket is a socket with a listener on SQL1, and what the client gets.
func listenerSocket(t *testing.T) (*querySocket, *listenerServer, func() string) {
	t.Helper()
	conns := make(chan *ws.Conn, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if c, err := ws.Upgrade(w, r, nil); err == nil {
			conns <- c
		}
	}))
	t.Cleanup(ts.Close)
	nc, err := net.Dial("tcp", ts.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { nc.Close() })
	io.WriteString(nc, "GET / HTTP/1.1\r\nHost: "+ts.Listener.Addr().String()+"\r\nOrigin: "+ts.URL+"\r\nConnection: Upgrade\r\nUpgrade: websocket\r\nSec-WebSocket-Version: 13\r\nSec-WebSocket-Key: dGhlIHNhbXBsZSBub25jZQ==\r\n\r\n")
	br := bufio.NewReader(nc)
	if resp, err := http.ReadResponse(br, nil); err != nil || resp.StatusCode != 101 {
		t.Fatal("no websocket", err)
	}
	read := func() string { // a short frame
		nc.SetReadDeadline(time.Now().Add(2 * time.Second))
		var h [2]byte
		if _, err := io.ReadFull(br, h[:]); err != nil {
			return ""
		}
		n := int(h[1])
		if n == 126 {
			io.ReadFull(br, h[:])
			n = int(h[0])<<8 | int(h[1])
		}
		b := make([]byte, n)
		io.ReadFull(br, b)
		return string(b)
	}
	s := &listenerServer{}
	s.at.Store("SQL1")
	q := &querySocket{conn: <-conns, srv: &Server{pools: &pools{m: map[string]*poolEntry{}}}, oe: map[string]*oeConn{}}
	q.oe["l"] = &oeConn{profile: "l", pool: poolAt("SQL1", "AWL", s), shown: "SQL1"}
	return q, s, read
}

// The first change after a move is stopped, whoever noticed the move.
func TestListenerMoveStopsOneChange(t *testing.T) {
	q, s, read := listenerSocket(t)
	c, ctx := q.oe["l"], context.Background()
	do := func(call string) error { return q.sameServer(ctx, c, inMsg{Tab: "l", Call: call}) }
	if err := do("login.drop"); err != nil {
		t.Fatal("stopped without a move: ", err)
	}
	s.at.Store("SQL2")
	if err := do("login.get"); err != nil {
		t.Error("a read was stopped: ", err)
	}
	if got := read(); !strings.Contains(got, `"oe-moved"`) || !strings.Contains(got, `"SQL2"`) {
		t.Errorf("the client was told %q", got)
	}
	if err := do("login.drop"); err == nil || !strings.Contains(err.Error(), "SQL2") {
		t.Errorf("the change was not stopped: %v", err)
	}
	if err := do("login.drop"); err != nil {
		t.Errorf("stopped twice: %v", err)
	}
	s.down.Store(true)
	if err := do("login.drop"); err == nil {
		t.Error("a change went to an unknown server")
	}
	if got := c.pool.info().ServerName; got != "SQL2" {
		t.Errorf("audit would say %s", got)
	}
}

func TestFollowListeners(t *testing.T) {
	old := followEvery
	followEvery = 10 * time.Millisecond
	defer func() { followEvery = old }()
	q, s, read := listenerSocket(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { q.followListeners(ctx); close(done) }()
	s.at.Store("SQL2")
	if got := read(); !strings.Contains(got, `"oe-moved"`) || !strings.Contains(got, `"listener":"AWL"`) {
		t.Errorf("the client was told %q", got)
	}
	cancel()
	<-done
	if q.oe["l"].pool.refs != 1 {
		t.Errorf("%d users of the pool", q.oe["l"].pool.refs)
	}
}

// Work on a group never goes through the listener, and the listener is not
// one of its servers.
func TestGroupWorkIsDirect(t *testing.T) {
	q, _, _ := listenerSocket(t)
	l := q.oe["l"]
	if _, err := q.direct(l, "ag.failover"); err == nil || !strings.Contains(err.Error(), "SQL1") {
		t.Errorf("a failover through the listener: %v", err)
	}
	if c, err := q.direct(l, "ag.get"); c != l || err != nil {
		t.Errorf("the dashboard does not open: %v", err)
	}
	one := &oeConn{profile: "1", pool: poolAt("SQL1", "", &fakeServer{}), shown: "SQL1"}
	two := &oeConn{profile: "2", pool: poolAt("SQL2", "", &fakeServer{}), shown: "SQL2"}
	q.oe["1"], q.oe["2"] = one, two
	if c, err := q.direct(l, "ag.failover"); c != one || err != nil {
		t.Errorf("not the server's own connection: %v", err)
	}
	peers, release := q.peers(two, func(engine.Features) bool { return true })
	defer release()
	if len(peers) != 1 || peers["SQL1"] != one.pool.srv {
		t.Errorf("servers of the group: %v", peers)
	}
}

func TestOnlyReads(t *testing.T) {
	for _, c := range []string{"search", "plan.get", "restore.plan", "database.drop-info", "login.drop-plan", "task.backup-info", "activity.kill-script"} {
		if !onlyReads(c) {
			t.Errorf("%s counts as a change", c)
		}
	}
	for _, c := range []string{"plan.run", "restore.run", "database.drop", "activity.kill", "data.apply", "diagram.create-store", "agentjob.start", "task.agent-delete", "new.thing"} {
		if onlyReads(c) {
			t.Errorf("%s counts as a read", c)
		}
	}
}
