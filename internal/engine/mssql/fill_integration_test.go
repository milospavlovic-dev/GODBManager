//go:build integration

package mssql

import (
	"context"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// What the server writes itself, for the lists of INSERT and SELECT *.
func TestAutoColumns(t *testing.T) {
	srv, s := openSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	run(t, s, "USE tempdb")
	drop := "IF OBJECT_ID('dbo.godbm_auto') IS NOT NULL BEGIN IF OBJECTPROPERTY(OBJECT_ID('dbo.godbm_auto'), 'TableTemporalType') = 2 ALTER TABLE dbo.godbm_auto SET (SYSTEM_VERSIONING = OFF); DROP TABLE dbo.godbm_auto END"
	run(t, s, drop)
	c := run(t, s, `CREATE TABLE dbo.godbm_auto (id int IDENTITY PRIMARY KEY, a int NOT NULL, b AS a + 1, r rowversion, d int DEFAULT 5,
		f datetime2 GENERATED ALWAYS AS ROW START NOT NULL, u datetime2 GENERATED ALWAYS AS ROW END HIDDEN NOT NULL, PERIOD FOR SYSTEM_TIME (f, u))`)
	for _, m := range c.msgs {
		if m.Error {
			t.Fatalf("%+v", m)
		}
	}
	defer run(t, s, drop)
	id := objectID(t, srv, "tempdb", "table", "dbo.godbm_auto")
	cols, err := srv.(engine.NameSource).ColumnNames(ctx, "tempdb", []int64{id})
	if err != nil {
		t.Fatal(err)
	}
	got := ""
	for _, x := range cols[id] {
		got += x.Name + ":" + x.Auto
		if x.Hidden {
			got += " hidden"
		}
		got += ","
	}
	if want := "id:identity,a:,b:computed,r:rowversion,d:,f:period,u:period hidden,"; got != want {
		t.Errorf("got %s, want %s", got, want)
	}
}
