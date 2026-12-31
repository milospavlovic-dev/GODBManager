package mssql

import (
	"context"
	"crypto/rand"
	"database/sql"
	_ "embed"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"godbmanager/internal/engine"
)

// Tasks as SQL Server Agent jobs (ADR-0019 §2): a job with one T-SQL step,
// started once. The job stays with its history until somebody deletes it.

//go:embed queries/agent_tasks.sql
var agentTasks string

// agentCategory tells our jobs from all others. Stop and Delete touch only
// jobs in it.
const agentCategory = "GODBManager task"

var _ engine.TaskAgent = (*server)(nil)

// AgentReady implements engine.TaskAgent.
func (s *server) AgentReady(ctx context.Context) (string, error) {
	var edition int
	var status sql.NullString
	err := s.meta.QueryRowContext(ctx, `SELECT CAST(SERVERPROPERTY('EngineEdition') AS int),
		(SELECT MAX(status_desc) FROM sys.dm_server_services WHERE servicename LIKE N'SQL Server Agent%')`).Scan(&edition, &status)
	if err != nil {
		return "", serverError(err)
	}
	switch {
	case edition == 4:
		return "This is SQL Server Express, which has no SQL Server Agent.", nil
	case edition == 5:
		return "Azure SQL Database has no SQL Server Agent.", nil
	case status.Valid && status.String != "Running":
		return "SQL Server Agent is not running on this server.", nil
	}
	return "", nil // an unknown state is not a reason: starting the job will tell
}

// AgentScript implements engine.TaskAgent.
func (*server) AgentScript(title, script string) (string, error) {
	b := make([]byte, 4)
	rand.Read(b)
	return agentScript(title, script, hex.EncodeToString(b))
}

func agentScript(title, script, unique string) (string, error) {
	if strings.Contains(script, "$(") {
		return "", errors.New("SQL Server Agent reads $( as the start of a token, and this script has it, probably in a database name. Run it with GODBManager instead.")
	}
	name := "GODBManager: " + title
	if r := []rune(name); len(r) > 115 {
		name = string(r[:114]) + "…"
	}
	if r := []rune(title); len(r) > 500 {
		title = string(r[:500])
	}
	return fmt.Sprintf(`SET XACT_ABORT ON;
DECLARE @job uniqueidentifier;
BEGIN TRANSACTION;
IF NOT EXISTS (SELECT 1 FROM msdb.dbo.syscategories WHERE category_class = 1 AND name = %[1]s)
    EXEC msdb.dbo.sp_add_category @class = N'JOB', @type = N'LOCAL', @name = %[1]s;
EXEC msdb.dbo.sp_add_job @job_name = %[2]s, @description = %[3]s,
     @category_name = %[1]s,
     @notify_level_eventlog = 2, -- a failure goes to the event log
     @job_id = @job OUTPUT;
EXEC msdb.dbo.sp_add_jobstep @job_id = @job, @step_name = N'Task', @subsystem = N'TSQL', @database_name = N'master',
     @flags = 12, -- the whole output goes to a table, and its beginning to the history
     @command = %[4]s;
EXEC msdb.dbo.sp_add_jobserver @job_id = @job, @server_name = N'(local)';
COMMIT;
BEGIN TRY
    EXEC msdb.dbo.sp_start_job @job_id = @job, @output_flag = 0;
END TRY
BEGIN CATCH
    EXEC msdb.dbo.sp_delete_job @job_id = @job; -- it would wait in the list for good
    THROW;
END CATCH;
SELECT LOWER(CONVERT(varchar(36), @job));
`, nstr(agentCategory), nstr(name+" "+unique), nstr(title), nstr(script)), nil
}

// StartAgentTask implements engine.TaskAgent.
func (s *server) StartAgentTask(ctx context.Context, title, script string) (string, error) {
	text, err := s.AgentScript(title, script)
	if err != nil {
		return "", err
	}
	return s.startAgentScript(ctx, text)
}

func (s *server) startAgentScript(ctx context.Context, text string) (string, error) {
	c, err := s.meta.Conn(ctx)
	if err != nil {
		return "", serverError(err)
	}
	defer c.Close()
	var id string
	if err := c.QueryRowContext(ctx, text).Scan(&id); err != nil {
		c.ExecContext(ctx, "IF @@TRANCOUNT > 0 ROLLBACK")
		return "", serverError(err)
	}
	return id, nil
}

func (s *server) agentTasks(ctx context.Context, id any) ([]engine.AgentTask, error) {
	out := []engine.AgentTask{}
	err := s.each(ctx, "", namesPrefix+agentTasks, []any{agentCategory, id, planCategory}, func(scan func(...any) error) error {
		var x engine.AgentTask
		err := scan(&x.ID, &x.Title, &x.Login, &x.State, &x.Created, &x.Started, &x.Ended, &x.Error, &x.Percent, &x.Phase, &x.Plan)
		switch x.State {
		case "failed":
		case "interrupted":
			x.Error = "SQL Server Agent stopped before the job ended."
		default:
			x.Error = ""
		}
		out = append(out, x)
		return err
	})
	return out, err
}

