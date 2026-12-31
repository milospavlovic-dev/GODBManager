//go:build integration

package mssql

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

func TestLoginsAndUsers(t *testing.T) {
	eng, _ := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const db, name = "godbm sec]'", "godbm]sec'login"
	exec := func(q string) {
		t.Helper()
		if _, err := srv.meta.ExecContext(ctx, q); err != nil {
			t.Fatalf("%v\n%s", err, q)
		}
	}
	clean := func() {
		c := context.WithoutCancel(ctx)
		srv.meta.ExecContext(c, "IF DB_ID("+nstr(db)+") IS NOT NULL BEGIN ALTER DATABASE "+quoteName(db)+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE "+quoteName(db)+"; END")
		srv.meta.ExecContext(c, "IF SUSER_ID("+nstr(name)+") IS NOT NULL DROP LOGIN "+quoteName(name))
	}
	clean()
	defer clean()
	exec("CREATE DATABASE " + quoteName(db))
	exec("ALTER DATABASE " + quoteName(db) + " SET RECOVERY SIMPLE")

	node := func(ref engine.NodeRef, name string) *engine.Node {
		t.Helper()
		l, err := srv.Children(ctx, ref)
		if err != nil {
			t.Fatal(err)
		}
		for i := range l {
			if l[i].Name == name {
				return &l[i]
			}
		}
		return nil
	}
	login := func() *engine.LoginState {
		t.Helper()
		n := node(engine.NodeRef{Kind: "logins"}, name)
		if n == nil {
			t.Fatal("no login in the tree")
		}
		x, err := srv.Login(ctx, int(n.ID))
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	save := func(l engine.Login, password string) {
		t.Helper()
		script, err := srv.LoginScript(ctx, l, password)
		if err != nil {
			t.Fatal(err)
		}
		if password != "" && (strings.Contains(script, password) || strings.Contains(script, nstr(password))) {
			t.Error("the password is in the script")
		}
		if err := srv.SaveLogin(ctx, l, password, script); err != nil {
			t.Fatalf("%v\n%s", err, script)
		}
	}
	works := func(password string) bool {
		t.Helper()
		var ok bool
		if err := srv.meta.QueryRowContext(ctx, "SELECT CAST(COUNT(*) AS bit) FROM sys.sql_logins WHERE name = @p1 AND is_disabled = 0 AND PWDCOMPARE(@p2, password_hash) = 1", name, password).Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}

	fresh, err := srv.Login(ctx, 0)
	if err != nil || !slices.Contains(fresh.Roles, "sysadmin") {
		t.Fatal(fresh, err)
	}
	const pw1, pw2 = "Lozinka-1'x]", "Lozinka-2;--x"
	l := fresh.Login
	l.Name, l.Roles = name, []string{"dbcreator"}
	l.Maps = []engine.UserIn{{DB: db, Roles: []string{"db_datareader", "db_datawriter"}}}
	save(l, pw1)
	x := login()
	if !works(pw1) || !slices.Equal(x.Login.Roles, []string{"dbcreator"}) || len(x.Login.Maps) != 1 || len(x.Login.Maps[0].Roles) != 2 || x.Login.Own {
		t.Errorf("made %+v", x.Login)
	}

	// All or nothing: the last statement fails.
	bad := x.Login
	bad.DefaultDB = db
	script, _ := srv.LoginScript(ctx, bad, "")
	if err := srv.runSecurity(ctx, strings.Replace(script, "\nCOMMIT", "\nALTER SERVER ROLE [godbm no such] ADD MEMBER [x];\nCOMMIT", 1)); err == nil || login().Login.DefaultDB != "master" {
		t.Errorf("half done: %v", err)
	}
	if err := srv.SaveLogin(ctx, bad, "", script+" "); err == nil {
		t.Error("runs another script")
	}

	l = x.Login
	l.Roles, l.Maps[0].Roles, l.DefaultDB = nil, []string{"db_datareader"}, db
	save(l, pw2)
	if x = login(); !works(pw2) || works(pw1) || len(x.Login.Roles) != 0 || len(x.Login.Maps[0].Roles) != 1 || x.Login.DefaultDB != db {
		t.Errorf("changed %+v", x.Login)
	}
	l = x.Login
	l.Enabled = false
	save(l, "")
	if n := node(engine.NodeRef{Kind: "logins"}, name); !n.Disabled {
		t.Error("not disabled")
	}

	// The login goes, the user stays: the tree says so, and a login made
	// again with the same name takes it back.
	drop := func(users bool) {
		t.Helper()
		id := login().Login.ID
		p, err := srv.DropLoginPlan(ctx, id, users)
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.DropLogin(ctx, id, users, p.Script); err != nil {
			t.Fatalf("%v\n%s", err, p.Script)
		}
	}
	users := engine.NodeRef{Kind: "users", DB: db}
	drop(false)
	n := node(users, name)
	if n == nil || n.Hint == "" {
		t.Fatalf("the orphan: %+v", n)
	}
	l = fresh.Login
	l.Name = name
	save(l, pw1)
	u, err := srv.User(ctx, db, int(n.ID))
	if err != nil || !u.User.Orphan || !slices.Contains(u.Logins, name) {
		t.Fatalf("%+v %v", u, err)
	}
	saveUser := func(u engine.DBUser) {
		t.Helper()
		script, err := srv.UserScript(ctx, db, u)
		if err == nil {
			err = srv.SaveUser(ctx, db, u, script)
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, script)
		}
	}
	u.User.Login, u.User.Roles = name, []string{"db_datareader", "db_owner"}
	saveUser(u.User)
	if x = login(); len(x.Login.Maps) != 1 || len(x.Login.Maps[0].Roles) != 2 {
		t.Errorf("found again: %+v", x.Login.Maps)
	}
	drop(false)
	l.Maps = []engine.UserIn{{DB: db, Roles: []string{"db_ddladmin"}}}
	save(l, pw1)
	if x = login(); len(x.Login.Maps) != 1 || len(x.Login.Maps[0].Roles) != 3 {
		t.Errorf("found by the login: %+v", x.Login.Maps)
	}

	// A user that owns a schema and a role goes with its login.
	exec("USE " + quoteName(db) + "; EXEC(N'CREATE SCHEMA s1 AUTHORIZATION " + strings.ReplaceAll(quoteName(name), "'", "''") + "'); CREATE ROLE r1 AUTHORIZATION " + quoteName(name) + "; USE master;")
	drop(true)
	if n := node(users, name); n != nil {
		t.Errorf("the user is still there: %+v", n)
	}

	// A user without a login.
	saveUser(engine.DBUser{Name: "plain'one", Schema: "s1", Roles: []string{"r1"}})
	n = node(users, "plain'one")
	if n == nil || n.Hint != "" {
		t.Fatalf("%+v", n)
	}
	p, err := srv.DropUserPlan(ctx, db, int(n.ID))
	if err == nil {
		err = srv.DropUser(ctx, db, int(n.ID), p.Script)
	}
	if err != nil || node(users, "plain'one") != nil {
		t.Error("not deleted", err)
	}

	// Whoever is connected cannot shut themselves out.
	var me, sa int
	if err := srv.meta.QueryRowContext(ctx, "SELECT SUSER_ID(), SUSER_ID(SUSER_SNAME(0x01))").Scan(&me, &sa); err != nil {
		t.Fatal(err)
	}
	if x, err := srv.Login(ctx, me); err != nil || !x.Login.Own {
		t.Errorf("own login %+v %v", x, err)
	}
	for _, id := range []int{me, sa} {
		if _, err := srv.DropLoginPlan(ctx, id, false); err == nil {
			t.Error("deletes login", id)
		}
	}
	if _, err := srv.DropUserPlan(ctx, db, 1); err == nil {
		t.Error("deletes dbo")
	}
}
