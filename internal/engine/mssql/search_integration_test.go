//go:build integration

package mssql

import (
	"context"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

func TestSearch(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN")
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	search := func(db, text string, source bool) *engine.SearchResult {
		t.Helper()
		r, err := srv.(engine.Searcher).Search(ctx, engine.SearchRequest{Text: text, DB: db, Source: source})
		if err != nil {
			t.Fatalf("search %q: %v", text, err)
		}
		return r
	}
	const aw = "AdventureWorks2022"
	// Every kind of hit must be where its path says.
	follow := func(h engine.SearchHit) {
		t.Helper()
		at := engine.Node{Kind: "server"}
		for _, step := range h.Path {
			var next *engine.Node
			for _, n := range children(t, srv, ref(at)) {
				if strings.SplitN(n.Kind, "-", 2)[0] == step.Kind && (step.Name == "" || n.Name == step.Name) && (step.ID == 0 || n.ID == step.ID) {
					next = &n
					break
				}
			}
			if next == nil {
				t.Fatalf("%s: no %+v under %s", h.Node.Label, step, at.Label)
			}
			at = *next
		}
	}
	first := func(text string, source bool, label, column string) engine.SearchHit {
		t.Helper()
		r := search(aw, text, source)
		if len(r.Hits) == 0 || r.Hits[0].Node.Label != label || r.Hits[0].Column != column {
			t.Fatalf("search %q: first of %d hits is %+v, want %s %s", text, len(r.Hits), r.Hits[:min(1, len(r.Hits))], label, column)
		}
		if len(r.Hits[0].Path) == 0 {
			t.Fatalf("search %q: no path", text)
		}
		follow(r.Hits[0])
		return r.Hits[0]
	}
	first("customer", false, "Sales.Customer", "")
	first("sales.salesorderH", false, "Sales.SalesOrderHeader", "")
	first("[Sales].[Customer]", false, "Sales.Customer", "")
	first("header sales", false, "Sales.SalesOrderHeader", "")
	first("uspGetBill", false, "dbo.uspGetBillOfMaterials", "")
	first("ufnGetStock", false, "dbo.ufnGetStock", "")
	first("ufnGetContactInformation", false, "dbo.ufnGetContactInformation", "")
	first("dEmployee", false, "dEmployee", "")
	first("CarrierTracking", false, "Sales.SalesOrderDetail", "CarrierTrackingNumber")
	if h := first("uspLogError]", true, "dVendor", ""); !strings.Contains(h.Source, "uspLogError]") {
		t.Errorf("source line = %q", h.Source)
	}
	for _, text := range []string{"%", "a_b_c", `\`, "zz'--", "   "} {
		if r := search(aw, text, false); len(r.Hits) != 0 {
			t.Errorf("%q must be taken as it is, got %d hits, first %+v", text, len(r.Hits), r.Hits[0])
		}
	}
	r := search("", "e", false)
	if !r.More || len(r.Hits) != searchMax {
		t.Errorf("all databases: %d hits, more %v", len(r.Hits), r.More)
	}
	found := false
	for _, h := range search("", "Customer", false).Hits {
		found = found || h.Node.DB != aw && h.Node.DB != ""
	}
	if !found {
		t.Error("the search of all databases stayed in one")
	}
	if _, err := srv.(engine.Searcher).Search(ctx, engine.SearchRequest{Text: "x", DB: "no such database"}); err == nil {
		t.Error("a missing database gave no error")
	}
}

func TestSearchIgnoresCaseAndAccents(t *testing.T) {
	srv, s := openSession(t)
	run(t, s, "USE tempdb; DROP TABLE IF EXISTS dbo.[godbm_Šifarnik_100%]; CREATE TABLE dbo.[godbm_Šifarnik_100%] (a int)")
	defer run(t, s, "USE tempdb; DROP TABLE IF EXISTS dbo.[godbm_Šifarnik_100%]")
	for _, text := range []string{"godbm_sifar", "ŠIFARNIK_100%"} {
		r, err := srv.(engine.Searcher).Search(context.Background(), engine.SearchRequest{Text: text, DB: "tempdb"})
		if err != nil || len(r.Hits) != 1 || r.Hits[0].Path[1].Kind != "sysdatabases" {
			t.Errorf("%q: %+v %v", text, r, err)
		}
	}
}

// Every word is a parameter or more; there can be ten of them.
func TestSearchManyWords(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN").(engine.Searcher)
	r, err := srv.Search(context.Background(), engine.SearchRequest{Text: "sales order header sales reason s o h r e", DB: "AdventureWorks2022"})
	if err != nil || len(r.Hits) == 0 {
		t.Errorf("%+v %v", r, err)
	}
}