// AgentTasks implements engine.TaskAgent.
func (s *server) AgentTasks(ctx context.Context) ([]engine.AgentTask, error) {
	return s.agentTasks(ctx, nil)
}

var errNoAgentTask = errors.New("This job is no longer on the server.")

var isGUID = regexp.MustCompile(`^[0-9a-fA-F]{8}(-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}$`)

// AgentTask implements engine.TaskAgent.
func (s *server) AgentTask(ctx context.Context, id string) (*engine.AgentTask, error) {
	if !isGUID.MatchString(id) {
		return nil, errNoAgentTask
	}
	list, err := s.agentTasks(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errNoAgentTask
	}
	x := &list[0]
	// A step that the last run did not get to still has the log of an
	// earlier one.
	var scripts, logs []string
	err = s.each(ctx, "", `SELECT t.command, COALESCE(l.log, N'')
  FROM msdb.dbo.sysjobsteps AS t
 OUTER APPLY (SELECT MAX(a.start_execution_date) AS start FROM msdb.dbo.sysjobactivity AS a WHERE a.job_id = t.job_id) AS a
 OUTER APPLY (SELECT TOP (1) x.log FROM msdb.dbo.sysjobstepslogs AS x
               WHERE x.step_uid = t.step_uid AND x.date_modified >= DATEADD(second, -1, a.start) ORDER BY x.log_id DESC) AS l
 WHERE t.job_id = CONVERT(uniqueidentifier, @p1)
 ORDER BY t.step_id`, []any{id}, func(scan func(...any) error) error {
		var script, log string
		err := scan(&script, &log)
		scripts, logs = append(scripts, script), append(logs, log)
		return err
	})
	if err != nil {
		return nil, err
	}
	x.Script = strings.Join(scripts, "\nGO\n\n")
	x.Log = agentLog(strings.Join(logs, "\n"))
	if x.State == "failed" {
		for _, l := range x.Log { // the script ends with its summary
			if l.Error {
				x.Error = l.Text
			}
		}
	}
	return x, nil
}

var sqlState = regexp.MustCompile(` \[SQLSTATE ([0-9A-Z]{5})\]$`)

// agentLog reads the output of a T-SQL step. SQLSTATE 01000 is a message,
// whatever its severity says.
func agentLog(s string) []engine.AgentLog {
	var out []engine.AgentLog
	for _, l := range strings.Split(s, "\n") {
		l = strings.TrimSpace(l)
		if l == "" {
			continue
		}
		var x engine.AgentLog
		if m := sqlState.FindStringSubmatch(l); m != nil {
			x.Error = m[1] != "01000" && m[1] != "00000"
			l = l[:len(l)-len(m[0])]
		}
		x.Text = l
		out = append(out, x)
	}
	return out
}

// ours checks that a job is one of ours before it is changed.
func (s *server) ours(ctx context.Context, id string) (engine.AgentTask, error) {
	if !isGUID.MatchString(id) {
		return engine.AgentTask{}, errNoAgentTask
	}
	list, err := s.agentTasks(ctx, id)
	if err != nil {
		return engine.AgentTask{}, err
	}
	if len(list) == 0 {
		return engine.AgentTask{}, errNoAgentTask
	}
	return list[0], nil
}

// StopAgentTask implements engine.TaskAgent.
func (s *server) StopAgentTask(ctx context.Context, id string) error {
	if _, err := s.ours(ctx, id); err != nil {
		return err
	}
	_, err := s.meta.ExecContext(ctx, `DECLARE @id uniqueidentifier = CONVERT(uniqueidentifier, @p1); EXEC msdb.dbo.sp_stop_job @job_id = @id`, id)
	return serverErrorOrNil(err)
}

// DeleteAgentTask implements engine.TaskAgent.
func (s *server) DeleteAgentTask(ctx context.Context, id string) error {
	x, err := s.ours(ctx, id)
	if err != nil {
		return err
	}
	if x.Plan {
		return errors.New("This job belongs to a maintenance plan. Change or delete the plan.")
	}
	// A job that waits may be one that Agent was never asked to start.
	asked := x.State == "running"
	if x.State == "queued" {
		if err := s.meta.QueryRowContext(ctx, `SELECT CAST(COUNT(*) AS bit) FROM msdb.dbo.sysjobactivity
 WHERE job_id = CONVERT(uniqueidentifier, @p1) AND run_requested_date IS NOT NULL AND stop_execution_date IS NULL
   AND session_id = (SELECT MAX(session_id) FROM msdb.dbo.syssessions)`, id).Scan(&asked); err != nil {
			return serverError(err)
		}
	}
	if asked {
		return errors.New("The job has not ended. Stop it first.")
	}
	_, err = s.meta.ExecContext(ctx, `DECLARE @id uniqueidentifier = CONVERT(uniqueidentifier, @p1); EXEC msdb.dbo.sp_delete_job @job_id = @id`, id)
	return serverErrorOrNil(err)
}
