package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"godbmanager/internal/auth"
	"godbmanager/internal/engine"
	"godbmanager/internal/store"
	"godbmanager/internal/ws"
)

const (
	// ackWindow is how many rows messages may be unacknowledged before the
	// server waits; it keeps a huge result from flooding the browser.
	ackWindow = 8
	maxTabs   = 64
	pingEvery = 30 * time.Second
	readIdle  = 3 * pingEvery
)

// querySocket serves one browser WebSocket: many editor tabs, each with
// its own engine session.
type querySocket struct {
	conn *ws.Conn
	srv  *Server
	sess *auth.Session
	ip   string
	log  *slog.Logger

	mu   sync.Mutex
	tabs map[string]*tab
	oe   map[string]*oeConn // Object Explorer connections by tab id
	// opening has the tabs and Object Explorer connections that are being
	// opened. A close, or another open, ends the attempt.
	opening map[string]*attempt
	oeSem   chan struct{} // limits concurrent catalog queries per socket
	nmSem   chan struct{} // the same for IntelliSense, so it does not wait for Object Explorer
	// scriptStop cancels the running script of a whole database.
	scriptStop context.CancelFunc
}

type attempt struct{ cancel context.CancelFunc }

// begin starts opening id in the background. Under q.mu, open must check
// ctx before it keeps what it opened, and it reports nothing once ctx ended.
func (q *querySocket) begin(ctx context.Context, id string, open func(context.Context)) {
	ctx, cancel := context.WithCancel(ctx)
	a := &attempt{cancel}
	q.mu.Lock()
	if old := q.opening[id]; old != nil {
		old.cancel()
	}
	if q.opening == nil {
		q.opening = map[string]*attempt{}
	}
	q.opening[id] = a
	q.mu.Unlock()
	go func() {
		q.srv.guard("open", func() { open(ctx) }, func(text string) { q.send(failMsg{Type: "fail", Tab: id, Text: text}) })
		q.mu.Lock()
		if q.opening[id] == a {
			delete(q.opening, id)
		}
		q.mu.Unlock()
		cancel()
	}()
}

// giveUp ends the attempt to open id, if there is one.
func (q *querySocket) giveUp(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if a := q.opening[id]; a != nil {
		a.cancel()
		delete(q.opening, id)
	}
}

type oeConn struct {
	profile string
	pool    *poolEntry
	// shown is the server the client was told; moved is true after a
	// listener went to another one, until the user was stopped once.
	shown string
	moved bool
}

type tab struct {
	id      string
	profile string
	session engine.Session
	pool    *poolEntry
	// srv is the tab's server; if it is an engine.Splitter, scripts
	// are split into batches by its rules.
	srv  engine.Server
	caps engine.Capabilities
	info engine.ServerInfo

	mu sync.Mutex
	// database is the one the last run left the session in.
	database string
	running  bool
	cancel   context.CancelFunc
	acks     chan struct{}
}

func (q *querySocket) send(v any) error {
	// Without the escapes for HTML: they make XML three times as long.
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(v); err != nil {
		return err
	}
	return q.conn.WriteMessage(ws.OpText, b.Bytes())
}

// sendTab sends what belongs to one session of a tab. Once the client has
// closed the tab, or opened it on another connection, it wants no more.
func (q *querySocket) sendTab(t *tab, v any) error {
	q.mu.Lock()
	open := q.tabs[t.id] == t
	q.mu.Unlock()
	if !open {
		return context.Canceled
	}
	return q.send(v)
}

func (q *querySocket) serve(ctx context.Context) {
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel() // first, so that a tab that is being opened is not left behind
		q.closeAll()
	}()

	go q.srv.guard("listeners", func() { q.followListeners(ctx) }, nil)
	go func() {
		t := time.NewTicker(pingEvery)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if err := q.conn.WriteMessage(ws.OpPing, nil); err != nil {
					return
				}
				// An open socket counts as activity for the idle timeout.
				q.srv.cfg.Sessions.Touch(q.sess)
			}
		}
	}()

	q.conn.SetIdle(readIdle)
	for {
		op, data, err := q.conn.ReadMessage()
		if err != nil {
			var ce *ws.CloseError
			if !errors.As(err, &ce) {
				q.log.Debug("websocket read", "err", err)
			}
			return
		}
		if op != ws.OpText {
			continue
		}
		var m inMsg
		if err := json.Unmarshal(data, &m); err != nil || m.Tab == "" {
			q.send(failMsg{Type: "fail", Text: "malformed message"})
			continue
		}
		q.handle(ctx, m)
	}
}

