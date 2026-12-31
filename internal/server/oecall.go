package server

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"godbmanager/internal/engine"
)

// longCalls can take minutes or hours. They get none of the few places for
// calls, or the rest of Object Explorer would wait for them. Only one runs
// in a group, or on a database, at a time.
var longCalls = map[string]bool{"ag.create": true, "ag.delete": true, "ag.failover": true, "ag.force": true, "ag.listener-add": true,
	"ag.props-save": true, "ag.rejoin": true, "ag.repair": true, "database.drop": true}

// oeCall runs an operation on an explorer connection: the database
// diagrams (ADR-0015), table data editing (ADR-0017) and Activity Monitor. Each call has its own arguments in m.Data.
func (q *querySocket) oeCall(ctx context.Context, c *oeConn, m inMsg) {
	out := oeResultMsg{Type: "oe-result", Tab: m.Tab, Req: m.Req}
	// Some changes go on when the browser leaves; the connection has to stay
	// open until they end.
	if !q.srv.retain(c.pool) {
		out.Error = "Not connected."
		q.send(out)
		return
	}
	defer q.srv.release(c.pool)
	if m.Call == "script.database" {
		data, err := q.scriptDatabase(ctx, c, m)
		if err != nil {
			out.Error = err.Error()
		} else {
			out.Data = data
		}
		q.send(out)
		return
	}
	if m.Call == "server.ping" { // does not wait for calls to a server that is away
		pctx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		if p, ok := c.pool.srv.(engine.Pinger); ok {
			if err := p.Ping(pctx); err != nil {
				out.Error = err.Error()
			}
		}
		q.send(out)
		return
	}
	if !longCalls[m.Call] {
		select {
		case q.oeSem <- struct{}{}:
			defer func() { <-q.oeSem }()
		case <-ctx.Done():
			return
		}
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	var data any
	err := q.sameServer(cctx, c, m)
	if err != nil {
		// not done
	} else if m.Call == "search" {
		data, err = searchCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "activity.") {
		data, err = q.activityCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "task.") {
		data, err = q.taskCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "operator.") {
		data, err = q.operatorCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "restore.") {
		data, err = q.restoreCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "database.") {
		data, err = q.databaseCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "agentjob.") {
		data, err = q.agentJobCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "login.") || strings.HasPrefix(m.Call, "user.") {
		data, err = q.securityCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "ag.") {
		data, err = q.availabilityCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "mail.") {
		data, err = q.mailCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "plan.") {
		data, err = q.planCall(cctx, c, m)
	} else if strings.HasPrefix(m.Call, "data.") {
		data, err = q.dataCall(cctx, c, m)
	} else {
		data, err = q.diagramCall(cctx, c, m)
	}
	var ce *engine.ChangeError
	switch {
	case errors.As(err, &ce):
		out.Code, out.Error = "change", ce.Msg
		out.Data = map[string]int{"index": ce.Index}
	case errors.Is(err, engine.ErrNoDiagramStore):
		out.Code, out.Error = "nostore", "This database has no table for diagrams yet."
		out.Data = map[string]string{"script": c.pool.srv.(engine.Diagrammer).DiagramStoreScript(m.DB)}
	case errors.Is(err, context.DeadlineExceeded):
		out.Error = "The server did not answer in time. It may be very busy; try again."
	case err != nil:
		out.Error = err.Error()
	default:
		out.Data = data
	}
	q.send(out)
}

// searchCall finds objects; m.DB is empty for the whole server.
func searchCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	s, ok := c.pool.srv.(engine.Searcher)
	if !ok || !c.pool.caps.Features.Search {
		return nil, errors.New("Search is not available for this server.")
	}
	var req engine.SearchRequest
	if err := json.Unmarshal(m.Data, &req); err != nil || len(req.Text) > 1000 {
		return nil, errors.New("malformed arguments")
	}
	req.DB = m.DB
	return s.Search(ctx, req)
}

