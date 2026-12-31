//go:build integration

package mssql

import (
	"context"
	"sync"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// An application that connects again at once must not take the one place of a
// database that is being deleted, and a database it holds is opened again.
func TestDropWhileApplicationReturns(t *testing.T) {
	eng, _ := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	const name = "godbm_busy_a]'"
	q := quoteName(name)
	exec := func(text string) {
		t.Helper()
		if _, err := srv.meta.ExecContext(ctx, text); err != nil {
			t.Fatalf("%s: %v", text, err)
		}
	}
	clean := func() {
		exec("USE master; IF DB_ID(" + nstr(name) + ") IS NOT NULL BEGIN " + letIn(name, "MULTI_USER", "") + " ALTER DATABASE " + q + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE " + q + "; END")
	}
	clean()
	defer clean()
	app, _ := openSession(t) // with connections of its own
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			app.(*server).meta.ExecContext(ctx, "USE "+q+"; WAITFOR DELAY '00:00:00.02'; USE master")
			time.Sleep(100 * time.Millisecond)
		}
	})
	for range 3 {
		exec("CREATE DATABASE " + q)
		time.Sleep(200 * time.Millisecond)
		r := engine.DropDatabaseRequest{Name: name, Close: true}
		p, err := srv.DropDatabasePlan(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		start := time.Now()
		if err := srv.DropDatabase(ctx, r, p.Script); err != nil {
			t.Errorf("%v", err)
			clean()
		}
		t.Logf("deleted in %v", time.Since(start).Round(time.Millisecond))
	}
	close(stop)
	wg.Wait()

	// Somebody holds the one place.
	exec("CREATE DATABASE " + q)
	c, err := app.(*server).meta.Conn(ctx) // it is ended, so not one of ours
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if _, err := c.ExecContext(ctx, "USE "+q+"; ALTER DATABASE "+q+" SET SINGLE_USER WITH ROLLBACK IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	// It is somebody's work, so a deletion that fails leaves them alone.
	alive := func() (n int) {
		t.Helper()
		if err := srv.meta.QueryRowContext(ctx, "SELECT COUNT(*) FROM sys.dm_exec_sessions WHERE database_id = DB_ID("+nstr(name)+") AND is_user_process = 1").Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	r := engine.DropDatabaseRequest{Name: name, Close: true}
	p, err := srv.DropDatabasePlan(ctx, r)
	if err != nil {
		t.Fatal(err)
	}
	if err := srv.DropDatabase(ctx, r, p.Script); err == nil || alive() != 1 {
		t.Errorf("the one who works in it was ended: %v", err)
	}
	exec("USE master;\n" + letIn(name, "MULTI_USER", ""))
	var access string
	if err := srv.meta.QueryRowContext(ctx, "SELECT user_access_desc FROM sys.databases WHERE name = "+nstr(name)).Scan(&access); err != nil || access != "MULTI_USER" {
		t.Errorf("%s %v", access, err)
	}
}

func TestAgentTaskWithoutHistoryAndNeverStarted(t *testing.T) {
	eng, _ := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	id, err := srv.StartAgentTask(ctx, "godbm_fixes_test", "SELECT 1")
	if err != nil {
		t.Fatal(err)
	}
	state := func() string {
		x, err := srv.AgentTask(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		return x.State
	}
	for range 100 {
		if s := state(); s != "queued" && s != "running" {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	if _, err := srv.meta.ExecContext(ctx, "DELETE msdb.dbo.sysjobhistory WHERE job_id = CONVERT(uniqueidentifier, @p1)", id); err != nil {
		t.Fatal(err)
	}
	if s := state(); s != "ok" {
		t.Errorf("without its history it is %s", s)
	}
	if err := srv.DeleteAgentTask(ctx, id); err != nil {
		t.Error(err)
	}
	if err := srv.meta.QueryRowContext(ctx, `DECLARE @j uniqueidentifier;
EXEC msdb.dbo.sp_add_job @job_name = N'GODBManager: godbm_never_started', @category_name = @p1, @job_id = @j OUTPUT;
EXEC msdb.dbo.sp_add_jobserver @job_id = @j, @server_name = N'(local)';
SELECT LOWER(CONVERT(varchar(36), @j))`, agentCategory).Scan(&id); err != nil {
		t.Fatal(err)
	}
	if s := state(); s != "queued" {
		t.Error(s)
	}
	if err := srv.DeleteAgentTask(ctx, id); err != nil {
		t.Errorf("a job that never started cannot be deleted: %v", err)
	}
}