func (q *querySocket) handle(ctx context.Context, m inMsg) {
	q.mu.Lock()
	t := q.tabs[m.Tab]
	q.mu.Unlock()

	switch m.Type {
	case "open":
		if t != nil {
			q.send(failMsg{Type: "fail", Tab: m.Tab, Text: "tab already open"})
			return
		}
		if m.Profile == "" {
			q.send(failMsg{Type: "fail", Tab: m.Tab, Text: "no connection chosen"})
			return
		}
		q.begin(ctx, m.Tab, func(ctx context.Context) { q.open(ctx, m) })
	case "execute":
		if t == nil {
			q.send(failMsg{Type: "fail", Tab: m.Tab, Text: "tab is not connected"})
			return
		}
		t.mu.Lock()
		if t.running {
			t.mu.Unlock()
			q.send(failMsg{Type: "fail", Tab: m.Tab, Text: "a query is already running in this tab"})
			return
		}
		if m.Plan != engine.PlanEstimated && m.Plan != engine.PlanParse && !m.Confirmed && q.srv.environment(q.sess.Owner, t.profile, t.pool) == store.EnvProd {
			if rf, ok := t.srv.(engine.RiskFinder); ok {
				if risks := rf.Risks(m.SQL); len(risks) > 0 {
					t.mu.Unlock()
					q.send(confirmMsg{Type: "confirm", Tab: m.Tab, Risks: risks})
					return
				}
			}
		}
		ectx, cancel := context.WithCancel(ctx)
		t.running, t.cancel = true, cancel
		t.acks = make(chan struct{}, ackWindow*2)
		t.mu.Unlock()
		go q.guardTab(t, func() { q.execute(ectx, t, m) })
	case "use":
		if t == nil {
			q.send(failMsg{Type: "fail", Tab: m.Tab, Text: "tab is not connected"})
			return
		}
		t.mu.Lock()
		if t.running {
			t.mu.Unlock()
			q.send(databaseMsg{Type: "database", Tab: m.Tab, Error: "A query is running in this tab."})
			return
		}
		uctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		t.running, t.cancel = true, cancel
		t.mu.Unlock()
		go q.guardTab(t, func() { q.useDatabase(uctx, t, m.Database) })
	case "options":
		if t == nil {
			q.send(failMsg{Type: "fail", Tab: m.Tab, Text: "tab is not connected"})
			return
		}
		t.mu.Lock()
		if t.running {
			t.mu.Unlock()
			q.send(optionsMsg{Type: "options", Tab: m.Tab, Error: "A query is running in this tab."})
			return
		}
		uctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		t.running, t.cancel = true, cancel
		t.mu.Unlock()
		go q.guardTab(t, func() { q.setOptions(uctx, t, m.Options) })
	case "cancel":
		if t != nil {
			t.mu.Lock()
			if t.cancel != nil {
				t.cancel()
			}
			t.mu.Unlock()
		}
	case "ack":
		if t != nil {
			t.mu.Lock()
			acks := t.acks
			t.mu.Unlock()
			if acks != nil {
				select {
				case acks <- struct{}{}:
				default:
				}
			}
		}
	case "close":
		q.giveUp(m.Tab)
		if t != nil {
			q.closeTab(t)
		}
		q.send(closedMsg{Type: "closed", Tab: m.Tab})
	case "oe-connect":
		if m.Profile == "" {
			q.send(failMsg{Type: "fail", Tab: m.Tab, Text: "no connection chosen"})
			return
		}
		q.begin(ctx, m.Tab, func(ctx context.Context) { q.oeConnect(ctx, m) })
	case "oe-children":
		q.mu.Lock()
		c := q.oe[m.Tab]
		q.mu.Unlock()
		if c == nil || m.Node == nil {
			q.send(oeNodesMsg{Type: "oe-nodes", Tab: m.Tab, Req: m.Req, Error: "Not connected."})
			return
		}
		go q.srv.guard(m.Type, func() { q.oeChildren(ctx, c, m) }, func(text string) {
			q.send(oeNodesMsg{Type: "oe-nodes", Tab: m.Tab, Req: m.Req, Error: text})
		})
	case "oe-script":
		q.mu.Lock()
		c := q.oe[m.Tab]
		q.mu.Unlock()
		if c == nil || m.Node == nil {
			q.send(oeScriptMsg{Type: "oe-script", Tab: m.Tab, Req: m.Req, Error: "Not connected."})
			return
		}
		go q.srv.guard(m.Type, func() { q.oeScript(ctx, c, m) }, func(text string) {
			q.send(oeScriptMsg{Type: "oe-script", Tab: m.Tab, Req: m.Req, Error: text})
		})
	case "oe-call":
		q.mu.Lock()
		c := q.oe[m.Tab]
		q.mu.Unlock()
		if c == nil {
			q.send(oeResultMsg{Type: "oe-result", Tab: m.Tab, Req: m.Req, Error: "Not connected."})
			return
		}
		if m.Call == "script.cancel" {
			q.mu.Lock()
			if q.scriptStop != nil {
				q.scriptStop()
			}
			q.mu.Unlock()
			q.send(oeResultMsg{Type: "oe-result", Tab: m.Tab, Req: m.Req})
			return
		}
		go q.srv.guard(m.Call, func() { q.oeCall(ctx, c, m) }, func(text string) {
			q.send(oeResultMsg{Type: "oe-result", Tab: m.Tab, Req: m.Req, Error: text})
		})
	case "names":
		if t == nil {
			q.send(oeResultMsg{Type: "names", Tab: m.Tab, Req: m.Req, Error: "Not connected."})
			return
		}
		go q.srv.guard(m.Call, func() { q.names(ctx, t, m) }, func(text string) {
			q.send(oeResultMsg{Type: "names", Tab: m.Tab, Req: m.Req, Error: text})
		})
	case "oe-close":
		q.giveUp(m.Tab)
		q.oeClose(m.Tab)
		q.send(closedMsg{Type: "closed", Tab: m.Tab})
	default:
		q.send(failMsg{Type: "fail", Tab: m.Tab, Text: "unknown message type"})
	}
}