func (q *querySocket) dataCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	d, ok := c.pool.srv.(engine.DataEditor)
	if !ok || !c.pool.caps.Features.DataEdit {
		return nil, errors.New("Editing rows is not available for this server.")
	}
	var args struct {
		ID      int64               `json:"id"`
		Schema  string              `json:"schema"`
		Object  string              `json:"object"`
		Changes []engine.DataChange `json:"changes"`
		Script  string              `json:"script"`
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	if m.DB == "" || args.ID == 0 {
		return nil, errors.New("no table")
	}
	switch m.Call {
	case "data.rows":
		return d.EditRows(ctx, engine.NodeRef{DB: m.DB, ID: args.ID, Schema: args.Schema, Object: args.Object})
	case "data.script":
		s, err := d.ChangeScript(ctx, m.DB, args.ID, args.Changes)
		return map[string]string{"script": s}, err
	case "data.apply":
		return nil, q.audited(c, m.DB, "data.edit", "", args.Script,
			func() error { return d.ApplyChanges(ctx, m.DB, args.ID, args.Changes, args.Script) })
	}
	return nil, errors.New("unknown call")
}

func (q *querySocket) diagramCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	d, ok := c.pool.srv.(engine.Diagrammer)
	if !ok || !c.pool.caps.Features.Diagrams {
		return nil, errors.New("Database diagrams are not available for this server.")
	}
	if m.DB == "" {
		return nil, errors.New("no database")
	}
	var args struct {
		Table   engine.TableName   `json:"table"`
		Tables  []engine.TableName `json:"tables"`
		ID      int64              `json:"id"`
		Diagram engine.Diagram     `json:"diagram"`
	}
	if len(m.Data) > 0 {
		if err := json.Unmarshal(m.Data, &args); err != nil {
			return nil, errors.New("malformed arguments")
		}
	}
	switch m.Call {
	case "diagram.tables":
		return d.DiagramTables(ctx, m.DB)
	case "diagram.related":
		return d.RelatedTables(ctx, m.DB, args.Table)
	case "diagram.model":
		return d.DiagramModel(ctx, m.DB, args.Tables)
	case "diagram.load":
		return d.LoadDiagram(ctx, m.DB, args.ID)
	case "diagram.save":
		id, err := d.SaveDiagram(ctx, m.DB, args.Diagram)
		return map[string]int64{"id": id}, err
	case "diagram.delete":
		return nil, d.DeleteDiagram(ctx, m.DB, args.ID)
	case "diagram.create-store":
		return nil, d.CreateDiagramStore(ctx, m.DB)
	}
	return nil, errors.New("unknown call")
}

// scriptDatabase scripts a whole database. It can take minutes, so it has
// its own time limit, reports progress, stops with "script.cancel", and
// does not take one of the places for quick catalog queries.
func (q *querySocket) scriptDatabase(ctx context.Context, c *oeConn, m inMsg) (*engine.DatabaseScript, error) {
	sc, ok := c.pool.srv.(engine.DatabaseScripter)
	if !ok || !c.pool.caps.Features.Scripting {
		return nil, errors.New("Scripting is not available for this server.")
	}
	var opt engine.DatabaseScriptOptions
	if err := json.Unmarshal(m.Data, &opt); err != nil {
		return nil, errors.New("malformed arguments")
	}
	sctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	q.mu.Lock()
	if q.scriptStop != nil {
		q.mu.Unlock()
		return nil, errors.New("Another database is being scripted. Wait for it to finish.")
	}
	q.scriptStop = cancel
	q.mu.Unlock()
	defer func() {
		q.mu.Lock()
		q.scriptStop = nil
		q.mu.Unlock()
	}()
	var last time.Time
	out, err := sc.GenerateScript(sctx, m.DB, opt, func(done, total int) { // one call at a time
		if now := time.Now(); done == total || now.Sub(last) > 200*time.Millisecond {
			last = now
			q.send(oeProgressMsg{Type: "oe-progress", Tab: m.Tab, Req: m.Req, Done: done, Total: total})
		}
	})
	switch {
	case errors.Is(sctx.Err(), context.Canceled):
		return nil, errors.New("Canceled.")
	case errors.Is(sctx.Err(), context.DeadlineExceeded):
		return nil, errors.New("Scripting took longer than 30 minutes and was stopped.")
	}
	return out, err
}
