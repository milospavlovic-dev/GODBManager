//go:build integration

package mssql

import (
	"context"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
	"godbmanager/internal/lang/tsql"
)

func nameID(l *engine.NameList, full string) (int64, byte) {
	for i, n := range l.Names {
		if l.Schemas[l.SchemaIx[i]]+"."+n == full {
			return l.IDs[i], l.Kinds[i]
		}
	}
	return 0, 0
}

func TestNames(t *testing.T) {
	src := openServer(t, "GODBM_TEST_DSN").(engine.NameSource)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const db = "AdventureWorks2022"

	dbs, err := src.DatabaseNames(ctx)
	if err != nil || !strings.Contains(strings.Join(dbs, ","), db) {
		t.Fatalf("databases %v, %v", dbs, err)
	}
	l, err := src.ObjectNames(ctx, db, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(l.Names) != len(l.Kinds) || len(l.Names) != len(l.IDs) || len(l.Names) != len(l.SchemaIx) {
		t.Fatalf("lengths %d %d %d %d", len(l.Names), len(l.Kinds), len(l.IDs), len(l.SchemaIx))
	}
	for name, kind := range map[string]byte{"Sales.SalesOrderHeader": 'T', "HumanResources.vEmployee": 'V', "dbo.uspGetBillOfMaterials": 'P', "dbo.ufnGetStock": 'N', "dbo.ufnGetContactInformation": 'F'} {
		if id, k := nameID(l, name); id == 0 || k != kind {
			t.Errorf("%s: id %d kind %c", name, id, k)
		}
	}
	same, err := src.ObjectNames(ctx, db, l.Version)
	if err != nil || !same.Same || same.Names != nil {
		t.Fatalf("unchanged: %+v, %v", same, err)
	}
	id, _ := nameID(l, "Sales.SalesOrderHeader")
	cols, err := src.ColumnNames(ctx, db, []int64{id})
	if err != nil || len(cols[id]) != 26 {
		t.Fatalf("columns %v, %v", cols, err)
	}
	if c := cols[id][0]; c.Name != "SalesOrderID" || c.Detail != "PK, identity, int, not null" || c.Note != "Primary key." {
		t.Fatalf("first column %+v", c)
	}

	found := false
	for _, k := range l.Keys {
		if k.Name == "FK_SalesOrderHeader_Customer_CustomerID" {
			to, _ := nameID(l, "Sales.Customer")
			found = k.From == id && k.To == to && len(k.Columns) == 1 && k.Columns[0] == "CustomerID" && k.RefColumns[0] == "CustomerID"
		}
		if k.Name == "FK_SalesOrderDetail_SpecialOfferProduct_SpecialOfferIDProductID" && strings.Join(k.Columns, ",") != "SpecialOfferID,ProductID" {
			t.Errorf("key of two columns: %+v", k)
		}
	}
	if !found {
		t.Errorf("no key to Customer in %d keys", len(l.Keys))
	}

	sys, err := src.ObjectNames(ctx, "", "")
	if err != nil {
		t.Fatal(err)
	}
	tid, k := nameID(sys, "sys.tables")
	if _, p := nameID(sys, "sys.sp_help"); k != 'V' || p != 'P' {
		t.Fatalf("system objects: %c %c", k, p)
	}
	if cols, err = src.ColumnNames(ctx, "", []int64{tid}); err != nil || len(cols[tid]) < 10 || cols[tid][0].Name != "name" {
		t.Fatalf("columns of sys.tables %v, %v", cols, err)
	}
}

// The version changes with every kind of change, and an open transaction
// with DDL does not block the names; it even shows them.
func TestNamesFollowChanges(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN")
	src := srv.(engine.NameSource)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ses, err := srv.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ses.Close()
	run := func(sql string) {
		t.Helper()
		sink := &collect{}
		if err := ses.Execute(ctx, engine.Request{Text: sql}, sink); err != nil {
			t.Fatal(err)
		}
		for _, m := range sink.msgs {
			if m.Error {
				t.Fatalf("%s: %s", sql, m.Text)
			}
		}
	}
	const db = "godbm_names"
	run("IF DB_ID('godbm_names') IS NOT NULL DROP DATABASE godbm_names; CREATE DATABASE godbm_names")
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ses.Execute(cctx, engine.Request{Text: "IF @@TRANCOUNT > 0 ROLLBACK; USE master; ALTER DATABASE godbm_names SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE godbm_names"}, &collect{})
	}()
	run("USE godbm_names")

	version := ""
	step := func(sql string) *engine.NameList {
		t.Helper()
		run(sql)
		t0 := time.Now()
		l, err := src.ObjectNames(ctx, db, version)
		if err != nil {
			t.Fatalf("%s: %v", sql, err)
		}
		if d := time.Since(t0); d > 2*time.Second {
			t.Errorf("%s: names took %v", sql, d)
		}
		if l.Same {
			t.Fatalf("%s: the version did not change", sql)
		}
		version = l.Version
		return l
	}
	step("CREATE TABLE dbo.A (id int)")
	step("ALTER TABLE dbo.A ADD b int")
	step("EXEC sp_rename 'dbo.A.b', 'c', 'COLUMN'")
	step("EXEC sp_rename 'dbo.A', 'A2'")
	step("CREATE SCHEMA empty_one")
	step("DROP TABLE dbo.A2")
	l := step("CREATE TABLE dbo.T (id int PRIMARY KEY, n nvarchar(20) NULL)")
	l = step("CREATE SYNONYM dbo.S FOR dbo.T; CREATE SYNONYM dbo.F FOR AdventureWorks2022.HumanResources.Shift")
	s1, _ := nameID(l, "dbo.S")
	s2, _ := nameID(l, "dbo.F")
	cols, err := src.ColumnNames(ctx, db, []int64{s1, s2})
	if err != nil || len(cols[s1]) != 2 || cols[s1][1].Detail != "nvarchar(20), null" || len(cols[s2]) != 5 {
		t.Fatalf("synonyms %v, %v", cols, err)
	}

	l = step("CREATE TABLE dbo.U (id int CONSTRAINT fk_u FOREIGN KEY REFERENCES dbo.T (id))")
	if len(l.Keys) != 1 || l.Keys[0].Name != "fk_u" {
		t.Fatalf("keys %+v", l.Keys)
	}
	if l = step("ALTER TABLE dbo.U DROP CONSTRAINT fk_u"); len(l.Keys) != 0 {
		t.Fatalf("keys after drop %+v", l.Keys)
	}

	l = step("BEGIN TRAN; CREATE TABLE dbo.Uncommitted (x int)")
	id, _ := nameID(l, "dbo.Uncommitted")
	if id == 0 {
		t.Fatal("the table of the open transaction is not in the list")
	}
	t0 := time.Now()
	if cols, err = src.ColumnNames(ctx, db, []int64{id}); err != nil {
		t.Logf("columns of an uncommitted table after %v: %v", time.Since(t0), err)
	} else {
		t.Logf("columns of an uncommitted table: %v in %v", cols[id], time.Since(t0))
	}
}

