package server

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"godbmanager/internal/engine"
)

// A connection through an availability group listener leads to another server
// after a failover (ADR-0029).

// followEvery is how often a listener is asked which server it leads to.
var followEvery = 5 * time.Second

// info is the server the pool leads to, as far as is known.
func (e *poolEntry) info() engine.ServerInfo {
	if i := e.at.Load(); i != nil {
		return *i
	}
	return engine.ServerInfo{}
}

// locate asks a listener which server it leads to now. Other connections
// always lead to the same one.
func (e *poolEntry) locate(ctx context.Context) error {
	old := e.info()
	if old.Listener == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	now, err := e.srv.Info(ctx)
	if err != nil {
		return err
	}
	if now.Listener == "" {
		now.Listener = old.Listener // it could not be read this time
	}
	e.at.Store(&now)
	return nil
}

// followListeners tells the client when a listener has moved.
func (q *querySocket) followListeners(ctx context.Context) {
	t := time.NewTicker(followEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		conns := map[string]*oeConn{}
		q.mu.Lock()
		for id, c := range q.oe {
			if c.pool.info().Listener != "" {
				conns[id] = c
			}
		}
		q.mu.Unlock()
		for id, c := range conns {
			if q.srv.retain(c.pool) {
				q.locate(ctx, id, c)
				q.srv.release(c.pool)
			}
		}
	}
}

func (q *querySocket) locate(ctx context.Context, id string, c *oeConn) error {
	if err := c.pool.locate(ctx); err != nil {
		return err
	}
	now := c.pool.info()
	q.mu.Lock()
	moved := now.ServerName != c.shown && q.oe[id] == c
	if moved {
		c.shown, c.moved = now.ServerName, true
	}
	q.mu.Unlock()
	if moved {
		q.send(oeMovedMsg{Type: "oe-moved", Tab: id, Server: now})
	}
	return nil
}

// sameServer stops the first change after a listener has moved: the user
// looked at the logins, jobs and databases of the server before. Groups have
// their own way, see direct.
func (q *querySocket) sameServer(ctx context.Context, c *oeConn, m inMsg) error {
	if c.pool.info().Listener == "" || strings.HasPrefix(m.Call, "ag.") {
		return nil
	}
	err := q.locate(ctx, m.Tab, c)
	if onlyReads(m.Call) {
		return nil
	}
	now := c.pool.info()
	if err != nil {
		return fmt.Errorf("Nothing was changed: %s does not say which server it leads to now. Try again.", now.Listener)
	}
	q.mu.Lock()
	moved := c.moved
	c.moved = false
	q.mu.Unlock()
	if moved {
		return fmt.Errorf("Nothing was changed: %s has moved and leads to %s now. Close this window and look again; if you still want it there, repeat it.", now.Listener, now.ServerName)
	}
	return nil
}

// onlyReads says whether a call changes nothing. One that is not known here
// counts as a change.
func onlyReads(call string) bool {
	_, what, _ := strings.Cut(call, ".")
	switch what {
	case "", "get", "list", "rows", "script", "plan", "snapshot", "session", "top", "history",
		"model", "load", "related", "tables", "folder", "sets", "agent-ready", "agent-list", "agent-get":
		return true
	}
	return strings.HasSuffix(what, "-plan") || strings.HasSuffix(what, "-info") || strings.HasSuffix(what, "-script")
}

// direct gives the connection for work on availability groups. That goes
// server by server, and a listener would change servers in the middle: the
// server's own connection does it when there is one.
func (q *querySocket) direct(c *oeConn, call string) (*oeConn, error) {
	at := c.pool.info()
	if at.Listener == "" {
		return c, nil
	}
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, o := range q.oe {
		if i := o.pool.info(); i.Listener == "" && strings.EqualFold(i.ServerName, at.ServerName) {
			return o, nil
		}
	}
	switch call {
	case "ag.get", "ag.history", "ag.care", "ag.cluster", "ag.cluster-waiting", "ag.props", "ag.props-script", "ag.listener", "ag.listener-script":
		return c, nil
	}
	return nil, errors.New("This connection goes through the listener " + at.Listener + " and moves with the group. Connect to " + at.ServerName + " itself in Object Explorer first.")
}
