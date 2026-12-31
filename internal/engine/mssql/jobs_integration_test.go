//go:build integration

package mssql

import (
	"context"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// The tree shows how the jobs are doing.
func TestJobsInTree(t *testing.T) {
	eng, _ := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	want := map[string]string{"godbm tree good": "job", "godbm tree bad": "job-failed", "godbm tree new": "job-idle", "godbm tree hand": "job-idle"}
	clean := func() {
		for n := range want {
			srv.meta.ExecContext(context.WithoutCancel(ctx), "IF EXISTS (SELECT 1 FROM msdb.dbo.sysjobs WHERE name = "+nstr(n)+") EXEC msdb.dbo.sp_delete_job @job_name = "+nstr(n))
		}
	}
	clean()
	defer clean()
	for n := range want {
		q := "EXEC msdb.dbo.sp_add_job @job_name = " + nstr(n) + "; EXEC msdb.dbo.sp_add_jobserver @job_name = " + nstr(n) + ";"
		command := "SELECT 1"
		if n == "godbm tree bad" {
			command = "RAISERROR('x', 16, 1)"
		}
		q += "EXEC msdb.dbo.sp_add_jobstep @job_name = " + nstr(n) + ", @step_name = N'x', @command = " + nstr(command) + ";"
		if n != "godbm tree hand" {
			q += "EXEC msdb.dbo.sp_add_jobschedule @job_name = " + nstr(n) + ", @name = " + nstr(n) + ", @freq_type = 4, @freq_interval = 1, @active_start_date = 20900101;"
		}
		if n != "godbm tree new" {
			q += "EXEC msdb.dbo.sp_start_job @job_name = " + nstr(n) + ", @output_flag = 0;"
		}
		if _, err := srv.meta.ExecContext(ctx, q); err != nil {
			t.Fatal(n, err)
		}
	}
	for try := 0; ; try++ {
		nodes, err := srv.Children(ctx, engine.NodeRef{Kind: "jobs"})
		if err != nil {
			t.Fatal(err)
		}
		bad := ""
		for _, n := range nodes {
			if k := want[n.Label]; k != "" && (k != n.Kind || n.Disabled != (n.Label == "godbm tree new")) {
				bad += n.Label + " is " + n.Kind + " (" + n.Hint + ") "
			}
		}
		if bad == "" {
			return
		}
		if try == 40 {
			t.Fatal(bad)
		}
		time.Sleep(500 * time.Millisecond)
	}
}
