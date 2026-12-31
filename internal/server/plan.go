package server

import (
	"context"
	"encoding/json"
	"errors"

	"godbmanager/internal/engine"
)

// planCall reads and changes the maintenance plans of a server (ADR-0019 §3).
func (q *querySocket) planCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	pl, ok := c.pool.srv.(engine.Planner)
	if f := c.pool.caps.Features; !ok || !f.Maintenance || !f.Agent {
		return nil, errors.New("Maintenance plans need SQL Server Agent and a login with the sysadmin role.")
	}
	var args struct {
		ID     string      `json:"id"`
		Title  string      `json:"title"`
		Plan   engine.Plan `json:"plan"`
		Script string      `json:"script"` // what the user saw
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	switch m.Call {
	case "plan.get":
		return pl.Plan(ctx, args.ID)
	case "plan.script":
		s, err := pl.PlanScript(ctx, args.Plan)
		return map[string]string{"script": s}, err
	case "plan.save":
		err := q.audited(c, "", "plan.save", args.Plan.Name, args.Script, func() error { return pl.SavePlan(ctx, args.Plan, args.Script) })
		if err != nil {
			return nil, err
		}
		return pl.Plan(ctx, args.Plan.ID)
	case "plan.delete":
		return nil, q.audited(c, "", "plan.delete", args.Title+" "+args.ID, "", func() error { return pl.DeletePlan(ctx, args.ID) })
	case "plan.run":
		err := q.audited(c, "", "plan.run", args.Title+" "+args.ID, "", func() error { return pl.StartPlanJob(ctx, args.ID) })
		return map[string]any{"id": args.ID, "agent": true}, err
	}
	return nil, errors.New("unknown call")
}
