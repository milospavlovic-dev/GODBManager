package mssql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/golang-sql/sqlexp"
	mssqldb "github.com/microsoft/go-mssqldb"

	"godbmanager/internal/engine"
	"godbmanager/internal/lang/tsql"
)

// Rows go to the sink this many at once, or fewer when they are large or
// come slowly.
const (
	rowBatch      = 500
	rowBatchBytes = 1 << 20
	rowBatchTime  = 300 * time.Millisecond
)

type session struct {
	conn *sql.Conn
	spid string
	link *link
	srv  *server
}

// What a tab asks after every run.
const (
	askDatabase = "SELECT DB_NAME()"
	askOpenTran = "SELECT @@TRANCOUNT"
)

func (s *session) ID() string { return s.spid }

func (s *session) Database(ctx context.Context) (string, error) {
	var db string
	if err := s.conn.QueryRowContext(ctx, askDatabase).Scan(&db); err != nil {
		return "", fmt.Errorf("mssql: current database: %w", err)
	}
	return db, nil
}

// OpenTransactions implements engine.TransactionCounter.
func (s *session) OpenTransactions(ctx context.Context) (int, error) {
	var n int
	if err := s.conn.QueryRowContext(ctx, askOpenTran).Scan(&n); err != nil {
		return 0, fmt.Errorf("mssql: open transactions: %w", err)
	}
	return n, nil
}

// Close closes the tab's connection. The pool keeps no idle connections
// (see Open), so the physical connection is closed and the server rolls back
// any transaction the tab left open.
func (s *session) Close() error {
	s.srv.last.Delete(s.spid)
	return s.conn.Close()
}

// Execute runs one batch and streams messages, result sets and row counts
// into sink in the order the server sends them.
func (s *session) Execute(ctx context.Context, req engine.Request, sink engine.ResultSink) error {
	s.srv.last.Store(s.spid, req.Text)
	err := s.execute(ctx, req, sink)
	if s.link.lost() {
		return engine.ErrSessionLost
	}
	return err
}

