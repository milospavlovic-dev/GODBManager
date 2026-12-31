//go:build integration

package mssql

import (
	"context"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// A plan is saved, read back, run, changed here and by hand, and deleted.
func TestPlan(t *testing.T) {
	eng, _ := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	exec := func(q string, args ...any) {
		t.Helper()
		if _, err := srv.meta.ExecContext(ctx, q, args...); err != nil {
			t.Fatal(err)
		}
	}
	srv.DeletePlan(ctx, testPlanID) // of a run that broke
	defer srv.DeletePlan(context.WithoutCancel(ctx), testPlanID)
	save := func(p engine.Plan) *engine.Plan {
		t.Helper()
		script, err := srv.PlanScript(ctx, p)
		if err != nil {
			t.Fatal(err)
		}
		if err := srv.SavePlan(ctx, p, script+" "); err == nil {
			t.Fatal("another script was run")
		}
		if err := srv.SavePlan(ctx, p, script); err != nil {
			t.Fatalf("%v\n%s", err, script)
		}
		got, err := srv.Plan(ctx, testPlanID)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	run := func(id string) *engine.AgentTask {
		t.Helper()
		if err := srv.StartPlanJob(ctx, id); err != nil {
			t.Fatal(err)
		}
		for {
			x, err := srv.AgentTask(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if x.State != "running" && x.State != "queued" {
				return x
			}
			time.Sleep(300 * time.Millisecond)
		}
	}

	// The first step fails, the second goes well.
	p := testPlan()
	p.Subplans[0].Steps[0].Databases = engine.DatabaseSet{Mode: engine.SetList, Names: []string{"godbm_not_there"}}
	p.Subplans = append(p.Subplans, engine.Subplan{Name: "By hand", Schedule: engine.Schedule{Kind: engine.ScheduleManual}, Steps: p.Subplans[0].Steps})
	got := save(p)
	if len(got.Subplans) != 2 || len(got.Problems) != 0 || got.Name != p.Name || len(got.Subplans[0].Steps) != 2 ||
		!got.Subplans[0].Enabled || got.Subplans[1].Enabled || !sameSchedule(got.Subplans[0].Schedule, p.Subplans[0].Schedule) ||
		got.Subplans[1].Schedule.Kind != engine.ScheduleManual {
		t.Fatalf("read back: %+v", got)
	}
	list, err := srv.Plans(ctx)
	if err != nil || !strings.Contains(strings.ToLower(strings.Join(planNames(list), "|")), p.Name) {
		t.Errorf("plans: %+v %v", list, err)
	}

	log := func(x *engine.AgentTask) (s string) {
		for _, l := range x.Log {
			s += l.Text + "\n"
		}
		return s
	}
	x := run(got.Subplans[0].JobID)
	if s := log(x); x.State != "failed" || !x.Plan || !strings.Contains(s, "3 database(s), no errors") || !strings.Contains(x.Error, "Failed: 1. Check") {
		t.Errorf("goes on: %s %q\n%s", x.State, x.Error, s)
	}
	x = run(got.Subplans[1].JobID)
	if s := log(x); x.State != "failed" || strings.Contains(s, "3 database(s)") {
		t.Errorf("stops: %s\n%s", x.State, s)
	}
	if err := srv.DeleteAgentTask(ctx, got.Subplans[1].JobID); err == nil {
		t.Error("the job of a plan was deleted as a task")
	}

	// Two subplans change names with each other, and back.
	for range 2 {
		swap := *got
		swap.Subplans = append([]engine.Subplan{}, got.Subplans...)
		swap.Subplans[0].Name, swap.Subplans[1].Name = swap.Subplans[1].Name, swap.Subplans[0].Name
		want := map[string]string{swap.Subplans[0].JobID: swap.Subplans[0].Name, swap.Subplans[1].JobID: swap.Subplans[1].Name}
		got = save(swap)
		if len(got.Subplans) != 2 || want[got.Subplans[0].JobID] != got.Subplans[0].Name || want[got.Subplans[1].JobID] != got.Subplans[1].Name {
			t.Fatalf("swapped: %+v", got.Subplans)
		}
	}

	// A change keeps the job; a removed subplan takes its job with it.
	stale := *got
	first := got.Subplans[0].JobID
	next := *got
	next.Name = "godbm test plan 2"
	next.Subplans = next.Subplans[:1]
	next.Subplans[0].Steps = next.Subplans[0].Steps[1:]
	next.Subplans[0].Schedule = engine.Schedule{Kind: engine.ScheduleMonthly, Every: 1, Time: "03:00", Repeat: 120, Until: "21:00"}
	got = save(next)
	if len(got.Subplans) != 1 || got.Subplans[0].JobID != first || got.Name != next.Name || !sameSchedule(got.Subplans[0].Schedule, next.Subplans[0].Schedule) {
		t.Fatalf("changed: %+v", got)
	}
	if _, err := srv.PlanScript(ctx, stale); err == nil {
		t.Error("an old state was accepted")
	}
	if x = run(first); x.State != "ok" {
		t.Errorf("good step: %s\n%s", x.State, log(x))
	}

	// Who gets a mail, told by the jobs themselves.
	const boss, boss2 = "godbm test'operator", "godbm test operator 2"
	dropOperators := func() {
		for _, n := range []string{boss, boss2} {
			srv.meta.ExecContext(context.WithoutCancel(ctx), "IF EXISTS (SELECT 1 FROM msdb.dbo.sysoperators WHERE name = "+nstr(n)+") EXEC msdb.dbo.sp_delete_operator @name = "+nstr(n))
		}
	}
	dropOperators()
	defer dropOperators()
	operator := func(o engine.Operator) engine.Operator {
		t.Helper()
		script, err := srv.OperatorScript(ctx, o)
		if err == nil {
			err = srv.SaveOperator(ctx, o, script)
		}
		if err != nil {
			t.Fatal(err)
		}
		list, err := srv.Operators(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range list.Operators {
			if x.Name == o.Name {
				return x
			}
		}
		t.Fatal("no operator", o.Name)
		return o
	}
	op := operator(engine.Operator{Name: boss, Email: "nobody@example.invalid", Enabled: true})
	next = *got
	next.Notify = boss
	if got = save(next); got.Notify != boss || len(got.Problems) != 0 {
		t.Errorf("notify: %+v", got)
	}
	op.Name = boss2
	if op = operator(op); len(op.Jobs) != 1 {
		t.Errorf("jobs of the operator: %+v", op)
	}
	if got, err = srv.Plan(ctx, testPlanID); err != nil || got.Notify != boss2 {
		t.Errorf("renamed: %+v %v", got, err)
	}
	next = *got
	next.Notify = ""
	if got = save(next); got.Notify != "" {
		t.Errorf("nobody: %+v", got)
	}
	next = *got
	next.Notify = boss2
	got = save(next)
	if err := srv.DeleteOperator(ctx, op.ID); err != nil {
		t.Fatal(err)
	}
	if got, err = srv.Plan(ctx, testPlanID); err != nil || got.Notify != "" || len(got.Problems) != 0 {
		t.Errorf("operator deleted: %+v %v", got, err)
	}

	// A script of the user; one for a database that is not there does nothing.
	for db, want := range map[string]string{"msdb": "ok", "godbm_not_there": "failed"} {
		next = *got
		next.Subplans[0].Steps = []engine.Task{{Kind: engine.TaskSQL, SQL: &engine.SQLOptions{Name: "Mine", Database: db, Text: "PRINT N'in ' + DB_NAME();"}}}
		got = save(next)
		if x = run(first); x.State != want || strings.Contains(log(x), "in m") != (want == "ok") {
			t.Errorf("T-SQL in %s: %s\n%s", db, x.State, log(x))
		}
	}

	// Changes made outside the designer are told, a schedule stays.
	exec(`DECLARE @c nvarchar(max) = (SELECT command + N' -- mine' FROM msdb.dbo.sysjobsteps WHERE job_id = CONVERT(uniqueidentifier, @p1) AND step_id = 1);
DECLARE @j uniqueidentifier = CONVERT(uniqueidentifier, @p1);
EXEC msdb.dbo.sp_update_jobstep @job_id = @j, @step_id = 1, @command = @c;
EXEC msdb.dbo.sp_add_jobschedule @job_id = @j, @name = N'godbm mine', @freq_type = 64;`, first)
	if _, err := srv.PlanScript(ctx, *got); err == nil {
		t.Error("a change made outside was not seen")
	}
	got, err = srv.Plan(ctx, testPlanID)
	if err != nil || len(got.Problems) != 1 || got.Subplans[0].Schedule.Kind != engine.ScheduleCustom {
		t.Fatalf("outside: %+v %v", got, err)
	}
	if got = save(*got); len(got.Problems) != 0 || got.Subplans[0].Schedule.Kind != engine.ScheduleCustom {
		t.Errorf("saved over: %+v", got)
	}

	if err := srv.DeletePlan(ctx, testPlanID); err != nil {
		t.Fatal(err)
	}
	if _, err := srv.Plan(ctx, testPlanID); err == nil {
		t.Error("the plan is still there")
	}
	var left int
	if err := srv.meta.QueryRowContext(ctx, `SELECT (SELECT COUNT(*) FROM msdb.dbo.sysjobs WHERE name LIKE N'godbm test plan%') + (SELECT COUNT(*) FROM msdb.dbo.sysschedules WHERE name LIKE N'godbm %')`).Scan(&left); err != nil || left != 0 {
		t.Errorf("left behind: %d %v", left, err)
	}
}

func planNames(list []engine.PlanInfo) (out []string) {
	for _, p := range list {
		out = append(out, p.Name)
	}
	return out
}
