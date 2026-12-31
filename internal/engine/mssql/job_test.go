package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestJobScript(t *testing.T) {
	step := func(id int, name string, fail int) engine.JobStep {
		return engine.JobStep{ID: id, Name: name, Subsystem: "TSQL", Database: "master", Command: "SELECT '" + name + "'", OnFail: fail}
	}
	fresh := engine.AgentJob{Name: "O'job", Enabled: true, Owner: "sa", Schedule: engine.Schedule{Kind: "manual"}, Steps: []engine.JobStep{step(0, "a", 3), step(0, "b", 3)}}
	now := func(change func(*jobNow)) *jobNow {
		j := &jobNow{AgentJob: engine.AgentJob{ID: "11111111-1111-1111-1111-111111111111", Name: "old", Enabled: true, Owner: "gone", Rev: "r", Schedule: engine.Schedule{Kind: "manual"}},
			steps: []jobStep{{JobStep: step(1, "a", 2), okAction: 3, flags: 8, output: "/x"}, {JobStep: engine.JobStep{ID: 2, Name: "cmd", Subsystem: "CmdExec", Command: "ls", OnFail: 2}, okAction: 1, proxy: 7}}}
		if change != nil {
			change(j)
		}
		for _, x := range j.steps {
			j.Steps = append(j.Steps, x.JobStep)
		}
		return j
	}
	for name, c := range map[string]struct {
		now       *jobNow // nil is a new job
		change    func(*engine.AgentJob)
		want, not string // want "" is refused
	}{
		"new":              {want: "@job_name = N'O''job', @enabled = 1"},
		"new, last step":   {want: "@on_success_action = 1, @on_fail_action = 2"},
		"new, first step":  {want: "@on_success_action = 3, @on_fail_action = 3"},
		"no steps":         {change: func(j *engine.AgentJob) { j.Steps = nil }},
		"no owner":         {change: func(j *engine.AgentJob) { j.Owner = "nobody" }},
		"same step twice":  {change: func(j *engine.AgentJob) { j.Steps[1].Name = "A" }},
		"scheduled":        {change: func(j *engine.AgentJob) { j.Schedule = engine.Schedule{Kind: "daily", Every: 1, Time: "02:00"} }, want: "@freq_type = 4, @freq_interval = 1"},
		"mail":             {change: func(j *engine.AgentJob) { j.Notify = "ops" }, want: "@notify_level_email = 2, @notify_email_operator_name = N'ops'"},
		"nothing":          {now: now(nil)},
		"changed there":    {now: now(nil), change: func(j *engine.AgentJob) { j.Rev = "x"; j.Name = "n" }},
		"renamed":          {now: now(nil), change: func(j *engine.AgentJob) { j.Name = "n" }, want: "@job_id = @job, @new_name = N'n';\nCOMMIT", not: "jobstep"},
		"command":          {now: now(nil), change: func(j *engine.AgentJob) { j.Steps[1].Command = "pwd" }, want: "sp_update_jobstep @job_id = @job, @step_id = 2, \n     @command = N'pwd';", not: "sp_add_jobstep"},
		"last goes on":     {now: now(nil), change: func(j *engine.AgentJob) { j.Steps[1].OnFail = 3; j.Name = "n" }, want: "@new_name", not: "@on_fail_action = 3"},
		"moved":            {now: now(nil), change: func(j *engine.AgentJob) { j.Steps[0], j.Steps[1] = j.Steps[1], j.Steps[0] }, want: "@subsystem = N'CmdExec',\n     @on_success_action = 3, @on_fail_action = 2, @retry_attempts = 0, @retry_interval = 0, @flags = 0, @proxy_id = 7"},
		"moved, keeps all": {now: now(nil), change: func(j *engine.AgentJob) { j.Steps[0], j.Steps[1] = j.Steps[1], j.Steps[0] }, want: "@output_file_name = N'/x',\n     @on_success_action = 1, @on_fail_action = 2, @retry_attempts = 0, @retry_interval = 0, @flags = 8"},
		"moved, jumps":     {now: now(func(j *jobNow) { j.Fixed = true }), change: func(j *engine.AgentJob) { j.Steps = j.Steps[:1] }},
		"edited, jumps":    {now: now(func(j *jobNow) { j.Fixed = true }), change: func(j *engine.AgentJob) { j.Steps[0].Command = "x" }, want: "@step_id = 1"},
		"new shell step":   {change: func(j *engine.AgentJob) { j.Steps[0].Subsystem = "CmdExec" }},
		"schedule off": {now: now(func(j *jobNow) {
			j.schedules = []agentSchedule{{id: 5}, {id: 6}}
			j.Schedule = engine.Schedule{Kind: "custom"}
		}), change: func(j *engine.AgentJob) { j.Schedule = engine.Schedule{Kind: "manual"} }, want: "@schedule_id = 5, @delete_unused_schedule = 1;\nEXEC msdb.dbo.sp_detach_schedule @job_id = @job, @schedule_id = 6"},
	} {
		j := fresh
		if c.now != nil {
			j = c.now.AgentJob
		}
		j.Steps = append([]engine.JobStep{}, j.Steps...)
		if c.change != nil {
			c.change(&j)
		}
		got, err := jobScript(j, c.now, []string{"sa"})
		if (err != nil) != (c.want == "") || !strings.Contains(got, c.want) || c.not != "" && strings.Contains(got, c.not) {
			t.Errorf("%s: %v\n%s", name, err, got)
		}
	}
}

func TestJobRuns(t *testing.T) {
	rows := []jobRow{{step: 1, status: 1, name: "a"}, {step: 0, status: 0, duration: 10203}, {step: 2, status: 0, name: "b"}, {step: 1, status: 1, name: "a"}, {step: 0, status: 1}}
	got := jobRuns(rows, &engine.JobRun{State: "running"})
	if len(got) != 3 || len(got[0].Steps) != 1 || got[1].State != "failed" || got[1].Seconds != 3723 || len(got[1].Steps) != 2 || got[1].Steps[0].Name != "1. a" || len(got[2].Steps) != 0 {
		t.Errorf("%+v", got)
	}
	if got = jobRuns(rows[:1], nil); len(got) != 1 || got[0].State != "interrupted" {
		t.Errorf("cut off: %+v", got)
	}
	// Agent stopped in step 2 of a run, twice, before one that succeeded.
	rows = []jobRow{{step: 0, status: 1, time: "2026-01-03 10:00:00"}, {step: 2, status: 1, time: "2026-01-03 10:00:05"}, {step: 1, status: 1, time: "2026-01-03 10:00:00"},
		{step: 2, status: 2, time: "2026-01-02 10:00:05"}, {step: 1, status: 1, time: "2026-01-02 10:00:00"}, {step: 2, status: 2, time: "2026-01-01 10:00:05"}, {step: 1, status: 1, time: "2026-01-01 10:00:00"}}
	got = jobRuns(rows, nil)
	if len(got) != 3 || got[0].State != "succeeded" || len(got[0].Steps) != 2 || got[1].State != "interrupted" || got[1].Time != "2026-01-02 10:00:00" || len(got[1].Steps) != 2 || got[2].Time != "2026-01-01 10:00:00" {
		t.Errorf("interrupted before: %+v", got)
	}
}
