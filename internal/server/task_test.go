package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"godbmanager/internal/auth"
	"godbmanager/internal/engine"
)

// slowAgent makes a job only when it is given the time.
type slowAgent struct {
	engine.Server
	engine.TaskAgent
	takes time.Duration
}

func (a slowAgent) StartAgentTask(ctx context.Context, _, _ string) (string, error) {
	select {
	case <-time.After(a.takes):
		return "id", nil
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

func TestStartAgentOnSlowServer(t *testing.T) {
	q := &querySocket{srv: &Server{cfg: Config{}}, sess: &auth.Session{}}
	start := func(takes time.Duration) error {
		// The browser is gone, or the call has used up its own time.
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		_, err := q.startAgent(ctx, &oeConn{pool: &poolEntry{srv: slowAgent{takes: takes}}}, "restore", "x", "SELECT 1")
		return err
	}
	if err := start(20 * time.Millisecond); err != nil {
		t.Errorf("the job was given up: %v", err)
	}
	defer func(d time.Duration) { agentStartLimit = d }(agentStartLimit)
	agentStartLimit = 20 * time.Millisecond
	if err := start(time.Minute); !errors.Is(err, errAgentSlow) {
		t.Errorf("too slow: %v", err)
	}
}
