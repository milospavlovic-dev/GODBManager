package server

import (
	"context"
	"errors"
	"fmt"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
)

// guard runs f, the work of one goroutine. A bug in it must not end the
// program and with it the sessions of everybody; failed, if there is one,
// tells the user.
func (s *Server) guard(what string, f func(), failed func(text string)) {
	defer func() {
		if v := recover(); v != nil {
			s.log.Error("internal error", "in", what, "err", v, "stack", string(debug.Stack()))
			if failed != nil {
				failed(fmt.Sprintf("Internal error in GODBManager: %v", v))
			}
		}
	}()
	f()
}

// guardTab is guard for the work of a tab. What state its session is in is
// not known then, so the tab is closed.
func (q *querySocket) guardTab(t *tab, f func()) {
	q.srv.guard("tab", f, func(text string) {
		if q.closeTab(t) {
			q.send(closedMsg{Type: "lost", Tab: t.id})
			q.send(failMsg{Type: "fail", Tab: t.id, Text: text})
		}
	})
}

// changes counts the work that must not stop halfway, such as a failover:
// it goes on when the browser leaves, and the program waits for it at its end.
type changes struct {
	mu      sync.Mutex
	running []string
	closing bool
	idle    chan struct{} // closed when nothing runs any more
}

var errClosing = errors.New("GODBManager is being stopped. Nothing was changed.")

// begin tells that what has started. The caller calls done at its end.
func (c *changes) begin(what string) (done func(), err error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closing {
		return nil, errClosing
	}
	c.running = append(c.running, what)
	return func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		i := slices.Index(c.running, what)
		c.running = slices.Delete(c.running, i, i+1)
		if c.closing && len(c.running) == 0 {
			close(c.idle)
		}
	}, nil
}

// Finish lets no new changes begin and waits for those that run.
func (s *Server) Finish(ctx context.Context) error {
	c := &s.changes
	c.mu.Lock()
	if !c.closing {
		c.closing, c.idle = true, make(chan struct{})
		if len(c.running) == 0 {
			close(c.idle)
		}
	}
	left := strings.Join(c.running, ", ")
	c.mu.Unlock()
	if left != "" {
		s.log.Warn("waiting for changes that must not stop halfway", "changes", left)
	}
	select {
	case <-c.idle:
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		defer c.mu.Unlock()
		return fmt.Errorf("not finished: %s", strings.Join(c.running, ", "))
	}
}
