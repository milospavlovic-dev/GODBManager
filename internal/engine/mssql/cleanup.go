package mssql

import (
	_ "embed"
	"errors"
	"fmt"
	"strings"

	"godbmanager/internal/engine"
)

// The cleanup task (ADR-0019 §7). It deletes only backup files that msdb
// knows, and never one that a restore to a time within the limit needs.

//go:embed queries/task_cleanup_files.sql
var taskCleanupFiles string

func cleanupScript(t engine.Task) (string, error) {
	o := t.Cleanup
	for _, d := range []int{o.FileDays, o.BackupDays, o.JobDays} {
		if d < 0 || d > 36500 {
			return "", errors.New("The number of days must be from 0 to 36500.")
		}
	}
	if o.LogHours < 0 || o.LogHours > 36500*24 {
		return "", errors.New("The number of hours must be from 0 to 876000.")
	}
	files := o.FileDays > 0 || o.LogHours > 0
	switch {
	case !files && o.BackupDays == 0 && o.JobDays == 0:
		return "", errors.New("Nothing is chosen: every limit is 0.")
	case o.FileDays > 0 && o.LogHours > o.FileDays*24:
		return "", errors.New("Keep the full backups at least as long as the log backups: without them the logs cannot be restored.")
	case o.BackupDays > 0 && (o.BackupDays < o.FileDays || o.BackupDays*24 < o.LogHours):
		return "", errors.New("Keep the backup history at least as long as the backup files: without it the files cannot be found.")
	}
	dry := "0"
	if o.DryRun {
		dry = "1"
	}
	var b strings.Builder
	if files {
		cutoff, logCutoff := "NULL", "NULL"
		if o.FileDays > 0 {
			cutoff = fmt.Sprintf("DATEADD(day, -%d, GETDATE())", o.FileDays)
		}
		if o.LogHours > 0 {
			logCutoff = fmt.Sprintf("DATEADD(hour, -%d, GETDATE())", o.LogHours)
		}
		folder, sep, err := backupFolder(o.Folder)
		if err != nil {
			return "", err
		}
		s, err := forDatabases(t.Databases, dbLoop{
			title: "Clean Up Backup Files and History",
			what:  "Cleanup of backup files",
			declare: fmt.Sprintf(`DECLARE @cutoff datetime = %s, -- for full and differential backups, NULL leaves them
        @logcutoff datetime = %s, -- for log backups, NULL is as the full ones
        @folder nvarchar(300) = %s,
        @dry bit = %s, -- 1 only says what it would delete
        @keep datetime, -- the history since then stays, whatever its limit
        @oldest datetime, @base datetime, @logbase datetime, @age int, @file nvarchar(260), @text nvarchar(30), @n int, @files int = 0;
IF OBJECT_ID(N'tempdb..#godbm_files') IS NOT NULL DROP TABLE #godbm_files; -- from an earlier run in this session
CREATE TABLE #godbm_files (id int IDENTITY PRIMARY KEY, name nvarchar(260) NOT NULL);
IF OBJECT_ID(N'tempdb..#godbm_good') IS NOT NULL DROP TABLE #godbm_good;
CREATE TABLE #godbm_good (type char(1), started datetime, finished datetime, uuid uniqueidentifier, base uniqueidentifier);
`, cutoff, logCutoff, nstr(folder+sep), dry),
			body: taskCleanupFiles,
		})
		if err != nil {
			return "", err
		}
		b.WriteString(s)
		if o.DryRun {
			b.WriteString("RAISERROR(N'%d backup file(s) would be deleted. Nothing was.', 0, 1, @files) WITH NOWAIT;\n")
		} else {
			b.WriteString("RAISERROR(N'%d backup file(s) deleted.', 0, 1, @files) WITH NOWAIT;\n")
		}
	} else {
		b.WriteString("-- Clean Up Backup Files and History\nSET NOCOUNT ON;\nSET XACT_ABORT OFF;\nDECLARE @dry bit = " + dry + "; -- 1 only says what it would delete\n")
	}
	if o.BackupDays == 0 && o.JobDays == 0 {
		return b.String(), nil
	}
	if !files {
		b.WriteString("DECLARE @oldest datetime;\n")
	}
	b.WriteString("\nDECLARE @day nvarchar(10), @rows int, @bad bit = 0;\n")
	if o.BackupDays > 0 {
		cond, keep := "", ""
		if files {
			// Without its history a file is never found again.
			b.WriteString("IF @failed <> N''\n    RAISERROR(N'Backup history: left as it is, because the files are not all cleaned up.', 0, 1) WITH NOWAIT;\nELSE\n")
			cond = " -- the files are done"
			keep = "    IF @keep < @oldest SELECT @oldest = @keep, @day = CONVERT(nvarchar(10), @keep, 120);\n"
		}
		fmt.Fprintf(&b, `BEGIN%[1]s
    SELECT @oldest = DATEADD(day, -%[2]d, GETDATE()), @day = CONVERT(nvarchar(10), DATEADD(day, -%[2]d, GETDATE()), 120);
%[3]s    SELECT @rows = COUNT(*) FROM msdb.dbo.backupset WHERE backup_finish_date < @oldest;
    RAISERROR(N'Backup history: %%d backup(s) before %%s', 0, 1, @rows, @day) WITH NOWAIT;
    IF @dry = 0
    BEGIN
        EXEC msdb.dbo.sp_delete_backuphistory @oldest_date = @oldest;
        IF @@ERROR <> 0 SET @bad = 1;
    END;
END;
`, cond, o.BackupDays, keep)
	}
	if o.JobDays > 0 {
		fmt.Fprintf(&b, `SELECT @oldest = DATEADD(day, -%[1]d, GETDATE()), @day = CONVERT(nvarchar(10), @oldest, 120);
SELECT @rows = COUNT(*) FROM msdb.dbo.sysjobhistory WHERE run_date < CAST(CONVERT(char(8), @oldest, 112) AS int);
RAISERROR(N'Job history: %%d row(s) before %%s', 0, 1, @rows, @day) WITH NOWAIT;
IF @dry = 0
BEGIN
    EXEC msdb.dbo.sp_purge_jobhistory @oldest_date = @oldest;
    IF @@ERROR <> 0 SET @bad = 1;
END;
-- The jobs of single tasks that GODBManager made. Each has run once.
DECLARE @job uniqueidentifier, @name sysname;
DECLARE jobs CURSOR LOCAL STATIC READ_ONLY FORWARD_ONLY FOR
SELECT j.job_id, j.name
  FROM msdb.dbo.sysjobs AS j
  JOIN msdb.dbo.syscategories AS c ON c.category_id = j.category_id
 WHERE c.name = %[2]s AND j.date_created < @oldest
   AND NOT EXISTS (SELECT 1 FROM msdb.dbo.sysjobschedules AS x WHERE x.job_id = j.job_id)
   AND NOT EXISTS (SELECT 1 FROM msdb.dbo.sysjobactivity AS a
                    WHERE a.job_id = j.job_id AND a.session_id = (SELECT MAX(session_id) FROM msdb.dbo.syssessions)
                      AND a.start_execution_date IS NOT NULL AND a.stop_execution_date IS NULL);
OPEN jobs;
FETCH NEXT FROM jobs INTO @job, @name;
WHILE @@FETCH_STATUS = 0
BEGIN
    IF @dry = 1
        RAISERROR(N'would delete the job %%s', 0, 1, @name) WITH NOWAIT;
    ELSE
    BEGIN
        RAISERROR(N'delete the job %%s', 0, 1, @name) WITH NOWAIT;
        EXEC msdb.dbo.sp_delete_job @job_id = @job;
        IF @@ERROR <> 0 SET @bad = 1;
    END;
    FETCH NEXT FROM jobs INTO @job, @name;
END;
CLOSE jobs;
DEALLOCATE jobs;
`, o.JobDays, nstr(agentCategory))
	}
	b.WriteString("IF @bad = 1\n    RAISERROR(N'Cleanup of the history failed.', 16, 1);\nELSE IF @dry = 1\n    RAISERROR(N'Nothing was deleted: this only shows what would be.', 0, 1) WITH NOWAIT;\n")
	return b.String(), nil
}
