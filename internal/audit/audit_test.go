package audit

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLog(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "audit.jsonl")
	l := New(path)
	end, err := l.Begin(Entry{Action: "session.kill", Script: "KILL 57;"})
	if err != nil {
		t.Fatal(err)
	}
	// The application stops in the middle of a line.
	f, _ := os.OpenFile(path, os.O_APPEND|os.O_WRONLY, 0)
	f.WriteString(`{"id":"cut`)
	f.Close()
	if err := end(errors.New("no")); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(path)
	if err != nil || st.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v, %v", st.Mode(), err)
	}
	b, _ := os.ReadFile(path)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 3 {
		t.Fatalf("%d lines: %s", len(lines), b)
	}
	var first, last Entry
	if json.Unmarshal([]byte(lines[0]), &first) != nil || json.Unmarshal([]byte(lines[2]), &last) != nil {
		t.Fatalf("%s", b)
	}
	if first.Script != "KILL 57;" || first.State != "" || last.ID != first.ID || last.State != "failed" || last.Error != "no" {
		t.Errorf("%+v\n%+v", first, last)
	}
}

func TestNilLog(t *testing.T) {
	var l *Log
	end, err := l.Begin(Entry{})
	if err != nil || end(nil) != nil {
		t.Error("a nil log must do nothing")
	}
}
