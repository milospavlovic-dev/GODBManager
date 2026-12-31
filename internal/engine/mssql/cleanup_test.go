package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestCleanupScript(t *testing.T) {
	script := func(o engine.CleanupOptions) (string, error) {
		return taskScript(engine.Task{Kind: engine.TaskCleanup, Databases: engine.DatabaseSet{Mode: engine.SetUser}, Cleanup: o})
	}
	for _, c := range []struct {
		o         engine.CleanupOptions
		want, not []string
	}{
		{engine.CleanupOptions{FileDays: 14, Folder: `D:\O'Neil\`, BackupDays: 60, JobDays: 30},
			[]string{"DATEADD(day, -14, GETDATE())", `@folder nvarchar(300) = N'D:\O''Neil\'`, "@dry bit = 0", "xp_delete_file 0, @file", "IF @failed <> N''\n    RAISERROR(N'Backup history: left", "DATEADD(day, -60, GETDATE())", "DATEADD(day, -30, GETDATE())", "sp_delete_backuphistory", "sp_purge_jobhistory", "N'GODBManager task'"}, nil},
		{engine.CleanupOptions{FileDays: 1, Folder: "/", DryRun: true},
			[]string{"@folder nvarchar(300) = N'/'", "@dry bit = 1"}, []string{"sp_delete_backuphistory", "sp_purge_jobhistory"}},
		{engine.CleanupOptions{FileDays: 5, LogHours: 24, Folder: "/b"}, []string{"@cutoff datetime = DATEADD(day, -5, GETDATE())", "@logcutoff datetime = DATEADD(hour, -24, GETDATE())"}, nil},
		{engine.CleanupOptions{LogHours: 24, Folder: "/b"}, []string{"@cutoff datetime = NULL", "xp_delete_file"}, nil},
		{engine.CleanupOptions{BackupDays: 60}, []string{"SET NOCOUNT ON", "sp_delete_backuphistory"}, []string{"xp_delete_file", "@failed", "sp_delete_job"}},
		{engine.CleanupOptions{JobDays: 60}, []string{"sp_purge_jobhistory", "sp_delete_job"}, []string{"sp_delete_backuphistory"}},
	} {
		got, err := script(c.o)
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range c.want {
			if !strings.Contains(got, w) {
				t.Errorf("no %q in\n%s", w, got)
			}
		}
		for _, w := range c.not {
			if strings.Contains(got, w) {
				t.Errorf("%q in\n%s", w, got)
			}
		}
	}
	for name, o := range map[string]engine.CleanupOptions{
		"nothing":       {Folder: "/b"},
		"negative":      {JobDays: -1},
		"too long":      {JobDays: 36501},
		"no folder":     {FileDays: 7},
		"relative":      {FileDays: 7, Folder: "b"},
		"logs longer":   {FileDays: 1, LogHours: 25, Folder: "/b"},
		"logs, history": {LogHours: 49, Folder: "/b", BackupDays: 2},
		"negative logs": {LogHours: -1, Folder: "/b"},
		"short history": {FileDays: 30, Folder: "/b", BackupDays: 29},
	} {
		if _, err := script(o); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
