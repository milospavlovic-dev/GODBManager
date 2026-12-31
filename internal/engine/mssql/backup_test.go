package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestBackupScript(t *testing.T) {
	user := engine.DatabaseSet{Mode: engine.SetUser}
	script := func(o engine.BackupOptions) (string, error) {
		return taskScript(engine.Task{Kind: engine.TaskBackup, Databases: user, Backup: o})
	}
	for _, c := range []struct {
		o    engine.BackupOptions
		want []string
		not  []string
	}{
		{engine.BackupOptions{Type: "full", Folder: `D:\O'Neil\`, Checksum: true, Verify: true, CopyOnly: true, Compression: "on", Certificate: "a]b"},
			[]string{`SET @folder = N'D:\O''Neil';`, `N'\' + @name + N'_FULL_'`, "N'.bak'", "BACKUP DATABASE @db", "WITH COPY_ONLY, COMPRESSION, CHECKSUM, ENCRYPTION (ALGORITHM = AES_256, SERVER CERTIFICATE = [a]]b]);", "VERIFYONLY FROM DISK = @file WITH CHECKSUM"},
			[]string{"BEGIN TRY", "xp_create_subdir", "recovery_model"}},
		{engine.BackupOptions{Type: "log", Folder: "/backup", Subfolders: true},
			[]string{"SET @folder = N'/backup/' + @name;", "xp_create_subdir", "BACKUP LOG @db TO DISK = @file;", "N'.trn'", "recovery_model = 3"},
			[]string{"VERIFYONLY"}},
		{engine.BackupOptions{Type: "diff", Folder: `\\nas\sql`, Compression: "off"},
			[]string{`N'\\nas\sql'`, "WITH DIFFERENTIAL, NO_COMPRESSION;", "N'master'"}, nil},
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
	for name, o := range map[string]engine.BackupOptions{
		"type":        {Folder: "/b"},
		"no folder":   {Type: "full", Folder: " "},
		"relative":    {Type: "full", Folder: `b\c`},
		"line":        {Type: "full", Folder: "/b\nGO"},
		"diff copy":   {Type: "diff", Folder: "/b", CopyOnly: true},
		"compression": {Type: "full", Folder: "/b", Compression: "x"},
	} {
		if _, err := script(o); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
