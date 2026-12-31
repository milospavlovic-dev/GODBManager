package mssql

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"slices"
	"strings"

	"godbmanager/internal/engine"
)

// Jobs of SQL Server Agent (ADR-0023).

var _ engine.JobKeeper = (*server)(nil)

var errPlanJob = errors.New("This job belongs to a maintenance plan. Change it there: Management, Maintenance Plans.")

// jobStep is a step with everything that must survive when the steps are
// written again.
type jobStep struct {
	engine.JobStep
	params, dbUser, server, output                             string
	okCode, okAction, okStep, failStep, flags, priority, proxy int
}

// jobNow is a job as it is on the server.
type jobNow struct {
	engine.AgentJob
	plan      bool
	level     int // when the operator gets a mail
	start     int // the first step
	version   int
	schedules []agentSchedule
	steps     []jobStep
}

func (s *server) jobNow(ctx context.Context, id string) (*jobNow, error) {
	if !isGUID.MatchString(id) {
		return nil, errNoAgentTask
	}
	j := &jobNow{}
	err := s.meta.QueryRowContext(ctx, `SELECT LOWER(CONVERT(varchar(36), j.job_id)), j.name, CAST(j.enabled AS bit), COALESCE(j.description, N''), COALESCE(SUSER_SNAME(j.owner_sid), N''),
       COALESCE(o.name, N''), CASE WHEN o.name IS NULL THEN 0 ELSE j.notify_level_email END, j.start_step_id, j.version_number, CAST(CASE WHEN c.name = @p2 THEN 1 ELSE 0 END AS bit)
  FROM msdb.dbo.sysjobs AS j
  LEFT JOIN msdb.dbo.sysoperators AS o ON o.id = j.notify_email_operator_id
  LEFT JOIN msdb.dbo.syscategories AS c ON c.category_id = j.category_id
 WHERE j.job_id = CONVERT(uniqueidentifier, @p1)`, id, planCategory).Scan(&j.ID, &j.Name, &j.Enabled, &j.Description, &j.Owner, &j.Notify, &j.level, &j.start, &j.version, &j.plan)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errNoAgentTask
	}
	if err != nil {
		return nil, serverError(err)
	}
	if j.Description == "No description available." { // what Agent writes when there is none
		j.Description = ""
	}
	if j.level != 2 && j.level != 3 { // a mail only when it goes well is not a mail on failure
		j.Notify = ""
	}
	j.Steps = []engine.JobStep{}
	err = s.each(ctx, "", `SELECT step_id, step_name, subsystem, COALESCE(database_name, N''), COALESCE(command, N''), on_fail_action, retry_attempts, retry_interval,
       COALESCE(additional_parameters, N''), COALESCE(database_user_name, N''), COALESCE(server, N''), COALESCE(output_file_name, N''),
       cmdexec_success_code, on_success_action, on_success_step_id, on_fail_step_id, flags, os_run_priority, COALESCE(proxy_id, 0)
  FROM msdb.dbo.sysjobsteps WHERE job_id = CONVERT(uniqueidentifier, @p1) ORDER BY step_id`, []any{id}, func(scan func(...any) error) error {
		var x jobStep
		err := scan(&x.ID, &x.Name, &x.Subsystem, &x.Database, &x.Command, &x.OnFail, &x.Retries, &x.RetryWait,
			&x.params, &x.dbUser, &x.server, &x.output, &x.okCode, &x.okAction, &x.okStep, &x.failStep, &x.flags, &x.priority, &x.proxy)
		j.steps = append(j.steps, x)
		j.Steps = append(j.Steps, x.JobStep)
		j.Fixed = j.Fixed || x.okAction == engine.StepJumps || x.OnFail == engine.StepJumps
		return err
	})
	if err != nil {
		return nil, err
	}
	j.Fixed = j.Fixed || j.start > 1
	err = s.each(ctx, "", `SELECT s.schedule_id, s.version_number, s.freq_type, s.freq_interval, s.freq_subday_type, s.freq_subday_interval,
       s.freq_relative_interval, s.freq_recurrence_factor, s.active_start_time, s.active_end_time,
       CAST(CASE WHEN s.enabled = 1 AND s.active_end_date = 99991231 AND s.active_start_date <= CONVERT(int, CONVERT(char(8), GETDATE(), 112)) THEN 1 ELSE 0 END AS bit)
  FROM msdb.dbo.sysjobschedules AS x JOIN msdb.dbo.sysschedules AS s ON s.schedule_id = x.schedule_id
 WHERE x.job_id = CONVERT(uniqueidentifier, @p1) ORDER BY s.schedule_id`, []any{id}, func(scan func(...any) error) error {
		var x agentSchedule
		err := scan(&x.id, &x.version, &x.kind, &x.interval, &x.subType, &x.subInterval, &x.relative, &x.factor, &x.start, &x.end, &x.plain)
		j.schedules = append(j.schedules, x)
		return err
	})
	if err != nil {
		return nil, err
	}
	j.Schedule = readSchedule(j.schedules)
	h := sha256.New()
	fmt.Fprintf(h, "%q %d %d %d %v %+v", []string{j.ID, j.Name, j.Description, j.Owner, j.Notify}, j.level, j.version, j.start, j.Enabled, j.schedules)
	for _, x := range j.steps {
		fmt.Fprintf(h, "%#v", x)
	}
	j.Rev = hex.EncodeToString(h.Sum(nil)[:8])
	return j, nil
}

