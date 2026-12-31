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

func TestRestore(t *testing.T) {
	eng, sess := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 110*time.Second)
	defer cancel()
	const db, copyDB = "godbm_restore_a'%s", "godbm_restore_b"
	run := func(q string) (errs, info string) {
		t.Helper()
		c := &collect{}
		if err := sess.Execute(ctx, engine.Request{Text: q}, c); err != nil {
			t.Fatal(err)
		}
		for _, m := range c.msgs {
			if m.Error {
				errs += m.Text + "\n"
			} else {
				info += m.Text + "\n"
			}
		}
		return errs, info
	}
	must := func(q string) {
		t.Helper()
		if errs, _ := run(q); errs != "" {
			t.Fatalf("%.120s: %s", q, errs)
		}
	}
	text := func(q string) (s string) {
		t.Helper()
		if err := srv.meta.QueryRowContext(ctx, q).Scan(&s); err != nil {
			t.Fatalf("%.120s: %v", q, err)
		}
		return s
	}
	info, err := srv.BackupInfo(ctx)
	if err != nil {
		t.Fatal(err)
	}
	folder := folder0(info.Folder) + "godbm_restore_test/"
	path := func(f string) string { return folder + f }
	files := []string{"f1.bak", "l1.trn", "d1.bak", "l2.trn", "l3.trn", "l4.trn", "l5.trn", "bad.bak"}
	clean := func() {
		for _, n := range []string{db, copyDB} {
			run("USE master; IF DB_ID(" + nstr(n) + ") IS NOT NULL BEGIN IF DATABASEPROPERTYEX(" + nstr(n) + ", 'Status') = N'ONLINE' ALTER DATABASE " + quoteName(n) + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DROP DATABASE " + quoteName(n) + "; END")
		}
		// DROP DATABASE leaves the files of a restore that broke.
		for _, f := range []string{"godbm_restore_a.mdf", "godbm_restore_a.ldf", copyDB + ".mdf", copyDB + "_log.ldf"} {
			f = nstr("/var/opt/mssql/data/" + f)
			run("IF EXISTS (SELECT 1 FROM sys.dm_os_file_exists(" + f + ") WHERE file_exists = 1) AND NOT EXISTS (SELECT 1 FROM sys.master_files WHERE physical_name = " + f + ") EXEC master.sys.xp_delete_files " + f)
		}
		// The backups of the end of the log go to the default folder.
		run("DECLARE @f nvarchar(400); DECLARE f CURSOR LOCAL STATIC FOR SELECT m.physical_device_name FROM msdb.dbo.backupset b JOIN msdb.dbo.backupmediafamily m ON m.media_set_id = b.media_set_id WHERE b.database_name = " + nstr(db) + " AND m.physical_device_name LIKE N'%/godbm[_]restore[_]a%[_]TAIL[_]%'; OPEN f; FETCH f INTO @f; WHILE @@FETCH_STATUS = 0 BEGIN EXEC master.sys.xp_delete_files @f; FETCH f INTO @f; END")
		for _, f := range files {
			run("IF EXISTS (SELECT 1 FROM sys.dm_os_file_exists(" + nstr(path(f)) + ") WHERE file_exists = 1) EXEC master.sys.xp_delete_files " + nstr(path(f)))
		}
		for _, n := range []string{db, copyDB} {
			run("EXEC msdb.dbo.sp_delete_database_backuphistory " + nstr(n))
		}
	}
	clean()
	defer func() { clean(); run("EXEC master.sys.xp_delete_files " + nstr(strings.TrimRight(folder, "/"))) }()
	must("EXEC master.sys.xp_create_subdir " + nstr(folder))
	must("CREATE DATABASE " + quoteName(db) + " ON (NAME = d, FILENAME = " + nstr(folder0(info.Folder)+"godbm_restore_a.mdf") + ") LOG ON (NAME = l, FILENAME = " + nstr(folder0(info.Folder)+"godbm_restore_a.ldf") + ")")
	must("ALTER DATABASE " + quoteName(db) + " SET RECOVERY FULL; ")
	must("CREATE TABLE " + quoteName(db) + ".dbo.t (id int)")
	insert := func(n int) { t.Helper(); must(fmt.Sprintf("INSERT %s.dbo.t VALUES (%d)", quoteName(db), n)) }
	backup := func(what, f string, more string) {
		t.Helper()
		must("BACKUP " + what + " " + quoteName(db) + " TO DISK = " + nstr(path(f)) + " WITH INIT, CHECKSUM" + more)
	}
	rows := func(name string) string {
		t.Helper()
		return text("SELECT CONCAT(COUNT(*), ':', MAX(id)) FROM " + quoteName(name) + ".dbo.t")
	}

	insert(1)
	backup("DATABASE", "f1.bak", "")
	insert(2)
	backup("LOG", "l1.trn", "")
	insert(3)
	backup("DATABASE", "d1.bak", ", DIFFERENTIAL")
	insert(4)
	backup("LOG", "l2.trn", "")
	backup("LOG", "l3.trn", "") // nothing happened in this one
	// Another file, which only the logs know.
	must("ALTER DATABASE " + quoteName(db) + " ADD FILE (NAME = d2, FILENAME = " + nstr(folder0(info.Folder)+"godbm_restore_a2.ndf") + ")")
	insert(5)
	time.Sleep(1100 * time.Millisecond)
	before6 := text("SELECT CONVERT(varchar(19), GETDATE(), 120)")
	time.Sleep(1100 * time.Millisecond)
	insert(6)
	time.Sleep(1100 * time.Millisecond)
	backup("LOG", "l4.trn", "")

	history := engine.RestoreSource{Database: db}
	plan := func(r engine.RestoreRequest) *engine.RestorePlan {
		t.Helper()
		p, err := srv.RestorePlan(ctx, r)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	kinds := func(p *engine.RestorePlan) (s string) {
		for _, x := range p.Steps {
			s += x.Type[:1]
		}
		return s
	}
	dropCopy := func() {
		t.Helper()
		must("USE master; IF DB_ID(N'" + copyDB + "') IS NOT NULL DROP DATABASE " + copyDB)
	}
	restore := func(r engine.RestoreRequest, steps, want string) *engine.RestorePlan {
		t.Helper()
		p := plan(r)
		if kinds(p) != steps {
			t.Errorf("%s: steps %s, want %s", r.To, kinds(p), steps)
		}
		if errs, msgs := run(p.Script); errs != "" {
			t.Fatalf("%s: %s\n%s\n%s", r.To, errs, msgs, p.Script)
		}
		if got := rows(r.Target); got != want {
			t.Errorf("%s: rows %s, want %s", r.To, got, want)
		}
		return p
	}

	// Into a new database: to the end, to a moment, to one backup.
	p := restore(engine.RestoreRequest{Source: history, To: "latest", Target: copyDB, Verify: true}, "fdlll", "6:6")
	if len(p.Files) != 3 || p.Replaces {
		t.Errorf("files: %+v", p.Files)
	}
	if _, err := srv.RestorePlan(ctx, engine.RestoreRequest{Source: history, To: "latest", Target: copyDB}); err == nil {
		t.Error("an existing database would be replaced")
	}
	dropCopy()
	restore(engine.RestoreRequest{Source: history, To: "time", Time: strings.Replace(before6, " ", "T", 1), Target: copyDB}, "fdlll", "5:5")
	dropCopy()
	sets, err := srv.RestoreSets(ctx, history)
	if err != nil || len(sets.Sets) != 6 {
		t.Fatalf("sets: %+v %v", sets, err)
	}
	id := func(f string) string {
		for _, x := range sets.Sets {
			if x.File == path(f) {
				return x.ID
			}
		}
		t.Fatal("no set", f)
		return ""
	}
	restore(engine.RestoreRequest{Source: history, To: "set", Set: id("l1.trn"), Target: copyDB}, "fl", "2:2")
	dropCopy()

	// From files, as on another server, by Agent.
	from := engine.RestoreSource{Files: []string{path("l1.trn"), path("f1.bak"), path("d1.bak")}}
	p = plan(engine.RestoreRequest{Source: from, To: "latest", Target: copyDB, NoRecovery: true})
	if kinds(p) != "fd" {
		t.Errorf("files: %s", kinds(p))
	}
	agentID, err := srv.StartAgentTask(ctx, "godbm restore test", p.Script)
	if err != nil {
		t.Fatal(err)
	}
	for {
		x, err := srv.AgentTask(ctx, agentID)
		if err != nil {
			t.Fatal(err)
		}
		if x.State != "running" && x.State != "queued" {
			if x.State != "ok" || text("SELECT CAST(DATABASEPROPERTYEX(N'"+copyDB+"', 'Status') AS nvarchar(30))") != "RESTORING" {
				t.Errorf("by Agent: %+v", x)
			}
			break
		}
		time.Sleep(300 * time.Millisecond)
	}
	srv.DeleteAgentTask(ctx, agentID)
	dropCopy()

	if _, err := srv.RestoreSets(ctx, engine.RestoreSource{Files: []string{path("not_there.bak")}}); err == nil || !strings.Contains(err.Error(), "Cannot open backup device") {
		t.Errorf("a file that is not there: %v", err)
	}

	// Over the database itself, while somebody is in it.
	insert(7) // only in the log
	other, err := eng.Session(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer other.Close()
	c := &collect{}
	other.Execute(ctx, engine.Request{Text: "USE " + quoteName(db) + "; BEGIN TRAN; INSERT dbo.t VALUES (99)"}, c)
	restore(engine.RestoreRequest{Source: history, To: "time", Time: before6, Target: db, Overwrite: true, Tail: true, Verify: true}, "fdlll", "5:5")
	if x := text("SELECT user_access_desc FROM sys.databases WHERE name = " + nstr(db)); x != "MULTI_USER" {
		t.Error(x)
	}
	// Row 7 is in the backup of the end of the log: nothing was lost.
	restore(engine.RestoreRequest{Source: history, To: "latest", Target: copyDB}, "fdllll", "7:7")
	dropCopy()

	// The history goes on in a new fork, and is followed.
	insert(8)
	backup("LOG", "l5.trn", "")
	restore(engine.RestoreRequest{Source: history, To: "latest", Target: copyDB}, "fdlll", "6:8")
	dropCopy()

	// A file that is damaged after all: the old database stays, and works.
	p = plan(engine.RestoreRequest{Source: history, To: "set", Set: id("f1.bak"), Target: db, Overwrite: true, Tail: true})
	broken := strings.ReplaceAll(p.Script, "f1.bak", "not_there.bak")
	if errs, _ := run(broken); !strings.Contains(errs, "Nothing was restored") {
		t.Errorf("broken: %s", errs)
	}
	if x := text("SELECT CONCAT(state_desc, ' ', user_access_desc) FROM sys.databases WHERE name = " + nstr(db)); x != "ONLINE MULTI_USER" || rows(db) != "6:8" {
		t.Errorf("after a failure: %s %s", x, rows(db))
	}

	// The backup breaks in the middle: the old database is gone, and that is
	// what is said. DBCC WRITEPAGE damages a page of the copy.
	must("CREATE DATABASE " + copyDB + "; ALTER DATABASE " + copyDB + " SET RECOVERY SIMPLE; ALTER DATABASE " + copyDB + " SET PAGE_VERIFY CHECKSUM")
	must("USE " + copyDB + "; CREATE TABLE t (id int IDENTITY, c char(8000) NOT NULL DEFAULT 'x'); SET NOCOUNT ON; INSERT t DEFAULT VALUES; DECLARE @n int = 0; WHILE @n < 9 BEGIN INSERT t (c) SELECT c FROM t; SET @n += 1; END; CHECKPOINT")
	page := text("SELECT CAST(MAX(allocated_page_page_id) AS varchar(20)) FROM sys.dm_db_database_page_allocations(DB_ID(N'" + copyDB + "'), OBJECT_ID(N'" + copyDB + ".dbo.t'), NULL, NULL, 'DETAILED') WHERE page_type = 1")
	must("USE master; ALTER DATABASE " + copyDB + " SET SINGLE_USER WITH ROLLBACK IMMEDIATE; DBCC WRITEPAGE (N'" + copyDB + "', 1, " + page + ", 4000, 1, 0x41, 1) WITH NO_INFOMSGS; ALTER DATABASE " + copyDB + " SET MULTI_USER")
	run("BACKUP DATABASE " + copyDB + " TO DISK = " + nstr(path("bad.bak")) + " WITH INIT, CHECKSUM, CONTINUE_AFTER_ERROR")
	dropCopy()
	for target, overwrite := range map[string]bool{db: true, copyDB: false} {
		p = plan(engine.RestoreRequest{Source: history, To: "set", Set: id("f1.bak"), Target: target, Overwrite: overwrite, Tail: true})
		bad := strings.ReplaceAll(p.Script, "f1.bak", "bad.bak")
		for _, f := range p.Files { // the damaged backup is of another database
			bad = strings.ReplaceAll(bad, "MOVE "+nstr(f.Name), "MOVE "+nstr(map[bool]string{true: copyDB + "_log", false: copyDB}[strings.HasSuffix(f.Path, ".ldf")]))
		}
		errs, _ := run(bad)
		state := text("SELECT COALESCE((SELECT state_desc FROM sys.databases WHERE name = " + nstr(target) + "), 'none')")
		t.Logf("%s after a break: %s\n%s", target, state, errs)
		if state == "ONLINE" || state != "none" && !strings.Contains(errs, "is not usable") {
			t.Errorf("%s: %s, said:\n%s", target, state, errs)
		}
	}
}
