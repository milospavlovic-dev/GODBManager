package engine

import "context"

// Kinds of a Login and of a DBUser.
const (
	LoginSQL     = "sql"
	LoginWindows = "windows"
	LoginGroup   = "group" // of Windows
	LoginOther   = "other" // of a certificate and the like: only shown
)

// Login is a login of the server with what it may do.
type Login struct {
	ID        int      `json:"id"` // 0 is a new one
	Name      string   `json:"name"`
	Kind      string   `json:"kind"`
	Enabled   bool     `json:"enabled"`
	DefaultDB string   `json:"defaultDb"`
	Policy    bool     `json:"policy"`  // passwords by the rules of the computer
	Expires   bool     `json:"expires"` // the password, by the same rules
	Change    bool     `json:"change"`  // a new password must be changed at the first login
	Locked    bool     `json:"locked"`  // after wrong passwords; false unlocks
	Roles     []string `json:"roles"`   // of the server, without public
	Maps      []UserIn `json:"maps"`    // its users in databases
	Own       bool     `json:"own"`     // who is connected now
	Fixed     bool     `json:"fixed"`   // sa: its roles cannot be changed
}

// UserIn is the user of a login in a database.
type UserIn struct {
	DB    string   `json:"db"`
	User  string   `json:"user"`
	Roles []string `json:"roles"` // without public
	Owner bool     `json:"owner"` // it is dbo, and stays so
}

// DBRoles are the roles a database has.
type DBRoles struct {
	DB    string   `json:"db"`
	Roles []string `json:"roles"`
}

// LoginState is a login, or a new one, and what it can be given.
type LoginState struct {
	Login     Login     `json:"login"`
	Roles     []string  `json:"roles"`
	Databases []DBRoles `json:"databases"`
	Windows   bool      `json:"windows"` // the server knows Windows logins
}

// DBUser is a user of a database.
type DBUser struct {
	ID     int      `json:"id"` // 0 is a new one
	Name   string   `json:"name"`
	Kind   string   `json:"kind"`
	Login  string   `json:"login"`  // "" is a user without one
	Orphan bool     `json:"orphan"` // its login is not on this server
	Schema string   `json:"schema"` // the default one
	Roles  []string `json:"roles"`
}

// UserState is a user, or a new one, and what it can be given.
type UserState struct {
	User    DBUser   `json:"user"`
	Roles   []string `json:"roles"`
	Schemas []string `json:"schemas"`
	Logins  []string `json:"logins"` // that have no user in this database
}

// DropPlan is how a login or a user is deleted.
type DropPlan struct {
	Script string   `json:"script"`
	Notes  []string `json:"notes"`
}

// SecurityKeeper changes logins and users. A script never has the password
// in it; Save puts it in. Save and Drop refuse a script other than the one
// that was shown.
type SecurityKeeper interface {
	Login(ctx context.Context, id int) (*LoginState, error)
	LoginScript(ctx context.Context, l Login, password string) (string, error)
	SaveLogin(ctx context.Context, l Login, password, script string) error
	DropLoginPlan(ctx context.Context, id int, users bool) (*DropPlan, error)
	DropLogin(ctx context.Context, id int, users bool, script string) error

	User(ctx context.Context, db string, id int) (*UserState, error)
	UserScript(ctx context.Context, db string, u DBUser) (string, error)
	SaveUser(ctx context.Context, db string, u DBUser, script string) error
	DropUserPlan(ctx context.Context, db string, id int) (*DropPlan, error)
	DropUser(ctx context.Context, db string, id int, script string) error
}
