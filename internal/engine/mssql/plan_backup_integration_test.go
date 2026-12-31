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

// CHECKDB, backup with verify, cleanup, each only when the one before went
// well: a backup that fails must not cost an old one.
func TestPlanBackupThenCleanup(t *testing.T) {
	eng, _ := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	const id, db = "11111111-2222-3333-4444-666666666666", "godbm_plan_backup"
	exec := func(q string) {
		t.Helper()
		if _, err := srv.meta.ExecContext(ctx, q); err != nil {
			t.Fatalf("%.100s: %v", q, err)
		}
	}
	info, err := srv.BackupInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	folder := folder0(info.Folder) + "godbm_plan_test/"
	old := func(f string) string { return folder + f }
	exists := func(f string) (ok bool) {
		t.Helper()
		if err := srv.meta.QueryRowContext(ctx, "SELECT CAST(file_exists AS bit) FROM sys.dm_os_file_exists("+nstr(f)+")").Scan(&ok); err != nil {
			t.Fatal(err)
		}
		return ok
	}
	clean := func() {
		c := context.WithoutCancel(ctx)
		srv.DeletePlan(c, id)
		for _, q := range []string{
			"DECLARE @f nvarchar(260); DECLARE c CURSOR LOCAL STATIC FOR SELECT m.physical_device_name FROM msdb.dbo.backupset s JOIN msdb.dbo.backupmediafamily m ON m.media_set_id = s.media_set_id CROSS APPLY sys.dm_os_file_exists(m.physical_device_name) f WHERE s.database_name = N'" + db + "' AND f.file_exists = 1 AND m.physical_device_name LIKE N'%/godbm_plan_test/%'; OPEN c; FETCH NEXT FROM c INTO @f; WHILE @@FETCH_STATUS = 0 BEGIN EXEC master.sys.xp_delete_files @f; FETCH NEXT FROM c INTO @f; END",
			"EXEC master.sys.xp_delete_files " + nstr(strings.TrimRight(folder, "/")),
			"EXEC msdb.dbo.sp_delete_database_backuphistory N'" + db + "'",
			"IF DB_ID(N'" + db + "') IS NOT NULL DROP DATABASE " + db,
		} {
			srv.meta.ExecContext(c, q)
		}
	}
	clean()
	defer clean()
	exec("EXEC master.sys.xp_create_subdir " + nstr(folder))
	exec("CREATE DATABASE " + db)
	exec("ALTER DATABASE " + db + " SET RECOVERY FULL")
	backup := func(what, f string, hours int) {
		t.Helper()
		exec("BACKUP " + what + " " + db + " TO DISK = " + nstr(old(f)))
		exec(fmt.Sprintf("UPDATE msdb.dbo.backupset SET backup_start_date = DATEADD(hour, -%d, GETDATE()), backup_finish_date = DATEADD(hour, -%[1]d, GETDATE()) WHERE backup_set_id = (SELECT MAX(backup_set_id) FROM msdb.dbo.backupset WHERE database_name = N'%s')", hours, db))
	}
	backup("DATABASE", "f7.bak", 7*24)
	backup("DATABASE", "f6.bak", 6*24)
	backup("LOG", "l50.trn", 50)
	backup("DATABASE", "f2.bak", 2*24)
	backup("LOG", "l30.trn", 30)

	set := engine.DatabaseSet{Mode: engine.SetList, Names: []string{db}}
	full := engine.Task{Kind: engine.TaskBackup, Databases: set, Backup: engine.BackupOptions{Type: engine.BackupFull, Folder: folder + "f2.bak/", Checksum: true, Verify: true}}
	log := full
	log.Backup.Type = engine.BackupLog
	manual := engine.Schedule{Kind: engine.ScheduleManual}
	p := engine.Plan{ID: id, Name: "godbm backup plan", Subplans: []engine.Subplan{
		{Name: "Full", Schedule: manual, Steps: []engine.Task{{Kind: engine.TaskCheckDB, Databases: set}, full,
			{Kind: engine.TaskCleanup, Databases: set, Cleanup: engine.CleanupOptions{FileDays: 5, Folder: folder}}}},
		{Name: "Log", Schedule: manual, Steps: []engine.Task{log,
			{Kind: engine.TaskCleanup, Databases: set, Cleanup: engine.CleanupOptions{LogHours: 24, Folder: folder}}}},
	}}
	save := func() {
		t.Helper()
		script, err := srv.PlanScript(ctx, p)
		if err == nil {
			err = srv.SavePlan(ctx, p, script)
		}
		if err != nil {
			t.Fatal(err)
		}
		got, err := srv.Plan(ctx, id)
		if err != nil {
			t.Fatal(err)
		}
		p = *got
	}
	run := func(n int, state string) string {
		t.Helper()
		if err := srv.StartPlanJob(ctx, p.Subplans[n].JobID); err != nil {
			t.Fatal(err)
		}
		for {
			x, err := srv.AgentTask(ctx, p.Subplans[n].JobID)
			if err != nil {
				t.Fatal(err)
			}
			if x.State == "running" || x.State == "queued" {
				time.Sleep(300 * time.Millisecond)
				continue
			}
			text := ""
			for _, l := range x.Log {
				text += l.Text + "\n"
			}
			if x.State != state {
				t.Errorf("%s: %s, want %s\n%s", p.Subplans[n].Name, x.State, state, text)
			}
			return text
		}
	}
	left := func(when string, want map[string]bool) {
		t.Helper()
		for f, on := range want {
			if exists(old(f)) != on {
				t.Errorf("%s: %s is there: %v", when, f, !on)
			}
		}
	}

	// The folder is a file, so the backups fail.
	save()
	run(0, "failed")
	run(1, "failed")
	left("failed", map[string]bool{"f7.bak": true, "f6.bak": true, "l50.trn": true, "f2.bak": true, "l30.trn": true})

	for i := range p.Subplans {
		for k := range p.Subplans[i].Steps {
			if p.Subplans[i].Steps[k].Kind == engine.TaskBackup {
				p.Subplans[i].Steps[k].Backup.Folder = folder
			}
		}
	}
	save()
	run(1, "ok")
	left("log", map[string]bool{"f7.bak": true, "f6.bak": true, "l50.trn": false, "f2.bak": true, "l30.trn": true})
	run(0, "ok")
	left("full", map[string]bool{"f7.bak": false, "f6.bak": true, "f2.bak": true, "l30.trn": true})
}
