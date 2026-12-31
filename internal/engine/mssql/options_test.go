package mssql

import (
	"strings"
	"testing"
)

// The defaults of the dialog are those a new session gets.
func TestOptionDefaults(t *testing.T) {
	script, err := optionScript(nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Split(sessionDefaults, "\n") {
		if strings.HasPrefix(line, "SET ") && !strings.Contains(script, strings.TrimSpace(line)+"\n") {
			t.Errorf("%q is not a default of the options", line)
		}
	}
}

func TestOptionScript(t *testing.T) {
	script, err := optionScript(map[string]string{"arithabort": "off", "isolation": "read uncommitted", "rowcount": " 5"})
	if err == nil {
		t.Error("a number with a blank was taken")
	}
	script, err = optionScript(map[string]string{"arithabort": "off", "isolation": "read uncommitted", "rowcount": "5"})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"SET ARITHABORT OFF;", "SET TRANSACTION ISOLATION LEVEL READ UNCOMMITTED;", "SET ROWCOUNT 5;"} {
		if !strings.Contains(script, want) {
			t.Errorf("no %s in %s", want, script)
		}
	}
	if strings.Index(script, "ANSI_WARNINGS") > strings.Index(script, "ARITHABORT") {
		t.Error("ANSI_WARNINGS after ARITHABORT")
	}
	for _, bad := range []map[string]string{{"arithabort": "off; DROP TABLE x"}, {"rowcount": "-1"}, {"rowcount": "1 --"}, {"nothing": "on"}, {"lock-timeout": "-2"}, {"isolation": ""}} {
		if _, err := optionScript(bad); err == nil {
			t.Errorf("%v was taken", bad)
		}
	}
}
