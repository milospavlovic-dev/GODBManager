package mssql

import (
	"database/sql"
	"testing"
)

func TestJobNode(t *testing.T) {
	ran := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
	for name, c := range map[string]struct {
		enabled, scheduled bool
		outcome            sql.NullInt64
		kind               string
		dimmed             bool
	}{
		"scheduled, went well":  {true, true, ran(1), "job", false},
		"scheduled, failed":     {true, true, ran(0), "job-failed", false},
		"scheduled, not yet":    {true, true, sql.NullInt64{}, "job-idle", true},
		"by hand, went well":    {true, false, ran(1), "job-idle", false},
		"by hand, failed":       {true, false, ran(0), "job-failed", false},
		"cancelled":             {true, true, ran(3), "job-canceled", false},
		"disabled, once failed": {false, true, ran(0), "job-failed", true},
	} {
		n := jobNode("id", "x", c.enabled, c.scheduled, true, false, c.outcome, "2026-01-01 10:00")
		if n.Kind != c.kind || n.Disabled != c.dimmed || n.Hint == "" {
			t.Errorf("%s: %+v", name, n)
		}
	}
}
