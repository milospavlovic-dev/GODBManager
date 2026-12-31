package mssql

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"godbmanager/internal/engine"
)

// Logins and users (ADR-0022).

var _ engine.SecurityKeeper = (*server)(nil)

var (
	errNoLogin   = errors.New("This login is no longer on the server.")
	errNoUser    = errors.New("This user is no longer in the database.")
	errNotShown  = errors.New("The script is not the one that was shown. Look at it again.")
	errNoChanges = errors.New("Nothing was changed.")
)

// shownPassword stands in a shown script for the password.
const shownPassword = "N'<password>'"

// dbUser is a user as the scripts need it.
type dbUser struct {
	id      int
	name    string
	kind    string
	login   string // of the same SID
	orphan  bool
	schema  string // the default one
	roles   []string
	schemas []string // it owns
	owns    []string // roles it owns
}

// dbSecurity is what is read of a database.
type dbSecurity struct {
	name    string
	roles   []string
	schemas []string
	users   []dbUser
}

func (d *dbSecurity) user(match func(*dbUser) bool) *dbUser {
	for i := range d.users {
		if match(&d.users[i]) {
			return &d.users[i]
		}
	}
	return nil
}

const kindOfPrincipal = "CASE %s.type WHEN 'S' THEN 'sql' WHEN 'U' THEN 'windows' WHEN 'G' THEN 'group' ELSE 'other' END"

func (s *server) dbSecurity(ctx context.Context, db string) (*dbSecurity, error) {
	d := &dbSecurity{name: db}
	at := map[int]int{}
	err := s.each(ctx, db, `SELECT u.principal_id, u.name, `+fmt.Sprintf(kindOfPrincipal, "u")+`, COALESCE(l.name, N''),
       CAST(CASE WHEN u.type = 'S' AND u.authentication_type = 1 AND u.principal_id > 4 AND l.sid IS NULL THEN 1 ELSE 0 END AS bit), COALESCE(u.default_schema_name, N'')
  FROM {db}.sys.database_principals AS u
  LEFT JOIN sys.server_principals AS l ON l.sid = u.sid AND l.type <> 'R'
 WHERE u.type IN ('S','U','G','E','X','C','K') ORDER BY u.name`, nil, func(scan func(...any) error) error {
		var u dbUser
		err := scan(&u.id, &u.name, &u.kind, &u.login, &u.orphan, &u.schema)
		at[u.id] = len(d.users)
		d.users = append(d.users, u)
		return err
	})
	if err != nil {
		return nil, err
	}
	// What belongs to whom, and what there is.
	return d, s.each(ctx, db, `SELECT 'role', 0, name FROM {db}.sys.database_principals WHERE type = 'R' AND principal_id <> 0
UNION ALL SELECT 'schema', 0, name FROM {db}.sys.schemas WHERE schema_id < 16384 AND name NOT IN (N'sys', N'INFORMATION_SCHEMA', N'guest')
UNION ALL SELECT 'member', m.member_principal_id, r.name FROM {db}.sys.database_role_members AS m JOIN {db}.sys.database_principals AS r ON r.principal_id = m.role_principal_id
UNION ALL SELECT 'owns schema', principal_id, name FROM {db}.sys.schemas
UNION ALL SELECT 'owns role', owning_principal_id, name FROM {db}.sys.database_principals WHERE type = 'R'
ORDER BY 1, 3`, nil, func(scan func(...any) error) error {
		var what, name string
		var id int
		if err := scan(&what, &id, &name); err != nil {
			return err
		}
		i, known := at[id]
		switch {
		case what == "role":
			d.roles = append(d.roles, name)
		case what == "schema":
			d.schemas = append(d.schemas, name)
		case !known:
		case what == "member":
			d.users[i].roles = append(d.users[i].roles, name)
		case what == "owns schema":
			d.users[i].schemas = append(d.users[i].schemas, name)
		case what == "owns role":
			d.users[i].owns = append(d.users[i].owns, name)
		}
		return nil
	})
}

// securityState is everything a login script depends on.
type securityState struct {
	engine.LoginState
	names []string // of all logins
	dbs   []*dbSecurity
	// copies are the databases that are secondaries here, so their users
	// cannot be changed on this server.
	copies []string
}

func (x *securityState) db(name string) *dbSecurity {
	for _, d := range x.dbs {
		if d.name == name {
			return d
		}
	}
	return nil
}

