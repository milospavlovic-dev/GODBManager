package server

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"godbmanager/internal/engine"
)

// securityCall reads and changes logins and users (ADR-0022). A password
// goes to the server and nowhere else: not to the script that is shown, the
// audit log or an answer.
func (q *querySocket) securityCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	k, ok := c.pool.srv.(engine.SecurityKeeper)
	if !ok || !c.pool.caps.Features.Maintenance {
		return nil, errors.New("Logins and users need a login with the sysadmin role.")
	}
	var args struct {
		DB       string        `json:"db"`
		ID       int           `json:"id"`
		Title    string        `json:"title"`
		Login    engine.Login  `json:"login"`
		User     engine.DBUser `json:"user"`
		Users    bool          `json:"users"` // delete the users of the login too
		Password string        `json:"password"`
		Script   string        `json:"script"` // what the user saw
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	script := func(s string, err error) (any, error) { return map[string]string{"script": s}, err }
	target := args.Title + " " + strconv.Itoa(args.ID)
	switch m.Call {
	case "login.get":
		return k.Login(ctx, args.ID)
	case "login.script":
		return script(k.LoginScript(ctx, args.Login, args.Password))
	case "login.save":
		return nil, q.audited(c, "", m.Call, args.Login.Name, args.Script, func() error { return k.SaveLogin(ctx, args.Login, args.Password, args.Script) })
	case "login.drop-plan":
		return k.DropLoginPlan(ctx, args.ID, args.Users)
	case "login.drop":
		return nil, q.audited(c, "", m.Call, target, args.Script, func() error { return k.DropLogin(ctx, args.ID, args.Users, args.Script) })
	case "user.get":
		return k.User(ctx, args.DB, args.ID)
	case "user.script":
		return script(k.UserScript(ctx, args.DB, args.User))
	case "user.save":
		return nil, q.audited(c, args.DB, m.Call, args.User.Name, args.Script, func() error { return k.SaveUser(ctx, args.DB, args.User, args.Script) })
	case "user.drop-plan":
		return k.DropUserPlan(ctx, args.DB, args.ID)
	case "user.drop":
		return nil, q.audited(c, args.DB, m.Call, target, args.Script, func() error { return k.DropUser(ctx, args.DB, args.ID, args.Script) })
	}
	return nil, errors.New("unknown call")
}
