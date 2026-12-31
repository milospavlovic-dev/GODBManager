//go:build integration

package mssql

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// A session whose connection was killed says so at once, instead of waiting
// for messages that never come.
func TestKilledSessionEnds(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN")
	ctx := context.Background()
	a, err := srv.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	b, err := srv.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if err := b.Execute(ctx, engine.Request{Text: "KILL " + a.ID()}, &collect{}); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		done := make(chan error, 1)
		r := &collect{}
		go func() { done <- a.Execute(ctx, engine.Request{Text: "SELECT 1"}, r) }()
		select {
		case err := <-done:
			if !errors.Is(err, engine.ErrSessionLost) || !a.(engine.LossReporter).Lost() {
				t.Errorf("run %d: %v, messages %+v", i, err, r.msgs)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("still waiting")
		}
	}
}

// Its last messages arrive before that.
func TestFatalErrorShowsItsMessage(t *testing.T) {
	_, s := openSession(t)
	r := &collect{}
	err := s.Execute(context.Background(), engine.Request{Text: "PRINT 'before'; RAISERROR('fatal', 20, 1) WITH LOG"}, r)
	if !errors.Is(err, engine.ErrSessionLost) {
		t.Errorf("error %v", err)
	}
	var all string
	for _, m := range r.msgs {
		all += m.Text + "\n"
	}
	if !strings.Contains(all, "before") || !strings.Contains(all, "fatal") {
		t.Errorf("messages: %s", all)
	}
}

// A script that makes a table again gives it another id: a node of the tree
// that has the old one still works by name.
func TestRecreatedTableIsFoundByName(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN")
	ctx := context.Background()
	old := engine.NodeRef{Kind: "columns", DB: "AdventureWorks2022", ID: 2147480000, Schema: "HumanResources", Object: "Department"}
	cols, err := srv.(engine.Explorer).Children(ctx, old)
	if err != nil || len(cols) != 4 {
		t.Errorf("columns: %v %v", cols, err)
	}
	if text, err := srv.(engine.Scripter).Script(ctx, old, engine.ScriptCreate); err != nil || !strings.Contains(text, "[HumanResources].[Department]") {
		t.Errorf("script: %q %v", text, err)
	}
	if d, err := srv.(engine.DataEditor).EditRows(ctx, old); err != nil || d.ID == 0 || d.ID == old.ID {
		t.Errorf("rows of %d: %v", d.ID, err)
	}
	old.Object = "Gone]"
	if _, err := srv.(engine.Explorer).Children(ctx, old); !errors.Is(err, errObjectGone) {
		t.Errorf("a table that is gone: %v", err)
	}
}

// Large rows come in small batches, slow ones as they arrive.
func TestRowBatches(t *testing.T) {
	_, s := openSession(t)
	r := &batches{}
	if err := s.Execute(context.Background(), engine.Request{Text: "SELECT TOP 100 REPLICATE(CAST('x' AS varchar(max)), 60000) FROM sys.all_columns"}, r); err != nil {
		t.Fatal(err)
	}
	if len(r.n) < 5 || len(r.n) > 7 {
		t.Errorf("6 MB came in batches of %v rows", r.n)
	}
}

type batches struct {
	collect
	n []int
}

func (b *batches) Rows(rs int, rows [][]*string) error {
	b.n = append(b.n, len(rows))
	return nil
}
