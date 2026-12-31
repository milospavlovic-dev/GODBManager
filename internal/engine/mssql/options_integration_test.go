//go:build integration

package mssql

import (
	"context"
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestSetOptions(t *testing.T) {
	_, s := openSession(t)
	os := s.(engine.OptionSetter)
	ctx := context.Background()
	state := func() string {
		c := run(t, s, `SELECT CONCAT(arithabort, ansi_warnings, ansi_nulls, quoted_identifier, ' ', transaction_isolation_level, ' ', lock_timeout, ' ', deadlock_priority, ' ', row_count)
			FROM sys.dm_exec_sessions WHERE session_id = @@SPID`)
		got := c.cell(t, 0, 0, 0)
		return got[:strings.LastIndex(got, " ")]
	}
	def := state()
	if err := os.SetOptions(ctx, map[string]string{"arithabort": "off", "isolation": "snapshot", "lock-timeout": "1500", "deadlock-priority": "low", "rowcount": "3", "ansi-nulls": "off", "quoted-identifier": "off"}); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != "0100 5 1500 -5" {
		t.Errorf("options %q", got)
	}
	if c := run(t, s, "SELECT name FROM sys.all_objects"); len(c.rows[0]) != 3 {
		t.Errorf("ROWCOUNT 3 gave %d rows", len(c.rows[0]))
	}
	if err := os.SetOptions(ctx, nil); err != nil {
		t.Fatal(err)
	}
	if got := state(); got != def {
		t.Errorf("after a reset %q, want %q", got, def)
	}
	if c := run(t, s, "SELECT TOP (10) name FROM sys.all_objects"); len(c.rows[0]) != 10 {
		t.Errorf("ROWCOUNT is still on: %d rows", len(c.rows[0]))
	}
	if err := os.SetOptions(ctx, map[string]string{"statistics-io": "on", "nocount": "on"}); err != nil {
		t.Fatal(err)
	}
	c := run(t, s, "SELECT TOP (1) name FROM sys.objects")
	found := false
	for _, m := range c.msgs {
		found = found || strings.Contains(m.Text, "logical reads")
	}
	if !found {
		t.Errorf("no STATISTICS IO message: %v", c.msgs)
	}
}
