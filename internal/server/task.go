package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"godbmanager/internal/audit"
	"godbmanager/internal/engine"
	"godbmanager/internal/jobs"
)

// taskCall writes the script of a maintenance task, or runs it as a job
// (ADR-0019).
func (q *querySocket) taskCall(ctx context.Context, c *oeConn, m inMsg) (any, error) {
	ts, ok := c.pool.srv.(engine.TaskScripter)
	if !ok || !c.pool.caps.Features.Maintenance {
		return nil, errors.New("Maintenance tasks need a login with the sysadmin role.")
	}
	var args struct {
		Task   engine.Task `json:"task"`
		Script string      `json:"script"` // what the user saw
		Title  string      `json:"title"`
		Agent  bool        `json:"agent"` // as a job of the server, not of GODBManager
		ID     string      `json:"id"`
	}
	if err := json.Unmarshal(m.Data, &args); err != nil {
		return nil, errors.New("malformed arguments")
	}
	if strings.HasPrefix(m.Call, "task.agent-") {
		return q.agentCall(ctx, c, m.Call, args.ID)
	}
	if m.Call == "task.backup-info" {
		b, ok := c.pool.srv.(engine.BackupInformer)
		if !ok {
			return nil, errors.New("This server has no backups.")
		}
		return b.BackupInfo(ctx)
	}
	script, err := ts.TaskScript(args.Task)
	if err != nil {
		return nil, err
	}
	switch m.Call {
	case "task.script":
		return map[string]string{"script": script}, nil
	case "task.run":
		if args.Script != script {
			return nil, errors.New("The script is not the one that was shown. Look at it again.")
		}
		title := strings.TrimSpace(args.Title)
		if title == "" || len(title) > 300 {
			title = args.Task.Kind
		}
		if args.Agent {
			return q.startAgent(ctx, c, args.Task.Kind, title, script)
		}
		return q.startScript(c, args.Task.Kind, title, script)
	}
	return nil, errors.New("unknown call")
}

// agentStartLimit is how long the server may take to make a job and start it.
var agentStartLimit = 5 * time.Minute

var errAgentSlow = errors.New("The server is very slow: it did not make the job in time. Look in Jobs before you try again, it may have started after all.")

// startAgent gives a script to the server's own scheduler.
func (q *querySocket) startAgent(ctx context.Context, c *oeConn, kind, title, script string) (any, error) {
	ag, ok := c.pool.srv.(engine.TaskAgent)
	if !ok {
		return nil, errors.New("This server has no job scheduler.")
	}
	// A slow server can need more than a minute for this. It also goes on
	// when the browser leaves, so that nobody has to guess how it ended.
	done, err := q.srv.changes.begin("agent-job " + title)
	if err != nil {
		return nil, err
	}
	defer done()
	actx, cancel := context.WithTimeout(context.WithoutCancel(ctx), agentStartLimit)
	defer cancel()
	var id string
	err = q.audited(c, "", "agent-job."+kind, title, script, func() (err error) {
		id, err = ag.StartAgentTask(actx, title, script)
		if errors.Is(err, context.DeadlineExceeded) {
			return errAgentSlow
		}
		return err
	})
	return map[string]any{"id": id, "agent": true}, err
}

// agentCall reads and ends the jobs that startAgent made.
func (q *querySocket) agentCall(ctx context.Context, c *oeConn, call, id string) (any, error) {
	ag, ok := c.pool.srv.(engine.TaskAgent)
	if !ok {
		return nil, errors.New("This server has no job scheduler.")
	}
	switch call {
	case "task.agent-ready":
		why, err := ag.AgentReady(ctx)
		return map[string]string{"why": why}, err
	case "task.agent-list":
		return ag.AgentTasks(ctx)
	case "task.agent-get":
		return ag.AgentTask(ctx, id)
	case "task.agent-stop":
		return nil, q.audited(c, "", "agent-job.stop", id, "", func() error { return ag.StopAgentTask(ctx, id) })
	case "task.agent-delete":
		return nil, q.audited(c, "", "agent-job.delete", id, "", func() error { return ag.DeleteAgentTask(ctx, id) })
	}
	return nil, errors.New("unknown call")
}