// jobToChange is a job that is not part of a plan.
func (s *server) jobToChange(ctx context.Context, id string) (*jobNow, error) {
	j, err := s.jobNow(ctx, id)
	if err == nil && j.plan {
		return nil, errPlanJob
	}
	return j, err
}

func (s *server) jobOwners(ctx context.Context) ([]string, error) {
	out := []string{}
	err := s.each(ctx, "", `SELECT name FROM sys.server_principals WHERE type IN ('S','U') AND name NOT LIKE N'##%' ORDER BY CASE WHEN sid = 0x01 THEN 0 ELSE 1 END, name`, nil, func(scan func(...any) error) error {
		var n string
		err := scan(&n)
		out = append(out, n)
		return err
	})
	return out, err
}

// AgentJob implements engine.JobKeeper. A new job belongs to sa, so that it
// does not stop when a login is deleted.
func (s *server) AgentJob(ctx context.Context, id string) (*engine.AgentJob, error) {
	owners, err := s.jobOwners(ctx)
	if err != nil {
		return nil, err
	}
	j := &jobNow{AgentJob: engine.AgentJob{Enabled: true, Schedule: engine.Schedule{Kind: engine.ScheduleManual}, Steps: []engine.JobStep{}}}
	if id != "" {
		if j, err = s.jobToChange(ctx, id); err != nil {
			return nil, err
		}
	} else if len(owners) > 0 {
		j.Owner = owners[0]
	}
	j.Owners = owners
	return &j.AgentJob, nil
}

// JobScript implements engine.JobKeeper.
func (s *server) JobScript(ctx context.Context, j engine.AgentJob) (string, error) {
	text, _, err := s.jobScript(ctx, j)
	return text, err
}

func (s *server) jobScript(ctx context.Context, j engine.AgentJob) (string, *jobNow, error) {
	var now *jobNow
	var err error
	if j.ID != "" {
		if now, err = s.jobToChange(ctx, j.ID); err != nil {
			return "", nil, err
		}
	}
	owners, err := s.jobOwners(ctx)
	if err != nil {
		return "", nil, err
	}
	var other int
	err = s.meta.QueryRowContext(ctx, `SELECT COUNT(*) FROM msdb.dbo.sysjobs WHERE name = @p1 AND LOWER(CONVERT(varchar(36), job_id)) <> @p2`, j.Name, strings.ToLower(j.ID)).Scan(&other)
	if err != nil {
		return "", nil, serverError(err)
	}
	if other > 0 {
		return "", nil, fmt.Errorf("There is a job with the name %s.", j.Name)
	}
	text, err := jobScript(j, now, owners)
	return text, now, err
}

