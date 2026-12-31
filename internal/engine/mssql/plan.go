package mssql

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"

	"godbmanager/internal/engine"
)

// Maintenance plans (ADR-0019 §3). A subplan is a job of SQL Server Agent,
// and the plan is kept nowhere else: the first line of each step says what
// it was made from, with a checksum that shows a change made by hand.

// planCategory is not agentCategory: Clean Up deletes the jobs of that one.
const planCategory = "GODBManager plan"

const stepMark = "-- GODBManager plan 1 "

var _ engine.Planner = (*server)(nil)

// stepHead is the first line of a step.
type stepHead struct {
	Plan    string       `json:"plan"`
	Name    string       `json:"name"`
	N       int          `json:"n"` // the place of the subplan in the plan
	Subplan string       `json:"subplan"`
	GoOn    bool         `json:"goOn,omitempty"`
	Task    *engine.Task `json:"task,omitempty"` // nil: the last step, which only gives the result
}

func stepSum(head, script string) string {
	sum := sha256.Sum256([]byte(head + "\n" + strings.TrimSpace(strings.ReplaceAll(script, "\r\n", "\n"))))
	return hex.EncodeToString(sum[:8])
}

func stepCommand(x stepHead, script string) (string, error) {
	b, err := json.Marshal(x)
	if err != nil {
		return "", err
	}
	return stepMark + stepSum(string(b), script) + " " + string(b) + "\n" + script, nil
}

// readStep reads the head of a step; changed when the step is not as it was
// written. nil is a step from elsewhere.
func readStep(command string) (x *stepHead, changed bool) {
	first, script, _ := strings.Cut(strings.ReplaceAll(command, "\r\n", "\n"), "\n")
	rest, ok := strings.CutPrefix(strings.TrimRight(first, " "), stepMark)
	if !ok {
		return nil, true
	}
	sum, head, _ := strings.Cut(rest, " ")
	x = &stepHead{}
	if json.Unmarshal([]byte(head), x) != nil || !isGUID.MatchString(x.Plan) {
		return nil, true
	}
	return x, sum != stepSum(head, script)
}

var taskTitles = map[string]string{
	engine.TaskCheckDB: "Check Database Integrity",
	engine.TaskBackup:  "Back Up Databases",
	engine.TaskIndexes: "Maintain Indexes and Statistics",
	engine.TaskCleanup: "Clean Up Backup Files and History",
}

func taskTitle(t engine.Task) string {
	if t.Kind == engine.TaskSQL && t.SQL != nil {
		return t.SQL.Name
	}
	return taskTitles[t.Kind]
}

// resultScript is the last step of a subplan that goes on after a failure.
// Without it the job would succeed when only its last step did.
const resultScript = `DECLARE @job uniqueidentifier = CONVERT(uniqueidentifier, $(ESCAPE_NONE(JOBID))), @start datetime, @failed nvarchar(1000) = N'';
SELECT TOP (1) @start = CONVERT(datetime, CONVERT(varchar(19), start_execution_date, 120), 120)
  FROM msdb.dbo.sysjobactivity WHERE job_id = @job AND start_execution_date IS NOT NULL ORDER BY session_id DESC, start_execution_date DESC;
SELECT @failed += N', ' + step_name
  FROM msdb.dbo.sysjobhistory
 WHERE job_id = @job AND step_id > 0 AND run_status = 0 AND msdb.dbo.agent_datetime(run_date, run_time) >= @start
 ORDER BY step_id;
IF @failed <> N''
BEGIN
    SET @failed = STUFF(@failed, 1, 2, N'');
    RAISERROR(N'Failed: %s', 16, 1, @failed);
END
ELSE
    RAISERROR(N'All steps succeeded.', 0, 1);
`

type planStep struct{ name, command string }