// answer sends what an attempt to open has to say, unless it was given up.
func (q *querySocket) answer(ctx context.Context, v any) {
	if ctx.Err() == nil {
		q.send(v)
	}
}

func (q *querySocket) open(ctx context.Context, m inMsg) {
	id, profile, password, database := m.Tab, m.Profile, m.Password, m.Database
	q.mu.Lock()
	if len(q.tabs)+len(q.opening) > maxTabs { // this one is among them
		q.mu.Unlock()
		q.answer(ctx, failMsg{Type: "fail", Tab: id, Text: "too many open tabs"})
		return
	}
	q.mu.Unlock()

	owner := q.sess.Owner
	octx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	pool, err := q.srv.acquire(octx, q.ip, owner, profile, password)
	if errors.Is(err, errPasswordNeeded) {
		q.answer(ctx, failMsg{Type: "fail", Tab: id, Code: "password", Text: "Password required."})
		return
	}
	if err != nil {
		q.log.Info("open connection", "err", err)
		q.answer(ctx, failMsg{Type: "fail", Tab: id, Text: err.Error()})
		return
	}
	pool.locate(octx)
	s, err := pool.srv.Session(octx)
	if err != nil {
		q.srv.release(pool)
		q.log.Info("open session", "err", err)
		q.answer(ctx, failMsg{Type: "fail", Tab: id, Text: err.Error()})
		return
	}
	databaseError := ""
	if database != "" {
		if sw, ok := s.(engine.DatabaseSwitcher); ok {
			if err := sw.UseDatabase(octx, database); err != nil {
				databaseError = err.Error()
			}
		}
	}
	optionsError := ""
	if len(m.Options) > 0 {
		if os, ok := s.(engine.OptionSetter); !ok {
			optionsError = "This server has no query options."
		} else if err := os.SetOptions(octx, m.Options); err != nil {
			optionsError = err.Error()
		}
	}
	db, _ := s.Database(octx)

	q.mu.Lock()
	if q.tabs[id] != nil || ctx.Err() != nil {
		q.mu.Unlock()
		s.Close()
		q.srv.release(pool)
		return
	}
	q.tabs[id] = &tab{id: id, profile: profile, session: s, pool: pool, srv: pool.srv, caps: pool.caps, info: pool.info(), database: db}
	q.mu.Unlock()
	q.send(openedMsg{Type: "opened", Tab: id, Profile: profile, Name: pool.name, Env: q.srv.environment(owner, profile, pool), SPID: s.ID(), Database: db, DatabaseError: databaseError, OptionsError: optionsError, Server: pool.info(), Caps: pool.caps})
}

