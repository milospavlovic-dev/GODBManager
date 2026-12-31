package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"godbmanager/internal/engine"
)

// availabilityCall looks after availability groups (ADR-0024).
func (q *querySocket) availabilityCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	c, err := q.direct(c, m.Call)
	if err != nil {
		return nil, err
	}
	if !q.srv.retain(c.pool) { // it can be another one than oeCall holds
		return nil, errors.New("Not connected.")
	}
	defer q.srv.release(c.pool)
	k, ok := c.pool.srv.(engine.AvailabilityKeeper)
	if !ok || !c.pool.caps.Features.Activity {
		return nil, errors.New("The state of availability groups needs the VIEW SERVER STATE permission.")
	}
	var args struct {
		Group   string `json:"group"`
		Target  string `json:"target"`
		Script  string `json:"script"` // what the user saw
		ID      string `json:"id"`
		Confirm string `json:"confirm"` // the name of the server, typed by the user
		Save    bool   `json:"save"`

		New      engine.NewAvailability `json:"new"`
		Listener engine.NewListener     `json:"listener"`
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	switch m.Call {
	case "ag.get":
		peers, release := q.peers(c, func(f engine.Features) bool { return f.Activity })
		defer release()
		return k.AvailabilityView(ctx, args.Group, args.ID, c.pool.info().ServerName, peers)
	case "ag.props", "ag.props-script", "ag.props-save":
		return q.agPropsCall(ctx, c, m)
	case "ag.delete-plan", "ag.delete":
		r, ok := c.pool.srv.(engine.AvailabilityRemover)
		if !ok || !c.pool.caps.Features.Maintenance {
			return nil, errors.New("Deleting a group needs a login with the sysadmin role.")
		}
		peers, release := q.peers(c, func(f engine.Features) bool { return f.Maintenance })
		defer release()
		if m.Call == "ag.delete-plan" {
			return r.AvailabilityDeletePlan(ctx, args.Group, args.Save, peers)
		}
		if !strings.EqualFold(strings.TrimSpace(args.Confirm), args.Group) {
			return nil, fmt.Errorf("Type %s to delete the group.", args.Group)
		}
		return q.failover(ctx, c, m, args.Group, args.Group, args.Script, 10*time.Minute, func(ctx context.Context, progress func(done, total int)) (*engine.FailoverResult, error) {
			return r.DeleteAvailability(ctx, args.Group, args.Save, args.Script, peers, progress)
		})
	case "ag.listener", "ag.listener-script", "ag.listener-add":
		l, ok := c.pool.srv.(engine.ListenerMaker)
		if !ok || !c.pool.caps.Features.Maintenance {
			return nil, errors.New("A listener needs a login with the sysadmin role.")
		}
		switch m.Call {
		case "ag.listener":
			return l.ListenerChoices(ctx, args.Group)
		case "ag.listener-script":
			script, warnings, err := l.ListenerScript(ctx, args.Listener)
			if err != nil {
				return nil, err
			}
			return map[string]any{"script": script, "warnings": append([]string{}, warnings...)}, nil
		}
		group := args.Listener.Group
		if _, busy := q.srv.failovers.LoadOrStore(group, true); busy {
			return nil, errors.New("The roles in this group are being changed now. Wait for it to end.")
		}
		defer q.srv.failovers.Delete(group)
		done, err := q.srv.changes.begin(m.Call + " " + group)
		if err != nil {
			return nil, err
		}
		defer done()
		// The cluster can take long to make the name.
		lctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Minute)
		defer cancel()
		return nil, q.audited(c, "", m.Call, args.Listener.Name+" of "+group, args.Script, func() error {
			return l.AddListener(lctx, args.Listener, args.Script)
		})
	case "ag.new", "ag.new-plan", "ag.create":
		n, ok := c.pool.srv.(engine.AvailabilityCreator)
		if !ok || !c.pool.caps.Features.Maintenance {
			return nil, errors.New("A new group needs a login with the sysadmin role.")
		}
		peers, release := q.peers(c, func(f engine.Features) bool { return f.Maintenance })
		defer release()
		delete(peers, c.pool.info().ServerName) // a second connection to the same server is not another one
		switch m.Call {
		case "ag.new":
			return n.AvailabilityChoices(ctx, peers)
		case "ag.new-plan":
			return n.AvailabilityCreatePlan(ctx, args.New, peers)
		}
		// The backups take their time.
		return q.failover(ctx, c, m, args.New.Name, args.New.Name, args.Script, 12*time.Hour, func(ctx context.Context, progress func(done, total int)) (*engine.FailoverResult, error) {
			return n.CreateAvailability(ctx, args.New, args.Script, peers, progress)
		})
	case "ag.care", "ag.care-repair", "ag.cluster", "ag.cluster-check", "ag.cluster-save", "ag.cluster-terminal", "ag.cluster-waiting":
		return q.careCall(ctx, c, k, m)
	case "ag.history":
		if !c.pool.caps.Features.Maintenance {
			return &engine.AvailabilityPast{Changes: []engine.AvailabilityChange{}, Read: []string{}}, nil // the error log is for sysadmin
		}
		peers, release := q.peers(c, func(f engine.Features) bool { return f.Maintenance })
		defer release()
		return k.AvailabilityHistory(ctx, args.Group, args.ID, c.pool.info().ServerName, peers)
	case "ag.force-plan", "ag.force", "ag.rejoin-plan", "ag.rejoin", "ag.repair-plan", "ag.repair":
		r, ok := c.pool.srv.(engine.AvailabilityRescuer)
		if !ok || !c.pool.caps.Features.Maintenance {
			return nil, errors.New("This needs a login with the sysadmin role.")
		}
		servers, release := q.peers(c, func(f engine.Features) bool { return f.Maintenance })
		defer release()
		servers[c.pool.info().ServerName] = c.pool.srv
		switch m.Call {
		case "ag.force-plan":
			return r.ForcePlan(ctx, args.Group, args.ID, args.Target, servers)
		case "ag.rejoin-plan":
			return r.RejoinPlan(ctx, args.Group, args.ID, args.Target, args.Save, servers)
		case "ag.repair-plan":
			return r.RepairPlan(ctx, args.Group, args.ID, args.Target, servers)
		case "ag.repair":
			return q.failover(ctx, c, m, args.Group, args.Group+" on "+args.Target, args.Script, 3*time.Minute, func(ctx context.Context, progress func(done, total int)) (*engine.FailoverResult, error) {
				return r.Repair(ctx, args.Group, args.ID, args.Target, args.Script, servers, progress)
			})
		case "ag.force":
			return q.failover(ctx, c, m, args.Group, args.Group+" to "+args.Target, args.Script, 10*time.Minute, func(ctx context.Context, progress func(done, total int)) (*engine.FailoverResult, error) {
				return r.Force(ctx, args.Group, args.ID, args.Target, args.Script, args.Confirm, servers, progress)
			})
		}
		// The backups take their time.
		return q.failover(ctx, c, m, args.Group, args.Group+" on "+args.Target, args.Script, 12*time.Hour, func(ctx context.Context, progress func(done, total int)) (*engine.FailoverResult, error) {
			return r.Rejoin(ctx, args.Group, args.ID, args.Target, args.Save, args.Script, args.Confirm, servers, progress)
		})
	case "ag.failover-plan", "ag.failover":
		if !c.pool.caps.Features.Maintenance {
			return nil, errors.New("A failover needs a login with the sysadmin role.")
		}
		peers, release := q.peers(c, func(f engine.Features) bool { return f.Maintenance })
		defer release()
		if m.Call == "ag.failover-plan" {
			p, err := k.FailoverPlan(ctx, args.Group, args.Target, peers)
			if err == nil && p.ByHand {
				q.clusterPlan(ctx, k, p, args.Group, args.Target)
			}
			return p, err
		}
		return q.failover(ctx, c, m, args.Group, args.Group+" to "+args.Target, args.Script, 10*time.Minute, func(ctx context.Context, progress func(done, total int)) (*engine.FailoverResult, error) {
			p, err := k.FailoverPlan(ctx, args.Group, args.Target, peers)
			if err != nil {
				return nil, err
			}
			if p.Risk && !strings.EqualFold(strings.TrimSpace(args.Confirm), args.Target) {
				return nil, fmt.Errorf("Not all servers of the group are well now. Type %s to fail over anyway.", args.Target)
			}
			if id, nodes := q.clusterPlan(ctx, k, p, args.Group, args.Target); nodes != nil {
				if p.Script != args.Script {
					return nil, errors.New("The group has changed, and the steps with it. Look at them again.")
				}
				return q.clusterMove(ctx, k, nodes, args.Group, id, args.Target, c.pool.info().ServerName, peers, progress)
			}
			return k.Failover(ctx, args.Group, args.Target, args.Script, peers, progress)
		})
	}
	return nil, errors.New("unknown call")
}