// planSteps writes the steps of a subplan.
func planSteps(p engine.Plan, n int) ([]planStep, error) {
	sub := p.Subplans[n]
	var out []planStep
	add := func(name string, task *engine.Task, script string) error {
		c, err := stepCommand(stepHead{Plan: p.ID, Name: p.Name, N: n, Subplan: sub.Name, GoOn: sub.GoOn, Task: task}, script)
		out = append(out, planStep{strconv.Itoa(len(out)+1) + ". " + name, c})
		return err
	}
	for i := range sub.Steps {
		t := sub.Steps[i]
		script, err := taskScript(t)
		if err != nil {
			return nil, fmt.Errorf("%s, step %d (%s): %w", sub.Name, i+1, taskTitle(t), err)
		}
		if err := add(taskTitle(t), &t, script); err != nil {
			return nil, err
		}
		if strings.Contains(out[i].command, "$(") {
			return nil, fmt.Errorf("%s, step %d: SQL Server Agent reads $( as the start of a token, and this step has it, in a name or in its text.", sub.Name, i+1)
		}
	}
	if sub.GoOn {
		return out, add("Result", nil, resultScript)
	}
	return out, nil
}

// ---- schedules ----

func clock(s string) (int, bool) {
	if len(s) != 5 || s[2] != ':' {
		return 0, false
	}
	h, e1 := strconv.Atoi(s[:2])
	m, e2 := strconv.Atoi(s[3:])
	return h*10000 + m*100, e1 == nil && e2 == nil && h >= 0 && h < 24 && m >= 0 && m < 60
}

// scheduleArgs are the arguments of sp_add_jobschedule.
func scheduleArgs(x engine.Schedule) (string, error) {
	start, ok := clock(x.Time)
	if !ok {
		return "", errors.New("Enter the time of the schedule.")
	}
	if x.Every < 1 || x.Every > 100 {
		return "", errors.New("The schedule must repeat every 1 to 100 days, weeks or months.")
	}
	a := ""
	switch x.Kind {
	case engine.ScheduleDaily:
		a = fmt.Sprintf("@freq_type = 4, @freq_interval = %d", x.Every)
	case engine.ScheduleWeekly:
		mask := 0
		for _, d := range x.Days {
			if d < 0 || d > 6 {
				return "", errors.New("A day of the week is not valid.")
			}
			mask |= 1 << d
		}
		if mask == 0 {
			return "", errors.New("Choose at least one day of the week.")
		}
		a = fmt.Sprintf("@freq_type = 8, @freq_interval = %d, @freq_recurrence_factor = %d", mask, x.Every)
	case engine.ScheduleMonthly:
		switch {
		case x.Day == 0: // the last day; Agent leaves out the months that have no day 31
			a = fmt.Sprintf("@freq_type = 32, @freq_interval = 8, @freq_relative_interval = 16, @freq_recurrence_factor = %d", x.Every)
		case x.Day >= 1 && x.Day <= 28:
			a = fmt.Sprintf("@freq_type = 16, @freq_interval = %d, @freq_recurrence_factor = %d", x.Day, x.Every)
		default:
			return "", errors.New("Choose a day from 1 to 28, or the last day of the month.")
		}
	default:
		return "", errors.New("Choose the schedule.")
	}
	end := 235959
	switch {
	case x.Repeat == 0:
		a += ", @freq_subday_type = 1, @freq_subday_interval = 0"
	case x.Repeat >= 1 && x.Repeat < 60:
		a += fmt.Sprintf(", @freq_subday_type = 4, @freq_subday_interval = %d", x.Repeat)
	case x.Repeat%60 == 0 && x.Repeat > 0 && x.Repeat <= 720:
		a += fmt.Sprintf(", @freq_subday_type = 8, @freq_subday_interval = %d", x.Repeat/60)
	default:
		return "", errors.New("The time between runs is not valid.")
	}
	if x.Repeat > 0 && x.Until != "" {
		if end, ok = clock(x.Until); !ok || end <= start {
			return "", errors.New("The end time of the schedule must be after its start time.")
		}
	}
	return a + fmt.Sprintf(", @active_start_time = %d, @active_end_time = %d", start, end), nil
}

// agentSchedule is a row of sysschedules.
type agentSchedule struct {
	id, version, kind, interval, subType, subInterval, relative, factor, start, end int
	plain                                                                           bool // enabled, and without limits on the dates
}

