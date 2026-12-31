//go:build integration

package mssql

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

func openServer(t *testing.T, env string) engine.Server {
	t.Helper()
	dsn := os.Getenv(env)
	if dsn == "" {
		t.Skip(env + " not set")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	srv, err := New().Open(ctx, engine.Profile{Engine: "mssql", DSN: dsn})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { srv.Close() })
	return srv
}

func children(t *testing.T, srv engine.Server, ref engine.NodeRef) []engine.Node {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	nodes, err := srv.(engine.Explorer).Children(ctx, ref)
	if err != nil {
		t.Fatalf("children of %+v: %v", ref, err)
	}
	return nodes
}

func find(t *testing.T, nodes []engine.Node, label string) engine.Node {
	t.Helper()
	for _, n := range nodes {
		if n.Label == label {
			return n
		}
	}
	var labels []string
	for _, n := range nodes {
		labels = append(labels, n.Label)
	}
	t.Fatalf("no %q in %v", label, labels)
	return engine.Node{}
}

func ref(n engine.Node) engine.NodeRef {
	return engine.NodeRef{Kind: n.Kind, DB: n.DB, ID: n.ID, Name: n.Name}
}

// Walks the AdventureWorks tree like a user expanding nodes in SSMS.
func TestExplorerWalk(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN")
	dbsFolder := find(t, children(t, srv, engine.NodeRef{Kind: "server"}), "Databases")
	dbs := children(t, srv, ref(dbsFolder))
	find(t, children(t, srv, ref(find(t, dbs, "System Databases"))), "master")
	aw := find(t, dbs, "AdventureWorks2022")
	awKids := children(t, srv, ref(aw))
	tables := children(t, srv, ref(find(t, awKids, "Tables")))
	if tables[0].Label != "System Tables" {
		t.Fatalf("first table node %q", tables[0].Label)
	}
	person := find(t, tables, "Person.Person")
	pk := children(t, srv, ref(person))
	cols := children(t, srv, ref(find(t, pk, "Columns")))
	find(t, cols, "BusinessEntityID (PK, FK, int, not null)")
	find(t, cols, "Title (nvarchar(8), null)")
	find(t, cols, "FirstName (Name(nvarchar(50)), not null)")
	keys := children(t, srv, ref(find(t, pk, "Keys")))
	if keys[0].Label != "PK_Person_BusinessEntityID" || keys[0].Kind != "key-pk" || keys[1].Kind != "key-fk" {
		t.Fatalf("keys %+v", keys)
	}
	find(t, children(t, srv, ref(find(t, pk, "Constraints"))), "CK_Person_EmailPromotion")
	find(t, children(t, srv, ref(find(t, pk, "Triggers"))), "iuPerson")
	idx := children(t, srv, ref(find(t, pk, "Indexes")))
	find(t, idx, "PK_Person_BusinessEntityID (Clustered)")
	find(t, idx, "AK_Person_rowguid (Unique, Non-Clustered)")
	find(t, idx, "IX_Person_LastName_FirstName_MiddleName (Non-Unique, Non-Clustered)")
	find(t, idx, "PXML_Person_Demographics (Primary XML)")

	prog := children(t, srv, ref(find(t, awKids, "Programmability")))
	procs := children(t, srv, ref(find(t, prog, "Stored Procedures")))
	bom := find(t, procs, "dbo.uspGetBillOfMaterials")
	params := children(t, srv, ref(children(t, srv, ref(bom))[0]))
	find(t, params, "@StartProductID (int, Input, No default)")
	fns := children(t, srv, ref(find(t, prog, "Functions")))
	scalar := children(t, srv, ref(find(t, fns, "Scalar-valued Functions")))
	fn := find(t, scalar, "dbo.ufnGetAccountingEndDate")
	find(t, children(t, srv, ref(children(t, srv, ref(fn))[0])), "Returns datetime")
	views := children(t, srv, ref(find(t, awKids, "Views")))
	find(t, views, "Person.vAdditionalContactInfo")
}

// The reader sees every database in the list (VIEW ANY DATABASE), but
// SQL Server refuses to open one it has no user in; the error is SQL
// Server's own (ADR-0009).
func TestExplorerReaderPermissions(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN_READER")
	ctx := context.Background()
	_, err := srv.(engine.Explorer).Children(ctx, engine.NodeRef{Kind: "database", DB: "WideWorldImporters"})
	if err == nil || !strings.Contains(err.Error(), "Error: 916") {
		t.Fatalf("want error 916, got %v", err)
	}
	t.Log(err)
	// In AdventureWorks the reader sees tables (db_datareader).
	tables := children(t, srv, engine.NodeRef{Kind: "tables", DB: "AdventureWorks2022"})
	find(t, tables, "Person.Person")
}