// useDatabase changes the database of a tab, as the list in the toolbar
// asks for it.
func (q *querySocket) useDatabase(ctx context.Context, t *tab, name string) {
	out := databaseMsg{Type: "database", Tab: t.id}
	if sw, ok := t.session.(engine.DatabaseSwitcher); !ok {
		out.Error = "The database cannot be changed on this server."
	} else if err := sw.UseDatabase(ctx, name); err != nil {
		out.Error = err.Error()
	}
	dctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	out.Database, _ = t.session.Database(dctx)
	cancel()
	t.mu.Lock()
	t.cancel()
	t.running, t.cancel = false, nil
	if out.Database != "" {
		t.database = out.Database
	}
	t.mu.Unlock()
	q.sendTab(t, out)
	q.dropLost(t)
}

// setOptions changes the session settings of a tab (Query Options).
func (q *querySocket) setOptions(ctx context.Context, t *tab, values map[string]string) {
	out := optionsMsg{Type: "options", Tab: t.id}
	if os, ok := t.session.(engine.OptionSetter); !ok {
		out.Error = "This server has no query options."
	} else if err := os.SetOptions(ctx, values); err != nil {
		out.Error = err.Error()
	}
	t.mu.Lock()
	t.cancel()
	t.running, t.cancel = false, nil
	t.mu.Unlock()
	q.sendTab(t, out)
	q.dropLost(t)
}

// dropLost closes a tab whose connection broke. The client opens a new
// session for it.
func (q *querySocket) dropLost(t *tab) {
	if l, ok := t.session.(engine.LossReporter); !ok || !l.Lost() {
		return
	}
	if q.closeTab(t) {
		q.send(closedMsg{Type: "lost", Tab: t.id})
	}
}

func (q *querySocket) execute(ctx context.Context, t *tab, m inMsg) {
	start := time.Now()
	done := doneMsg{Type: "done", Tab: t.id}
	sink := &wsSink{q: q, t: t, ctx: ctx}
	record := func(doneMsg, int64) {}
	if m.Plan == "" || m.Plan == engine.PlanActual {
		record = q.record(t, m.SQL)
	}
	defer func() {
		t.mu.Lock()
		t.cancel()
		t.running, t.cancel, t.acks = false, nil, nil
		t.mu.Unlock()
		done.ElapsedMs = time.Since(start).Milliseconds()
		record(done, sink.rows)
		// The batch may have changed the database with USE.
		dctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		done.Database, _ = t.session.Database(dctx)
		if done.Database != "" {
			t.mu.Lock()
			t.database = done.Database
			t.mu.Unlock()
		}
		if tc, ok := t.session.(engine.TransactionCounter); ok {
			done.OpenTran, _ = tc.OpenTransactions(dctx)
		}
		cancel()
		q.sendTab(t, done)
		q.dropLost(t)
	}()

	switch m.Plan {
	case "", engine.PlanEstimated, engine.PlanActual, engine.PlanParse:
	default:
		done.Failure = "unknown plan kind"
		return
	}
	if m.Plan == engine.PlanParse && !t.caps.Features.Parse {
		done.Failure = "This server cannot check a script without running it."
		return
	}
	if m.Plan != "" && m.Plan != engine.PlanParse && !t.caps.Features.Plans {
		done.Failure = "Execution plans are not available for this server."
		return
	}
	lineOffset := max(m.Line, 1) - 1
	batches := []engine.Batch{{Text: m.SQL, StartLine: 1, Repeat: 1}}
	if sp, ok := t.srv.(engine.Splitter); ok {
		var err error
		if batches, err = sp.Split(m.SQL); err != nil {
			var se *engine.ScriptError
			if errors.As(err, &se) {
				q.sendTab(t, messageMsg{Type: "message", Tab: t.id, Message: engine.Message{Error: true, Line: se.Line + lineOffset, Text: se.Msg}})
				done.Errors++
				return
			}
			done.Failure = err.Error()
			return
		}
	}

	for i, b := range batches {
		if m.Plan == engine.PlanParse {
			b.Repeat = min(b.Repeat, 1)
		}
		for r := 0; r < b.Repeat; r++ {
			if ctx.Err() != nil {
				done.Cancelled = true
				return
			}
			q.sendTab(t, batchMsg{Type: "batch", Tab: t.id, Batch: i, Line: b.StartLine + lineOffset, Repeat: b.Repeat})
			sink.lineBase = b.StartLine + lineOffset - 1
			sink.rsBase = sink.rsNext
			bctx, cancel := ctx, context.CancelFunc(func() {})
			if m.Timeout > 0 {
				bctx, cancel = context.WithTimeout(ctx, time.Duration(m.Timeout)*time.Second)
			}
			sink.ctx = bctx
			err := t.session.Execute(bctx, engine.Request{Text: b.Text, Plan: m.Plan}, sink)
			late := err != nil && ctx.Err() == nil && bctx.Err() != nil
			cancel()
			switch {
			case late:
				done.Failure = fmt.Sprintf("Execution timeout expired: the batch ran longer than %d s (Query Options).", m.Timeout)
				return
			case errors.Is(err, context.Canceled):
				done.Cancelled = true
				return
			case err != nil:
				// Connection-level failure: the session may be gone, stop.
				done.Failure = err.Error()
				return
			}
		}
	}
	done.Errors = sink.errors
}

