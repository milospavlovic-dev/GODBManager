//go:build integration

package mssql

import (
	"context"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

func TestStatisticsMessages(t *testing.T) {
	_, s := openSession(t)
	run(t, s, "USE AdventureWorks2022")
	run(t, s, "SET STATISTICS IO, TIME ON")
	// Every message with numbers must be understood, in every language.
	for _, lang := range []string{"us_english", "German", "French", "Spanish", "Italian", "Russian", "Japanese", "Simplified Chinese", "Traditional Chinese", "Korean", "Brazilian", "Czech", "Polish", "Turkish"} {
		run(t, s, "SET LANGUAGE ["+lang+"]")
		c := run(t, s, "\nSELECT COUNT(*) FROM Person.Person")
		var io, times, compile int
		for _, m := range c.msgs {
			if m.Stats == nil {
				t.Errorf("%s: %d %q not read", lang, m.Number, m.Text)
				continue
			}
			switch m.Stats.Kind {
			case engine.StatIO:
				io++
				if m.Stats.Table != "Person" || m.Stats.Reads < 10 || len(m.Stats.Values) < 7 || m.Line != 2 {
					t.Errorf("%s: %+v from %q", lang, *m.Stats, m.Text)
				}
			case engine.StatTime:
				times++
			case engine.StatCompile:
				compile++
			}
		}
		if io != 1 || times != 1 || compile != 1 {
			t.Errorf("%s: io %d, times %d, compile %d", lang, io, times, compile)
		}
	}
	run(t, s, "SET LANGUAGE us_english")
	c := run(t, s, "CREATE TABLE #c (i int, INDEX x CLUSTERED COLUMNSTORE); INSERT #c SELECT TOP 200000 1 FROM sys.all_columns AS a, sys.all_columns AS b; SELECT SUM(i) FROM #c")
	segments := false
	for _, m := range c.msgs {
		if m.Stats != nil && m.Stats.Table == "#c" && strings.HasPrefix(m.Stats.Values[0].Name, "Segment") {
			segments = true
		}
	}
	if !segments {
		t.Errorf("no segments of #c in %+v", c.msgs)
	}
}

func TestIndexList(t *testing.T) {
	srv, s := openSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	list := func(db, kind, name string) [][]*string {
		t.Helper()
		id := objectID(t, srv, db, kind, name)
		text, err := srv.(engine.Scripter).Script(ctx, engine.NodeRef{Kind: "indexes", DB: db, ID: id}, engine.ScriptIndexList)
		if err != nil {
			t.Fatal(err)
		}
		use, query, _ := strings.Cut(text, "\nGO\n")
		run(t, s, use)
		c := run(t, s, query)
		for _, m := range c.msgs {
			if m.Error {
				t.Fatalf("%s: %+v", name, m)
			}
		}
		return c.rows[0]
	}
	rows := list("AdventureWorks2022", "table", "Sales.SalesOrderDetail")
	if len(rows) != 3 {
		t.Fatalf("%d indexes", len(rows))
	}
	pk := rows[0]
	if *pk[1] != "CLUSTERED" || *pk[2] != "Primary key" || *pk[3] != "SalesOrderID, SalesOrderDetailID" || *pk[6] != "121317" || *pk[10] != "NONE" || pk[7] == nil || pk[13] == nil {
		t.Errorf("primary key: %s %s %s %s %s", *pk[1], *pk[2], *pk[3], *pk[6], *pk[10])
	}
	// Included and filtered, partitioned, columnstore, view: they must run.
	run(t, s, "USE tempdb")
	run(t, s, "IF OBJECT_ID('dbo.godbm_[ix]]''t') IS NOT NULL DROP TABLE dbo.[godbm_ix]]'t]")
	run(t, s, "CREATE TABLE dbo.[godbm_ix]]'t] (a int, [b&<] int, c int); CREATE INDEX f ON dbo.[godbm_ix]]'t] (a DESC, [b&<]) INCLUDE (c) WHERE a > 1")
	defer run(t, s, "USE tempdb; DROP TABLE dbo.[godbm_ix]]'t]")
	rows = list("tempdb", "table", "dbo.godbm_ix]'t")
	if len(rows) != 2 || *rows[0][1] != "HEAP" || *rows[1][3] != "a DESC, b&<" || *rows[1][4] != "c" || *rows[1][5] != "([a]>(1))" {
		t.Errorf("filtered index: %d rows", len(rows))
	}
	if rows := list("AdventureWorks2022", "view", "Sales.vSalesPerson"); len(rows) != 0 {
		t.Errorf("a view without indexes has %d", len(rows))
	}
}
