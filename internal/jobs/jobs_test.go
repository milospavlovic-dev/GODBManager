package jobs

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func open(t *testing.T, path string, limit int) *Manager {
	t.Helper()
	m, err := Open(path, limit, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func waitFor(t *testing.T, m *Manager, id, state string) Job {
	t.Helper()
	for i := 0; i < 400; i++ {
		j, err := m.Get("me", id)
		if err != nil {
			t.Fatal(err)
		}
		if j.State == state {
			return j
		}
		time.Sleep(5 * time.Millisecond)
	}
	j, _ := m.Get("me", id)
	t.Fatalf("job is %s, not %s (%s)", j.State, state, j.Error)
	return j
}

func block(ctx context.Context, r *Run) error { <-ctx.Done(); return ctx.Err() }

func TestOutcomes(t *testing.T) {
	path := filepath.Join(t.TempDir(), "d", "jobs.jsonl")
	m := open(t, path, 5)
	ended := make(chan Job, 10)
	start := func(run func(context.Context, *Run) error) string {
		j, err := m.Start(Spec{Owner: "me", Server: "s", Title: "x", Script: "SELECT 1"}, run, func(j Job) { ended <- j })
		if err != nil {
			t.Fatal(err)
		}
		return j.ID
	}
	good := start(func(ctx context.Context, r *Run) error { r.Message(false, "step\nmore"); r.Percent(40); return nil })
	bad := start(func(ctx context.Context, r *Run) error { r.Message(true, "broken"); return errors.New("no") })
	panics := start(func(ctx context.Context, r *Run) error { panic("oops") })
	stopped := start(block)
	left := start(block)
	waitFor(t, m, good, OK)
	if j := waitFor(t, m, bad, Failed); j.Error != "no" || len(j.Log) != 1 || !j.Log[0].Error {
		t.Errorf("%+v", j)
	}
	waitFor(t, m, panics, Failed)
	waitFor(t, m, stopped, Running)
	if err := m.Cancel("other", stopped); !errors.Is(err, ErrNotFound) {
		t.Errorf("another owner cancelled it: %v", err)
	}
	if err := m.Cancel("me", stopped); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, stopped, Cancelled)
	waitFor(t, m, left, Running)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := m.Close(ctx); err != nil {
		t.Fatal(err)
	}
	waitFor(t, m, left, Interrupted)
	if len(ended) != 5 {
		t.Errorf("%d ends", len(ended))
	}
	if _, err := m.Start(Spec{Owner: "me"}, block, nil); err == nil {
		t.Error("started after Close")
	}
	if st, _ := os.Stat(path); st.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", st.Mode())
	}

	again := open(t, path, 5)
	if l := again.List("me"); len(l) != 5 || l[0].Script != "" || l[0].Log != nil {
		t.Errorf("%+v", l)
	}
	if j, err := again.Get("me", good); err != nil || j.State != OK || j.Script != "SELECT 1" || len(j.Log) != 1 {
		t.Errorf("%+v %v", j, err)
	}
	if len(again.List("other")) != 0 {
		t.Error("another owner sees the jobs")
	}
}

func TestLimitForEachServer(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "jobs.jsonl"), 1)
	start := func(server string) string {
		j, _ := m.Start(Spec{Owner: "me", Server: server}, block, nil)
		return j.ID
	}
	a := start("s1")
	waitFor(t, m, a, Running)
	b, c, other := start("s1"), start("s1"), start("s2")
	waitFor(t, m, other, Running)
	time.Sleep(30 * time.Millisecond)
	waitFor(t, m, b, Queued)
	m.Cancel("me", c) // while it waits
	if j := waitFor(t, m, c, Cancelled); j.Started != nil {
		t.Error("it ran")
	}
	m.Cancel("me", a)
	waitFor(t, m, b, Running)
	m.Close(context.Background())
}