// failover runs one change of roles in a group at a time, with a record in the audit
// log. It goes to its end also when the browser is closed: in the middle the
// group has no primary.
func (q *querySocket) failover(ctx context.Context, c *oeConn, m inMsg, group, target, script string, limit time.Duration, run func(ctx context.Context, progress func(done, total int)) (*engine.FailoverResult, error)) (any, error) {
	if _, busy := q.srv.failovers.LoadOrStore(group, true); busy {
		return nil, errors.New("The roles in this group are being changed already. Wait for it to end.")
	}
	defer q.srv.failovers.Delete(group)
	done, err := q.srv.changes.begin(m.Call + " " + target)
	if err != nil {
		return nil, err
	}
	defer done()
	fctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), limit)
	defer cancel()
	var out *engine.FailoverResult
	err = q.audited(c, "", m.Call, target, script, func() (err error) {
		out, err = run(fctx, func(done, total int) {
			q.send(oeProgressMsg{Type: "oe-progress", Tab: m.Tab, Req: m.Req, Done: done, Total: total})
		})
		if err == nil && len(out.Left) > 0 {
			return errors.New("Done, but not all of its steps: " + strings.Join(out.Left, " "))
		}
		return err
	})
	if out != nil {
		return out, nil // with what is left to do
	}
	return nil, err
}

// peers are the other servers of Object Explorer with the features that are
// needed, by server name. They stay connected until release is called.
func (q *querySocket) peers(c *oeConn, need func(engine.Features) bool) (map[string]engine.Server, func()) {
	q.mu.Lock()
	defer q.mu.Unlock()
	pl := q.srv.pools
	pl.mu.Lock()
	defer pl.mu.Unlock()
	out := map[string]engine.Server{}
	held := []*poolEntry{c.pool}
	c.pool.refs++
	for _, o := range q.oe {
		// A listener leads to one of the others, and to another one after a move.
		if o == c || o.pool.info().Listener != "" || !need(o.pool.caps.Features) || out[o.pool.info().ServerName] != nil {
			continue
		}
		o.pool.refs++
		held = append(held, o.pool)
		out[o.pool.info().ServerName] = o.pool.srv
	}
	return out, func() {
		for _, e := range held {
			q.srv.release(e)
		}
	}
}
