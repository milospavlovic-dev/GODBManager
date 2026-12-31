package server

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"godbmanager/internal/engine"
)

// mailCall sets up the mail of a server (ADR-0021). The password goes to the
// server and nowhere else: not to the script, the audit log or an answer.
func (q *querySocket) mailCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	k, ok := c.pool.srv.(engine.Mailer)
	if !ok || !c.pool.caps.Features.Maintenance {
		return nil, errors.New("Database Mail needs a login with the sysadmin role.")
	}
	var args struct {
		ID       int                `json:"id"`
		Title    string             `json:"title"`
		To       string             `json:"to"`
		Profile  engine.MailProfile `json:"profile"`
		Password string             `json:"password"`
		Script   string             `json:"script"` // what the user saw
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	target := args.Title + " " + strconv.Itoa(args.ID)
	switch m.Call {
	case "mail.get":
		return k.Mail(ctx)
	case "mail.script":
		s, err := k.MailScript(ctx, args.Profile, args.Password)
		return map[string]string{"script": s}, err
	case "mail.save":
		return nil, q.audited(c, "", "mail.save", args.Profile.Name, args.Script, func() error { return k.SaveMail(ctx, args.Profile, args.Password, args.Script) })
	case "mail.delete":
		return nil, q.audited(c, "", "mail.delete", target, "", func() error { return k.DeleteMail(ctx, args.ID) })
	case "mail.test":
		var id int
		err := q.audited(c, "", "mail.test", target+" to "+args.To, "", func() (err error) { id, err = k.TestMail(ctx, args.ID, args.To); return err })
		return map[string]int{"id": id}, err
	}
	return nil, errors.New("unknown call")
}