func readSchedule(list []agentSchedule) engine.Schedule {
	custom := engine.Schedule{Kind: engine.ScheduleCustom}
	if len(list) == 0 {
		return engine.Schedule{Kind: engine.ScheduleManual}
	}
	s := list[0]
	if len(list) > 1 || !s.plain || s.start%100 != 0 {
		return custom
	}
	hhmm := func(n int) string { return fmt.Sprintf("%02d:%02d", n/10000, n/100%100) }
	x := engine.Schedule{Every: s.factor, Time: hhmm(s.start)}
	switch {
	case s.kind == 4:
		x.Kind, x.Every = engine.ScheduleDaily, s.interval
	case s.kind == 8:
		x.Kind = engine.ScheduleWeekly
		for d := range 7 {
			if s.interval&(1<<d) != 0 {
				x.Days = append(x.Days, d)
			}
		}
	case s.kind == 16 && s.interval <= 28:
		x.Kind, x.Day = engine.ScheduleMonthly, s.interval
	case s.kind == 32 && s.interval == 8 && s.relative == 16:
		x.Kind = engine.ScheduleMonthly
	default:
		return custom
	}
	switch s.subType {
	case 1:
	case 4:
		x.Repeat = s.subInterval
	case 8:
		x.Repeat = s.subInterval * 60
	default:
		return custom
	}
	if x.Repeat > 0 && s.end != 235959 {
		if s.end%100 != 0 {
			return custom
		}
		x.Until = hhmm(s.end)
	}
	if _, err := scheduleArgs(x); err != nil {
		return custom
	}
	return x
}

func sameSchedule(a, b engine.Schedule) bool {
	norm := func(x engine.Schedule) string {
		x.Days = slices.Clone(x.Days)
		sort.Ints(x.Days)
		if x.Repeat == 0 {
			x.Until = ""
		}
		if x.Kind == engine.ScheduleManual || x.Kind == engine.ScheduleCustom {
			x = engine.Schedule{Kind: x.Kind}
		}
		b, _ := json.Marshal(x)
		return string(b)
	}
	return norm(a) == norm(b)
}

// ---- reading ----

type planJob struct {
	id, name  string
	enabled   bool
	version   int
	running   bool
	operator  string // who gets a mail
	level     int    // when: 2 is on failure
	steps     []string
	schedules []agentSchedule
	head      *stepHead // of the first step that has one
}

