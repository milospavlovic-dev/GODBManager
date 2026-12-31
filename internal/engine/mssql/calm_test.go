package mssql

import (
	"context"
	"database/sql/driver"
	"errors"
	"testing"
	"time"
)

type fakeConnector struct {
	driver.Connector
	tries   int
	reaches bool
	err     error
}

func (f *fakeConnector) Connect(ctx context.Context) (driver.Conn, error) {
	f.tries++
	if f.reaches {
		ctx.Value(reachedKey{}).(*reached).set()
	}
	return nil, f.err
}

// Failed sign-ins become rarer; a server that is away is asked every time.
func TestCalmConnector(t *testing.T) {
	now := time.Unix(0, 0)
	refused := errors.New("refused")
	f := &fakeConnector{reaches: true, err: refused}
	c := &calmConnector{Connector: f, now: func() time.Time { return now }}
	ask := func(d time.Duration) { // every 5 s
		for end := now.Add(d); now.Before(end); now = now.Add(5 * time.Second) {
			if _, err := c.Connect(context.Background()); err != f.err && err != refused {
				t.Fatalf("got %v", err)
			}
		}
	}
	ask(5 * time.Minute)
	if f.tries < 9 || f.tries > 13 {
		t.Errorf("%d sign-ins in 5 minutes", f.tries)
	}
	now = now.Add(calmMost)
	f.err = nil
	if _, err := c.Connect(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.tries, f.err, f.reaches = 0, errors.New("no route"), false
	ask(time.Minute)
	if f.tries != 12 {
		t.Errorf("a server that is away was asked %d times", f.tries)
	}
	f.tries, f.err, f.reaches = 0, refused, true
	c.Connect(context.Background())
	now = now.Add(calmFirst)
	c.Connect(context.Background())
	if f.tries != 2 {
		t.Error("the wait did not start again after a success")
	}
}
