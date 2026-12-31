package mssql

import (
	"errors"
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func p(s string) *string { return &s }

func col(name, base string) editColumn {
	return editColumn{DataColumn: engine.DataColumn{Name: name, Type: base}, base: base, cmp: true}
}

func TestEditLiterals(t *testing.T) {
	good := []struct{ base, in, want string }{
		{"varchar", "O'Brien", "'O''Brien'"},
		{"varchar", "Žika", "N'Žika'"},
		{"nvarchar", "", "N''"},
		{"nvarchar", "a\\\nb", "(CAST(N'' AS nvarchar(max)) + N'a\\' + N'\nb')"},
		{"varchar", "a\\\r\nb", "(CAST('' AS varchar(max)) + 'a\\' + CHAR(13) + '\nb')"},
		{"bit", "True", "1"}, {"int", " -5 ", "-5"}, {"money", "1.5000", "1.5000"},
		{"float", "1.5", "1.5E0"}, {"float", "1E-07", "1E-07"}, {"real", "1.1", "CAST(1.1E0 AS real)"},
		{"date", "2026-12-25", "'2026-12-25'"},
		{"datetime", "2026-12-25", "'2026-12-25T00:00:00'"},
		{"datetime", "2026-12-25 10:20:30.997", "'2026-12-25T10:20:30.997'"},
		{"datetimeoffset", "2026-12-25 10:20:30.1234567 +01:00", "'2026-12-25T10:20:30.1234567+01:00'"},
		{"varbinary", "0x", "0x"}, {"varbinary", "0x0aFF", "0x0aFF"},
	}
	for _, g := range good {
		c := col("c", g.base)
		if got, err := c.literal(p(g.in)); err != nil || got != g.want {
			t.Errorf("%s %q = %q %v, want %q", g.base, g.in, got, err, g.want)
		}
	}
	for _, b := range [][2]string{{"int", "1; DROP TABLE x"}, {"int", "1.5"}, {"decimal", "1,5"}, {"float", "NaN"}, {"bit", "2"},
		{"datetime", "25.12.2026"}, {"datetime", "12/25/2026"}, {"date", "2026-12-25' OR 1=1"}, {"varbinary", "0x1"},
		{"uniqueidentifier", "x"}, {"int", ""}, {"geography", "0x00"}, {"int", "1\n--"}} {
		c := col("c", b[0])
		if got, err := c.literal(p(b[1])); err == nil {
			t.Errorf("%s accepted %q as %s", b[0], b[1], got)
		}
	}
}

func editFixture() *editTable {
	id, name, note, ver := col("ID", "int"), col("Name", "nvarchar"), col("No]te", "varchar"), col("rv", "timestamp")
	id.Key, id.key, id.ReadOnly = true, true, "Identity"
	ver.ReadOnly = "rowversion"
	return &editTable{db: "d", schema: "dbo", name: "T", keyed: true, cols: []editColumn{id, name, note, ver}}
}

func TestBuildChanges(t *testing.T) {
	tb := editFixture()
	tb.cols = tb.cols[:3]
	old := []*string{p("7"), p("Ana"), nil}
	got, lines, err := buildChanges(tb, []engine.DataChange{
		{Kind: "insert", Set: map[string]*string{"No]te": nil, "Name": p("New")}},
		{Kind: "insert"},
		{Kind: "update", Old: old, Set: map[string]*string{"Name": p("Eva")}},
		{Kind: "delete", Old: old},
	})
	if err != nil {
		t.Fatal(err)
	}
	const msg = "THROW 51000, N'The row (ID = 7) was changed or deleted by someone else since it was read. Nothing was saved.', 1;"
	want := `SET XACT_ABORT ON;
BEGIN TRANSACTION;

DELETE FROM [dbo].[T]
WHERE [ID] = 7
  AND [Name] = N'Ana'
  AND [No]]te] IS NULL;
IF @@ROWCOUNT <> 1 ` + msg + `

UPDATE [dbo].[T]
SET [Name] = N'Eva'
WHERE [ID] = 7
  AND [Name] = N'Ana' COLLATE Latin1_General_100_BIN2
  AND [No]]te] IS NULL;
IF @@ROWCOUNT <> 1 ` + msg + `

INSERT INTO [dbo].[T] ([Name], [No]]te])
VALUES (N'New', NULL);

INSERT INTO [dbo].[T] DEFAULT VALUES;

COMMIT TRANSACTION;`
	if got != want {
		t.Fatalf("got:\n%s", got)
	}
	text := strings.Split(got, "\n")
	for i, start := range []string{"DELETE", "UPDATE", "INSERT", "INSERT"} {
		if !strings.HasPrefix(text[lines[i].first-1], start) || !strings.HasSuffix(text[lines[i].last-1], ";") {
			t.Errorf("lines of change %d: %+v", i, lines[i])
		}
	}
	if lines[0].index != 3 || lines[1].index != 2 || lines[2].index != 0 {
		t.Errorf("order %+v", lines)
	}
}

func TestBuildChangesRefuses(t *testing.T) {
	old := []*string{p("7"), p("Ana"), nil, p("0x01")}
	set := func(k, v string) map[string]*string { return map[string]*string{k: p(v)} }
	noKey := editFixture()
	noKey.keyed = false
	for name, c := range map[string]struct {
		t  *editTable
		ch engine.DataChange
	}{
		"read-only column": {editFixture(), engine.DataChange{Kind: "update", Old: old, Set: set("ID", "8")}},
		"unknown column":   {editFixture(), engine.DataChange{Kind: "insert", Set: set("x", "8")}},
		"no key":           {noKey, engine.DataChange{Kind: "delete", Old: old}},
		"other columns":    {editFixture(), engine.DataChange{Kind: "delete", Old: old[:2]}},
		"cut value":        {editFixture(), engine.DataChange{Kind: "update", Old: old, Long: []int{1}, Set: set("Name", "x")}},
		"nothing set":      {editFixture(), engine.DataChange{Kind: "update", Old: old}},
	} {
		_, _, err := buildChanges(c.t, []engine.DataChange{c.ch})
		var ce *engine.ChangeError
		if !errors.As(err, &ce) || ce.Index != 0 {
			t.Errorf("%s: %v", name, err)
		}
	}
	if _, _, err := buildChanges(editFixture(), []engine.DataChange{{Kind: "drop"}}); err == nil {
		t.Error("unknown kind accepted")
	}
}

// With a rowversion it alone says whether the row changed.
func TestRowversionIsEnough(t *testing.T) {
	got, _, err := buildChanges(editFixture(), []engine.DataChange{{Kind: "update", Old: []*string{p("7"), p("Ana"), nil, p("0x01")}, Set: map[string]*string{"Name": nil}}})
	if err != nil || !strings.Contains(got, "SET [Name] = NULL\nWHERE [ID] = 7\n  AND [rv] = 0x01;") {
		t.Fatalf("%v\n%s", err, got)
	}
}
