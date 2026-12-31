package server

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"godbmanager/internal/engine"
)

// agPropsCall shows and changes the settings of an availability group.
func (q *querySocket) agPropsCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	e, ok := c.pool.srv.(engine.AvailabilityEditor)
	if !ok || !c.pool.caps.Features.Maintenance {
		return nil, errors.New("This needs a login with the sysadmin role.")
	}
	var args struct {
		Group  string                   `json:"group"`
		Props  engine.AvailabilityProps `json:"props"`
		Script string                   `json:"script"` // what the user saw
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	switch m.Call {
	case "ag.props":
		return e.AvailabilityProps(ctx, args.Group)
	case "ag.props-script":
		script, warnings, err := e.AvailabilityPropsScript(ctx, args.Props)
		if err != nil {
			return nil, err
		}
		return map[string]any{"script": script, "warnings": append([]string{}, warnings...)}, nil
	}
	if _, busy := q.srv.failovers.LoadOrStore(args.Props.Name, true); busy {
		return nil, errors.New("The roles in this group are being changed now. Wait for it to end.")
	}
	defer q.srv.failovers.Delete(args.Props.Name)
	done, err := q.srv.changes.begin(m.Call + " " + args.Props.Name)
	if err != nil {
		return nil, err
	}
	defer done()
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
	defer cancel()
	return nil, q.audited(c, "", m.Call, args.Props.Name, args.Script, func() error {
		return e.SaveAvailabilityProps(sctx, args.Props, args.Script)
	})
}
