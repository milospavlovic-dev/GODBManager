package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestLoginScript(t *testing.T) {
	db := func(users ...dbUser) []*dbSecurity {
		return []*dbSecurity{{name: "A]b", roles: []string{"db_owner", "db_datareader"}, schemas: []string{"dbo"}, users: users}, {name: "master"}}
	}
	state := func(l engine.Login, d []*dbSecurity) *securityState {
		return &securityState{LoginState: engine.LoginState{Login: l, Roles: []string{"sysadmin", "dbcreator"}}, names: []string{"sa", "Taken", l.Name}, dbs: d}
	}
	fresh := engine.Login{Name: "x'y", Kind: "sql", Enabled: true, DefaultDB: "master", Policy: true}
	old := engine.Login{ID: 7, Name: "bob", Kind: "sql", Enabled: true, DefaultDB: "master", Policy: true, Roles: []string{"sysadmin"}, Maps: []engine.UserIn{{DB: "A]b", User: "bobby", Roles: []string{"db_owner"}}}}
	own := old
	own.Own = true
	locked := old
	locked.Locked = true
	reader := []engine.UserIn{{DB: "A]b", Roles: []string{"db_datareader"}}}
	bobby := dbUser{id: 5, name: "bobby", kind: "sql", login: "bob", roles: []string{"db_owner"}, schemas: []string{"s"}, owns: []string{"r"}}
	for name, c := range map[string]struct {
		from      engine.Login
		change    func(*engine.Login)
		secret    string
		dbs       []*dbSecurity
		want, not string // want "" is refused
	}{
		"new":                {from: fresh, secret: shownPassword, want: "CREATE LOGIN [x'y] WITH PASSWORD = N'<password>', DEFAULT_DATABASE = [master], CHECK_POLICY = ON, CHECK_EXPIRATION = OFF;"},
		"no password":        {from: fresh},
		"name taken":         {from: fresh, secret: "x", change: func(l *engine.Login) { l.Name = "TAKEN" }},
		"no such role":       {from: fresh, secret: "x", change: func(l *engine.Login) { l.Roles = []string{"god"} }},
		"windows":            {from: fresh, change: func(l *engine.Login) { l.Kind, l.Name = "windows", `D\x` }, want: `CREATE LOGIN [D\x] FROM WINDOWS`},
		"windows, no domain": {from: fresh, change: func(l *engine.Login) { l.Kind = "windows" }},
		"with a user":        {from: fresh, secret: "x", change: func(l *engine.Login) { l.Maps = reader }, want: "USE [A]]b];\nCREATE USER [x'y] FOR LOGIN [x'y];\nALTER ROLE [db_datareader] ADD MEMBER [x'y];"},
		"finds its orphan":   {from: fresh, secret: "x", dbs: db(dbUser{id: 5, name: "X'Y", kind: "sql", orphan: true, roles: []string{"db_owner"}}), change: func(l *engine.Login) { l.Maps = reader }, want: "ALTER USER [X'Y] WITH LOGIN = [x'y];\nALTER ROLE [db_datareader] ADD MEMBER [X'Y];", not: "DROP MEMBER"},
		"name is another's":  {from: fresh, secret: "x", dbs: db(dbUser{id: 5, name: "x'y", kind: "sql", login: "z"}), change: func(l *engine.Login) { l.Maps = reader }},
		"must change":        {from: fresh, secret: "x", change: func(l *engine.Login) { l.Expires, l.Change = true, true }, want: "= x MUST_CHANGE, DEFAULT"},
		"nothing":            {from: old},
		"disabled":           {from: old, change: func(l *engine.Login) { l.Enabled = false }, want: "ALTER LOGIN [bob] DISABLE;", not: "PASSWORD"},
		"own, disabled":      {from: own, change: func(l *engine.Login) { l.Enabled = false }},
		"own, no sysadmin":   {from: own, change: func(l *engine.Login) { l.Roles = nil }},
		"own, password":      {from: own, secret: "x", want: "ALTER LOGIN [bob] WITH PASSWORD = x;"},
		"not sysadmin":       {from: old, change: func(l *engine.Login) { l.Roles = []string{"dbcreator"} }, want: "ADD MEMBER [bob];\nALTER SERVER ROLE [sysadmin] DROP MEMBER [bob];"},
		"unlocked":           {from: locked, change: func(l *engine.Login) { l.Locked = false }, want: "CHECK_POLICY = OFF, CHECK_EXPIRATION = OFF;\nALTER LOGIN [bob] WITH CHECK_POLICY = ON"},
		"unlocked, new":      {from: locked, secret: "x", change: func(l *engine.Login) { l.Locked = false }, want: "PASSWORD = x UNLOCK;"},
		"renamed":            {from: old, change: func(l *engine.Login) { l.Name = "rob" }, want: "ALTER LOGIN [bob] WITH NAME = [rob];", not: "USER"},
		"user role":          {from: old, change: func(l *engine.Login) { l.Maps = []engine.UserIn{{DB: "A]b", User: "bobby"}} }, want: "ALTER ROLE [db_owner] DROP MEMBER [bobby];"},
		"user out":           {from: old, change: func(l *engine.Login) { l.Maps = nil }, want: "SCHEMA::[s] TO [dbo];\nALTER AUTHORIZATION ON ROLE::[r] TO [dbo];\nDROP USER [bobby];"},
	} {
		dbs := c.dbs
		if dbs == nil {
			dbs = db(bobby)
		}
		l := c.from
		if c.change != nil {
			c.change(&l)
		}
		was := c.from
		if was.ID == 0 {
			was = engine.Login{DefaultDB: "master"}
		}
		got, err := loginScript(l, c.secret, state(was, dbs))
		if (err != nil) != (c.want == "") || !strings.Contains(got, c.want) || c.not != "" && strings.Contains(got, c.not) {
			t.Errorf("%s: %v\n%s", name, err, got)
		}
	}

	x := state(old, db(bobby))
	p, err := dropLoginPlan(x, map[string][]string{}, false)
	if err != nil || strings.Contains(p.Script, "DROP USER") || len(p.Notes) != 1 {
		t.Errorf("drop: %+v %v", p, err)
	}
	if p, err = dropLoginPlan(x, nil, true); err != nil || !strings.Contains(p.Script, "DROP USER [bobby];\n\nUSE [master];\nDROP LOGIN [bob];") {
		t.Errorf("drop with users: %+v %v", p, err)
	}
	if _, err = dropLoginPlan(x, map[string][]string{"database": {"D"}, "session": {"55"}}, true); err == nil || !strings.Contains(err.Error(), "DATABASE::[D] TO [sa]") || !strings.Contains(err.Error(), "55") {
		t.Errorf("drop of an owner: %v", err)
	}
	if _, err = dropLoginPlan(state(own, db(bobby)), nil, true); err == nil {
		t.Error("deletes who is connected")
	}
}

