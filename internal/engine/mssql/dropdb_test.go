package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestDropDatabasePlan(t *testing.T) {
	ok := dropState{name: "a]b'c", state: "ONLINE", access: "RESTRICTED_USER"}
	for what, change := range map[string]func(*dropState){
		"belongs to SQL Server": func(x *dropState) { x.system = true },
		"availability group ag": func(x *dropState) { x.group = "ag" },
		"mirrored":              func(x *dropState) { x.mirrored = true },
		"replication":           func(x *dropState) { x.replicated = true },
		"snapshots: s1, s2":     func(x *dropState) { x.snapshots = "s1, s2" },
	} {
		x := ok
		change(&x)
		if _, err := dropDatabasePlan(&x, engine.DropDatabaseRequest{Close: true}); err == nil || !strings.Contains(err.Error(), what) {
			t.Errorf("%s: %v", what, err)
		}
	}
	plan := func(x dropState, r engine.DropDatabaseRequest) (script, notes string) {
		t.Helper()
		p, err := dropDatabasePlan(&x, r)
		if err != nil {
			t.Fatal(err)
		}
		return p.Script, strings.Join(p.Notes, "\n")
	}
	s, n := plan(ok, engine.DropDatabaseRequest{})
	if s != "USE master;\nDROP DATABASE [a]]b'c];\n" || n != "" {
		t.Errorf("plain: %s\n%s", s, n)
	}
	s, _ = plan(ok, engine.DropDatabaseRequest{Close: true, History: true})
	for _, w := range []string{"SET SINGLE_USER WITH ROLLBACK IMMEDIATE", "SET RESTRICTED_USER;", "THROW;", "@database_name = N'a]b''c';"} {
		if !strings.Contains(s, w) {
			t.Errorf("no %q in %s", w, s)
		}
	}
	// Only a database that is online has connections to end.
	for _, state := range []string{"OFFLINE", "RESTORING"} {
		x := ok
		x.state, x.files = state, `C:\a.mdf`
		s, n = plan(x, engine.DropDatabaseRequest{Close: true})
		if strings.Contains(s, "SINGLE_USER") || !strings.Contains(n, x.files) {
			t.Errorf("%s: %s\n%s", state, s, n)
		}
	}
	x := ok
	x.snapshot = true
	if s, n = plan(x, engine.DropDatabaseRequest{Close: true}); strings.Contains(s, "SINGLE_USER") || !strings.Contains(n, "snapshot") {
		t.Errorf("snapshot: %s\n%s", s, n)
	}
}