func checkJob(j engine.AgentJob, now *jobNow, owners []string) error {
	if !goodName(j.Name) {
		return errors.New("Enter a name for the job.")
	}
	if len([]rune(j.Description)) > 512 {
		return errors.New("The description can have up to 512 characters.")
	}
	if (now == nil || j.Owner != now.Owner) && !slices.Contains(owners, j.Owner) {
		return errors.New("Choose the owner of the job.")
	}
	if len(j.Steps) == 0 {
		return errors.New("Add a step to the job.")
	}
	names := map[string]bool{}
	for i, x := range j.Steps {
		if !goodName(x.Name) {
			return fmt.Errorf("Enter a name for step %d.", i+1)
		}
		if k := strings.ToLower(x.Name); names[k] {
			return fmt.Errorf("Two steps have the name %s.", x.Name)
		} else {
			names[k] = true
		}
		switch {
		case strings.TrimSpace(x.Command) == "":
			return fmt.Errorf("Step %s has no command.", x.Name)
		case x.Subsystem == "TSQL" && x.Database == "":
			return fmt.Errorf("Choose the database of step %s.", x.Name)
		case x.Retries < 0 || x.Retries > 100 || x.RetryWait < 0 || x.RetryWait > 1440:
			return fmt.Errorf("Step %s: up to 100 retries, and up to 1440 minutes between them.", x.Name)
		case x.OnFail < engine.StepEndsWell || x.OnFail > engine.StepJumps:
			return fmt.Errorf("Step %s: choose what happens when it fails.", x.Name)
		}
	}
	return nil
}

func jobScript(j engine.AgentJob, now *jobNow, owners []string) (string, error) {
	if err := checkJob(j, now, owners); err != nil {
		return "", err
	}
	if now != nil && now.Rev != j.Rev {
		return "", errors.New("The job was changed on the server after it was opened here. Open it again.")
	}
	enabled := 0
	if j.Enabled {
		enabled = 1
	}
	var w strings.Builder
	add := func(format string, a ...any) { fmt.Fprintf(&w, format+";\n", a...) }
	if now == nil {
		mail := ""
		if j.Notify != "" {
			mail = ",\n     @notify_level_email = 2, @notify_email_operator_name = " + nstr(j.Notify)
		}
		add("EXEC msdb.dbo.sp_add_job @job_name = %s, @enabled = %d, @description = %s, @owner_login_name = %s,\n     @notify_level_eventlog = 2%s,\n     @job_id = @job OUTPUT", nstr(j.Name), enabled, nstr(j.Description), nstr(j.Owner), mail)
		add("EXEC msdb.dbo.sp_add_jobserver @job_id = @job, @server_name = N'(local)'")
	} else {
		var set []string
		if j.Name != now.Name {
			set = append(set, "@new_name = "+nstr(j.Name))
		}
		if j.Enabled != now.Enabled {
			set = append(set, fmt.Sprintf("@enabled = %d", enabled))
		}
		if j.Description != now.Description {
			set = append(set, "@description = "+nstr(j.Description))
		}
		if j.Owner != now.Owner {
			set = append(set, "@owner_login_name = "+nstr(j.Owner))
		}
		if j.Notify != now.Notify {
			level := 2
			if j.Notify == "" {
				level = 0
			}
			set = append(set, fmt.Sprintf("@notify_level_email = %d, @notify_email_operator_name = %s", level, nstr(j.Notify)))
		}
		if set != nil {
			add("EXEC msdb.dbo.sp_update_job @job_id = @job, %s", strings.Join(set, ", "))
		}
	}
	if err := writeSteps(&w, j, now); err != nil {
		return "", err
	}

	before := engine.Schedule{Kind: engine.ScheduleManual}
	if now != nil {
		before = now.Schedule
	}
	if j.Schedule.Kind == engine.ScheduleCustom && before.Kind != engine.ScheduleCustom {
		return "", errors.New("Choose the schedule.")
	}
	if !sameSchedule(before, j.Schedule) {
		if now != nil {
			for _, x := range now.schedules { // one that other jobs use stays for them
				add("EXEC msdb.dbo.sp_detach_schedule @job_id = @job, @schedule_id = %d, @delete_unused_schedule = 1", x.id)
			}
		}
		if j.Schedule.Kind != engine.ScheduleManual {
			a, err := scheduleArgs(j.Schedule)
			if err != nil {
				return "", err
			}
			add("EXEC msdb.dbo.sp_add_jobschedule @job_id = @job, @name = %s, @enabled = 1,\n     %s", nstr(j.Name), a)
		}
	}
	if w.Len() == 0 {
		return "", errNoChanges
	}
	job := ""
	if now != nil {
		job = " = " + nstr(now.ID)
	}
	return "-- Job " + oneLine(j.Name) + "\nSET NOCOUNT ON;\nDECLARE @job uniqueidentifier" + job + ";\nBEGIN TRY\nBEGIN TRANSACTION;\n" + w.String() +
		"COMMIT;\nEND TRY\nBEGIN CATCH\n    IF @@TRANCOUNT > 0 ROLLBACK;\n    THROW;\nEND CATCH;\n", nil
}