// closeTab reports whether this call closed the tab: the client, a lost
// connection and the end of the socket can all come at once, and the pool
// must be released only one time.
func (q *querySocket) closeTab(t *tab) bool {
	q.mu.Lock()
	if q.tabs[t.id] != t {
		q.mu.Unlock()
		return false
	}
	delete(q.tabs, t.id)
	q.mu.Unlock()
	t.mu.Lock()
	if t.cancel != nil {
		t.cancel()
	}
	t.mu.Unlock()
	// Not here: Close waits until the server has stopped the query, and the
	// messages of the other tabs would wait too.
	go func() {
		t.session.Close()
		q.srv.release(t.pool)
	}()
	return true
}

func (q *querySocket) closeAll() {
	q.mu.Lock()
	tabs := make([]*tab, 0, len(q.tabs))
	for _, t := range q.tabs {
		tabs = append(tabs, t)
	}
	oes := make([]string, 0, len(q.oe))
	for id := range q.oe {
		oes = append(oes, id)
	}
	q.mu.Unlock()
	for _, t := range tabs {
		q.closeTab(t)
	}
	for _, id := range oes {
		q.oeClose(id)
	}
}

// ---- Object Explorer ----

func (q *querySocket) oeConnect(ctx context.Context, m inMsg) {
	owner := q.sess.Owner
	octx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	pool, err := q.srv.acquire(octx, q.ip, owner, m.Profile, m.Password)
	if errors.Is(err, errPasswordNeeded) {
		q.answer(ctx, failMsg{Type: "fail", Tab: m.Tab, Code: "password", Text: "Password required."})
		return
	}
	if err != nil {
		q.answer(ctx, failMsg{Type: "fail", Tab: m.Tab, Text: err.Error()})
		return
	}
	if _, ok := pool.srv.(engine.Explorer); !ok {
		q.srv.release(pool)
		q.answer(ctx, failMsg{Type: "fail", Tab: m.Tab, Text: "Object Explorer is not available for this server."})
		return
	}
	pool.locate(octx)
	q.mu.Lock()
	if old := q.oe[m.Tab]; old != nil || ctx.Err() != nil {
		q.mu.Unlock()
		q.srv.release(pool) // already connected (double click) or socket gone
		if old != nil {
			q.send(oeConnectedMsg{Type: "oe-connected", Tab: m.Tab, Profile: m.Profile, Name: old.pool.name, Env: q.srv.environment(owner, m.Profile, old.pool), Server: old.pool.info(), Caps: old.pool.caps})
		}
		return
	}
	at := pool.info()
	q.oe[m.Tab] = &oeConn{profile: m.Profile, pool: pool, shown: at.ServerName}
	q.mu.Unlock()
	q.send(oeConnectedMsg{Type: "oe-connected", Tab: m.Tab, Profile: m.Profile, Name: pool.name, Env: q.srv.environment(owner, m.Profile, pool), Server: at, Caps: pool.caps})
}

