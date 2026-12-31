package server

import (
	"testing"
	"time"
)

func TestStuckWatch(t *testing.T) {
	w := &stuckWatch{}
	t0 := time.Now()
	at := func(s int) time.Time { return t0.Add(time.Duration(s) * time.Second) }
	b := []string{"b"}
	for i, x := range []struct {
		sec   int
		stuck []string
		want  string
	}{{0, b, ""}, {40, b, ""}, {41, nil, ""}, {42, b, ""}, {86, b, ""}, {87, b, "b"}} {
		if got := w.due(x.stuck, at(x.sec)); got != x.want {
			t.Fatalf("%d: %q", i, got)
		}
	}
	// A repair that did not help is not repeated at once.
	w.tried("b", false, at(90))
	if got := w.due(b, at(100)) + w.due(b, at(200)) + w.due(b, at(1200)); got != "" {
		t.Errorf("again too soon: %q", got)
	}
	if got := w.due([]string{"b", "c"}, at(90+1201)); got != "b" {
		t.Errorf("%q", got)
	}
	w.tried("b", true, at(1300))
	if got := w.due([]string{"b", "c"}, at(1345)); got != "c" {
		t.Errorf("%q", got)
	}
}
