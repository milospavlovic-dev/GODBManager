package mssql

import (
	"strings"
	"testing"
)

// The name of an object must not get out of the comment above its script.
func TestNamesStayInComments(t *testing.T) {
	for _, name := range []string{"a*/ DROP TABLE x --", "a/* b", "*/*/*", "a\n*/\nGO\nDROP TABLE x"} {
		w := &scriptWriter{}
		w.header("Table", quoteName(name))
		got := strings.TrimSpace(w.String())
		if strings.Count(got, "/*") != 1 || strings.Count(got, "*/") != 1 || strings.Contains(got, "\n") {
			t.Errorf("%q: %s", name, got)
		}
	}
}