// startScript runs a script as a job, on a session of its own. The job holds
// the pool, so it goes on when the browser leaves.
func (q *querySocket) startScript(c *oeConn, kind, title, script string) (jobs.Job, error) {
	s, pool := q.srv, c.pool
	if s.cfg.Jobs == nil {
		return jobs.Job{}, errors.New("Background jobs are not available.")
	}
	if !s.retain(pool) {
		return jobs.Job{}, errors.New("Not connected.")
	}
	entry := audit.Entry{Owner: q.sess.Owner.ID, Address: q.ip, Server: pool.info().ServerName, Login: pool.info().Login,
		Action: "job." + kind, Target: title, Script: script}
	job, err := s.cfg.Jobs.Start(
		jobs.Spec{Owner: q.sess.Owner.ID, Kind: kind, Title: title, Profile: c.profile, Server: pool.info().ServerName, Login: pool.info().Login, Script: script},
		func(ctx context.Context, r *jobs.Run) error {
			return s.audited(entry, func() error { return runScript(ctx, pool.srv, script, r) })
		},
		func(jobs.Job) { s.release(pool) })
	if err != nil {
		s.release(pool)
	}
	return job, err
}

// progressEvery is how often a job asks how far its request is.
const progressEvery = time.Second

// runScript runs a script to its end or its first lost connection. It fails
// when the server reported any error.
func runScript(ctx context.Context, srv engine.Server, script string, r *jobs.Run) error {
	octx, cancel := context.WithTimeout(ctx, 60*time.Second)
	sess, err := srv.Session(octx)
	cancel()
	if err != nil {
		return err
	}
	defer sess.Close()
	if p, ok := srv.(engine.ProgressReader); ok {
		pctx, stop := context.WithCancel(ctx)
		defer stop()
		go func() {
			tick := time.NewTicker(progressEvery)
			defer tick.Stop()
			for {
				select {
				case <-pctx.Done():
					return
				case <-tick.C:
					qctx, cancel := context.WithTimeout(pctx, 10*time.Second)
					if n, err := p.Progress(qctx, sess.ID()); err == nil {
						r.Percent(n)
					}
					cancel()
				}
			}
		}()
	}
	batches := []engine.Batch{{Text: script, Repeat: 1}}
	if sp, ok := srv.(engine.Splitter); ok {
		if batches, err = sp.Split(script); err != nil {
			return err
		}
	}
	sink := &jobSink{run: r}
	for _, b := range batches {
		for i := 0; i < b.Repeat; i++ {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := sess.Execute(ctx, engine.Request{Text: b.Text}, sink); err != nil {
				return err
			}
		}
	}
	if sink.errors > 0 {
		return errors.New(sink.last)
	}
	return nil
}

// jobSink keeps the messages of a job; its rows are not shown.
type jobSink struct {
	run    *jobs.Run
	errors int
	last   string // the last error: a task ends with its summary
}

func (s *jobSink) ResultSet(int, []engine.Column) error { return nil }
func (s *jobSink) Rows(int, [][]*string) error          { return nil }
func (s *jobSink) RowsAffected(int64) error             { return nil }
func (s *jobSink) Plan(string) error                    { return nil }
func (s *jobSink) Message(m engine.Message) error {
	if m.Error {
		s.errors++
		s.last = m.Text
		s.run.Message(true, fmt.Sprintf("Msg %d, Level %d, State %d: %s", m.Number, m.Class, m.State, m.Text))
		return nil
	}
	s.run.Message(false, m.Text)
	return nil
}

// ---- the list of jobs ----

func (s *Server) listJobs(w http.ResponseWriter, r *http.Request) {
	list := []jobs.Job{}
	if s.cfg.Jobs != nil {
		list = s.cfg.Jobs.List(ownerFrom(r).ID)
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobs": list, "now": time.Now().UTC()})
}

func (s *Server) getJob(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Jobs != nil {
		if j, err := s.cfg.Jobs.Get(ownerFrom(r).ID, r.PathValue("id")); err == nil {
			writeJSON(w, http.StatusOK, j)
			return
		}
	}
	apiError(w, http.StatusNotFound, "This job is no longer in the list.")
}

func (s *Server) cancelJob(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Jobs == nil || s.cfg.Jobs.Cancel(ownerFrom(r).ID, r.PathValue("id")) != nil {
		apiError(w, http.StatusNotFound, "This job is no longer in the list.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