func (s *server) securityState(ctx context.Context, id int) (*securityState, error) {
	x := &securityState{LoginState: engine.LoginState{Login: engine.Login{Kind: engine.LoginSQL, Enabled: true, Policy: true, DefaultDB: "master", Roles: []string{}, Maps: []engine.UserIn{}}, Roles: []string{}, Databases: []engine.DBRoles{}}}
	found := id == 0
	err := s.each(ctx, "", `SELECT p.principal_id, p.name, `+fmt.Sprintf(kindOfPrincipal, "p")+`, CAST(1 - p.is_disabled AS bit), COALESCE(p.default_database_name, N''),
       COALESCE(q.is_policy_checked, 0), COALESCE(q.is_expiration_checked, 0), CAST(COALESCE(LOGINPROPERTY(p.name, 'IsLocked'), 0) AS bit),
       CAST(CASE WHEN EXISTS (SELECT 1 FROM sys.login_token AS k WHERE k.principal_id = p.principal_id) THEN 1 ELSE 0 END AS bit),
       CAST(CASE WHEN p.sid = 0x01 THEN 1 ELSE 0 END AS bit), CAST(CASE WHEN CHARINDEX(N'Linux', @@VERSION) = 0 THEN 1 ELSE 0 END AS bit)
  FROM sys.server_principals AS p LEFT JOIN sys.sql_logins AS q ON q.principal_id = p.principal_id
 WHERE p.type <> 'R'`, nil, func(scan func(...any) error) error {
		l := engine.Login{Roles: []string{}, Maps: []engine.UserIn{}}
		err := scan(&l.ID, &l.Name, &l.Kind, &l.Enabled, &l.DefaultDB, &l.Policy, &l.Expires, &l.Locked, &l.Own, &l.Fixed, &x.Windows)
		if strings.HasPrefix(l.Name, "##") {
			l.Kind = engine.LoginOther // SQL Server's own
		}
		x.Windows = x.Windows || l.Kind == engine.LoginWindows && strings.Contains(l.Name, `\`) && !strings.HasPrefix(l.Name, `NT `) && !strings.HasPrefix(l.Name, `BUILTIN\`)
		x.names = append(x.names, l.Name)
		if l.ID == id {
			x.Login, found = l, true
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errNoLogin
	}
	err = s.each(ctx, "", `SELECT r.name, CAST(CASE WHEN m.member_principal_id IS NULL THEN 0 ELSE 1 END AS bit) FROM sys.server_principals AS r
  LEFT JOIN sys.server_role_members AS m ON m.role_principal_id = r.principal_id AND m.member_principal_id = @p1
 WHERE r.type = 'R' AND r.principal_id <> 2 ORDER BY r.principal_id`, []any{id}, func(scan func(...any) error) error {
		var name string
		var in bool
		err := scan(&name, &in)
		x.Roles = append(x.Roles, name)
		if in {
			x.Login.Roles = append(x.Login.Roles, name)
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	var dbs []string
	err = s.each(ctx, "", `SELECT name FROM sys.databases WHERE state = 0 AND is_read_only = 0 AND user_access = 0 AND source_database_id IS NULL AND name <> N'tempdb' AND HAS_DBACCESS(name) = 1
   AND COALESCE(sys.fn_hadr_is_primary_replica(name), 1) = 1 -- users are changed on the primary
 ORDER BY CASE WHEN database_id <= 4 THEN 1 ELSE 0 END, name`, nil, func(scan func(...any) error) error {
		var name string
		err := scan(&name)
		dbs = append(dbs, name)
		return err
	})
	if err != nil {
		return nil, err
	}
	if err := s.each(ctx, "", `SELECT name FROM sys.databases WHERE sys.fn_hadr_is_primary_replica(name) = 0 ORDER BY name`, nil, func(scan func(...any) error) error {
		var name string
		err := scan(&name)
		x.copies = append(x.copies, name)
		return err
	}); err != nil {
		return nil, err
	}
	for _, name := range dbs {
		d, err := s.dbSecurity(ctx, name)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		x.dbs = append(x.dbs, d)
		x.Databases = append(x.Databases, engine.DBRoles{DB: name, Roles: d.roles})
		if id == 0 {
			continue
		}
		if u := d.user(func(u *dbUser) bool { return u.login == x.Login.Name }); u != nil {
			x.Login.Maps = append(x.Login.Maps, engine.UserIn{DB: name, User: u.name, Roles: append([]string{}, u.roles...), Owner: u.id == 1})
		}
	}
	return x, nil
}

// Login implements engine.SecurityKeeper.
func (s *server) Login(ctx context.Context, id int) (*engine.LoginState, error) {
	x, err := s.securityState(ctx, id)
	if err != nil {
		return nil, err
	}
	return &x.LoginState, nil
}

// secScript collects statements for the server and for databases.
type secScript struct{ strings.Builder }

func (w *secScript) add(format string, a ...any) { fmt.Fprintf(w, format+";\n", a...) }

func (w *secScript) use(db string) { fmt.Fprintf(w, "\nUSE %s;\n", quoteName(db)) }

// whole makes all of it happen or nothing.
func (w *secScript) whole() (string, error) {
	if w.Len() == 0 {
		return "", errNoChanges
	}
	return "SET NOCOUNT ON;\nSET XACT_ABORT ON;\nUSE master;\nBEGIN TRANSACTION;\n\n" + strings.TrimLeft(w.String(), "\n") + "\nCOMMIT;\n", nil
}

// roles writes the changes of a user's or a login's roles.
func (w *secScript) roles(kind, member string, old, now []string) {
	for _, r := range now {
		if !slices.Contains(old, r) {
			w.add("ALTER %s %s ADD MEMBER %s", kind, quoteName(r), quoteName(member))
		}
	}
	for _, r := range old {
		if !slices.Contains(now, r) {
			w.add("ALTER %s %s DROP MEMBER %s", kind, quoteName(r), quoteName(member))
		}
	}
}

// dropUser gives what the user owns to dbo first: a user that owns a schema
// or a role cannot be deleted.
func (w *secScript) dropUser(u *dbUser) {
	for _, n := range u.schemas {
		w.add("ALTER AUTHORIZATION ON SCHEMA::%s TO [dbo]", quoteName(n))
	}
	for _, n := range u.owns {
		w.add("ALTER AUTHORIZATION ON ROLE::%s TO [dbo]", quoteName(n))
	}
	w.add("DROP USER %s", quoteName(u.name))
}

func goodName(s string) bool {
	return s != "" && s == oneLine(strings.TrimSpace(s)) && len([]rune(s)) <= 128
}

func known(what string, list, all []string) error {
	for _, r := range list {
		if !slices.Contains(all, r) {
			return fmt.Errorf("There is no %s %s.", what, r)
		}
	}
	return nil
}

// loginScript is what turns the login as it is, x.Login, into l. secret
// stands for the password; it is "" when none was typed.
func loginScript(l engine.Login, secret string, x *securityState) (string, error) {
	old := x.Login
	isNew := l.ID == 0
	name := quoteName(l.Name)
	if !isNew {
		l.Kind = old.Kind
	}
	sql := l.Kind == engine.LoginSQL
	switch {
	case l.Kind == engine.LoginOther:
		return "", errors.New("This login belongs to SQL Server and is not changed here.")
	case !goodName(l.Name) || strings.HasPrefix(l.Name, "##"):
		return "", errors.New("Enter a name for the login.")
	case sql && strings.Contains(l.Name, `\`):
		return "", errors.New(`The name of a SQL Server login cannot have \ in it.`)
	case !sql && isNew && strings.Count(l.Name, `\`) != 1:
		return "", errors.New(`Enter the Windows user or group as DOMAIN\name.`)
	case !sql && !isNew && l.Name != old.Name:
		return "", errors.New("A Windows login gets its name from Windows.")
	case l.Expires && !l.Policy:
		return "", errors.New("A password can expire only when the password rules are on.")
	case l.Change && (!l.Expires || !l.Policy):
		return "", errors.New("Changing the password at the first login needs the password rules and expiration.")
	case isNew && sql && secret == "":
		return "", errors.New("Enter the password.")
	case !sql && secret != "":
		return "", errors.New("A Windows login has no password here.")
	}
	for _, n := range x.names {
		if strings.EqualFold(n, l.Name) && (isNew || n != old.Name) {
			return "", fmt.Errorf("There is a login with the name %s.", n)
		}
	}
	if err := known("server role", l.Roles, x.LoginState.Roles); err != nil {
		return "", err
	}
	if l.DefaultDB != old.DefaultDB && x.db(l.DefaultDB) == nil && l.DefaultDB != "tempdb" {
		return "", fmt.Errorf("There is no database %s.", l.DefaultDB)
	}
	if old.Own && !isNew {
		// Whoever is connected must be able to connect again.
		switch {
		case !l.Enabled:
			return "", errors.New("You are connected with this login. It cannot be disabled from here.")
		case l.Name != old.Name:
			return "", errors.New("You are connected with this login. It cannot be renamed from here.")
		case slices.Contains(old.Roles, "sysadmin") && !slices.Contains(l.Roles, "sysadmin"):
			return "", errors.New("You are connected with this login. It cannot be taken out of sysadmin from here.")
		}
	}

	var w secScript
	if isNew {
		if sql {
			change := ""
			if l.Change {
				change = " MUST_CHANGE"
			}
			w.add("CREATE LOGIN %s WITH PASSWORD = %s%s, DEFAULT_DATABASE = %s, CHECK_POLICY = %s, CHECK_EXPIRATION = %s", name, secret, change, quoteName(l.DefaultDB), onOff(l.Policy), onOff(l.Expires))
		} else {
			w.add("CREATE LOGIN %s FROM WINDOWS WITH DEFAULT_DATABASE = %s", name, quoteName(l.DefaultDB))
		}
		if !l.Enabled {
			w.add("ALTER LOGIN %s DISABLE", name)
		}
		old = engine.Login{}
	} else {
		if l.Name != old.Name {
			w.add("ALTER LOGIN %s WITH NAME = %s", quoteName(old.Name), name)
		}
		unlock := sql && old.Locked && !l.Locked
		var with []string
		if l.DefaultDB != old.DefaultDB {
			with = append(with, "DEFAULT_DATABASE = "+quoteName(l.DefaultDB))
		}
		if sql && (l.Policy != old.Policy || l.Expires != old.Expires) {
			if !l.Policy {
				with = append(with, "CHECK_EXPIRATION = OFF", "CHECK_POLICY = OFF")
			} else {
				with = append(with, "CHECK_POLICY = ON", "CHECK_EXPIRATION = "+onOff(l.Expires))
			}
		}
		if with != nil {
			w.add("ALTER LOGIN %s WITH %s", name, strings.Join(with, ", "))
		}
		if secret != "" {
			more := ""
			if l.Change {
				more += " MUST_CHANGE"
			}
			if unlock {
				more += " UNLOCK"
			}
			w.add("ALTER LOGIN %s WITH PASSWORD = %s%s", name, secret, more)
		} else if unlock {
			if !old.Policy || !l.Policy {
				return "", errors.New("To unlock this login, enter a new password for it.")
			}
			// Unlocks and keeps the password.
			w.add("ALTER LOGIN %s WITH CHECK_POLICY = OFF, CHECK_EXPIRATION = OFF", name)
			w.add("ALTER LOGIN %s WITH CHECK_POLICY = ON, CHECK_EXPIRATION = %s", name, onOff(l.Expires))
		}
		if l.Enabled != old.Enabled {
			w.add("ALTER LOGIN %s %s", name, map[bool]string{true: "ENABLE", false: "DISABLE"}[l.Enabled])
		}
	}
	if old.Fixed {
		l.Roles = old.Roles
	}
	w.roles("SERVER ROLE", l.Name, old.Roles, l.Roles)

	for _, d := range x.dbs {
		find := func(list []engine.UserIn) *engine.UserIn {
			for i := range list {
				if list[i].DB == d.name {
					return &list[i]
				}
			}
			return nil
		}
		was, now := find(old.Maps), find(l.Maps)
		if was != nil && was.Owner || was == nil && now == nil {
			continue // dbo comes from owning the database
		}
		var part secScript
		if now == nil {
			part.dropUser(d.user(func(u *dbUser) bool { return u.name == was.User }))
		} else {
			if err := known("role in "+d.name+":", now.Roles, d.roles); err != nil {
				return "", err
			}
			var had []string
			user := l.Name
			if was != nil {
				user, had = was.User, was.Roles
			} else if u := d.user(func(u *dbUser) bool { return strings.EqualFold(u.name, l.Name) }); u != nil {
				// The user is there already, as after a restore from another server.
				if !u.orphan || !sql {
					return "", fmt.Errorf("The database %s already has a user %s, for another login.", d.name, u.name)
				}
				user = u.name
				part.add("ALTER USER %s WITH LOGIN = %s", quoteName(u.name), name)
				// It keeps its roles; those chosen are added.
				now = &engine.UserIn{Roles: append(slices.Clone(u.roles), now.Roles...)}
				had = u.roles
			} else {
				part.add("CREATE USER %s FOR LOGIN %s", quoteName(user), name)
			}
			part.roles("ROLE", user, had, now.Roles)
		}
		if part.Len() > 0 {
			w.use(d.name)
			w.WriteString(part.String())
		}
	}
	return w.whole()
}

// LoginScript implements engine.SecurityKeeper.
func (s *server) LoginScript(ctx context.Context, l engine.Login, password string) (string, error) {
	x, err := s.securityState(ctx, l.ID)
	if err != nil {
		return "", err
	}
	return loginScript(l, masked(password), x)
}

func masked(password string) string {
	if password == "" {
		return ""
	}
	return shownPassword
}

// SaveLogin implements engine.SecurityKeeper.
func (s *server) SaveLogin(ctx context.Context, l engine.Login, password, script string) error {
	x, err := s.securityState(ctx, l.ID)
	if err != nil {
		return err
	}
	now, err := loginScript(l, masked(password), x)
	if err != nil {
		return err
	}
	if now != script {
		return errNotShown
	}
	if password != "" {
		if len([]rune(password)) > 128 || strings.ContainsRune(password, 0) {
			return errors.New("The password can have up to 128 characters.")
		}
		// In the text, not as a parameter: SQL Server hides the text of
		// statements with a password from traces.
		if now, err = loginScript(l, nstr(password), x); err != nil {
			return err
		}
	}
	return s.runSecurity(ctx, now)
}

func (s *server) runSecurity(ctx context.Context, script string) error {
	c, err := s.meta.Conn(ctx)
	if err != nil {
		return serverError(err)
	}
	defer c.Close()
	if _, err = c.ExecContext(ctx, script); err != nil {
		err = serverError(firstError(err))
	}
	c.ExecContext(context.WithoutCancel(ctx), "IF @@TRANCOUNT > 0 ROLLBACK; USE master;")
	return err
}

// DropLoginPlan implements engine.SecurityKeeper. A login that owns
// databases or jobs is refused: they would stay without an owner.
func (s *server) DropLoginPlan(ctx context.Context, id int, users bool) (*engine.DropPlan, error) {
	if id == 0 {
		return nil, errNoLogin
	}
	x, err := s.securityState(ctx, id)
	if err != nil {
		return nil, err
	}
	owns := map[string][]string{}
	err = s.each(ctx, "", `SELECT 'database', d.name FROM sys.databases AS d JOIN sys.server_principals AS p ON p.sid = d.owner_sid WHERE p.principal_id = @p1
UNION ALL SELECT 'job', j.name FROM msdb.dbo.sysjobs AS j JOIN sys.server_principals AS p ON p.sid = j.owner_sid WHERE p.principal_id = @p1
UNION ALL SELECT 'server role', name FROM sys.server_principals WHERE type = 'R' AND owning_principal_id = @p1
UNION ALL SELECT 'endpoint', name FROM sys.endpoints WHERE principal_id = @p1
UNION ALL SELECT 'session', CAST(session_id AS nvarchar(10)) FROM sys.dm_exec_sessions AS e JOIN sys.server_principals AS p ON p.sid = e.security_id WHERE p.principal_id = @p1
ORDER BY 1, 2`, []any{id}, func(scan func(...any) error) error {
		var what, name string
		err := scan(&what, &name)
		owns[what] = append(owns[what], name)
		return err
	})
	if err != nil {
		return nil, err
	}
	return dropLoginPlan(x, owns, users)
}

func dropLoginPlan(x *securityState, owns map[string][]string, users bool) (*engine.DropPlan, error) {
	l := x.Login
	switch {
	case l.Kind == engine.LoginOther || l.Fixed:
		return nil, errors.New("This login belongs to SQL Server and cannot be deleted.")
	case l.Own:
		return nil, errors.New("You are connected with this login. It cannot be deleted from here.")
	}
	var stop []string
	for _, k := range []struct{ what, text, fix string }{
		{"database", "databases", "ALTER AUTHORIZATION ON DATABASE::%s TO [sa];"},
		{"job", "jobs of SQL Server Agent", "EXEC msdb.dbo.sp_update_job @job_name = %s, @owner_login_name = N'sa';"},
		{"server role", "server roles", "ALTER AUTHORIZATION ON SERVER ROLE::%s TO [sa];"},
		{"endpoint", "endpoints", "ALTER AUTHORIZATION ON ENDPOINT::%s TO [sa];"},
	} {
		if list := owns[k.what]; len(list) > 0 {
			text := "It owns " + k.text + ". Give them to another login first:"
			for _, n := range list {
				q := quoteName(n)
				if k.what == "job" {
					q = nstr(n)
				}
				text += "\n" + fmt.Sprintf(k.fix, q)
			}
			stop = append(stop, text)
		}
	}
	if n := owns["session"]; len(n) > 0 {
		stop = append(stop, "It is connected now, in session "+strings.Join(n, ", ")+".")
	}
	if stop != nil {
		return nil, fmt.Errorf("The login %s cannot be deleted.\n%s", l.Name, strings.Join(stop, "\n"))
	}
	p := &engine.DropPlan{Notes: []string{}}
	var w secScript
	var left []string
	for _, m := range l.Maps {
		if m.Owner {
			continue
		}
		if !users {
			left = append(left, m.DB)
			continue
		}
		d := x.db(m.DB)
		w.use(d.name)
		w.dropUser(d.user(func(u *dbUser) bool { return u.name == m.User }))
	}
	if w.Len() > 0 {
		w.use("master")
	}
	w.add("DROP LOGIN %s", quoteName(l.Name))
	if left != nil {
		p.Notes = append(p.Notes, "Its users stay, without a login, in: "+strings.Join(left, ", "))
	}
	if x.copies != nil {
		p.Notes = append(p.Notes, "These databases are secondary copies here. Its users in them, if any, are deleted on the primary: "+strings.Join(x.copies, ", "))
	}
	var err error
	p.Script, err = w.whole()
	return p, err
}

// DropLogin implements engine.SecurityKeeper.
func (s *server) DropLogin(ctx context.Context, id int, users bool, script string) error {
	p, err := s.DropLoginPlan(ctx, id, users)
	if err != nil {
		return err
	}
	if p.Script != script {
		return errNotShown
	}
	return s.runSecurity(ctx, script)
}

// userIn reads a database and the user id in it; nil is a new one.
func (s *server) userIn(ctx context.Context, db string, id int) (*dbSecurity, *dbUser, error) {
	d, err := s.dbSecurity(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	u := d.user(func(u *dbUser) bool { return u.id == id })
	switch {
	case id == 0:
		return d, nil, nil
	case u == nil:
		return nil, nil, errNoUser
	case id <= 4 || u.kind == engine.LoginOther || strings.HasPrefix(u.name, "##"):
		return nil, nil, errors.New("This user belongs to SQL Server and is not changed here.")
	}
	return d, u, nil
}

// User implements engine.SecurityKeeper.
func (s *server) User(ctx context.Context, db string, id int) (*engine.UserState, error) {
	d, u, err := s.userIn(ctx, db, id)
	if err != nil {
		return nil, err
	}
	x := &engine.UserState{Roles: d.roles, Schemas: d.schemas, Logins: []string{}, User: engine.DBUser{Kind: engine.LoginSQL, Schema: "dbo", Roles: []string{}}}
	if u != nil {
		x.User = engine.DBUser{ID: u.id, Name: u.name, Kind: u.kind, Login: u.login, Orphan: u.orphan, Schema: u.schema, Roles: append([]string{}, u.roles...)}
	}
	// A user stays with its kind of login.
	want := "'S','U','G'"
	if u != nil {
		want = map[string]string{engine.LoginSQL: "'S'", engine.LoginWindows: "'U'", engine.LoginGroup: "'G'"}[u.kind]
	}
	return x, s.each(ctx, db, `SELECT l.name FROM sys.server_principals AS l WHERE l.type IN (`+want+`) AND l.name NOT LIKE N'##%' AND l.sid <> 0x01
   AND NOT EXISTS (SELECT 1 FROM {db}.sys.database_principals AS u WHERE u.sid = l.sid) ORDER BY l.name`, nil, func(scan func(...any) error) error {
		var n string
		err := scan(&n)
		x.Logins = append(x.Logins, n)
		return err
	})
}

func userScript(n engine.DBUser, d *dbSecurity, old *dbUser, logins []string) (string, error) {
	if !goodName(n.Name) || strings.HasPrefix(n.Name, "##") {
		return "", errors.New("Enter a name for the user.")
	}
	if u := d.user(func(u *dbUser) bool { return strings.EqualFold(u.name, n.Name) }); u != nil && (old == nil || u.id != old.id) {
		return "", fmt.Errorf("There is a user with the name %s.", u.name)
	}
	if slices.ContainsFunc(d.roles, func(r string) bool { return strings.EqualFold(r, n.Name) }) {
		return "", fmt.Errorf("There is a role with the name %s.", n.Name)
	}
	if err := known("role", n.Roles, d.roles); err != nil {
		return "", err
	}
	if n.Schema != "" && (old == nil || n.Schema != old.schema) && !slices.Contains(d.schemas, n.Schema) {
		return "", fmt.Errorf("There is no schema %s.", n.Schema)
	}
	if n.Login != "" && (old == nil || n.Login != old.login) && !slices.Contains(logins, n.Login) {
		return "", fmt.Errorf("The login %s is not on the server, or has a user in this database already.", n.Login)
	}
	var w secScript
	var had []string
	if old == nil {
		from := "WITHOUT LOGIN"
		if n.Login != "" {
			from = "FOR LOGIN " + quoteName(n.Login)
		} else if strings.Contains(n.Name, `\`) {
			return "", errors.New("Choose the login of a Windows user.")
		}
		schema := ""
		if n.Schema != "" {
			schema = " WITH DEFAULT_SCHEMA = " + quoteName(n.Schema)
		}
		w.add("CREATE USER %s %s%s", quoteName(n.Name), from, schema)
	} else {
		had = old.roles
		var with []string
		if n.Name != old.name {
			with = append(with, "NAME = "+quoteName(n.Name))
		}
		if n.Schema != old.schema {
			if n.Schema == "" {
				return "", errors.New("Choose the default schema.")
			}
			with = append(with, "DEFAULT_SCHEMA = "+quoteName(n.Schema))
		}
		if n.Login != old.login {
			if n.Login == "" {
				return "", errors.New("A user cannot be taken from its login. Delete the user instead.")
			}
			if old.login == "" && !old.orphan {
				return "", errors.New("SQL Server cannot give a login to a user made without one. Make a new user.")
			}
			with = append(with, "LOGIN = "+quoteName(n.Login))
		}
		if with != nil {
			w.add("ALTER USER %s WITH %s", quoteName(old.name), strings.Join(with, ", "))
		}
	}
	w.roles("ROLE", n.Name, had, n.Roles)
	if w.Len() == 0 {
		return "", errNoChanges
	}
	var all secScript
	all.use(d.name)
	all.WriteString(w.String())
	return all.whole()
}

// UserScript implements engine.SecurityKeeper.
func (s *server) UserScript(ctx context.Context, db string, u engine.DBUser) (string, error) {
	d, old, err := s.userIn(ctx, db, u.ID)
	if err != nil {
		return "", err
	}
	x, err := s.User(ctx, db, u.ID)
	if err != nil {
		return "", err
	}
	return userScript(u, d, old, x.Logins)
}

// SaveUser implements engine.SecurityKeeper.
func (s *server) SaveUser(ctx context.Context, db string, u engine.DBUser, script string) error {
	now, err := s.UserScript(ctx, db, u)
	if err != nil {
		return err
	}
	if now != script {
		return errNotShown
	}
	return s.runSecurity(ctx, script)
}

// DropUserPlan implements engine.SecurityKeeper.
func (s *server) DropUserPlan(ctx context.Context, db string, id int) (*engine.DropPlan, error) {
	d, u, err := s.userIn(ctx, db, id)
	if err != nil || u == nil {
		return nil, cmpErr(err, errNoUser)
	}
	p := &engine.DropPlan{Notes: []string{}}
	if u.login != "" {
		p.Notes = append(p.Notes, "The login "+u.login+" stays on the server.")
	}
	if len(u.schemas) > 0 {
		p.Notes = append(p.Notes, "Schemas it owns go to dbo: "+strings.Join(u.schemas, ", "))
	}
	if len(u.owns) > 0 {
		p.Notes = append(p.Notes, "Roles it owns go to dbo: "+strings.Join(u.owns, ", "))
	}
	var w secScript
	w.use(d.name)
	w.dropUser(u)
	p.Script, err = w.whole()
	return p, err
}

// DropUser implements engine.SecurityKeeper.
func (s *server) DropUser(ctx context.Context, db string, id int, script string) error {
	p, err := s.DropUserPlan(ctx, db, id)
	if err != nil {
		return err
	}
	if p.Script != script {
		return errNotShown
	}
	return s.runSecurity(ctx, script)
}