// writeSteps changes steps where they are; only when some were added, moved
// or removed are all of them written again.
func writeSteps(w *strings.Builder, j engine.AgentJob, now *jobNow) error {
	var old []jobStep
	if now != nil {
		old = now.steps
	}
	find := func(id int) *jobStep {
		for i := range old {
			if id != 0 && old[i].ID == id {
				return &old[i]
			}
		}
		return nil
	}
	same := len(old) == len(j.Steps)
	used := map[int]bool{}
	for i, x := range j.Steps {
		o := find(x.ID)
		if x.ID != 0 && (o == nil || used[x.ID]) {
			return fmt.Errorf("Step %s is no longer in the job.", x.Name)
		}
		used[x.ID] = x.ID != 0
		same = same && x.ID == i+1
		if o == nil && x.Subsystem != "TSQL" {
			return errors.New("Only T-SQL steps can be added.")
		}
		if o != nil && x.Subsystem != o.Subsystem {
			return errors.New("The kind of a step cannot be changed.")
		}
		if x.OnFail == engine.StepJumps && (o == nil || o.OnFail != engine.StepJumps) {
			return fmt.Errorf("Step %s: choose what happens when it fails.", x.Name)
		}
	}
	last := len(j.Steps) - 1
	if same {
		for i, x := range j.Steps {
			o := old[i]
			if i == last && x.OnFail == engine.StepGoesOn && o.OnFail != x.OnFail {
				x.OnFail = engine.StepEndsBad // there is no next one
			}
			var set []string
			if x.Name != o.Name {
				set = append(set, "@step_name = "+nstr(x.Name))
			}
			if x.Database != o.Database {
				set = append(set, "@database_name = "+nstr(x.Database))
			}
			if x.OnFail != o.OnFail {
				set = append(set, fmt.Sprintf("@on_fail_action = %d", x.OnFail))
			}
			if x.Retries != o.Retries || x.RetryWait != o.RetryWait {
				set = append(set, fmt.Sprintf("@retry_attempts = %d, @retry_interval = %d", x.Retries, x.RetryWait))
			}
			if x.Command != o.Command {
				set = append(set, "\n     @command = "+nstr(x.Command))
			}
			if set != nil {
				fmt.Fprintf(w, "EXEC msdb.dbo.sp_update_jobstep @job_id = @job, @step_id = %d, %s;\n", x.ID, strings.Join(set, ", "))
			}
		}
		return nil
	}
	if now != nil {
		if now.Fixed {
			return errors.New("The steps of this job jump to one another. They can be edited, but not added, moved or removed.")
		}
		w.WriteString("EXEC msdb.dbo.sp_delete_jobstep @job_id = @job, @step_id = 0; -- all of them, written again below\n")
	}
	for i, x := range j.Steps {
		st := jobStep{flags: 4, okAction: engine.StepGoesOn} // 4: what it prints goes to the history
		if o := find(x.ID); o != nil {
			st = *o
			if st.okAction == engine.StepEndsWell && o.ID == len(old) {
				st.okAction = engine.StepGoesOn // it was the last one
			}
		}
		if i == last {
			if st.okAction == engine.StepGoesOn {
				st.okAction = engine.StepEndsWell
			}
			if x.OnFail == engine.StepGoesOn {
				x.OnFail = engine.StepEndsBad
			}
		}
		fmt.Fprintf(w, "EXEC msdb.dbo.sp_add_jobstep @job_id = @job, @step_name = %s, @subsystem = %s", nstr(x.Name), nstr(x.Subsystem))
		for _, a := range []struct{ name, value string }{{"database_name", x.Database}, {"database_user_name", st.dbUser}, {"server", st.server}, {"additional_parameters", st.params}, {"output_file_name", st.output}} {
			if a.value != "" {
				fmt.Fprintf(w, ", @%s = %s", a.name, nstr(a.value))
			}
		}
		fmt.Fprintf(w, ",\n     @on_success_action = %d, @on_fail_action = %d, @retry_attempts = %d, @retry_interval = %d, @flags = %d", st.okAction, x.OnFail, x.Retries, x.RetryWait, st.flags)
		for _, a := range []struct {
			name  string
			value int
		}{{"cmdexec_success_code", st.okCode}, {"os_run_priority", st.priority}, {"proxy_id", st.proxy}} {
			if a.value != 0 {
				fmt.Fprintf(w, ", @%s = %d", a.name, a.value)
			}
		}
		fmt.Fprintf(w, ",\n     @command = %s;\n", nstr(x.Command))
	}
	w.WriteString("EXEC msdb.dbo.sp_update_job @job_id = @job, @start_step_id = 1;\n")
	return nil
}

