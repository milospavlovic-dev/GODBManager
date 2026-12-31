package mssql

import (
	"errors"
	"reflect"
	"testing"

	"godbmanager/internal/engine"
)

func TestWithActions(t *testing.T) {
	nodes := withActions([]engine.Node{
		{Kind: "database", Name: "AW"},
		{Kind: "database", Name: "master"},
		{Kind: "database", Name: "Old", Leaf: true},
		{Kind: "table", Schema: "Sales", Name: "Order]s"},
		{Kind: "procedure", Schema: "dbo", Name: "usp"},
		{Kind: "column", Name: "ID", Leaf: true},
		{Kind: "tables"},
	})
	want := []engine.Node{
		{Kind: "database", Name: "AW", Type: "Database", Copy: "[AW]", Actions: []string{engine.ActNewQuery, engine.ActScriptAs, engine.ActScriptAll, engine.ActBackup, engine.ActRestore, engine.ActCheckDB, engine.ActIndexes, engine.ActCopyName, engine.ActDropDB},
			Scripts: []string{engine.ScriptCreate, engine.ScriptDrop, engine.ScriptDropCreate}},
		{Kind: "database", Name: "master", Copy: "[master]", Actions: []string{engine.ActNewQuery, engine.ActBackup, engine.ActCheckDB, engine.ActIndexes, engine.ActCopyName}},
		{Kind: "database", Name: "Old", Leaf: true, Copy: "[Old]", Actions: []string{engine.ActCopyName, engine.ActDropDB}},
		{Kind: "table", Schema: "Sales", Name: "Order]s", Type: "Table", Copy: "[Sales].[Order]]s]",
			Actions: []string{engine.ActSelectTop, engine.ActEditTop, engine.ActScriptAs, engine.ActIndexList, engine.ActCopyName}, Scripts: scriptKinds("table", false)},
		{Kind: "procedure", Schema: "dbo", Name: "usp", Type: "Stored Procedure", Copy: "[dbo].[usp]",
			Actions: []string{engine.ActScriptAs, engine.ActCopyName}, Scripts: scriptKinds("procedure", false)},
		{Kind: "column", Name: "ID", Leaf: true, Copy: "[ID]", Actions: []string{engine.ActCopyName}},
		{Kind: "tables"},
	}
	if !reflect.DeepEqual(nodes, want) {
		t.Fatalf("got  %+v\nwant %+v", nodes, want)
	}
}

func TestSplit(t *testing.T) {
	s := &server{}
	b, err := s.Split("SELECT 1\nGO 2\nSELECT 2\n")
	if err != nil || len(b) != 2 || b[0].Repeat != 2 || b[1].StartLine != 3 {
		t.Fatalf("split: %+v %v", b, err)
	}
	_, err = s.Split("SELECT 1\nGO 0\n")
	var se *engine.ScriptError
	if !errors.As(err, &se) || se.Line != 2 {
		t.Fatalf("bad GO: %v", err)
	}
}
