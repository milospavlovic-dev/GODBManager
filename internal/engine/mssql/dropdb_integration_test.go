//go:build integration

package mssql

import (
	"context"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

func TestDropDatabase(t *testing.T) {
	eng, sess := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	const name, snap = "godbm_drop_a]'%s", "godbm_drop_snap"
	q := quoteName(name)
	clean := func() {
		// Not in the session of the test: that one is ended with the database.
		if err := srv.runSecurity(ctx, "USE master; DROP DATABASE IF EXISTS "+snap+"; IF DB_ID("+nstr(name)+") IS NOT NULL BEGIN ALTER DATABASE "+q+" SET ONLINE; ALTER DATABASE "+q+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+q+"; END"); err != nil {
			t.Error(err)
		}
	}
	clean()
	defer clean()
	must := func(text string) {
		t.Helper()
		for _, m := range run(t, sess, text).msgs {
			if m.Error {
				t.Fatalf("%s: %s", text, m.Text)
			}
		}
	}
	scalar := func(text string) (v string) {
		t.Helper()
		if err := srv.meta.QueryRowContext(ctx, text).Scan(&v); err != nil {
			t.Fatal(err)
		}
		return v
	}
	plan := func(r engine.DropDatabaseRequest) *engine.DropPlan {
		t.Helper()
		r.Name = name
		p, err := srv.DropDatabasePlan(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	refused := func(db, why string) {
		t.Helper()
		if _, err := srv.DropDatabasePlan(ctx, engine.DropDatabaseRequest{Name: db}); err == nil || !strings.Contains(err.Error(), why) {
			t.Errorf("%s: %v", db, err)
		}
	}
	refused("master", "belongs to SQL Server")
	refused("godbm_not_there", "no longer")

	must("CREATE DATABASE " + q)
	// The files get names the server chose; a snapshot needs the logical one.
	logical := scalar("SELECT name FROM sys.master_files WHERE type = 0 AND database_id = DB_ID(" + nstr(name) + ")")
	folder := folder0(scalar("SELECT CAST(SERVERPROPERTY('InstanceDefaultDataPath') AS nvarchar(300))"))
	must("CREATE DATABASE " + snap + " ON (NAME = " + quoteName(logical) + ", FILENAME = " + nstr(folder+snap+".ss") + ") AS SNAPSHOT OF " + q)
	refused(name, "snapshots: "+snap)
	sr := engine.DropDatabaseRequest{Name: snap, Close: true}
	sp, err := srv.DropDatabasePlan(ctx, sr)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.DropDatabase(ctx, sr, sp.Script); err != nil {
		t.Fatal(err)
	}

	// Another session is in it, with work that is not committed.
	must("USE " + q + "; CREATE TABLE t (i int); BEGIN TRANSACTION; INSERT t VALUES (1);")
	p := plan(engine.DropDatabaseRequest{})
	if n := strings.Join(srv.DropDatabaseInfo(ctx, name), "\n"); !strings.Contains(n, " MB.") || !strings.Contains(n, "Sessions in it now: 1") || !strings.Contains(n, "NEVER") {
		t.Errorf("notes: %s", n)
	}
	r := engine.DropDatabaseRequest{Name: name}
	if err := srv.DropDatabase(ctx, r, p.Script+" "); err != errNotShown {
		t.Errorf("another script: %v", err)
	}
	if err := srv.DropDatabase(ctx, r, p.Script); err == nil || !strings.Contains(err.Error(), "3702") {
		t.Errorf("in use: %v", err)
	}
	if a := scalar("SELECT user_access_desc FROM sys.databases WHERE name = " + nstr(name)); a != "MULTI_USER" {
		t.Errorf("after a refusal it is %s", a)
	}
	r.Close, r.History = true, true
	if err := srv.DropDatabase(ctx, r, plan(r).Script); err != nil {
		t.Fatal(err)
	}
	if n := scalar("SELECT CAST(COUNT(*) AS varchar(9)) FROM sys.databases WHERE name = " + nstr(name)); n != "0" {
		t.Error("it is still there")
	}
}