func (q *querySocket) oeChildren(ctx context.Context, c *oeConn, m inMsg) {
	select {
	case q.oeSem <- struct{}{}:
		defer func() { <-q.oeSem }()
	case <-ctx.Done():
		return
	}
	cctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	nodes, err := c.pool.srv.(engine.Explorer).Children(cctx, *m.Node)
	out := oeNodesMsg{Type: "oe-nodes", Tab: m.Tab, Req: m.Req, Nodes: nodes}
	if err != nil {
		out.Nodes, out.Error = nil, err.Error()
	}
	q.send(out)
}

// oeScript answers a script for an object node: Script As CREATE
// (ADR-0005) or Select Top 1000 Rows.
func (q *querySocket) oeScript(ctx context.Context, c *oeConn, m inMsg) {
	out := oeScriptMsg{Type: "oe-script", Tab: m.Tab, Req: m.Req}
	sc, ok := c.pool.srv.(engine.Scripter)
	if !ok {
		out.Error = "Scripting is not available for this server."
		q.send(out)
		return
	}
	select {
	case q.oeSem <- struct{}{}:
		defer func() { <-q.oeSem }()
	case <-ctx.Done():
		return
	}
	sctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	text, err := sc.Script(sctx, *m.Node, m.Script)
	if err != nil {
		out.Error = err.Error()
	} else {
		out.Text = text
	}
	q.send(out)
}

func (q *querySocket) oeClose(id string) {
	q.mu.Lock()
	c := q.oe[id]
	delete(q.oe, id)
	q.mu.Unlock()
	if c != nil {
		q.srv.release(c.pool)
	}
}

// wsSink forwards engine results of one execution to the socket.
type wsSink struct {
	q        *querySocket
	t        *tab
	ctx      context.Context
	lineBase int // added to batch-relative line numbers
	rsBase   int // result set numbers continue across batches
	rsNext   int
	inFlight int
	errors   int
	plans    int
	rows     int64
}

func (s *wsSink) ResultSet(rs int, cols []engine.Column) error {
	s.rsNext = s.rsBase + rs + 1
	return s.q.sendTab(s.t, resultSetMsg{Type: "resultset", Tab: s.t.id, RS: s.rsBase + rs, Columns: cols})
}

func (s *wsSink) Rows(rs int, rows [][]*string) error {
	if s.inFlight >= ackWindow {
		s.t.mu.Lock()
		acks := s.t.acks
		s.t.mu.Unlock()
		select {
		case <-acks:
			s.inFlight--
		case <-s.ctx.Done():
			return s.ctx.Err()
		}
	}
	s.inFlight++
	s.rows += int64(len(rows))
	return s.q.sendTab(s.t, rowsMsg{Type: "rows", Tab: s.t.id, RS: s.rsBase + rs, Rows: rows})
}

func (s *wsSink) Message(m engine.Message) error {
	// Lines inside a procedure belong to the procedure, as in SSMS.
	if m.Line > 0 && m.Proc == "" {
		m.Line += s.lineBase
	}
	if m.Error {
		s.errors++
	}
	return s.q.sendTab(s.t, messageMsg{Type: "message", Tab: s.t.id, Message: m})
}

// maxPlans limits the plans of one execution: a loop with actual plans on
// would otherwise send one plan per statement run.
const maxPlans = 500

func (s *wsSink) Plan(plan string) error {
	if s.plans++; s.plans > maxPlans {
		if s.plans == maxPlans+1 {
			return s.q.sendTab(s.t, messageMsg{Type: "message", Tab: s.t.id, Message: engine.Message{Text: "More execution plans were returned; only the first 500 are shown."}})
		}
		return nil
	}
	return s.q.sendTab(s.t, planMsg{Type: "plan", Tab: s.t.id, Plan: plan})
}

func (s *wsSink) RowsAffected(n int64) error {
	return s.q.sendTab(s.t, affectedMsg{Type: "affected", Tab: s.t.id, Count: n})
}
