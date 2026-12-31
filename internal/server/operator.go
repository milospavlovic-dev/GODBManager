package server

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

	"godbmanager/internal/engine"
)

// operatorCall reads and changes the operators of the server's scheduler.
func (q *querySocket) operatorCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	k, ok := c.pool.srv.(engine.OperatorKeeper)
	if f := c.pool.caps.Features; !ok || !f.Maintenance || !f.Agent {
		return nil, errors.New("Operators need SQL Server Agent and a login with the sysadmin role.")
	}
	var args struct {
		ID       int             `json:"id"`
		Title    string          `json:"title"`
		Operator engine.Operator `json:"operator"`
		Script   string          `json:"script"` // what the user saw
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	switch m.Call {
	case "operator.list":
		return k.Operators(ctx)
	case "operator.script":
		s, err := k.OperatorScript(ctx, args.Operator)
		return map[string]string{"script": s}, err
	case "operator.save":
		return nil, q.audited(c, "", "operator.save", args.Operator.Name, args.Script, func() error { return k.SaveOperator(ctx, args.Operator, args.Script) })
	case "operator.delete":
		return nil, q.audited(c, "", "operator.delete", args.Title+" "+strconv.Itoa(args.ID), "", func() error { return k.DeleteOperator(ctx, args.ID) })
	}
	return nil, errors.New("unknown call")
}