func (s *server) jobRunning(ctx context.Context, id string) (bool, error) {
	var on bool
	err := s.meta.QueryRowContext(ctx, `SELECT CAST(CASE WHEN EXISTS (SELECT 1 FROM msdb.dbo.sysjobactivity AS a
 WHERE a.job_id = CONVERT(uniqueidentifier, @p1) AND a.session_id = (SELECT MAX(session_id) FROM msdb.dbo.syssessions)
   AND a.start_execution_date IS NOT NULL AND a.stop_execution_date IS NULL) THEN 1 ELSE 0 END AS bit)`, id).Scan(&on)
	return on, serverErrorOrNil(err)
}

func (s *server) jobIsIdle(ctx context.Context, id string) error {
	on, err := s.jobRunning(ctx, id)
	if err == nil && on {
		err = errors.New("The job is running. Wait until it ends, or stop it.")
	}
	return err
}

// SaveJob implements engine.JobKeeper.
func (s *server) SaveJob(ctx context.Context, j engine.AgentJob, script string) error {
	text, now, err := s.jobScript(ctx, j)
	if err != nil {
		return err
	}
	if text != script {
		return errNotShown
	}
	if now != nil {
		if err := s.jobIsIdle(ctx, now.ID); err != nil {
			return err
		}
	}
	return s.runPlanScript(ctx, script)
}

// DeleteJob implements engine.JobKeeper.
func (s *server) DeleteJob(ctx context.Context, id string) error {
	j, err := s.jobToChange(ctx, id)
	if err != nil {
		return err
	}
	if err := s.jobIsIdle(ctx, j.ID); err != nil {
		return err
	}
	return s.runPlanScript(ctx, "EXEC msdb.dbo.sp_delete_job @job_id = "+nstr(j.ID))
}

// EnableJob implements engine.JobKeeper.
func (s *server) EnableJob(ctx context.Context, id string, on bool) error {
	j, err := s.jobToChange(ctx, id)
	if err != nil {
		return err
	}
	n := 0
	if on {
		n = 1
	}
	return s.runPlanScript(ctx, fmt.Sprintf("EXEC msdb.dbo.sp_update_job @job_id = %s, @enabled = %d", nstr(j.ID), n))
}

