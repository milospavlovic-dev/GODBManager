//go:build integration

package mssql

import (
	"context"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// TestAvailabilityProps changes everything there is on the group without a
// cluster, and puts it back.
func TestAvailabilityProps(t *testing.T) {
	all := openHA(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	name, _ := haPrimary(t, ctx, all)
	s := all[name]
	old, err := s.AvailabilityProps(ctx, haGroup)
	if err != nil {
		t.Fatal(err)
	}
	set := func(p engine.AvailabilityProps) {
		t.Helper()
		script, _, err := s.AvailabilityPropsScript(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SaveAvailabilityProps(ctx, p, script+" "); err == nil {
			t.Fatal("another script was accepted")
		}
		if err := s.SaveAvailabilityProps(ctx, p, script); err != nil {
			t.Fatalf("%v\n%s", err, script)
		}
	}
	back := *old
	defer func() {
		if _, _, err := s.AvailabilityPropsScript(ctx, back); err == nil {
			set(back)
		}
		haPrimary(t, ctx, all)
	}()
	p := *old
	p.Replicas = append([]engine.ReplicaProps{}, old.Replicas...)
	p.Backup = "primary"
	for i := range p.Replicas {
		r := &p.Replicas[i]
		r.Priority, r.Timeout = r.Priority/2+1, r.Timeout+5
		r.Read = map[string]string{"all": "read_only", "read_only": "no", "no": "all"}[r.Read]
		if r.Name != name {
			r.Sync = !r.Sync
		}
	}
	set(p)
	got, err := s.AvailabilityProps(ctx, haGroup)
	if err != nil {
		t.Fatal(err)
	}
	for i, r := range got.Replicas {
		if r != p.Replicas[i] {
			t.Errorf("%+v, not %+v", r, p.Replicas[i])
		}
	}
	if got.Backup != "primary" {
		t.Error(got.Backup)
	}
	for n, o := range all {
		if n != name {
			if _, err := o.AvailabilityProps(ctx, haGroup); err == nil {
				t.Errorf("%s is a secondary", n)
			}
		}
	}
}
