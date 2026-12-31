package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestCheckDBScript(t *testing.T) {
	user := engine.DatabaseSet{Mode: engine.SetUser}
	got, err := taskScript(engine.Task{Kind: engine.TaskCheckDB, Databases: engine.DatabaseSet{Mode: engine.SetList, Names: []string{"a'b"}},
		CheckDB: engine.CheckDBOptions{PhysicalOnly: true, NoIndex: true, TabLock: true, MaxDOP: 2}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"N'a''b'", "QUOTENAME(@db) + N', NOINDEX) WITH NO_INFOMSGS, ALL_ERRORMSGS, PHYSICAL_ONLY, TABLOCK, MAXDOP = 2;'", "@@ERROR"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in\n%s", want, got)
		}
	}
	// It hides what DBCC finds (ADR-0019).
	if strings.Contains(got, "BEGIN TRY") {
		t.Error("TRY around DBCC CHECKDB")
	}
	for name, bad := range map[string]engine.Task{
		"kind":     {Kind: "x", Databases: user},
		"no mode":  {Kind: engine.TaskCheckDB},
		"no names": {Kind: engine.TaskCheckDB, Databases: engine.DatabaseSet{Mode: engine.SetExcept}},
		"empty":    {Kind: engine.TaskCheckDB, Databases: engine.DatabaseSet{Mode: engine.SetList, Names: []string{""}}},
		"options":  {Kind: engine.TaskCheckDB, Databases: user, CheckDB: engine.CheckDBOptions{PhysicalOnly: true, Extended: true}},
		"maxdop":   {Kind: engine.TaskCheckDB, Databases: user, CheckDB: engine.CheckDBOptions{MaxDOP: -1}},
	} {
		if _, err := taskScript(bad); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