func TestObjectInfo(t *testing.T) {
	srv := openServer(t, "GODBM_TEST_DSN")
	src := srv.(engine.NameSource)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	l, err := src.ObjectNames(ctx, "AdventureWorks2022", "")
	if err != nil {
		t.Fatal(err)
	}
	id := func(name string) int64 {
		n, _ := nameID(l, name)
		if n == 0 {
			t.Fatal("no " + name)
		}
		return n
	}
	table, proc, fn := id("Sales.SalesOrderHeader"), id("dbo.uspGetBillOfMaterials"), id("dbo.ufnGetStock")
	info, err := src.ObjectInfo(ctx, "AdventureWorks2022", []int64{table, proc, fn, 1})
	if err != nil {
		t.Fatal(err)
	}
	if x := info[table]; x.Rows == nil || *x.Rows < 1000 || x.Note != "General sales order information." || x.Params != nil {
		t.Errorf("table %+v", x)
	}
	if x := info[proc]; len(x.Params) != 2 || x.Params[0].Name != "@StartProductID" || x.Params[0].Type != "int" || x.Rows != nil {
		t.Errorf("procedure %+v", x)
	}
	if x := info[fn]; len(x.Params) != 1 || x.Returns != "int" {
		t.Errorf("function %+v", x)
	}
	if info[1] == nil {
		t.Error("an unknown id has no answer")
	}

	if l, err = src.ObjectNames(ctx, "", ""); err != nil {
		t.Fatal(err)
	}
	help, xsql := id("sys.sp_helptext"), id("sys.sp_executesql")
	if info, err = src.ObjectInfo(ctx, "", []int64{help, xsql}); err != nil {
		t.Fatal(err)
	}
	if x := info[help]; len(x.Params) != 2 || x.Params[1].Default == nil || !strings.EqualFold(*x.Params[1].Default, "NULL") {
		t.Errorf("sp_helptext %+v", x)
	}
	t.Logf("sp_executesql %+v", info[xsql])

	// Defaults, OUTPUT and a synonym, in a database of its own.
	ses, err := srv.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer ses.Close()
	run := func(sql string) {
		sink := &collect{}
		if err := ses.Execute(ctx, engine.Request{Text: sql}, sink); err != nil {
			t.Fatal(err)
		}
		for _, m := range sink.msgs {
			if m.Error {
				t.Fatalf("%s: %s", sql, m.Text)
			}
		}
	}
	const db = "godbm_info"
	run("IF DB_ID('godbm_info') IS NOT NULL DROP DATABASE godbm_info; CREATE DATABASE godbm_info")
	defer func() {
		cctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		ses.Execute(cctx, engine.Request{Text: "USE master; ALTER DATABASE godbm_info SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE godbm_info"}, &collect{})
	}()
	run("USE godbm_info")
	run("CREATE TYPE dbo.Ids AS TABLE (id int)")
	run("CREATE PROCEDURE dbo.P @a int, @b nvarchar(50) = N'x, y', @c decimal(10,2) = NULL OUTPUT, @ids dbo.Ids READONLY AS DECLARE @d int = 5")
	run("CREATE SYNONYM dbo.S FOR dbo.P; CREATE SYNONYM dbo.Lost FOR dbo.Nothing")
	if l, err = src.ObjectNames(ctx, db, ""); err != nil {
		t.Fatal(err)
	}
	p, syn, lost := id("dbo.P"), id("dbo.S"), id("dbo.Lost")
	if info, err = src.ObjectInfo(ctx, db, []int64{p, syn, lost}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []int64{p, syn} {
		x := info[n].Params
		if len(x) != 4 || x[0].Default != nil || x[1].Default == nil || *x[1].Default != "N'x, y'" || !x[2].Output || *x[2].Default != "NULL" || x[3].Type != "Ids" {
			t.Errorf("parameters %+v", x)
		}
	}
	if info[syn].Base != "dbo.P" && info[syn].Base != "[dbo].[P]" || info[lost].Base == "" {
		t.Errorf("synonyms %+v %+v", info[syn], info[lost])
	}
}

// The editor writes data types in capitals; that must work in a database
// that is case-sensitive.
func TestTypesInCaseSensitiveDatabase(t *testing.T) {
	ses, err := openServer(t, "GODBM_TEST_DSN").Session(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer ses.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	run := func(sql string) string {
		sink := &collect{}
		if err := ses.Execute(ctx, engine.Request{Text: sql}, sink); err != nil {
			return err.Error()
		}
		for _, m := range sink.msgs {
			if m.Error {
				return m.Text
			}
		}
		return ""
	}
	if e := run("IF DB_ID('godbm_types') IS NOT NULL DROP DATABASE godbm_types; CREATE DATABASE godbm_types COLLATE Latin1_General_BIN2"); e != "" {
		t.Fatal(e)
	}
	defer run("USE master; ALTER DATABASE godbm_types SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE godbm_types")
	if e := run("USE godbm_types"); e != "" {
		t.Fatal(e)
	}
	src := "DECLARE @a "
	n := 0
	for _, x := range tsql.Complete(src, len(src), "", &tsql.Catalog{}).Items {
		if x.Kind != tsql.SugType || x.Insert == "TABLE" || x.Insert == "CURSOR" {
			continue
		}
		n++
		if e := run("CREATE TABLE #t (a " + x.Insert + "); DROP TABLE #t"); e != "" {
			t.Errorf("%s: %s", x.Insert, e)
		}
	}
	if n < 25 {
		t.Fatalf("only %d types", n)
	}
	for _, x := range []string{"TIMESTAMP", "INTEGER", "DEC", "CHARACTER"} {
		if e := run("CREATE TABLE #t (a " + x + "); DROP TABLE #t"); e != "" {
			t.Errorf("%s: %s", x, e)
		}
	}
	if run("DECLARE @a SYSNAME") == "" {
		t.Log("SYSNAME works too")
	}
}

// A login without rights gets an error that says so, not an empty list.
func TestNamesNoAccess(t *testing.T) {
	src := openServer(t, "GODBM_TEST_DSN_READER").(engine.NameSource)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	dbs, err := src.DatabaseNames(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("reader: %v", dbs)
	if _, err := src.ObjectNames(ctx, "no_such_database", ""); err == nil {
		t.Fatal("no error for a missing database")
	}
}
