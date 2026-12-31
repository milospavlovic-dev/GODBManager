//go:build integration

package mssql

import (
	"context"
	"testing"
)

// Asking where a connection leads, as is done for a listener every few
// seconds, makes no new sign-ins.
func TestInfoReusesConnection(t *testing.T) {
	ctx := context.Background()
	for name, s := range openHA(t) {
		var before, after int64
		read := func(n *int64) {
			t.Helper()
			if err := s.meta.QueryRowContext(ctx, `SELECT cntr_value FROM sys.dm_os_performance_counters WHERE counter_name = N'Logins/sec'`).Scan(n); err != nil {
				t.Fatal(err)
			}
		}
		read(&before)
		for range 50 {
			if _, err := s.Info(ctx); err != nil {
				t.Fatal(err)
			}
		}
		read(&after)
		t.Logf("%s: %d sign-ins for 50 questions", name, after-before)
		if after-before > 5 { // others may sign in meanwhile
			t.Errorf("%s: %d sign-ins for 50 questions", name, after-before)
		}
	}
}
