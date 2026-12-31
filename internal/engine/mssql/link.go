package mssql

import (
	"context"
	"net"
	"sync"
	"time"

	"github.com/golang-sql/sqlexp"

	"godbmanager/internal/engine"
)

// link knows whether the network connection of a session is still there. When
// it breaks (KILL, a restart of the server, the network), the driver sends no
// message, and whoever waits for the next one would wait forever.
type link struct {
	once sync.Once
	dead chan struct{}
}

func newLink() *link { return &link{dead: make(chan struct{})} }

func (l *link) broken() { l.once.Do(func() { close(l.dead) }) }

func (l *link) lost() bool {
	select {
	case <-l.dead:
		return true
	default:
		return false
	}
}

// after hears every error: from severity 20 on, SQL Server ends the session,
// though the connection may close only a moment later.
func (l *link) after(m engine.Message) {
	if m.Class >= 20 {
		l.broken()
	}
}

type linkKey struct{}

// withLink makes the connection that is opened with ctx report to l.
func withLink(ctx context.Context, l *link) context.Context {
	return context.WithValue(ctx, linkKey{}, l)
}

// linkDialer is the dialer of the driver, with links.
type linkDialer struct{ net.Dialer }

func (d *linkDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := d.Dialer.DialContext(ctx, network, addr)
	if l, ok := ctx.Value(linkKey{}).(*link); ok && err == nil && network == "tcp" {
		return &linkConn{Conn: c, link: l}, nil
	}
	return c, err
}

type linkConn struct {
	net.Conn
	link *link
}

func (c *linkConn) Read(b []byte) (int, error) {
	n, err := c.Conn.Read(b)
	if err != nil {
		c.link.broken()
	}
	return n, err
}

func (c *linkConn) Write(b []byte) (int, error) {
	n, err := c.Conn.Write(b)
	if err != nil {
		c.link.broken()
	}
	return n, err
}

// lastMessages is how long to wait for a message after the connection broke:
// those the server sent before that are on their way.
const lastMessages = 200 * time.Millisecond

// message waits for the next message of the driver. ok is false when the
// connection broke and there are no more.
func (l *link) message(ctx context.Context, ret *sqlexp.ReturnMessage) (m sqlexp.RawMessage, ok bool) {
	mctx, cancel := context.WithCancel(ctx)
	defer cancel()
	got := make(chan struct{})
	defer close(got)
	go func() {
		select {
		case <-got:
			return
		case <-l.dead:
		}
		select {
		case <-got:
		case <-time.After(lastMessages):
			cancel()
		}
	}()
	m = ret.Message(mctx)
	return m, mctx.Err() == nil || ctx.Err() != nil
}

// Lost implements engine.LossReporter.
func (s *session) Lost() bool { return s.link.lost() }

var _ engine.LossReporter = (*session)(nil)