func TestCrash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.jsonl")
	os.WriteFile(path, []byte(`{"id":"a","owner":"me","state":"queued"}`+"\n\n"+`{"id":"b","owner":"me","state":"ok"}`+"\n"+`{"id":"c","ow`), 0o600)
	m := open(t, path, 1)
	waitFor(t, m, "a", Interrupted)
	waitFor(t, m, "b", OK)
	if len(m.List("me")) != 2 {
		t.Error("the broken line")
	}
}

func TestLongLog(t *testing.T) {
	m := open(t, filepath.Join(t.TempDir(), "jobs.jsonl"), 1)
	j, _ := m.Start(Spec{Owner: "me"}, func(ctx context.Context, r *Run) error {
		for i := 0; i < maxLines+50; i++ {
			r.Message(false, "x")
		}
		r.Message(true, strings.Repeat("ž", maxText))
		return nil
	}, nil)
	got := waitFor(t, m, j.ID, OK)
	if got.Cut != 50 || len(got.Log) != maxLines+1 || !got.Log[maxLines].Error || len(got.Log[maxLines].Text) > maxText+3 {
		t.Errorf("cut %d, %d lines", got.Cut, len(got.Log))
	}
}

// A service that runs for months must not keep every job.
func TestOldJobsAreForgotten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.jsonl")
	m := open(t, path, 1)
	long, _ := m.Start(Spec{Owner: "me", Server: "slow"}, block, nil)
	other, _ := m.Start(Spec{Owner: "other", Server: "s"}, func(context.Context, *Run) error { return nil }, nil)
	var first, last string
	for i := 0; i < keep+5; i++ {
		done := make(chan struct{})
		j, err := m.Start(Spec{Owner: "me", Server: "s"}, func(context.Context, *Run) error { return nil }, func(Job) { close(done) })
		if err != nil {
			t.Fatal(err)
		}
		<-done
		if i == 0 {
			first = j.ID
		}
		last = j.ID
	}
	if n := len(m.List("me")); n != keep+1 {
		t.Errorf("%d jobs are kept", n)
	}
	if _, err := m.Get("me", first); !errors.Is(err, ErrNotFound) {
		t.Error("the oldest job is still there")
	}
	for owner, id := range map[string]string{"me": last, "other": other.ID} {
		if _, err := m.Get(owner, id); err != nil {
			t.Errorf("a job of %s is gone", owner)
		}
	}
	if j, err := m.Get("me", long.ID); err != nil || j.Done() {
		t.Error("the running job was forgotten")
	}
	// It began first, but it ends last: how it ended must stay.
	m.Cancel("me", long.ID)
	waitFor(t, m, long.ID, Cancelled)
	if n := len(m.List("me")); n != keep {
		t.Errorf("%d jobs are kept at the end", n)
	}
	m.Close(context.Background())
	again := open(t, path, 1)
	if _, err := again.Get("me", long.ID); err != nil || len(again.List("me")) != keep {
		t.Errorf("after a start: %d jobs, %v", len(again.List("me")), err)
	}
}

// A long job that a crash interrupted began before all the others. It must not
// be the first to go when the next one ends: nobody would see what happened.
func TestInterruptedStaysAfterCrash(t *testing.T) {
	path := filepath.Join(t.TempDir(), "jobs.jsonl")
	var b strings.Builder
	b.WriteString(`{"id":"long","owner":"me","state":"running","created":"2026-01-01T00:00:00Z"}` + "\n")
	for i := range keep {
		fmt.Fprintf(&b, `{"id":"s%d","owner":"me","state":"ok","created":"2026-01-02T00:00:00Z","ended":"2026-01-02T00:%02d:%02dZ"}`+"\n", i, i/60, i%60)
	}
	os.WriteFile(path, []byte(b.String()), 0o600)
	m := open(t, path, 1)
	waitFor(t, m, "long", Interrupted)
	j, _ := m.Start(Spec{Owner: "me"}, func(context.Context, *Run) error { return nil }, nil)
	waitFor(t, m, j.ID, OK)
	waitFor(t, m, "long", Interrupted)
	m.Close(context.Background())
	waitFor(t, open(t, path, 1), "long", Interrupted) // and after one more start
}