func (s *session) execute(ctx context.Context, req engine.Request, sink engine.ResultSink) error {
	if req.Plan == engine.PlanParse {
		if line := setsParseOnly(req.Text); line > 0 {
			return sink.Message(engine.Message{Error: true, Line: line, Text: "Parse was not done: the script has SET PARSEONLY, with which Parse would run it. Take that line out to check the syntax."})
		}
	}
	if set := planSet[req.Plan]; set != "" {
		// SET SHOWPLAN_XML must be alone in its batch; the settings are
		// turned off again even when the batch fails or is cancelled.
		if _, err := s.conn.ExecContext(ctx, "SET "+set+" ON"); err != nil {
			if m, ok := sqlError(err); ok {
				return sink.Message(m)
			}
			return fmt.Errorf("mssql: execute: %w", err)
		}
		defer func() {
			if s.link.lost() {
				return
			}
			octx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			s.conn.ExecContext(octx, "SET "+set+" OFF")
		}()
	}
	var retmsg sqlexp.ReturnMessage
	rows, err := s.conn.QueryContext(ctx, req.Text, &retmsg)
	if err != nil {
		if m, ok := sqlError(err); ok {
			s.link.after(m)
			return sink.Message(m)
		}
		return fmt.Errorf("mssql: execute: %w", err)
	}
	defer rows.Close()

	rs := -1
	for active := true; active; {
		raw, ok := s.link.message(ctx, &retmsg)
		if !ok {
			return engine.ErrSessionLost
		}
		switch m := raw.(type) {
		case sqlexp.MsgNotice:
			if err := sink.Message(notice(m.Message)); err != nil {
				return err
			}
		case sqlexp.MsgError:
			msg, ok := sqlError(m.Error)
			if !ok && s.link.lost() {
				return engine.ErrSessionLost
			}
			if !ok {
				msg = engine.Message{Error: true, Text: m.Error.Error()}
			}
			s.link.after(msg)
			if err := sink.Message(msg); err != nil {
				return err
			}
		case sqlexp.MsgRowsAffected:
			if err := sink.RowsAffected(m.Count); err != nil {
				return err
			}
		case sqlexp.MsgNext:
			if req.Plan != "" {
				plan, err := readPlan(rows, sink)
				if err != nil {
					return err
				}
				if plan {
					continue
				}
			}
			rs++
			if err := streamResultSet(rows, rs, sink); err != nil {
				return err
			}
		case sqlexp.MsgNextResultSet:
			active = rows.NextResultSet()
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		if _, ok := sqlError(err); ok {
			// Already delivered as MsgError.
			return nil
		}
		return fmt.Errorf("mssql: execute: %w", err)
	}
	return nil
}

// planSet is the session setting for each plan kind.
var planSet = map[string]string{engine.PlanEstimated: "SHOWPLAN_XML", engine.PlanActual: "STATISTICS XML", engine.PlanParse: "PARSEONLY"}

// setsParseOnly gives the line of a SET PARSEONLY in a batch, or 0. The server
// obeys it while it reads the batch: after OFF, Parse would run the rest.
func setsParseOnly(text string) int {
	set := false // in the names after SET, which can be several with commas
	for _, t := range tsql.Lex(text) {
		switch word := t.Text(text); {
		case t.Kind == tsql.Whitespace || t.Kind == tsql.Newline || t.Kind == tsql.LineComment || t.Kind == tsql.BlockComment || word == ",":
		case t.Kind != tsql.Word:
			set = false
		case strings.EqualFold(word, "SET"):
			set = true
		case set && strings.EqualFold(word, "PARSEONLY"):
			return t.Line
		}
	}
	return 0
}

// planColumn is the one column of the result sets that carry plans.
const planColumn = "Microsoft SQL Server 2005 XML Showplan"

// readPlan sends a showplan result set to sink.Plan; plan is false (and
// nothing is read) for any other result set.
func readPlan(rows *sql.Rows, sink engine.ResultSink) (plan bool, err error) {
	cols, err := rows.Columns()
	if err != nil {
		return false, fmt.Errorf("mssql: columns: %w", err)
	}
	if len(cols) != 1 || cols[0] != planColumn {
		return false, nil
	}
	for rows.Next() {
		var v any
		if err := rows.Scan(&v); err != nil {
			return true, fmt.Errorf("mssql: scan plan: %w", err)
		}
		var xml string
		switch x := v.(type) {
		case string:
			xml = x
		case []byte:
			xml = string(x)
		default:
			continue
		}
		if err := sink.Plan(xml); err != nil {
			return true, err
		}
	}
	return true, nil
}

func notice(s fmt.Stringer) engine.Message {
	var e mssqldb.Error
	switch v := s.(type) {
	case mssqldb.Error:
		e = v
	case *mssqldb.Error:
		e = *v
	default:
		return engine.Message{Text: s.String()}
	}
	return engine.Message{Number: int(e.Number), Class: int(e.Class), State: int(e.State), Line: int(e.LineNo), Proc: e.ProcName, Text: e.Message, Stats: statistics(int(e.Number), e.Message)}
}

func streamResultSet(rows *sql.Rows, rs int, sink engine.ResultSink) error {
	types, err := rows.ColumnTypes()
	if err != nil {
		return fmt.Errorf("mssql: column types: %w", err)
	}
	cols := make([]engine.Column, len(types))
	fmts := make([]colFormat, len(types))
	for i, t := range types {
		fmts[i] = newColFormat(t)
		nullable, _ := t.Nullable()
		cols[i] = engine.Column{Name: t.Name(), Type: typeDecl(t), Nullable: nullable, Kind: kindOf(fmts[i].typ)}
	}
	if err := sink.ResultSet(rs, cols); err != nil {
		return err
	}

	raw := make([]any, len(types))
	ptrs := make([]any, len(types))
	for i := range raw {
		ptrs[i] = &raw[i]
	}
	batch, size, sent := make([][]*string, 0, rowBatch), 0, time.Now()
	for rows.Next() {
		if err := rows.Scan(ptrs...); err != nil {
			return fmt.Errorf("mssql: scan: %w", err)
		}
		row := make([]*string, len(raw))
		for i, v := range raw {
			row[i] = fmts[i].format(v)
			if row[i] != nil {
				size += len(*row[i])
			}
		}
		batch = append(batch, row)
		if len(batch) == rowBatch || size > rowBatchBytes || time.Since(sent) > rowBatchTime {
			if err := sink.Rows(rs, batch); err != nil {
				return err
			}
			batch, size, sent = make([][]*string, 0, rowBatch), 0, time.Now()
		}
	}
	if len(batch) > 0 {
		if err := sink.Rows(rs, batch); err != nil {
			return err
		}
	}
	// rows.Err after the result set: SQL errors also arrive as MsgError,
	// cancellation is reported by Execute through ctx.
	if err := rows.Err(); err != nil && !errors.Is(err, context.Canceled) {
		if _, ok := sqlError(err); !ok {
			return fmt.Errorf("mssql: read rows: %w", err)
		}
	}
	return nil
}

// UseDatabase implements engine.DatabaseSwitcher.
func (s *session) UseDatabase(ctx context.Context, name string) error {
	_, err := s.conn.ExecContext(ctx, "USE "+quoteName(name))
	if m, ok := sqlError(err); ok {
		return fmt.Errorf("%s (Microsoft SQL Server, Error: %d)", m.Text, m.Number)
	}
	return err
}
