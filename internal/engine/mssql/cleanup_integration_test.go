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

// Only what no restore needs is deleted. The backups are made now and get
// their age in msdb. The history that is deleted is from 1990, so nothing
// of anybody else is touched.
func TestCleanupTask(t *testing.T) {
	srv, s := openSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	const db, other = "godbm_cleanup_a'%s", "godbm_cleanup_b"
	run := func(q string) (errs, info string, rows [][]*string) {
		t.Helper()
		c := &collect{}
		if err := s.Execute(ctx, engine.Request{Text: q}, c); err != nil {
			t.Fatal(err)
		}
		for _, m := range c.msgs {
			if m.Error {
				errs += m.Text + "\n"
			} else {
				info += m.Text + "\n"
			}
		}
		return errs, info, c.rows[0]
	}
	must := func(q string) {
		t.Helper()
		if errs, _, _ := run(q); errs != "" {
			t.Fatalf("%.120s: %s", q, errs)
		}
	}
	count := func(q string) string {
		t.Helper()
		errs, _, r := run(q)
		if errs != "" || len(r) != 1 {
			t.Fatalf("%.120s: %s", q, errs)
		}
		return *r[0][0]
	}
	info, err := srv.(engine.BackupInformer).BackupInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	root := folder0(info.Folder)
	folder := root + "godbm_cleanup_test/"
	const outside = "godbm_cleanup_outside.bak"
	files := []string{"f1.bak", "l1.trn", "copy.bak", "shared.bak", "f2.bak", "l2.trn", "w.bak", "f3.bak", "x.bak"}
	path := func(f string) string {
		if f == outside {
			return root + f
		}
		return folder + f
	}
	exists := func(f string) bool {
		return count("SELECT file_exists FROM sys.dm_os_file_exists("+nstr(path(f))+")") == "1"
	}
	const jobName = "GODBManager: godbm_cleanup_test"
	clean := func() {
		for _, f := range append([]string{outside}, files...) {
			if exists(f) {
				run("EXEC master.sys.xp_delete_files " + nstr(path(f)))
			}
		}
		for _, n := range []string{db, other} {
			run("EXEC msdb.dbo.sp_delete_database_backuphistory " + nstr(n))
			run("USE master; IF DB_ID(" + nstr(n) + ") IS NOT NULL DROP DATABASE " + quoteName(n))
		}
		run("IF EXISTS (SELECT 1 FROM msdb.dbo.sysjobs WHERE name = " + nstr(jobName) + ") EXEC msdb.dbo.sp_delete_job @job_name = " + nstr(jobName))
	}
	clean()
	defer func() { clean(); run("EXEC master.sys.xp_delete_files " + nstr(strings.TrimRight(folder, "/"))) }()
	must("EXEC master.sys.xp_create_subdir " + nstr(folder))
	must("CREATE DATABASE " + quoteName(db))
	must("CREATE DATABASE " + quoteName(other))
	must("ALTER DATABASE " + quoteName(db) + " SET RECOVERY FULL")
	backup := func(what, name, file, with string, days int) {
		t.Helper()
		must("BACKUP " + what + " " + quoteName(name) + " TO DISK = " + nstr(path(file)) + " WITH " + with)
		must(fmt.Sprintf(`UPDATE msdb.dbo.backupset SET backup_start_date = DATEADD(day, -%d, GETDATE()), backup_finish_date = DATEADD(second, 2, DATEADD(day, -%[1]d, GETDATE()))
WHERE backup_set_id = (SELECT MAX(backup_set_id) FROM msdb.dbo.backupset WHERE database_name = %s)`, days, nstr(name)))
	}
	backup("DATABASE", db, "f1.bak", "INIT", 60)
	backup("LOG", db, "l1.trn", "INIT", 59)
	backup("DATABASE", db, "shared.bak", "INIT", 58)
	backup("DATABASE", other, "shared.bak", "NOINIT", 58)
	backup("DATABASE", db, outside, "INIT", 57)
	backup("DATABASE", db, "copy.bak", "INIT, COPY_ONLY", 50)
	backup("DATABASE", db, "f2.bak", "INIT", 40) // the base for 28 days
	backup("LOG", db, "l2.trn", "INIT", 34)
	backup("DATABASE", db, "w.bak", "INIT", 30) // newer, but it is not there any more:
	backup("LOG", db, "w.bak", "INIT", 3)       // this has overwritten it
	backup("DATABASE", db, "x.bak", "INIT", 29) // nor is this, deleted by hand
	must("EXEC master.sys.xp_delete_files " + nstr(path("x.bak")))
	backup("DATABASE", db, "f3.bak", "INIT", 5)

	task := func(o engine.CleanupOptions, names ...string) engine.Task {
		o.Folder = folder
		return engine.Task{Kind: engine.TaskCleanup, Databases: engine.DatabaseSet{Mode: engine.SetList, Names: names}, Cleanup: o}
	}
	do := func(o engine.CleanupOptions, names ...string) (errs, info string) {
		t.Helper()
		script, err := srv.(engine.TaskScripter).TaskScript(task(o, names...))
		if err != nil {
			t.Fatal(err)
		}
		errs, info, _ = run(script)
		return errs, info
	}
	left := func(when string, gone ...string) {
		t.Helper()
		for _, f := range append([]string{outside}, files[:len(files)-1]...) {
			want := true
			for _, g := range gone {
				want = want && g != f
			}
			if exists(f) != want {
				t.Errorf("%s: %s is there: %v", when, f, !want)
			}
		}
	}

	errs, msgs := do(engine.CleanupOptions{FileDays: 28, DryRun: true}, db, other)
	if errs != "" || !strings.Contains(msgs, "would delete "+path("f1.bak")) || !strings.Contains(msgs, "2 backup file(s) would be deleted. Nothing was.") {
		t.Errorf("dry run:\n%s\n%s", errs, msgs)
	}
	left("dry run")
	// No full backup is old enough: nothing may go.
	if errs, msgs = do(engine.CleanupOptions{FileDays: 90}, db); errs != "" || !strings.Contains(msgs, "no full backup is older than 90 days") {
		t.Errorf("90 days:\n%s\n%s", errs, msgs)
	}
	left("90 days")
	agentRun(t, ctx, srv, task(engine.CleanupOptions{FileDays: 28}, db, other), "ok", "", "deleted "+path("l1.trn"))
	left("28 days", "f1.bak", "l1.trn")
	if errs, msgs = do(engine.CleanupOptions{FileDays: 28}, db); errs != "" || !strings.Contains(msgs, "0 backup file(s) deleted") {
		t.Errorf("again:\n%s\n%s", errs, msgs)
	}
	// Logs have a limit of their own: they go up to the last full or
	// differential backup before it, and the full ones stay.
	backup("LOG", db, "l3.trn", "INIT", 4)
	backup("DATABASE", db, "d1.bak", "INIT, DIFFERENTIAL", 3)
	backup("LOG", db, "l4.trn", "INIT", 2)
	files = append([]string{"l3.trn", "d1.bak", "l4.trn"}, files...)
	if errs, msgs = do(engine.CleanupOptions{LogHours: 24 * 100}, db); errs != "" || !strings.Contains(msgs, "older than 2400 hours") {
		t.Errorf("logs, long:\n%s\n%s", errs, msgs)
	}
	left("logs, long", "f1.bak", "l1.trn")
	if errs, msgs = do(engine.CleanupOptions{FileDays: 28, LogHours: 24}, db); errs != "" || !strings.Contains(msgs, "2 backup file(s) deleted") {
		t.Errorf("logs:\n%s\n%s", errs, msgs)
	}
	left("logs", "f1.bak", "l1.trn", "l2.trn", "l3.trn") // l4 goes on from d1
	// What is left can be restored.
	if errs, _, _ = run("RESTORE VERIFYONLY FROM DISK = " + nstr(path("f2.bak"))); errs != "" {
		t.Error(errs)
	}

	// History, only from 1990.
	const days = 12000
	if n := count(fmt.Sprintf("SELECT (SELECT COUNT(*) FROM msdb.dbo.backupset WHERE backup_finish_date < DATEADD(day, -%d, GETDATE())) + (SELECT COUNT(*) FROM msdb.dbo.sysjobhistory WHERE run_date < 19950101)", days)); n != "0" {
		t.Skip("the server has history that old:", n)
	}
	must("UPDATE msdb.dbo.backupset SET backup_start_date = '19900101', backup_finish_date = '19900101' WHERE database_name = " + nstr(other))
	must("DECLARE @j uniqueidentifier; EXEC msdb.dbo.sp_add_job @job_name = " + nstr(jobName) + ", @category_name = " + nstr(agentCategory) + ", @job_id = @j OUTPUT; UPDATE msdb.dbo.sysjobs SET date_created = '19900101' WHERE job_id = @j; " +
		"INSERT msdb.dbo.sysjobhistory (job_id, step_id, step_name, sql_message_id, sql_severity, message, run_status, run_date, run_time, run_duration, operator_id_emailed, operator_id_netsent, operator_id_paged, retries_attempted, server) VALUES (@j, 0, N'x', 0, 0, N'x', 1, 19900101, 0, 0, 0, 0, 0, 0, @@SERVERNAME)")
	const old = "SELECT (SELECT COUNT(*) FROM msdb.dbo.backupset WHERE database_name = N'godbm_cleanup_b') * 100 + (SELECT COUNT(*) FROM msdb.dbo.sysjobhistory WHERE run_date = 19900101) * 10 + (SELECT COUNT(*) FROM msdb.dbo.sysjobs WHERE name = N'" + jobName + "')"
	if errs, msgs = do(engine.CleanupOptions{BackupDays: days, JobDays: days, DryRun: true}); errs != "" || !strings.Contains(msgs, "would delete the job "+jobName) || count(old) != "111" {
		t.Errorf("history, dry run: %s\n%s\n%s", count(old), errs, msgs)
	}
	// The base f2 is older than both limits. Its file stays, and so must its
	// history, or nothing would ever find the file again.
	must("UPDATE msdb.dbo.backupset SET backup_start_date = DATEADD(year, 5, '19880101'), backup_finish_date = DATEADD(year, 5, '19880101') WHERE database_name = " + nstr(db) + " AND media_set_id IN (SELECT media_set_id FROM msdb.dbo.backupmediafamily WHERE physical_device_name = " + nstr(path("f2.bak")) + ")")
	must("UPDATE msdb.dbo.backupset SET backup_start_date = '19950101', backup_finish_date = '19950101' WHERE database_name = " + nstr(other))
	if errs, msgs = do(engine.CleanupOptions{FileDays: 11000, BackupDays: 11000}, db); errs != "" || !exists("f2.bak") || count("SELECT COUNT(*) FROM msdb.dbo.backupset AS s JOIN msdb.dbo.backupmediafamily AS m ON m.media_set_id = s.media_set_id WHERE m.physical_device_name = "+nstr(path("f2.bak"))) != "1" {
		t.Errorf("the history of a file that stays is gone:\n%s\n%s", errs, msgs)
	}
	must("UPDATE msdb.dbo.backupset SET backup_start_date = DATEADD(day, -40, GETDATE()), backup_finish_date = DATEADD(second, 2, DATEADD(day, -40, GETDATE())) WHERE database_name = " + nstr(db) + " AND backup_finish_date < '20000101'")
	must("UPDATE msdb.dbo.backupset SET backup_start_date = '19900101', backup_finish_date = '19900101' WHERE database_name = " + nstr(other))

	// Only logs have a limit, and what they need is a differential backup: its
	// full one, older than the limit of the history, stays known.
	backup("DATABASE", db, "f4.bak", "INIT", 11950)
	backup("DATABASE", db, "d4.bak", "INIT, DIFFERENTIAL", 11850)
	files = append([]string{"f4.bak", "d4.bak"}, files...)
	if errs, msgs = do(engine.CleanupOptions{LogHours: 24 * 11840, BackupDays: 11900}, db); errs != "" || count("SELECT COUNT(*) FROM msdb.dbo.backupset AS s JOIN msdb.dbo.backupmediafamily AS m ON m.media_set_id = s.media_set_id WHERE m.physical_device_name = "+nstr(path("f4.bak"))) != "1" {
		t.Errorf("the history of the full backup is gone:\n%s\n%s", errs, msgs)
	}
	must("EXEC master.sys.xp_delete_files " + nstr(path("f4.bak")) + ", " + nstr(path("d4.bak")))
	files = files[2:]

	// The same file is written again and again: its old rows are only history.
	backup("DATABASE", db, "again.bak", "INIT", 11900)
	backup("DATABASE", db, "again.bak", "INIT", 1)
	files = append([]string{"again.bak"}, files...)
	again := "SELECT COUNT(*) FROM msdb.dbo.backupset AS s JOIN msdb.dbo.backupmediafamily AS m ON m.media_set_id = s.media_set_id WHERE m.physical_device_name = " + nstr(path("again.bak"))
	if errs, msgs = do(engine.CleanupOptions{FileDays: 28, BackupDays: 11800}, db); errs != "" || count(again) != "1" {
		t.Errorf("the history of an overwritten file stays:\n%s\n%s", errs, msgs)
	}
	must("UPDATE msdb.dbo.backupset SET backup_start_date = '19900101', backup_finish_date = '19900101' WHERE database_name = " + nstr(other))
	if count("SELECT COUNT(*) FROM msdb.dbo.backupset WHERE database_name = "+nstr(other)) == "0" {
		backup("DATABASE", other, "shared.bak", "NOINIT", 58)
		must("UPDATE msdb.dbo.backupset SET backup_start_date = '19900101', backup_finish_date = '19900101' WHERE database_name = " + nstr(other))
	}

	// A failure of the files keeps the history of backups, and the job fails.
	agentRun(t, ctx, srv, task(engine.CleanupOptions{FileDays: 28, BackupDays: days}, db, "godbm_not_there"), "failed", "failed for: godbm_not_there", "Backup history: left as it is")
	if x := count(old); x != "111" {
		t.Error("history after a failure:", x)
	}
	agentRun(t, ctx, srv, task(engine.CleanupOptions{FileDays: 28, BackupDays: days, JobDays: days}, db), "ok", "", "delete the job "+jobName)
	if x := count(old); x != "0" {
		t.Error("history is left:", x)
	}
}
