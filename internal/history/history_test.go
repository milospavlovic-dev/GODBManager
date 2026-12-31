package history

import (
	"errors"
	"os"
	"strings"
	"testing"
)

func add(t *testing.T, l *Log, owner, sql string) string {
	t.Helper()
	id, err := l.Add(owner, Entry{SQL: sql, Server: "SRV", Database: "Sales"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestLog(t *testing.T) {
	l := New(t.TempDir() + "/history")
	if list, more, err := l.Find("u", "", 10); err != nil || more || len(list) != 0 {
		t.Fatal(list, more, err)
	}
	a := add(t, l, "u", "SELECT 1\nFROM  Šifra")
	b := add(t, l, "u", "DROP TABLE x")
	add(t, l, "browser:other", "SELECT 'secret'")
	if err := l.End("u", a, Result{State: OK, Ms: 12, Rows: 3}); err != nil {
		t.Fatal(err)
	}

	l = New(l.dir) // a restart
	list, more, err := l.Find("u", "", 10)
	if err != nil || more || len(list) != 2 || list[0].ID != b || list[1].Rows != 3 || list[1].State != OK || list[0].State != "" {
		t.Fatalf("%+v %v %v", list, more, err)
	}
	if list[1].SQL != "SELECT 1 FROM Šifra" {
		t.Errorf("preview %q", list[1].SQL)
	}
	for q, want := range map[string]int{"select ŠIFRA": 1, "sales": 2, "srv table": 1, "secret": 0} {
		if list, _, _ := l.Find("u", q, 10); len(list) != want {
			t.Errorf("%q: %d entries", q, len(list))
		}
	}
	if list, more, _ := l.Find("u", "", 1); len(list) != 1 || !more {
		t.Error("limit")
	}
	if e, err := l.Get("u", a); err != nil || e.SQL != "SELECT 1\nFROM  Šifra" {
		t.Errorf("%+v %v", e, err)
	}
	if _, err := l.Get("browser:other", a); !errors.Is(err, ErrNotFound) {
		t.Error("another owner's entry:", err)
	}
	if st, _ := os.Stat(l.path("u")); st.Mode().Perm() != 0o600 {
		t.Error("mode", st.Mode())
	}
	if err := l.Clear("u"); err != nil {
		t.Fatal(err)
	}
	if list, _, _ := l.Find("u", "", 10); len(list) != 0 {
		t.Error("not cleared")
	}
	if list, _, _ := l.Find("browser:other", "", 10); len(list) != 1 {
		t.Error("cleared for another owner")
	}
}

// A crash in the middle of a write loses only that line.
func TestTornLine(t *testing.T) {
	l := New(t.TempDir())
	add(t, l, "u", "one")
	f, _ := os.OpenFile(l.path("u"), os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"id":"x","sql":"tw`)
	f.Close()
	add(t, l, "u", "three")
	list, _, err := l.Find("u", "", 10)
	if err != nil || len(list) != 2 || list[0].SQL != "three" || list[1].SQL != "one" {
		t.Fatalf("%+v %v", list, err)
	}
}

func TestShorten(t *testing.T) {
	l := New(t.TempDir())
	l.maxText, l.maxFile, l.keepFile = 3000, 20000, 10000
	var last string
	for i := 0; i < 100; i++ {
		last = add(t, l, "u", strings.Repeat("x", 500))
		if err := l.End("u", last, Result{State: Errors}); err != nil {
			t.Fatal(err)
		}
		if st, _ := os.Stat(l.path("u")); st.Size() > 20000 {
			t.Fatal("size", st.Size())
		}
	}
	list, _, _ := l.Find("u", "", 1000)
	if len(list) < 10 || list[0].ID != last || list[len(list)-1].State != Errors {
		t.Fatal(len(list))
	}
	if e, _ := l.Get("u", add(t, l, "u", strings.Repeat("y", 4000))); !e.Cut || len(e.SQL) != 2000 {
		t.Error("a script over the limit", e.Cut, len(e.SQL))
	}
}
