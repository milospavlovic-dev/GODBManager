//go:build integration

package mssql

import (
	"context"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

// The backups are there, can be restored, and a damaged database fails
// without stopping the others.
func TestBackupTask(t *testing.T) {
	srv, s := openSession(t)
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	const bad, good, simple, back = "godbm_backup_bad", "godbm_backup_a/b]'%s", "godbm_backup_simple", "godbm_backup_restored"
	const first = "godbm_backup_first"
	all := []string{bad, good, simple, back, first}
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
			t.Fatalf("%.80s: %s", q, errs)
		}
	}
	info, err := srv.(engine.BackupInformer).BackupInfo(ctx)
	if err != nil || info.Folder == "" {
		t.Fatal(info, err)
	}
	folder := strings.TrimRight(info.Folder, "/") + "/godbm_backup_test"
	clean := func() {
		for _, n := range all {
			// Only the files of these databases, as msdb has them.
			run("DECLARE @f nvarchar(400); DECLARE f CURSOR LOCAL STATIC FOR SELECT m.physical_device_name FROM msdb.dbo.backupset b JOIN msdb.dbo.backupmediafamily m ON m.media_set_id = b.media_set_id WHERE b.database_name = " + nstr(n) + " AND m.physical_device_name LIKE " + nstr(folder+"/%") +
				"; OPEN f; FETCH f INTO @f; WHILE @@FETCH_STATUS = 0 BEGIN EXEC master.sys.xp_delete_files @f; FETCH f INTO @f; END; EXEC msdb.dbo.sp_delete_database_backuphistory " + nstr(n))
			run("USE master; IF DB_ID(" + nstr(n) + ") IS NOT NULL BEGIN ALTER DATABASE " + quoteName(n) + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE " + quoteName(n) + "; END")
		}
	}
	clean()
	defer func() {
		_, _, dirs := run("CREATE TABLE #d (n nvarchar(300), d int, f int); INSERT #d EXEC master.sys.xp_dirtree " + nstr(folder) + ", 1, 1; SELECT n FROM #d WHERE f = 0; DROP TABLE #d")
		clean()
		for _, d := range dirs {
			run("EXEC master.sys.xp_delete_files " + nstr(folder+"/"+*d[0]))
		}
		run("EXEC master.sys.xp_delete_files " + nstr(folder))
	}()
	for _, n := range []string{bad, good, simple} {
		must("CREATE DATABASE " + quoteName(n) + " ON (NAME = d, FILENAME = " + nstr(folder0(info.Folder)+n[:14]+n[len(n)-1:]+".mdf") + ") LOG ON (NAME = l, FILENAME = " + nstr(folder0(info.Folder)+n[:14]+n[len(n)-1:]+".ldf") + ")")
	}
	must("CREATE DATABASE " + first + "; ALTER DATABASE " + first + " SET RECOVERY FULL; ALTER DATABASE " + quoteName(bad) + " SET RECOVERY FULL")
	must("ALTER DATABASE " + quoteName(simple) + " SET RECOVERY SIMPLE; ALTER DATABASE " + quoteName(good) + " SET RECOVERY FULL")
	must("USE " + quoteName(good) + "; CREATE TABLE dbo.t (id int); INSERT dbo.t VALUES (1); USE master")
	damage(must, bad)

	task := func(o engine.BackupOptions, names ...string) engine.Task {
		o.Folder, o.Checksum, o.Verify, o.Subfolders = folder, true, true, true
		return engine.Task{Kind: engine.TaskBackup, Databases: engine.DatabaseSet{Mode: engine.SetList, Names: names}, Backup: o}
	}
	backup := func(o engine.BackupOptions, names ...string) (errs, info string) {
		t.Helper()
		script, err := srv.(engine.TaskScripter).TaskScript(task(o, names...))
		if err != nil {
			t.Fatal(err)
		}
		errs, info, _ = run(script)
		return errs, info
	}
	state := func(name string) engine.BackupState {
		t.Helper()
		x, err := srv.(engine.BackupInformer).BackupInfo(ctx)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range x.Databases {
			if d.Name == name {
				return d
			}
		}
		t.Fatal("no", name)
		return engine.BackupState{}
	}

	// A log backup before the first full one, and of a SIMPLE database.
	errs, _ := backup(engine.BackupOptions{Type: "log"}, good, simple)
	if !strings.Contains(errs, "no current database backup") || !strings.Contains(errs, simple+": the recovery model is SIMPLE") || !strings.Contains(errs, "BACKUP LOG failed for: "+good+", "+simple) {
		t.Errorf("log first:\n%s", errs)
	}
	// With FullFirst the full one is made, and only once.
	if errs, msgs := backup(engine.BackupOptions{Type: "log", FullFirst: true}, first); errs != "" || !strings.Contains(msgs, "one is made first") || state(first).Full == "" || state(first).Log == "" {
		t.Errorf("full first:\n%s\n%s", errs, msgs)
	}
	if errs, msgs := backup(engine.BackupOptions{Type: "log", FullFirst: true}, first); errs != "" || strings.Contains(msgs, "one is made first") {
		t.Errorf("full first, again:\n%s\n%s", errs, msgs)
	}
	// The damaged one has no full backup, so there is no log backup either.
	if errs, msgs := backup(engine.BackupOptions{Type: "log", FullFirst: true}, bad); !strings.Contains(errs, "BACKUP LOG failed for: "+bad) || strings.Contains(msgs, "_LOG_") {
		t.Errorf("full first, damaged:\n%s\n%s", errs, msgs)
	}
	if errs, _ = backup(engine.BackupOptions{Type: "diff"}, "master"); !strings.Contains(errs, "master can only have a full backup") {
		t.Errorf("master:\n%s", errs)
	}
	// Copy-only does not count as the last full backup.
	if errs, _ = backup(engine.BackupOptions{Type: "full", CopyOnly: true}, good); errs != "" || state(good).Full != "" {
		t.Errorf("copy-only: %s %+v", errs, state(good))
	}
	// The damaged one fails, by Agent too, and the others are done.
	agentRun(t, ctx, srv, task(engine.BackupOptions{Type: "full", Compression: "on"}, bad, good), "failed", "failed for: "+bad, good+": done")
	if state(good).Full == "" || state(bad).Full != "" {
		t.Errorf("full: %+v %+v", state(good), state(bad))
	}
	must("INSERT " + quoteName(good) + ".dbo.t VALUES (2)")
	errs, msgs := backup(engine.BackupOptions{Type: "diff"}, good)
	if errs != "" || !strings.Contains(msgs, "is valid") || !strings.Contains(msgs, "1 database(s), no errors") {
		t.Errorf("diff:\n%s\n%s", errs, msgs)
	}
	must("INSERT " + quoteName(good) + ".dbo.t VALUES (3)")
	agentRun(t, ctx, srv, task(engine.BackupOptions{Type: "log"}, good), "ok", "", good+": done")
	if x := state(good); x.Diff == "" || x.Log == "" {
		t.Errorf("last: %+v", x)
	}

	// Each backup has its own file, also in the same second.
	if _, _, r := run("SELECT COUNT(*) FROM msdb.dbo.backupset WHERE database_name = " + nstr(good) + " AND position > 1"); *r[0][0] != "0" {
		t.Error("two backups in one file")
	}
	// What the files are for: full, differential and log back into a database.
	file := func(kind, copyOnly string) string {
		t.Helper()
		_, _, r := run("SELECT TOP (1) m.physical_device_name FROM msdb.dbo.backupset b JOIN msdb.dbo.backupmediafamily m ON m.media_set_id = b.media_set_id WHERE b.database_name = " + nstr(good) + " AND b.type = '" + kind + "' AND b.is_copy_only = " + copyOnly + " ORDER BY b.backup_set_id DESC")
		if len(r) != 1 {
			t.Fatal("no backup", kind)
		}
		return nstr(*r[0][0])
	}
	restore := func(from, with string) string {
		return " FROM DISK = " + from + " WITH " + with
	}
	must("RESTORE DATABASE " + back + restore(file("D", "0"), "NORECOVERY, MOVE 'd' TO "+nstr(folder0(info.Folder)+back+".mdf")+", MOVE 'l' TO "+nstr(folder0(info.Folder)+back+".ldf")))
	must("RESTORE DATABASE " + back + restore(file("I", "0"), "NORECOVERY"))
	must("RESTORE LOG " + back + restore(file("L", "0"), "RECOVERY"))
	if _, _, r := run("SELECT COUNT(*) FROM " + back + ".dbo.t"); len(r) != 1 || *r[0][0] != "3" {
		t.Error("the restored database does not have the 3 rows")
	}
	if x := state(back); x.Full != "" {
		t.Errorf("a restored database without a backup: %+v", x)
	}

	// Encryption, only where there is no master key that belongs to somebody.
	if _, _, r := run("SELECT COUNT(*) FROM master.sys.symmetric_keys WHERE name = '##MS_DatabaseMasterKey##'"); *r[0][0] != "0" {
		t.Log("master has a master key: encryption not tested")
		return
	}
	must("USE master; CREATE MASTER KEY ENCRYPTION BY PASSWORD = 'Godbm-" + time.Now().Format("150405.000") + "-test'")
	defer run("USE master; DROP MASTER KEY")
	must("CREATE CERTIFICATE [godbm_backup]]cert] WITH SUBJECT = 'GODBManager test'")
	defer run("USE master; DROP CERTIFICATE [godbm_backup]]cert]")
	x, err := srv.(engine.BackupInformer).BackupInfo(ctx)
	if err != nil || len(x.Certificates) != 1 || x.Certificates[0] != "godbm_backup]cert" {
		t.Errorf("certificates: %v %v", x, err)
	}
	if errs, msgs = backup(engine.BackupOptions{Type: "full", Certificate: "godbm_backup]cert"}, simple); errs != "" {
		t.Errorf("encrypted:\n%s\n%s", errs, msgs)
	}
	if _, _, r := run("SELECT TOP (1) key_algorithm FROM msdb.dbo.backupset WHERE database_name = " + nstr(simple) + " ORDER BY backup_set_id DESC"); len(r) != 1 || r[0][0] == nil || *r[0][0] != "aes_256" {
		t.Error("the backup is not encrypted")
	}
}

func folder0(f string) string { return strings.TrimRight(f, "/") + "/" }
