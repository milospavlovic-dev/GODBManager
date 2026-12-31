package server

import (
	"context"
	"encoding/json"
	"errors"

	"godbmanager/internal/engine"
)

// restoreCall plans a restore and starts it as a job (ADR-0020).
func (q *querySocket) restoreCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	r, ok := c.pool.srv.(engine.Restorer)
	if !ok || !c.pool.caps.Features.Maintenance {
		return nil, errors.New("Restoring needs a login with the sysadmin role.")
	}
	var args struct {
		Source  engine.RestoreSource  `json:"source"`
		Request engine.RestoreRequest `json:"request"`
		Script  string                `json:"script"`  // what the user saw
		Confirm string                `json:"confirm"` // the name of the database that is replaced, typed by the user
		Agent   bool                  `json:"agent"`
		Path    string                `json:"path"`  // restore.folder
		Start   bool                  `json:"start"` // restore.folder
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	switch m.Call {
	case "restore.folder":
		b, ok := c.pool.srv.(engine.FileBrowser)
		if !ok {
			return nil, errors.New("The files of this server cannot be listed.")
		}
		return b.ListFolder(ctx, args.Path, args.Start)
	case "restore.sets":
		return r.RestoreSets(ctx, args.Source)
	case "restore.plan":
		return r.RestorePlan(ctx, args.Request)
	case "restore.run":
		p, err := r.RestorePlan(ctx, args.Request)
		if err != nil {
			return nil, err
		}
		if p.Script != args.Script {
			return nil, errors.New("Something has changed on the server, such as a new backup, and the script with it. Look at it again.")
		}
		if p.Replaces && args.Confirm != args.Request.Target {
			return nil, errors.New("Type the name of the database that will be replaced.")
		}
		title := "Restore Database: " + args.Request.Target
		if args.Agent {
			return q.startAgent(ctx, c, "restore", title, p.Script)
		}
		return q.startScript(c, "restore", title, p.Script)
	}
	return nil, errors.New("unknown call")
}