// planJobs reads the jobs of all plans, by plan and in the order of the
// subplans.
func (s *server) planJobs(ctx context.Context) (map[string][]*planJob, error) {
	byID := map[string]*planJob{}
	err := s.each(ctx, "", `SELECT LOWER(CONVERT(varchar(36), j.job_id)), j.name, j.enabled, j.version_number,
       CAST(CASE WHEN EXISTS (SELECT 1 FROM msdb.dbo.sysjobactivity AS a
                               WHERE a.job_id = j.job_id AND a.session_id = (SELECT MAX(session_id) FROM msdb.dbo.syssessions)
                                 AND a.start_execution_date IS NOT NULL AND a.stop_execution_date IS NULL) THEN 1 ELSE 0 END AS bit),
       COALESCE(o.name, N''), CASE WHEN o.name IS NULL THEN 0 ELSE j.notify_level_email END
  FROM msdb.dbo.sysjobs AS j
  LEFT JOIN msdb.dbo.sysoperators AS o ON o.id = j.notify_email_operator_id
  JOIN msdb.dbo.syscategories AS c ON c.category_id = j.category_id
 WHERE c.name = @p1`, []any{planCategory}, func(scan func(...any) error) error {
		j := &planJob{}
		err := scan(&j.id, &j.name, &j.enabled, &j.version, &j.running, &j.operator, &j.level)
		byID[j.id] = j
		return err
	})
	if err != nil || len(byID) == 0 {
		return nil, err
	}
	const ofPlans = `FROM msdb.dbo.sysjobs AS j
  JOIN msdb.dbo.syscategories AS c ON c.category_id = j.category_id AND c.name = @p1
`
	err = s.each(ctx, "", `SELECT LOWER(CONVERT(varchar(36), j.job_id)), COALESCE(t.command, N'') `+ofPlans+`  JOIN msdb.dbo.sysjobsteps AS t ON t.job_id = j.job_id
 ORDER BY j.job_id, t.step_id`, []any{planCategory}, func(scan func(...any) error) error {
		var id, command string
		if err := scan(&id, &command); err != nil {
			return err
		}
		if j := byID[id]; j != nil {
			j.steps = append(j.steps, command)
			if x, _ := readStep(command); x != nil && j.head == nil {
				j.head = x
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	err = s.each(ctx, "", `SELECT LOWER(CONVERT(varchar(36), j.job_id)), s.schedule_id, s.version_number, s.freq_type, s.freq_interval, s.freq_subday_type, s.freq_subday_interval,
       s.freq_relative_interval, s.freq_recurrence_factor, s.active_start_time, s.active_end_time,
       CAST(CASE WHEN s.enabled = 1 AND s.active_end_date = 99991231 AND s.active_start_date <= CONVERT(int, CONVERT(char(8), GETDATE(), 112)) THEN 1 ELSE 0 END AS bit)
  `+ofPlans+`  JOIN msdb.dbo.sysjobschedules AS x ON x.job_id = j.job_id
  JOIN msdb.dbo.sysschedules AS s ON s.schedule_id = x.schedule_id
 ORDER BY j.job_id, s.schedule_id`, []any{planCategory}, func(scan func(...any) error) error {
		var id string
		var x agentSchedule
		if err := scan(&id, &x.id, &x.version, &x.kind, &x.interval, &x.subType, &x.subInterval, &x.relative, &x.factor, &x.start, &x.end, &x.plain); err != nil {
			return err
		}
		if j := byID[id]; j != nil {
			j.schedules = append(j.schedules, x)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	out := map[string][]*planJob{}
	for _, j := range byID {
		if j.head != nil {
			id := strings.ToLower(j.head.Plan)
			out[id] = append(out[id], j)
		}
	}
	for _, list := range out {
		sort.Slice(list, func(a, b int) bool {
			if list[a].head.N != list[b].head.N {
				return list[a].head.N < list[b].head.N
			}
			return list[a].id < list[b].id
		})
	}
	return out, nil
}

// planRev changes when anybody changes a job of the plan.
func planRev(list []*planJob) string {
	if len(list) == 0 {
		return ""
	}
	h := sha256.New()
	for _, j := range list {
		fmt.Fprintln(h, j.id, j.name, j.enabled, j.version, j.operator, j.level, j.schedules, len(j.steps))
		for _, c := range j.steps {
			fmt.Fprintf(h, "%d %s\n", len(c), c)
		}
	}
	return hex.EncodeToString(h.Sum(nil)[:8])
}

// Plans implements engine.Planner.
func (s *server) Plans(ctx context.Context) ([]engine.PlanInfo, error) {
	all, err := s.planJobs(ctx)
	if err != nil {
		return nil, err
	}
	var out []engine.PlanInfo
	for id, list := range all {
		x := engine.PlanInfo{ID: id, Name: list[0].head.Name, Total: len(list)}
		for _, j := range list {
			if j.enabled {
				x.Enabled++
			}
		}
		out = append(out, x)
	}
	sort.Slice(out, func(a, b int) bool {
		if x, y := strings.ToLower(out[a].Name), strings.ToLower(out[b].Name); x != y {
			return x < y
		}
		return out[a].ID < out[b].ID
	})
	return out, nil
}

var errNoPlan = errors.New("This plan is no longer on the server.")

func (s *server) jobsOfPlan(ctx context.Context, id string) ([]*planJob, error) {
	all, err := s.planJobs(ctx)
	return all[strings.ToLower(id)], err
}

// Plan implements engine.Planner.
func (s *server) Plan(ctx context.Context, id string) (*engine.Plan, error) {
	list, err := s.jobsOfPlan(ctx, id)
	if err != nil {
		return nil, err
	}
	if len(list) == 0 {
		return nil, errNoPlan
	}
	return planOf(list), nil
}

func planOf(list []*planJob) *engine.Plan {
	p := &engine.Plan{ID: strings.ToLower(list[0].head.Plan), Name: list[0].head.Name, Rev: planRev(list)}
	// One operator for the whole plan, for failures.
	if first := list[0]; first.level > 0 {
		p.Notify = first.operator
	}
	for _, j := range list {
		if j.operator != list[0].operator || j.level != list[0].level || j.level != 0 && j.level != 2 {
			p.Problems = append(p.Problems, "Who gets a mail, and when, was changed in the jobs.")
			break
		}
	}
	for _, j := range list {
		sub := engine.Subplan{JobID: j.id, Name: j.head.Subplan, Enabled: j.enabled, GoOn: j.head.GoOn, Schedule: readSchedule(j.schedules), Steps: []engine.Task{}}
		for i, c := range j.steps {
			x, changed := readStep(c)
			if x == nil {
				p.Problems = append(p.Problems, fmt.Sprintf("%s: step %d was not made here and is not shown.", sub.Name, i+1))
				continue
			}
			if changed {
				p.Problems = append(p.Problems, fmt.Sprintf("%s: the script of step %d was changed by hand.", sub.Name, i+1))
			}
			if x.Task != nil {
				sub.Steps = append(sub.Steps, *x.Task)
			}
		}
		p.Subplans = append(p.Subplans, sub)
	}
	return p
}

// ---- writing ----

func checkPlan(p engine.Plan) error {
	good := func(s string, max int) bool {
		return s != "" && s == strings.TrimSpace(s) && len([]rune(s)) <= max && !strings.ContainsFunc(s, func(r rune) bool { return r < ' ' })
	}
	switch {
	case !isGUID.MatchString(p.ID):
		return errors.New("malformed plan")
	case !good(p.Name, 60):
		return errors.New("Enter a name for the plan, of up to 60 characters.")
	case len(p.Subplans) == 0:
		return errors.New("A plan needs at least one subplan.")
	case len(p.Subplans) > 50:
		return errors.New("A plan can have up to 50 subplans.")
	}
	seen := map[string]bool{}
	for _, x := range p.Subplans {
		key := strings.ToLower(x.Name)
		switch {
		case !good(x.Name, 60):
			return errors.New("Enter a name for each subplan, of up to 60 characters.")
		case seen[key]:
			return fmt.Errorf("Two subplans have the name %s.", x.Name)
		case len(x.Steps) == 0:
			return fmt.Errorf("%s: add at least one step.", x.Name)
		case len(x.Steps) > 50:
			return fmt.Errorf("%s: a subplan can have up to 50 steps.", x.Name)
		}
		seen[key] = true
	}
	return nil
}

// PlanScript implements engine.Planner.
func (s *server) PlanScript(ctx context.Context, p engine.Plan) (string, error) {
	list, err := s.jobsOfPlan(ctx, p.ID)
	if err != nil {
		return "", err
	}
	return planScript(p, list)
}

func planScript(p engine.Plan, now []*planJob) (string, error) {
	p.ID = strings.ToLower(p.ID)
	if err := checkPlan(p); err != nil {
		return "", err
	}
	if p.Rev != planRev(now) {
		if len(now) == 0 {
			return "", errNoPlan
		}
		return "", errors.New("The plan was changed on the server after it was opened here. Reload it first.")
	}
	old := map[string]*planJob{}
	for _, j := range now {
		old[j.id] = j
	}
	var w strings.Builder
	fmt.Fprintf(&w, `-- Maintenance plan %s
SET NOCOUNT ON;
DECLARE @job uniqueidentifier, @schedule int, @owner sysname = SUSER_SNAME(0x01); -- a plan must not stop when a login is dropped
BEGIN TRY
BEGIN TRANSACTION;
IF NOT EXISTS (SELECT 1 FROM msdb.dbo.syscategories WHERE category_class = 1 AND name = %[2]s)
    EXEC msdb.dbo.sp_add_category @class = N'JOB', @type = N'LOCAL', @name = %[2]s;
`, p.Name, nstr(planCategory))
	keep := map[string]bool{}
	for _, x := range p.Subplans {
		if x.JobID != "" {
			id := strings.ToLower(x.JobID)
			if old[id] == nil || keep[id] {
				return "", fmt.Errorf("%s: its job is no longer on the server.", x.Name)
			}
			keep[id] = true
		}
	}
	for _, j := range now { // first, so that their names are free
		if !keep[j.id] {
			fmt.Fprintf(&w, "\n-- Removed: %s\nEXEC msdb.dbo.sp_delete_job @job_id = %s;\n", oneLine(j.name), nstr(j.id))
		}
	}
	// A name that one job gives up and another takes must be free by then.
	for _, x := range p.Subplans {
		job := old[strings.ToLower(x.JobID)]
		if job == nil || strings.EqualFold(job.name, p.Name+"."+x.Name) {
			continue
		}
		for _, o := range p.Subplans {
			if strings.EqualFold(job.name, p.Name+"."+o.Name) {
				fmt.Fprintf(&w, "EXEC msdb.dbo.sp_update_job @job_id = %s, @new_name = %s; -- for now: another subplan takes its name\n", nstr(job.id), nstr("GODBManager "+job.id))
				break
			}
		}
	}
	for n, x := range p.Subplans {
		steps, err := planSteps(p, n)
		if err != nil {
			return "", err
		}
		name := p.Name + "." + x.Name
		enabled := "0"
		if x.Enabled {
			enabled = "1"
		}
		const about = "Subplan of a maintenance plan made with GODBManager. Change it there: Management, Maintenance Plans."
		job := old[strings.ToLower(x.JobID)]
		before := engine.Schedule{Kind: engine.ScheduleManual}
		notify := "@notify_level_email = 0, @notify_email_operator_name = N''"
		if p.Notify != "" {
			notify = "@notify_level_email = 2, @notify_email_operator_name = " + nstr(p.Notify)
		}
		fmt.Fprintf(&w, "\n-- Subplan %s\n", x.Name)
		if job == nil {
			fmt.Fprintf(&w, `SET @job = NULL;
EXEC msdb.dbo.sp_add_job @job_name = %s, @enabled = %s, @description = %s,
     @category_name = %s, @owner_login_name = @owner,
     @notify_level_eventlog = 2, -- a failure goes to the event log
     %s,
     @job_id = @job OUTPUT;
EXEC msdb.dbo.sp_add_jobserver @job_id = @job, @server_name = N'(local)';
`, nstr(name), enabled, nstr(about), nstr(planCategory), notify)
		} else {
			before = readSchedule(job.schedules)
			fmt.Fprintf(&w, "SET @job = %s;\nEXEC msdb.dbo.sp_update_job @job_id = @job, @enabled = %s,\n     %s", nstr(job.id), enabled, notify)
			if name != job.name {
				w.WriteString(", @new_name = " + nstr(name))
			}
			w.WriteString(";\nEXEC msdb.dbo.sp_delete_jobstep @job_id = @job, @step_id = 0; -- all of them\n")
		}
		for i, st := range steps {
			success, fail := 3, 2 // the next step; the job fails
			if x.GoOn {
				fail = 3
			}
			if i == len(steps)-1 {
				success, fail = 1, 2
			}
			fmt.Fprintf(&w, `EXEC msdb.dbo.sp_add_jobstep @job_id = @job, @step_name = %s, @subsystem = N'TSQL', @database_name = N'master',
     @on_success_action = %d, @on_fail_action = %d, @flags = 12,
     @command = %s;
`, nstr(st.name), success, fail, nstr(st.command))
		}
		w.WriteString("EXEC msdb.dbo.sp_update_job @job_id = @job, @start_step_id = 1;\n")
		if x.Schedule.Kind == engine.ScheduleCustom && before.Kind != engine.ScheduleCustom {
			return "", fmt.Errorf("%s: choose the schedule.", x.Name)
		}
		if sameSchedule(before, x.Schedule) {
			continue
		}
		if job != nil && len(job.schedules) > 0 {
			w.WriteString(`WHILE 1 = 1
BEGIN
    SET @schedule = (SELECT TOP (1) schedule_id FROM msdb.dbo.sysjobschedules WHERE job_id = @job);
    IF @schedule IS NULL BREAK;
    EXEC msdb.dbo.sp_detach_schedule @job_id = @job, @schedule_id = @schedule, @delete_unused_schedule = 1;
END;
`)
		}
		if x.Schedule.Kind != engine.ScheduleManual {
			a, err := scheduleArgs(x.Schedule)
			if err != nil {
				return "", fmt.Errorf("%s: %w", x.Name, err)
			}
			fmt.Fprintf(&w, "EXEC msdb.dbo.sp_add_jobschedule @job_id = @job, @name = %s, @enabled = 1,\n     %s;\n", nstr(name), a)
		}
	}
	w.WriteString("\nCOMMIT;\nEND TRY\nBEGIN CATCH\n    IF @@TRANCOUNT > 0 ROLLBACK;\n    THROW;\nEND CATCH;\n")
	return w.String(), nil
}

// oneLine keeps a name inside a comment.
func oneLine(s string) string {
	return strings.Map(func(r rune) rune {
		if r < ' ' {
			return ' '
		}
		return r
	}, s)
}

func notRunning(list []*planJob) error {
	for _, j := range list {
		if j.running {
			return fmt.Errorf("%s is running. Wait until it ends, or stop it in Jobs.", j.name)
		}
	}
	return nil
}

// SavePlan implements engine.Planner.
func (s *server) SavePlan(ctx context.Context, p engine.Plan, script string) error {
	list, err := s.jobsOfPlan(ctx, p.ID)
	if err != nil {
		return err
	}
	now, err := planScript(p, list)
	if err != nil {
		return err
	}
	if now != script {
		return errors.New("The script is not the one that was shown. Look at it again.")
	}
	if err := notRunning(list); err != nil {
		return err
	}
	return s.runPlanScript(ctx, script)
}

func (s *server) runPlanScript(ctx context.Context, script string) error {
	c, err := s.meta.Conn(ctx)
	if err != nil {
		return serverError(err)
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, script); err != nil {
		c.ExecContext(context.WithoutCancel(ctx), "IF @@TRANCOUNT > 0 ROLLBACK")
		return serverError(err)
	}
	return nil
}

// DeletePlan implements engine.Planner.
func (s *server) DeletePlan(ctx context.Context, id string) error {
	list, err := s.jobsOfPlan(ctx, id)
	if err != nil {
		return err
	}
	if len(list) == 0 {
		return errNoPlan
	}
	if err := notRunning(list); err != nil {
		return err
	}
	var w strings.Builder
	w.WriteString("BEGIN TRY\nBEGIN TRANSACTION;\n")
	for _, j := range list {
		w.WriteString("EXEC msdb.dbo.sp_delete_job @job_id = " + nstr(j.id) + ";\n")
	}
	w.WriteString("COMMIT;\nEND TRY\nBEGIN CATCH\n    IF @@TRANCOUNT > 0 ROLLBACK;\n    THROW;\nEND CATCH;")
	return s.runPlanScript(ctx, w.String())
}

// StartPlanJob implements engine.Planner. It waits until Agent has started
// the job, so that a list read next has this run and not the one before.
func (s *server) StartPlanJob(ctx context.Context, jobID string) error {
	all, err := s.planJobs(ctx)
	if err != nil {
		return err
	}
	var job *planJob
	for _, list := range all {
		for _, j := range list {
			if j.id == strings.ToLower(jobID) {
				job = j
			}
		}
	}
	if job == nil {
		return errNoAgentTask
	}
	if err := notRunning([]*planJob{job}); err != nil {
		return err
	}
	return s.startJob(ctx, job.id)
}

func (s *server) startJob(ctx context.Context, id string) error {
	var started sql.NullBool
	err := s.meta.QueryRowContext(ctx, `SET NOCOUNT ON;
DECLARE @id uniqueidentifier = CONVERT(uniqueidentifier, @p1), @n int = 0,
        @last datetime = (SELECT MAX(start_execution_date) FROM msdb.dbo.sysjobactivity WHERE job_id = CONVERT(uniqueidentifier, @p1));
EXEC msdb.dbo.sp_start_job @job_id = @id, @output_flag = 0;
WHILE @n < 75 AND NOT EXISTS (SELECT 1 FROM msdb.dbo.sysjobactivity WHERE job_id = @id AND start_execution_date > COALESCE(@last, 0))
BEGIN
    WAITFOR DELAY '00:00:00.200';
    SET @n += 1;
END;
SELECT CAST(CASE WHEN @n < 75 THEN 1 ELSE 0 END AS bit)`, id).Scan(&started)
	return serverErrorOrNil(err)
}
