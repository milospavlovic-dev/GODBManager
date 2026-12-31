package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"godbmanager/internal/audit"
	"godbmanager/internal/engine"
)

func (q *querySocket) activityCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	src, ok := c.pool.srv.(engine.ActivitySource)
	if !ok || !c.pool.caps.Features.Activity {
		return nil, errors.New("Activity Monitor is not available: the login needs the VIEW SERVER STATE permission.")
	}
	var args struct {
		engine.SessionRef
		WithPlan bool   `json:"withPlan"`
		Order    string `json:"order"`
		Average  bool   `json:"average"`
		Key      string `json:"key"`
		About    string `json:"about"` // whose session it is, for the audit log
	}
	if len(m.Data) > 0 {
		if err := json.Unmarshal(m.Data, &args); err != nil {
			return nil, errors.New("malformed arguments")
		}
	}
	switch m.Call {
	case "activity.snapshot":
		return src.Activity(ctx)
	case "activity.session":
		return src.SessionDetail(ctx, args.SessionRef, args.WithPlan)
	case "activity.top":
		return src.TopQueries(ctx, args.Order, args.Average)
	case "activity.plan":
		plan, err := src.CachedPlan(ctx, args.Key)
		return map[string]string{"plan": plan}, err
	case "activity.kill-script":
		return map[string]string{"script": src.KillScript(args.SessionRef)}, nil
	case "activity.kill":
		target := fmt.Sprintf("session %d, started %s", args.ID, args.Start)
		if args.About != "" {
			target += ", " + args.About[:min(len(args.About), 500)]
		}
		return nil, q.audited(c, m.DB, "session.kill", target, src.KillScript(args.SessionRef),
			func() error { return src.Kill(ctx, args.SessionRef) })
	}
	return nil, errors.New("unknown call")
}

// audited runs an administrative action with a record in the audit log.
func (q *querySocket) audited(c *oeConn, db, action, target, script string, run func() error) error {
	return q.srv.audited(audit.Entry{Owner: q.sess.Owner.ID, Address: q.ip, Server: c.pool.info().ServerName, Login: c.pool.info().Login,
		Database: db, Action: action, Target: target, Script: script}, run)
}

// audited runs an action with a record in the audit log. As with the
// history, a log that cannot be written does not stop the action: a full
// disk must not keep a DBA from ending the session that blocks others.
func (s *Server) audited(e audit.Entry, run func() error) error {
	end, err := s.cfg.Audit.Begin(e)
	if err != nil {
		s.log.Error("write audit log", "action", e.Action, "err", err)
		return run()
	}
	failure := run()
	if err := end(failure); err != nil {
		s.log.Error("write audit log", "action", e.Action, "err", err)
	}
	return failure
}
