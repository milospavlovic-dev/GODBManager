//go:build integration

package mssql

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

func findSession(a *engine.Activity, id string) *engine.ActivitySession {
	for i := range a.Sessions {
		if strconv.Itoa(a.Sessions[i].ID) == id {
			return &a.Sessions[i]
		}
	}
	return nil
}

// One session holds a lock in an open transaction and does nothing, another
// waits for it: Activity shows both, and Kill ends the first.
func TestActivityBlockingAndKill(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN")
	src := srv.(engine.ActivitySource)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	open := func() engine.Session {
		s, err := srv.Session(ctx)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Close() })
		return s
	}
	head, victim := open(), open()
	run := func(s engine.Session, q string) error { return s.Execute(ctx, engine.Request{Text: q}, &collect{}) }
	// An application lock blocks like any other and touches no data.
	if err := run(head, "BEGIN TRAN; EXEC sp_getapplock 'godbm-activity-test', 'Exclusive'"); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		done <- run(victim, "/* ž */ BEGIN TRAN; EXEC sp_getapplock 'godbm-activity-test', 'Exclusive'; ROLLBACK")
	}()

	var a *engine.Activity
	var v *engine.ActivitySession
	for i := 0; i < 50; i++ {
		var err error
		if a, err = src.Activity(ctx); err != nil {
			t.Fatal(err)
		}
		if v = findSession(a, victim.ID()); v != nil && v.BlockedBy != 0 {
			break
		}
		time.Sleep(100 * time.Millisecond)
	}
	h := findSession(a, head.ID())
	if h == nil || v == nil || strconv.Itoa(v.BlockedBy) != head.ID() {
		t.Fatalf("head %+v, victim %+v", h, v)
	}
	if _, err := head.(engine.TransactionCounter).OpenTransactions(ctx); err != nil { // as a tab does
		t.Fatal(err)
	}
	if again, err := src.Activity(ctx); err != nil || !strings.Contains(findSession(again, head.ID()).Statement, "godbm-activity-test") {
		t.Errorf("the last batch of a tab is hidden by its own question: %v", err)
	}
	if h.Active || h.OpenTran != 1 || !strings.Contains(h.Statement, "godbm-activity-test") || h.Database != "AdventureWorks2022" {
		t.Errorf("head: %+v", h)
	}
	if !v.Active || !strings.HasPrefix(v.WaitType, "LCK_M_") || v.WaitFor == "" {
		t.Errorf("victim: %+v", v)
	}
	if a.Time == 0 || a.Load.CPUs == 0 || a.Load.CPUMs == 0 || a.Load.Requests == 0 || a.Load.Waiting == 0 || len(a.Waits) == 0 || len(a.Files) < 4 {
		t.Errorf("load %+v, %d waits, %d files", a.Load, len(a.Waits), len(a.Files))
	}

	d, err := src.SessionDetail(ctx, engine.SessionRef{ID: v.ID, Start: v.Start}, true)
	if err != nil || d.Text == "" || d.Statement == "" {
		t.Errorf("detail %+v: %v", d, err)
	}

	// The id is right, but it is another session.
	if err := src.Kill(ctx, engine.SessionRef{ID: h.ID, Start: "2001-01-01T00:00:00"}); !errors.Is(err, engine.ErrSessionGone) {
		t.Errorf("kill of an older session: %v", err)
	}
	if err := run(head, "SELECT 1"); err != nil {
		t.Fatalf("the wrong session was killed: %v", err)
	}
	ref := engine.SessionRef{ID: h.ID, Start: h.Start}
	if err := src.Kill(ctx, ref); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("victim: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the victim still waits")
	}
	time.Sleep(300 * time.Millisecond)
	if err := src.Kill(ctx, ref); !errors.Is(err, engine.ErrSessionGone) {
		t.Errorf("second kill: %v", err)
	}
}

func TestTopQueries(t *testing.T) {
	src := openServer(t, "GODBM_TEST_DSN").(engine.ActivitySource)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	for _, order := range []string{engine.TopCPU, engine.TopDuration, engine.TopReads, engine.TopWrites, engine.TopCount} {
		for _, avg := range []bool{false, true} {
			list, err := src.TopQueries(ctx, order, avg)
			if err != nil || len(list) == 0 {
				t.Fatalf("%s %v: %d, %v", order, avg, len(list), err)
			}
			val := func(q engine.TopQuery) float64 {
				n := float64(q.Count)
				if !avg {
					n = 1
				}
				switch order {
				case engine.TopReads:
					return float64(q.Reads) / n
				case engine.TopWrites:
					return float64(q.Writes) / n
				case engine.TopCount:
					return float64(q.Count)
				}
				return 0
			}
			for i := 1; i < len(list); i++ {
				if val(list[i]) > val(list[i-1]) {
					t.Errorf("%s %v: not in order at %d", order, avg, i)
					break
				}
			}
			if order == engine.TopCPU && !avg {
				p, err := src.CachedPlan(ctx, list[0].Plan)
				if err != nil || (p != "" && !strings.Contains(p, "ShowPlanXML")) {
					t.Errorf("plan: %.80s %v", p, err)
				}
			}
		}
	}
	if _, err := src.CachedPlan(ctx, "x:1"); err == nil {
		t.Error("a bad plan key was taken")
	}
}
