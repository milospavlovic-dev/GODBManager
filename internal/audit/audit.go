// Package audit keeps what administrative actions were run, by whom and
// where, in one append-only file (ADR-0007 §3, ADR-0011: full text, mode
// 0600). It is never shortened by the application.
package audit

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Entry is a line of the file. An action has two: one before it runs, and
// one with the same ID and State when it ends. An action without the second
// one was running when the application stopped.
type Entry struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Owner    string    `json:"owner,omitempty"`
	Address  string    `json:"address,omitempty"` // of the browser
	Server   string    `json:"server,omitempty"`
	Login    string    `json:"login,omitempty"`
	Database string    `json:"database,omitempty"`
	Action   string    `json:"action,omitempty"` // "session.kill"
	Target   string    `json:"target,omitempty"` // what Script does not say
	Script   string    `json:"script,omitempty"`
	State    string    `json:"state,omitempty"` // "ok" or "failed"
	Error    string    `json:"error,omitempty"`
	Ms       int64     `json:"ms,omitempty"`
}

// Log is safe for concurrent use. A nil Log writes nothing.
type Log struct {
	path string
	mu   sync.Mutex
}

// New writes to path; the file is created when it is needed.
func New(path string) *Log { return &Log{path: path} }

// Begin writes an action that is going to run, and returns what to call with
// its outcome.
func (l *Log) Begin(e Entry) (end func(error) error, err error) {
	if l == nil {
		return func(error) error { return nil }, nil
	}
	b := make([]byte, 12)
	rand.Read(b)
	start := time.Now()
	e.ID, e.Time = hex.EncodeToString(b), start.UTC()
	if err := l.write(e); err != nil {
		return nil, err
	}
	return func(failure error) error {
		x := Entry{ID: e.ID, Time: time.Now().UTC(), State: "ok", Ms: time.Since(start).Milliseconds()}
		if failure != nil {
			x.State, x.Error = "failed", failure.Error()
		}
		return l.write(x)
	}, nil
}

func (l *Log) write(e Entry) error {
	b, err := json.Marshal(e)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(filepath.Dir(l.path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(l.path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	// A line cut short by a crash must not swallow this one.
	if st, err := f.Stat(); err == nil && st.Size() > 0 {
		last := make([]byte, 1)
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			b = append([]byte{'\n'}, b...)
		}
	}
	if _, err := f.Write(b); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}
