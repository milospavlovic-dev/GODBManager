package server

import (
	"context"
	"encoding/json"
	"errors"

	"godbmanager/internal/engine"
)

// agentJobCall reads and changes the jobs of the server's scheduler
// (ADR-0023).
func (q *querySocket) agentJobCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	k, ok := c.pool.srv.(engine.JobKeeper)
	if f := c.pool.caps.Features; !ok || !f.Maintenance || !f.Agent {
		return nil, errors.New("Jobs need SQL Server Agent and a login with the sysadmin role.")
	}
	var args struct {
		ID     string          `json:"id"`
		Title  string          `json:"title"`
		On     bool            `json:"on"`
		Job    engine.AgentJob `json:"job"`
		Script string          `json:"script"` // what the user saw
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	do := func(action, script string, run func() error) (any, error) {
		target := args.Title + " " + args.ID
		if action == "agentjob.save" {
			target = args.Job.Name
		}
		return nil, q.audited(c, "", action, target, script, run)
	}
	switch m.Call {
	case "agentjob.get":
		return k.AgentJob(ctx, args.ID)
	case "agentjob.history":
		return k.JobHistory(ctx, args.ID)
	case "agentjob.script":
		s, err := k.JobScript(ctx, args.Job)
		return map[string]string{"script": s}, err
	case "agentjob.save":
		return do(m.Call, args.Script, func() error { return k.SaveJob(ctx, args.Job, args.Script) })
	case "agentjob.delete":
		return do(m.Call, "", func() error { return k.DeleteJob(ctx, args.ID) })
	case "agentjob.enable":
		action := "agentjob.disable"
		if args.On {
			action = m.Call
		}
		return do(action, "", func() error { return k.EnableJob(ctx, args.ID, args.On) })
	case "agentjob.start":
		return do(m.Call, "", func() error { return k.StartJob(ctx, args.ID) })
	case "agentjob.stop":
		return do(m.Call, "", func() error { return k.StopJob(ctx, args.ID) })
	}
	return nil, errors.New("unknown call")
}
