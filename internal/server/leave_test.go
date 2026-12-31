package server

import (
	"context"
	"encoding/json"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"godbmanager/internal/auth"
	"godbmanager/internal/engine"
)

// leaveServer sees whether its connection is closed during a change.
type leaveServer struct {
	engine.Server
	engine.DatabaseDropper
	engine.AvailabilityKeeper
	engine.AvailabilityEditor
	engine.ListenerMaker
	closed  atomic.Bool
	entered chan struct{}
	got     chan bool
}

func (s *leaveServer) Close() error { s.closed.Store(true); return nil }

func (s *leaveServer) work() error {
	close(s.entered)
	time.Sleep(200 * time.Millisecond)
	s.got <- s.closed.Load()
	return nil
}

func (s *leaveServer) DropDatabase(context.Context, engine.DropDatabaseRequest, string) error {
	return s.work()
}

func (s *leaveServer) SaveAvailabilityProps(context.Context, engine.AvailabilityProps, string) error {
	return s.work()
}

func (s *leaveServer) AddListener(context.Context, engine.NewListener, string) error {
	return s.work()
}

// These changes go on when the browser leaves, so their connection must too.
func TestChangeEndsWithoutBrowser(t *testing.T) {
	for _, x := range []struct {
		name, call, data string
		listener         bool // asked through a listener, done on the server's own connection
	}{
		{"drop", "database.drop", `{"request":{"name":"x"},"confirm":"x"}`, false},
		{"props", "ag.props-save", `{"group":"g"}`, false},
		{"listener", "ag.listener-add", `{"listener":{"group":"g","name":"l"}}`, false},
		{"props through a listener", "ag.props-save", `{"group":"g"}`, true},
	} {
		t.Run(x.name, func(t *testing.T) {
			q, _, _ := listenerSocket(t)
			q.srv.log = slog.New(slog.DiscardHandler)
			q.sess = &auth.Session{}
			q.oeSem = make(chan struct{}, 1)
			s := &leaveServer{entered: make(chan struct{}), got: make(chan bool, 1)}
			c := &oeConn{profile: "1", pool: poolAt("SQL1", "", s), shown: "SQL1"}
			c.pool.caps.Features.Activity = true
			q.oe["1"] = c
			asked, tab := c, "1"
			if x.listener {
				asked, tab = q.oe["l"], "l"
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			go q.oeCall(ctx, asked, inMsg{Tab: tab, Call: x.call, Data: json.RawMessage(x.data)})
			select {
			case <-s.entered:
			case <-time.After(3 * time.Second):
				t.Fatal("it did not start")
			}
			cancel()
			q.oeClose("1")
			if <-s.got {
				t.Error("the connection was closed during the change")
			}
			for i := 0; !s.closed.Load(); i++ {
				if i == 200 {
					t.Fatal("the connection stayed open after the change")
				}
				time.Sleep(5 * time.Millisecond)
			}
			q.oeCall(context.Background(), c, inMsg{Tab: "1", Call: x.call}) // must not reach a closed connection
		})
	}
}
