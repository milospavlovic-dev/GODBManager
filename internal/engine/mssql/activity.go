package mssql

import (
	"context"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"godbmanager/internal/engine"
)

// Activity Monitor. The queries are files (ADR-0007 §4). With namesPrefix they
// do not wait for locks: this is what the user opens when others do.
var (
	//go:embed queries/activity_load.sql
	activityLoad string
	//go:embed queries/activity_sessions.sql
	activitySessions string
	//go:embed queries/activity_waits.sql
	activityWaits string
	//go:embed queries/activity_files.sql
	activityFiles string
	//go:embed queries/activity_top_queries.sql
	activityTopQueries string
	//go:embed queries/activity_session.sql
	activitySession string
)

var _ engine.ActivitySource = (*server)(nil)

// Activity implements engine.ActivitySource.
func (s *server) Activity(ctx context.Context) (*engine.Activity, error) {
	a := &engine.Activity{Sessions: []engine.ActivitySession{}, Waits: []engine.ActivityWait{}, Files: []engine.ActivityFile{}}
	l := &a.Load
	if err := s.meta.QueryRowContext(ctx, activityLoad).Scan(&a.Time, &l.CPUs, &l.CPUMs, &l.Waiting, &l.Requests); err != nil {
		return nil, serverError(err)
	}
	err := s.each(ctx, "", namesPrefix+activitySessions, nil, func(scan func(...any) error) error {
		var x engine.ActivitySession
		err := scan(&x.ID, &x.Start, &x.User, &x.Self, &x.Login, &x.Host, &x.App, &x.Database, &x.State, &x.Active, &x.Command,
			&x.BlockedBy, &x.WaitType, &x.WaitMs, &x.WaitFor, &x.OpenTran, &x.CPUMs, &x.Reads, &x.Writes, &x.MemoryKB,
			&x.ElapsedMs, &x.PercentRun, &x.Statement)
		if last, ok := s.lastBatch(x.ID, x.Statement); ok {
			x.Statement = strings.TrimSpace(firstRunes(last, 500))
		}
		a.Sessions = append(a.Sessions, x)
		return err
	})
	if err != nil {
		return nil, err
	}
	err = s.each(ctx, "", namesPrefix+activityWaits, nil, func(scan func(...any) error) error {
		var x engine.ActivityWait
		err := scan(&x.Type, &x.Tasks, &x.WaitMs, &x.SignalMs)
		a.Waits = append(a.Waits, x)
		return err
	})
	if err != nil {
		return nil, err
	}
	err = s.each(ctx, "", namesPrefix+activityFiles, nil, func(scan func(...any) error) error {
		var x engine.ActivityFile
		err := scan(&x.ID, &x.Database, &x.Name, &x.Path, &x.Log, &x.SizeBytes, &x.Reads, &x.ReadBytes, &x.ReadStallMs,
			&x.Writes, &x.WriteBytes, &x.WriteStallMs)
		a.Files = append(a.Files, x)
		return err
	})
	if err != nil {
		return nil, err
	}
	return a, nil
}

// lastBatch is what the user ran in a tab of this connection, when the server
// has only the question the tab asked after it.
func (s *server) lastBatch(id int, text string) (string, bool) {
	if text != askDatabase && text != askOpenTran {
		return "", false
	}
	v, ok := s.last.Load(strconv.Itoa(id))
	if !ok {
		return "", false
	}
	return v.(string), true
}

func firstRunes(s string, n int) string {
	if r := []rune(s[:min(len(s), 4*n)]); len(r) > n {
		return string(r[:n])
	}
	return s
}

// SessionDetail implements engine.ActivitySource.
func (s *server) SessionDetail(ctx context.Context, ref engine.SessionRef, plan bool) (*engine.SessionDetail, error) {
	d := &engine.SessionDetail{}
	err := s.meta.QueryRowContext(ctx, activitySession, ref.ID, ref.Start, plan).Scan(&d.Text, &d.Input, &d.Statement, &d.Plan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("This session has ended.")
	}
	if err != nil {
		return nil, serverError(err)
	}
	if last, ok := s.lastBatch(ref.ID, d.Text); ok {
		d.Text, d.Input = last, ""
	}
	return d, nil
}

// TopQueries implements engine.ActivitySource.
func (s *server) TopQueries(ctx context.Context, order string, average bool) ([]engine.TopQuery, error) {
	switch order {
	case engine.TopCPU, engine.TopDuration, engine.TopReads, engine.TopWrites, engine.TopCount:
	default:
		return nil, errors.New("unknown order")
	}
	out := []engine.TopQuery{}
	err := s.each(ctx, "", namesPrefix+activityTopQueries, []any{order, average}, func(scan func(...any) error) error {
		var x engine.TopQuery
		var handle string
		var from, to int
		err := scan(&x.Text, &x.Database, &x.Count, &x.CPUMs, &x.DurationMs, &x.Reads, &x.Writes, &x.Plans, &x.Last, &handle, &from, &to)
		x.Plan = fmt.Sprintf("%s:%d:%d", handle, from, to)
		out = append(out, x)
		return err
	})
	return out, err
}

// CachedPlan implements engine.ActivitySource.
func (s *server) CachedPlan(ctx context.Context, key string) (string, error) {
	p := strings.Split(key, ":")
	bad := errors.New("malformed arguments")
	if len(p) != 3 {
		return "", bad
	}
	handle, err := hex.DecodeString(strings.TrimPrefix(p[0], "0x"))
	from, err1 := strconv.Atoi(p[1])
	to, err2 := strconv.Atoi(p[2])
	if err != nil || err1 != nil || err2 != nil || len(handle) == 0 || len(handle) > 64 {
		return "", bad
	}
	var plan sql.NullString
	err = s.meta.QueryRowContext(ctx, `SELECT query_plan FROM sys.dm_exec_text_query_plan(@p1, @p2, @p3)`, handle, from, to).Scan(&plan)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", serverError(err)
	}
	return plan.String, nil
}

// KillScript implements engine.ActivitySource.
func (s *server) KillScript(ref engine.SessionRef) string { return fmt.Sprintf("KILL %d;", ref.ID) }

// Kill implements engine.ActivitySource. The check and KILL are one batch, so
// that a new session that got the id in the meantime is not the one to die.
func (s *server) Kill(ctx context.Context, ref engine.SessionRef) error {
	if ref.ID <= 0 {
		return errors.New("This is not a session that can be killed.")
	}
	// KILL takes no variables; ID is a number.
	batch := fmt.Sprintf(`IF EXISTS (SELECT 1 FROM sys.dm_exec_sessions
           WHERE session_id = %d AND CONVERT(varchar(30), login_time, 126) = @p1)
BEGIN
    %s
    SELECT 1;
END
ELSE SELECT 0;`, ref.ID, s.KillScript(ref))
	var done int
	if err := s.meta.QueryRowContext(ctx, batch, ref.Start).Scan(&done); err != nil {
		return serverError(err)
	}
	if done == 0 {
		return engine.ErrSessionGone
	}
	return nil
}
