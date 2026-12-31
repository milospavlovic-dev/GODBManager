//go:build integration

package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

// walk expands every node under ref and returns them all; depth limits it.
func walk(t *testing.T, srv engine.Server, ref engine.NodeRef, depth int) []engine.Node {
	t.Helper()
	var all []engine.Node
	for _, n := range children(t, srv, ref) {
		all = append(all, n)
		if !n.Leaf && depth > 1 {
			all = append(all, walk(t, srv, engine.NodeRef{Kind: n.Kind, DB: n.DB, ID: n.ID, Name: n.Name}, depth-1)...)
		}
	}
	return all
}

func labels(nodes []engine.Node) []string {
	out := make([]string, len(nodes))
	for i, n := range nodes {
		out[i] = n.Label
	}
	return out
}

// A sysadmin sees every server-level folder, SQL Server Agent included,
// and every folder opens without an error.
func TestExplorerServerFolders(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN")
	top := children(t, srv, engine.NodeRef{Kind: "server"})
	t.Log(labels(top))
	for _, f := range top[1:] { // Databases is walked elsewhere
		nodes := walk(t, srv, ref(f), 4)
		t.Logf("%s: %v", f.Label, labels(nodes))
	}
	sec := children(t, srv, ref(find(t, top, "Security")))
	logins := children(t, srv, ref(find(t, sec, "Logins")))
	if n := find(t, logins, "sa"); !n.Disabled || n.Copy != "[sa]" {
		t.Fatalf("sa should be disabled with copy [sa]: %+v", n)
	}
	find(t, logins, "godbm_reader")
	find(t, children(t, srv, ref(find(t, sec, "Server Roles"))), "sysadmin")
	if len(top) != 6 || top[5].Kind != "agent-running" || top[5].Hint != "Running" {
		t.Fatalf("sysadmin should see SQL Server Agent: %v", labels(top))
	}

	dbsec := walk(t, srv, engine.NodeRef{Kind: "dbsecurity", DB: "AdventureWorks2022"}, 3)
	t.Log(labels(dbsec))
	find(t, dbsec, "dbo")
	if n := find(t, dbsec, "guest"); !n.Disabled {
		t.Fatalf("guest should be shown disabled: %+v", n)
	}
	find(t, dbsec, "db_owner")
	find(t, dbsec, "HumanResources")
}

// A login with no Agent rights gets no SQL Server Agent node; the other
// folders are there and SQL Server decides what is in them (ADR-0009).
func TestExplorerServerFoldersReader(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN_READER")
	top := children(t, srv, engine.NodeRef{Kind: "server"})
	for _, n := range top {
		if strings.HasPrefix(n.Kind, "agent") {
			t.Fatalf("reader should not see SQL Server Agent: %v", labels(top))
		}
	}
	sec := children(t, srv, ref(find(t, top, "Security")))
	logins := children(t, srv, ref(find(t, sec, "Logins")))
	t.Log("reader sees logins:", labels(logins))
	find(t, logins, "godbm_reader")
}
