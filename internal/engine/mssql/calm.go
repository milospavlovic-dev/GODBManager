package mssql

import (
	"context"
	"database/sql/driver"
	"net"
	"sync"
	"time"
)

// The tree and the dashboards ask a server every few seconds. When it
// answers but the sign-in fails, asking again at that pace means dozens of
// sign-ins a minute on a server that is already in trouble (ADR-0030).

const (
	calmFirst = 5 * time.Second
	calmMost  = 30 * time.Second
)

// calmConnector waits longer after every failed sign-in before the next one,
// and gives the last error meanwhile. A server that does not answer at all
// costs it nothing, so that is not counted.
type calmConnector struct {
	driver.Connector
	now func() time.Time

	mu    sync.Mutex
	err   error
	wait  time.Duration
	until time.Time
}

type reachedKey struct{}

// calmDialer notes that the server was reached.
type calmDialer struct{ net.Dialer }

func (d *calmDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := d.Dialer.DialContext(ctx, network, addr)
	if r, ok := ctx.Value(reachedKey{}).(*reached); ok && err == nil {
		r.set()
	}
	return c, err
}

// reached is set from the goroutines of a parallel dial.
type reached struct {
	mu  sync.Mutex
	yes bool
}

func (r *reached) set() { r.mu.Lock(); r.yes = true; r.mu.Unlock() }
func (r *reached) get() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.yes
}

func (c *calmConnector) Connect(ctx context.Context) (driver.Conn, error) {
	c.mu.Lock()
	if c.err != nil && c.now().Before(c.until) {
		defer c.mu.Unlock()
		return nil, c.err
	}
	c.mu.Unlock()
	r := &reached{}
	conn, err := c.Connector.Connect(context.WithValue(ctx, reachedKey{}, r))
	c.mu.Lock()
	defer c.mu.Unlock()
	switch {
	case err == nil:
		c.err, c.wait = nil, 0
	case r.get() && ctx.Err() != context.Canceled:
		c.wait = min(max(2*c.wait, calmFirst), calmMost)
		c.err, c.until = err, c.now().Add(c.wait)
	}
	return conn, err
}
