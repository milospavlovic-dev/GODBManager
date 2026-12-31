//go:build integration

package mssql

import (
	"context"
	"errors"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// A scratch database with two related tables: the diagram store is made
// there, never in the sample databases.
func TestDiagrams(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN").(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	const db = "godbm_dg_test"
	exec := func(q string) {
		t.Helper()
		if _, err := srv.meta.ExecContext(ctx, q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	exec(`IF DB_ID(N'` + db + `') IS NOT NULL BEGIN ALTER DATABASE [` + db + `] SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE [` + db + `]; END`)
	exec(`CREATE DATABASE [` + db + `]`)
	t.Cleanup(func() {
		srv.meta.ExecContext(context.Background(), `ALTER DATABASE [`+db+`] SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE [`+db+`]`)
	})
	exec(`CREATE TABLE [` + db + `].dbo.Customer (CustomerID int IDENTITY PRIMARY KEY, Name nvarchar(50) NOT NULL)`)
	exec(`CREATE TABLE [` + db + `].dbo.[Order] (OrderID int PRIMARY KEY, CustomerID int NOT NULL CONSTRAINT FK_Order_Customer REFERENCES dbo.Customer, Note varchar(max) NULL)`)

	tables, err := srv.DiagramTables(ctx, db)
	if err != nil || len(tables) != 2 {
		t.Fatalf("tables %v %v", tables, err)
	}
	rel, err := srv.RelatedTables(ctx, db, engine.TableName{Schema: "dbo", Name: "Customer"})
	if err != nil || len(rel) != 1 || rel[0].Name != "Order" {
		t.Fatalf("related %v %v", rel, err)
	}
	m, err := srv.DiagramModel(ctx, db, []engine.TableName{{Schema: "dbo", Name: "Order"}, {Schema: "dbo", Name: "Customer"}, {Schema: "dbo", Name: "Gone"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(m.Tables) != 2 || m.Tables[0].Name != "Order" || len(m.Missing) != 1 || len(m.Relations) != 1 {
		t.Fatalf("model %+v", m)
	}
	o := m.Tables[0]
	if !o.Columns[0].PK || !o.Columns[1].FK || o.Columns[2].Type != "varchar(max)" || !o.Columns[2].Nullable {
		t.Fatalf("columns %+v", o.Columns)
	}
	if r := m.Relations[0]; r.Name != "FK_Order_Customer" || r.From.Name != "Order" || r.To.Name != "Customer" || r.FromColumns[0] != "CustomerID" {
		t.Fatalf("relation %+v", r)
	}

	// No store yet: saving says so, and the folder is empty.
	if _, err := srv.SaveDiagram(ctx, db, engine.Diagram{Name: "Main", Definition: "{}"}); !errors.Is(err, engine.ErrNoDiagramStore) {
		t.Fatalf("want ErrNoDiagramStore, got %v", err)
	}
	if n := children(t, srv, engine.NodeRef{Kind: "diagrams", DB: db}); len(n) != 0 {
		t.Fatalf("diagrams before store: %+v", n)
	}
	if err := srv.CreateDiagramStore(ctx, db); err != nil {
		t.Fatal(err)
	}
	id, err := srv.SaveDiagram(ctx, db, engine.Diagram{Name: "Main", Definition: `{"version":1}`})
	if err != nil || id == 0 {
		t.Fatalf("save %d %v", id, err)
	}
	if _, err := srv.SaveDiagram(ctx, db, engine.Diagram{ID: id, Name: "Main v2", Definition: `{"version":2}`}); err != nil {
		t.Fatal(err)
	}
	d, err := srv.LoadDiagram(ctx, db, id)
	if err != nil || d.Name != "Main v2" || d.Definition != `{"version":2}` {
		t.Fatalf("load %+v %v", d, err)
	}
	nodes := children(t, srv, engine.NodeRef{Kind: "diagrams", DB: db})
	if len(nodes) != 1 || nodes[0].Label != "Main v2" || nodes[0].ID != id || len(nodes[0].Actions) == 0 {
		t.Fatalf("diagram nodes %+v", nodes)
	}
	// The store table itself is not offered in Add Table.
	if tables, _ := srv.DiagramTables(ctx, db); len(tables) != 2 {
		t.Fatalf("store listed as a table: %v", tables)
	}
	if err := srv.DeleteDiagram(ctx, db, id); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.LoadDiagram(ctx, db, id); err == nil {
		t.Fatal("deleted diagram still loads")
	}
}
