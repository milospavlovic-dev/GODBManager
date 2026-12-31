//go:build integration

package mssql

import (
	"context"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

func TestAgentJobs(t *testing.T) {
	eng, _ := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	const name, name2 = "godbm test'job", "godbm test job 2"
	clean := func() {
		for _, n := range []string{name, name2} {
			srv.meta.ExecContext(context.WithoutCancel(ctx), "IF EXISTS (SELECT 1 FROM msdb.dbo.sysjobs WHERE name = "+nstr(n)+") EXEC msdb.dbo.sp_delete_job @job_name = "+nstr(n))
		}
	}
	clean()
	defer clean()
	node := func(name string) *engine.Node {
		t.Helper()
		l, err := srv.Children(ctx, engine.NodeRef{Kind: "jobs"})
		if err != nil {
			t.Fatal(err)
		}
		for i := range l {
			if l[i].Label == name {
				return &l[i]
			}
		}
		return nil
	}
	save := func(j engine.AgentJob) *engine.AgentJob {
		t.Helper()
		script, err := srv.JobScript(ctx, j)
		if err == nil {
			err = srv.SaveJob(ctx, j, script)
		}
		if err != nil {
			t.Fatalf("%v\n%s", err, script)
		}
		n := node(j.Name)
		if n == nil {
			t.Fatal("not in the tree")
		}
		x, err := srv.AgentJob(ctx, n.Name)
		if err != nil {
			t.Fatal(err)
		}
		return x
	}
	run := func(id string, n int, until func(engine.JobRun) bool) engine.JobRun {
		t.Helper()
		for range 60 {
			l, err := srv.JobHistory(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			if len(l) == n && until(l[0]) {
				return l[0]
			}
			time.Sleep(300 * time.Millisecond)
		}
		t.Fatal("the run does not get there")
		return engine.JobRun{}
	}

	j, err := srv.AgentJob(ctx, "")
	if err != nil || j.Owner == "" {
		t.Fatal(j, err)
	}
	j.Name, j.Description = name, "It's a test"
	j.Schedule = engine.Schedule{Kind: "weekly", Every: 1, Days: []int{1, 3}, Time: "04:30"}
	j.Steps = []engine.JobStep{{Name: "bad", Subsystem: "TSQL", Database: "master", Command: "PRINT 'before'; RAISERROR('it''s bad', 16, 1)", OnFail: 3},
		{Name: "good", Subsystem: "TSQL", Database: "tempdb", Command: "SELECT DB_NAME()", OnFail: 2}}
	j = save(*j)
	if j.Description != "It's a test" || j.Schedule.Kind != "weekly" || len(j.Schedule.Days) != 2 || len(j.Steps) != 2 || j.Steps[1].Database != "tempdb" || j.Fixed {
		t.Errorf("read back %+v", j)
	}
	ended := func(r engine.JobRun) bool { return r.State != "running" }
	if err := srv.StartJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if r := run(j.ID, 1, ended); r.State != "succeeded" || len(r.Steps) != 2 || r.Steps[0].State != "failed" || !strings.Contains(r.Steps[0].Message, "it's bad") {
		t.Errorf("run %+v", r)
	}

	// Turned around, the bad step ends the job.
	j.Name = name2
	j.Steps[0], j.Steps[1] = j.Steps[1], j.Steps[0]
	j.Schedule = engine.Schedule{Kind: "manual"}
	stale := *j
	j = save(*j)
	if j.Schedule.Kind != "manual" || j.Steps[0].Name != "good" || j.Steps[1].OnFail != 2 {
		t.Errorf("changed %+v", j)
	}
	if _, err := srv.JobScript(ctx, stale); err == nil {
		t.Error("an old copy is saved over a newer job")
	}
	if err := srv.StartJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if r := run(j.ID, 2, ended); r.State != "failed" {
		t.Errorf("run %+v", r)
	}
	if n := node(name2); n.Kind != "job-failed" {
		t.Errorf("tree %+v", n)
	}

	// Stopped while it runs; meanwhile it is not changed.
	j.Steps[0].Command = "WAITFOR DELAY '00:01:00'"
	j = save(*j)
	if err := srv.StopJob(ctx, j.ID); err == nil {
		t.Error("stops a job that does not run")
	}
	if err := srv.StartJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	run(j.ID, 3, func(r engine.JobRun) bool { return r.State == "running" })
	if err := srv.StartJob(ctx, j.ID); err == nil {
		t.Error("starts twice")
	}
	if err := srv.DeleteJob(ctx, j.ID); err == nil {
		t.Error("deletes a running job")
	}
	if err := srv.StopJob(ctx, j.ID); err != nil {
		t.Fatal(err)
	}
	if r := run(j.ID, 3, ended); r.State != "cancelled" {
		t.Errorf("run %+v", r)
	}

	if err := srv.EnableJob(ctx, j.ID, false); err != nil || !node(name2).Disabled {
		t.Error("not disabled", err)
	}
	if err := srv.DeleteJob(ctx, j.ID); err != nil || node(name2) != nil {
		t.Error("not deleted", err)
	}

	// The jobs of a plan are left to the plan.
	plans, err := srv.planJobs(ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range plans {
		if _, err := srv.AgentJob(ctx, l[0].id); err == nil {
			t.Error("edits a job of a plan")
		}
		if _, err := srv.jobToChange(ctx, l[0].id); err == nil {
			t.Error("changes a job of a plan")
		}
	}
}
