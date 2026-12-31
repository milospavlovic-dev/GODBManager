package server

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"godbmanager/internal/engine"
)

// databaseCall deletes a database (ADR-0026).
func (q *querySocket) databaseCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	d, ok := c.pool.srv.(engine.DatabaseDropper)
	if !ok || !c.pool.caps.Features.Maintenance {
		return nil, errors.New("Deleting a database needs a login with the sysadmin role.")
	}
	var args struct {
		Request engine.DropDatabaseRequest `json:"request"`
		Script  string                     `json:"script"`  // what the user saw
		Confirm string                     `json:"confirm"` // the name, typed by the user
	}
	if err := json.Unmarshal(m.Data, &args); err != nil || args.Request.Name == "" {
		return nil, errors.New("malformed arguments")
	}
	switch m.Call {
	case "database.drop-plan":
		return d.DropDatabasePlan(ctx, args.Request)
	case "database.drop-info":
		return map[string]any{"notes": d.DropDatabaseInfo(ctx, args.Request.Name)}, nil
	case "database.drop":
		if args.Confirm != args.Request.Name {
			return nil, errors.New("Type the name of the database that will be deleted.")
		}
		// It is not left half done when the browser leaves.
		done, err := q.srv.changes.begin(m.Call + " " + args.Request.Name)
		if err != nil {
			return nil, err
		}
		defer done()
		dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		return nil, q.audited(c, args.Request.Name, m.Call, args.Request.Name, args.Script, func() error { return d.DropDatabase(dctx, args.Request, args.Script) })
	}
	return nil, errors.New("unknown call")
}
