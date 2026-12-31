//go:build integration

package mssql

import (
	"context"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// The three layers of ADR-0006 §3.3 on the dev server: a sysadmin sees
// the server-level features, a db_datareader does not.
func TestCapabilities(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	dba := openServer(t, "GODBM_TEST_DSN").Capabilities(ctx)
	if dba.Engine != "mssql" || dba.Languages[0].ID != "tsql" || !dba.Features.Explorer || !dba.Features.Cancel {
		t.Fatalf("engine layer: %+v", dba)
	}
	f := dba.Features
	if !f.ServerAdmin || !f.Activity || !f.Agent || !f.QueryStore {
		t.Fatalf("dba features: %+v", f)
	}
	if len(dba.TabKinds) != 3 || dba.TabKinds[1] != engine.TabTableData || dba.TabKinds[2] != engine.TabActivity {
		t.Fatalf("dba tab kinds: %v", dba.TabKinds)
	}

	reader := openServer(t, "GODBM_TEST_DSN_READER").Capabilities(ctx)
	f = reader.Features
	if f.ServerAdmin || f.Activity || f.Agent || f.Maintenance {
		t.Fatalf("reader features: %+v", f)
	}
	if !f.Explorer || !f.QueryStore || len(reader.TabKinds) != 2 {
		t.Fatalf("reader: %+v", reader)
	}
}

func TestScriptSelectTop(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	id := objectID(t, srv, "AdventureWorks2022", "table", "HumanResources.Shift")
	got, err := srv.(engine.Scripter).Script(ctx, engine.NodeRef{Kind: "table", DB: "AdventureWorks2022", ID: id}, engine.ScriptSelectTop)
	if err != nil {
		t.Fatal(err)
	}
	want := "SELECT TOP (1000) [ShiftID]\n      ,[Name]\n      ,[StartTime]\n      ,[EndTime]\n      ,[ModifiedDate]\n  FROM [AdventureWorks2022].[HumanResources].[Shift]"
	if got != want {
		t.Fatalf("got\n%s\nwant\n%s", got, want)
	}
	if _, err := srv.(engine.Scripter).Script(ctx, engine.NodeRef{Kind: "table", DB: "AdventureWorks2022", ID: 1}, engine.ScriptSelectTop); err == nil {
		t.Fatal("no error for a missing object")
	}
}
