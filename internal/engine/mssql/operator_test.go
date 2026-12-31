package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestOperatorScript(t *testing.T) {
	for _, c := range []struct {
		o    engine.Operator
		old  string
		want string // "" is refused
	}{
		{engine.Operator{Name: "O'Neil", Email: "a@b.rs; c@d.rs", Enabled: true}, "", "sp_add_operator @name = N'O''Neil', @enabled = 1, @email_address = N'a@b.rs; c@d.rs'"},
		{engine.Operator{Name: "x", Email: "a@b"}, "x", "sp_update_operator @name = N'x', @enabled = 0"},
		{engine.Operator{Name: "y", Email: "a@b"}, "x", "@name = N'x', @new_name = N'y'"},
		{engine.Operator{Name: "", Email: "a@b"}, "", ""},
		{engine.Operator{Name: "x\ny", Email: "a@b"}, "", ""},
		{engine.Operator{Name: "x", Email: ""}, "", ""},
		{engine.Operator{Name: "x", Email: "a@b, c@d"}, "", ""},
		{engine.Operator{Name: "x", Email: "a@b;"}, "", ""},
		{engine.Operator{Name: "x", Email: strings.Repeat("a", 100) + "@b"}, "", ""},
	} {
		got, err := operatorScript(c.o, c.old)
		if (err != nil) != (c.want == "") || !strings.Contains(got, c.want) {
			t.Errorf("%+v: %q %v", c.o, got, err)
		}
	}
}

func TestMailProblems(t *testing.T) {
	if x := mailProblems(true, false, 1, "p"); len(x) != 0 {
		t.Error(x)
	}
	if x := mailProblems(false, false, 0, ""); len(x) != 3 {
		t.Error(x)
	}
	if x := mailProblems(true, true, 1, ""); len(x) != 1 || !strings.Contains(x[0], "mssql-conf") {
		t.Error(x)
	}
}