func TestUserScript(t *testing.T) {
	d := &dbSecurity{name: "D", roles: []string{"db_owner", "app"}, schemas: []string{"dbo", "s"}, users: []dbUser{
		{id: 5, name: "lost", kind: "sql", orphan: true, schema: "dbo", roles: []string{"app"}}, {id: 6, name: "none", kind: "sql", schema: "dbo"}, {id: 7, name: "ok", kind: "sql", login: "ok", schema: "dbo"}}}
	for name, c := range map[string]struct {
		u    engine.DBUser
		want string
	}{
		"new":            {engine.DBUser{Name: "n", Login: "free", Schema: "s", Roles: []string{"app"}}, "CREATE USER [n] FOR LOGIN [free] WITH DEFAULT_SCHEMA = [s];\nALTER ROLE [app] ADD MEMBER [n];"},
		"without login":  {engine.DBUser{Name: "n"}, "CREATE USER [n] WITHOUT LOGIN;"},
		"login in use":   {engine.DBUser{Name: "n", Login: "ok"}, ""},
		"name in use":    {engine.DBUser{Name: "OK", Login: "free"}, ""},
		"name of a role": {engine.DBUser{Name: "APP", Login: "free"}, ""},
		"orphan":         {engine.DBUser{ID: 5, Name: "lost", Login: "free", Schema: "dbo", Roles: []string{"app"}}, "ALTER USER [lost] WITH LOGIN = [free];\n\nCOMMIT"},
		"made without":   {engine.DBUser{ID: 6, Name: "none", Login: "free", Schema: "dbo"}, ""},
		"login away":     {engine.DBUser{ID: 7, Name: "ok", Schema: "dbo"}, ""},
		"nothing":        {engine.DBUser{ID: 7, Name: "ok", Login: "ok", Schema: "dbo"}, ""},
		"renamed":        {engine.DBUser{ID: 7, Name: "new", Login: "ok", Schema: "s", Roles: []string{"app"}}, "ALTER USER [ok] WITH NAME = [new], DEFAULT_SCHEMA = [s];\nALTER ROLE [app] ADD MEMBER [new];"},
	} {
		got, err := userScript(c.u, d, d.user(func(u *dbUser) bool { return u.id == c.u.ID }), []string{"free"})
		if (err != nil) != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%s: %v\n%s", name, err, got)
		}
	}
}
