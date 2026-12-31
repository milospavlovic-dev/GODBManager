package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestIndexScript(t *testing.T) {
	script := func(o engine.IndexOptions) (string, error) {
		return taskScript(engine.Task{Kind: engine.TaskIndexes, Databases: engine.DatabaseSet{Mode: engine.SetUser}, Indexes: o})
	}
	got, err := script(engine.IndexOptions{Reorganize: 5, Rebuild: 30, MinPages: 1000, Online: true, SortInTempdb: true, MaxDOP: 2, Statistics: "modified", FullScan: true, Minutes: 60})
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range []string{"@reorganize = 5, @rebuild = 30, @pages = 1000, @online = 1, @with = N' WITH (ONLINE = ON, SORT_IN_TEMPDB = ON, MAXDOP = 2)'",
		"@all = 0, @since = @start, @with = N', FULLSCAN, MAXDOP = 2'", "SET QUOTED_IDENTIFIER", "@minutes int = 60;", "is_read_only"} {
		if !strings.Contains(got, w) {
			t.Errorf("no %q in\n%s", w, got)
		}
	}
	if got, err = script(engine.IndexOptions{Statistics: "all"}); err != nil || strings.Contains(got, "ALTER INDEX") || !strings.Contains(got, "@all = 1") {
		t.Errorf("only statistics: %v\n%s", err, got)
	}
	if got, err = script(engine.IndexOptions{Rebuild: 30}); err != nil || strings.Contains(got, "UPDATE STATISTICS '") {
		t.Errorf("only indexes: %v\n%s", err, got)
	}
	for name, o := range map[string]engine.IndexOptions{
		"nothing":    {},
		"order":      {Reorganize: 30, Rebuild: 30},
		"percent":    {Rebuild: 101},
		"statistics": {Rebuild: 30, Statistics: "x"},
		"minutes":    {Rebuild: 30, Minutes: -1},
	} {
		if _, err := script(o); err == nil {
			t.Errorf("%s: no error", name)
		}
	}
}