// StartJob implements engine.JobKeeper.
func (s *server) StartJob(ctx context.Context, id string) error {
	j, err := s.jobNow(ctx, id)
	if err != nil {
		return err
	}
	if err := s.jobIsIdle(ctx, j.ID); err != nil {
		return err
	}
	return s.startJob(ctx, j.ID)
}

// StopJob implements engine.JobKeeper.
func (s *server) StopJob(ctx context.Context, id string) error {
	j, err := s.jobNow(ctx, id)
	if err != nil {
		return err
	}
	on, err := s.jobRunning(ctx, j.ID)
	if err != nil {
		return err
	}
	if !on {
		return errors.New("The job is not running.")
	}
	return s.runPlanScript(ctx, "EXEC msdb.dbo.sp_stop_job @job_id = "+nstr(j.ID))
}

// JobHistory implements engine.JobKeeper: the last runs, the newest first.
func (s *server) JobHistory(ctx context.Context, id string) ([]engine.JobRun, error) {
	j, err := s.jobNow(ctx, id)
	if err != nil {
		return nil, err
	}
	var rows []jobRow
	err = s.each(ctx, "", `SELECT TOP (1000) step_id, step_name, run_status, CONVERT(varchar(19), msdb.dbo.agent_datetime(run_date, run_time), 120), run_duration, COALESCE(message, N'')
  FROM msdb.dbo.sysjobhistory WHERE job_id = CONVERT(uniqueidentifier, @p1) AND run_date > 0 ORDER BY instance_id DESC`, []any{j.ID}, func(scan func(...any) error) error {
		var x jobRow
		err := scan(&x.step, &x.name, &x.status, &x.time, &x.duration, &x.message)
		rows = append(rows, x)
		return err
	})
	if err != nil {
		return nil, err
	}
	var running *engine.JobRun
	var start string
	var seconds int
	err = s.meta.QueryRowContext(ctx, `SELECT TOP (1) CONVERT(varchar(19), a.start_execution_date, 120), DATEDIFF(second, a.start_execution_date, GETDATE()) FROM msdb.dbo.sysjobactivity AS a
 WHERE a.job_id = CONVERT(uniqueidentifier, @p1) AND a.session_id = (SELECT MAX(session_id) FROM msdb.dbo.syssessions)
   AND a.start_execution_date IS NOT NULL AND a.stop_execution_date IS NULL`, j.ID).Scan(&start, &seconds)
	if err == nil {
		running = &engine.JobRun{Time: start, Seconds: seconds, State: "running"}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, serverError(err)
	}
	return jobRuns(rows, running), nil
}

type jobRow struct {
	step, status, duration int
	name, time, message    string
}

// jobRuns puts the rows of the history, the newest first, under their runs.
// Agent writes the row of a run (step 0) after the rows of its steps.
func jobRuns(rows []jobRow, running *engine.JobRun) []engine.JobRun {
	states := map[int]string{0: "failed", 1: "succeeded", 2: "retried", 3: "cancelled", 4: "running"}
	out := []engine.JobRun{}
	if running != nil {
		out = append(out, *running)
	}
	last := 0 // the step before this row in an interrupted run
	for _, x := range rows {
		r := engine.JobRun{Time: x.time, Seconds: x.duration/10000*3600 + x.duration/100%100*60 + x.duration%100, State: states[x.status], Message: x.message}
		if x.step == 0 {
			out = append(out, r)
			continue
		}
		// When Agent stops, or the server, a run gets no row of its own. Its
		// steps are older than the start of the run that came after it.
		run := func() *engine.JobRun { return &out[len(out)-1] }
		if len(out) == 0 || run().State != "interrupted" && x.time < run().Time || run().State == "interrupted" && x.step > last {
			out = append(out, engine.JobRun{State: "interrupted"})
		}
		if last = x.step; run().State == "interrupted" {
			run().Time = x.time // that of its first step
		}
		r.Name = fmt.Sprintf("%d. %s", x.step, x.name)
		run().Steps = append(run().Steps, r)
	}
	for i := range out {
		slices.Reverse(out[i].Steps)
	}
	return out
}
