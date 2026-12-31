//go:build integration

package mssql

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// CHECKDB goes over the databases that are there, goes on after a damaged
// one, and the script fails at the end.
func TestCheckDBTask(t *testing.T) {
	srv, s := openSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const bad, good = "godbm_task_]bad%s", "godbm_task_good"
	run := func(q string) *collect {
		t.Helper()
		c := &collect{}
		if err := s.Execute(ctx, engine.Request{Text: q}, c); err != nil {
			t.Fatal(err)
		}
		return c
	}
	must := func(q string) {
		t.Helper()
		for _, m := range run(q).msgs {
			if m.Error {
				t.Fatalf("%.60s: %s", q, m.Text)
			}
		}
	}
	drop := func() {
		for _, n := range []string{bad, good} {
			run("USE master; IF DB_ID(" + nstr(n) + ") IS NOT NULL BEGIN ALTER DATABASE " + quoteName(n) + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE " + quoteName(n) + "; END")
		}
	}
	drop()
	defer drop()
	must("CREATE DATABASE " + quoteName(bad))
	must("CREATE DATABASE " + quoteName(good))
	damage(must, bad)

	check := func(set engine.DatabaseSet) (errs, info string) {
		t.Helper()
		script, err := srv.(engine.TaskScripter).TaskScript(engine.Task{Kind: engine.TaskCheckDB, Databases: set})
		if err != nil {
			t.Fatal(err)
		}
		for _, m := range run(script).msgs {
			if m.Error {
				errs += m.Text + "\n"
			} else {
				info += m.Text + "\n"
			}
		}
		return errs, info
	}
	errs, info := check(engine.DatabaseSet{Mode: engine.SetList, Names: []string{bad, good, "godbm_not_there"}})
	if !strings.Contains(errs, "Table error") || !strings.Contains(errs, "Not found: godbm_not_there") ||
		!strings.Contains(errs, "DBCC CHECKDB failed for: godbm_not_there, "+bad) || !strings.Contains(info, good+": done") {
		t.Errorf("damaged:\n%s\n%s", errs, info)
	}
	agentRun(t, ctx, srv, engine.Task{Kind: engine.TaskCheckDB, Databases: engine.DatabaseSet{Mode: engine.SetList, Names: []string{bad, good}}}, "failed", bad, good+": done")
	agentRun(t, ctx, srv, engine.Task{Kind: engine.TaskCheckDB, Databases: engine.DatabaseSet{Mode: engine.SetList, Names: []string{good}}}, "ok", "", good+": done")
	errs, info = check(engine.DatabaseSet{Mode: engine.SetSystem})
	if errs != "" || !strings.Contains(info, "3 database(s), no errors") {
		t.Errorf("system:\n%s\n%s", errs, info)
	}
	must("ALTER DATABASE " + quoteName(good) + " SET OFFLINE")
	errs, info = check(engine.DatabaseSet{Mode: engine.SetExcept, Names: []string{bad, "AdventureWorks2022", "AdventureWorksDW2022", "WideWorldImporters"}})
	// Other tests can make and drop databases at the same time.
	if strings.Contains(errs, good) || strings.Contains(info+errs, bad) || !strings.Contains(info, good+": skipped") {
		t.Errorf("offline:\n%s\n%s", errs, info)
	}
	must("ALTER DATABASE " + quoteName(good) + " SET ONLINE")
}

// agentRun runs a task as a job of SQL Server Agent and deletes the job.
func agentRun(t *testing.T, ctx context.Context, srv engine.Server, task engine.Task, state, inError, inLog string) {
	t.Helper()
	ag := srv.(engine.TaskAgent)
	if why, err := ag.AgentReady(ctx); why != "" || err != nil {
		t.Skip(why, err)
	}
	script, err := srv.(engine.TaskScripter).TaskScript(task)
	if err != nil {
		t.Fatal(err)
	}
	id, err := ag.StartAgentTask(ctx, "test "+task.Kind, script)
	if err != nil {
		t.Fatal(err)
	}
	var x *engine.AgentTask
	for i := 0; i < 100; i++ {
		if x, err = ag.AgentTask(ctx, id); err != nil {
			t.Fatal(err)
		}
		if x.State != "queued" && x.State != "running" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	all := ""
	for _, l := range x.Log {
		all += l.Text + "\n"
	}
	if x.State != state || !strings.Contains(x.Error, inError) || (inError == "") != (x.Error == "") || !strings.Contains(all, inLog) || x.Script != script || x.Started == "" || x.Ended == "" {
		t.Errorf("job %s, error %q, log:\n%s", x.State, x.Error, all)
	}
	list, err := ag.AgentTasks(ctx)
	if err != nil || len(list) == 0 {
		t.Errorf("list: %d %v", len(list), err)
	}
	if err := ag.DeleteAgentTask(ctx, id); err != nil {
		t.Error(err)
	}
	if err := ag.StopAgentTask(ctx, id); err == nil {
		t.Error("a deleted job was stopped")
	}
}

// Jobs that GODBManager did not make are out of reach.
func TestAgentOnlyOurJobs(t *testing.T) {
	srv, s := openSession(t)
	ctx := context.Background()
	const drop = "IF EXISTS (SELECT 1 FROM msdb.dbo.sysjobs WHERE name = 'godbm_other_job') EXEC msdb.dbo.sp_delete_job @job_name = 'godbm_other_job';"
	r := &collect{}
	if err := s.Execute(ctx, engine.Request{Text: drop + "DECLARE @j uniqueidentifier; EXEC msdb.dbo.sp_add_job @job_name = 'godbm_other_job', @job_id = @j OUTPUT; SELECT CONVERT(varchar(36), @j)"}, r); err != nil || len(r.rows[0]) == 0 {
		t.Fatal(err, r.msgs)
	}
	defer s.Execute(ctx, engine.Request{Text: drop}, &collect{})
	id := *r.rows[0][0][0]
	ag := srv.(engine.TaskAgent)
	if ag.StopAgentTask(ctx, id) != errNoAgentTask || ag.DeleteAgentTask(ctx, id) != errNoAgentTask {
		t.Error("another job could be changed")
	}
}

// damage makes a table in a throwaway database and breaks one of its pages.
func damage(must func(string), bad string) {
	must("USE " + quoteName(bad) + "; CREATE TABLE dbo.t (id int PRIMARY KEY, x char(4000) NOT NULL); INSERT dbo.t SELECT TOP 50 ROW_NUMBER() OVER (ORDER BY object_id), 'a' FROM sys.all_objects; CHECKPOINT; USE master")
	must("ALTER DATABASE " + quoteName(bad) + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE")
	must(fmt.Sprintf(`DECLARE @p int = (SELECT MAX(allocated_page_page_id) FROM sys.dm_db_database_page_allocations(DB_ID(%[1]s), NULL, NULL, NULL, 'DETAILED') WHERE page_type = 1 AND OBJECT_NAME(object_id, DB_ID(%[1]s)) = 't');
DBCC WRITEPAGE(%[1]s, 1, @p, 300, 4, 0xDEADBEEF, 1)`, nstr(bad)))
	must("ALTER DATABASE " + quoteName(bad) + " SET MULTI_USER")
}
