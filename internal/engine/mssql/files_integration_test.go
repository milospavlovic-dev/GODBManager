//go:build integration

package mssql

import (
	"context"
	"path"
	"strings"
	"testing"
	"time"

	"godbmanager/internal/engine"
)

func TestListFolder(t *testing.T) {
	eng, _ := openSession(t)
	srv := eng.(*server)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	list := func(p string, start bool) *engine.Folder {
		t.Helper()
		x, err := srv.ListFolder(ctx, p, start)
		if err != nil {
			t.Fatalf("%s: %v", p, err)
		}
		return x
	}
	// A database file is there on every server, and says where to look.
	var file string
	if err := srv.meta.QueryRowContext(ctx, `SELECT physical_name FROM sys.master_files WHERE database_id = 1 AND file_id = 1`).Scan(&file); err != nil {
		t.Fatal(err)
	}
	dir := path.Dir(file)
	for _, p := range []string{dir, dir + "/", file} {
		x := list(p, false)
		if x.Path != dir || x.Parent != path.Dir(dir) || len(x.Drives) == 0 {
			t.Fatalf("%s: %+v", p, x)
		}
		found, files := false, false
		for _, e := range x.Entries {
			files = files || !e.Folder
			if e.Folder && files {
				t.Errorf("the folder %s is after a file", e.Name)
			}
			if e.Path == file {
				found = !e.Folder && e.Size > 0 && e.Time != ""
			}
			if path.Dir(e.Path) != dir {
				t.Errorf("%s is not in %s", e.Path, dir)
			}
		}
		if !found {
			t.Errorf("%s is not in the list of %s", file, p)
		}
	}
	// The server writes its log all the time: the time must be that of its clock.
	var log, now string
	if err := srv.meta.QueryRowContext(ctx, `SELECT CAST(SERVERPROPERTY('ErrorLogFileName') AS nvarchar(300)), CONVERT(varchar(19), SYSDATETIME(), 120)`).Scan(&log, &now); err != nil {
		t.Fatal(err)
	}
	newest := ""
	for _, e := range list(path.Dir(log), false).Entries {
		if !e.Folder {
			newest = max(newest, e.Time)
		}
	}
	a, _ := time.Parse(time.DateTime, now)
	b, _ := time.Parse(time.DateTime, newest)
	if d := a.Sub(b); d < -time.Minute || d > 30*time.Minute {
		t.Errorf("the newest file is of %s, and it is %s", newest, now)
	}
	if x := list("/", false); x.Parent != "" || len(x.Entries) == 0 {
		t.Errorf("the top: %+v", x)
	}
	home := list("", true).Path
	if x := list("/not/there/x.bak", true); x.Path != home || home == "" {
		t.Errorf("start is %s and %s", x.Path, home)
	}
	for _, p := range []string{"", "/not/there", "/" + strings.Repeat("š", 300)} {
		if _, err := srv.ListFolder(ctx, p, false); err == nil || !strings.Contains(err.Error(), "has no folder") {
			t.Errorf("%.30q: %v", p, err)
		}
	}
}
