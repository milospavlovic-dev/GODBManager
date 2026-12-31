// Package history keeps what each owner has run, and the text of closed
// tabs, in one append-only file per owner (ADR-0011: full text, mode 0600).
package history

import (
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// States of an entry. A run without a state has not finished, or the
// application stopped before it did.
const (
	OK        = "ok"
	Errors    = "errors"
	Cancelled = "cancelled"
	Failed    = "failed"
	Closed    = "closed" // not a run: the text of a tab that was closed
)

// Entry is one run or closed tab.
type Entry struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	Profile  string    `json:"profile,omitempty"`
	Server   string    `json:"server,omitempty"`
	Login    string    `json:"login,omitempty"`
	Database string    `json:"database,omitempty"`
	SQL      string    `json:"sql"`
	Cut      bool      `json:"cut,omitempty"` // SQL is only the beginning
	Result
}

// Result is how a run ended.
type Result struct {
	State string `json:"state,omitempty"`
	Ms    int64  `json:"ms,omitempty"`
	Rows  int64  `json:"rows,omitempty"`
}

// line is a line of the file: an entry, or the result of an earlier one.
type line struct {
	Entry
	End bool `json:"end,omitempty"`
}

// ErrNotFound means there is no such entry (any more).
var ErrNotFound = errors.New("history: no such entry")

// Log is safe for concurrent use.
type Log struct {
	dir string
	mu  sync.Mutex

	maxText    int   // of one script
	maxFile    int64 // the file is shortened when it grows over this
	keepFile   int   // to about this size
	maxEntries int   // and at most this many entries
}

// New keeps the files in dir, which is created when it is needed.
func New(dir string) *Log {
	return &Log{dir: dir, maxText: 4 << 20, maxFile: 32 << 20, keepFile: 16 << 20, maxEntries: 10000}
}

// path hides the owner's ID, which is not always a valid file name.
func (l *Log) path(owner string) string {
	sum := sha256.Sum256([]byte(owner))
	return filepath.Join(l.dir, hex.EncodeToString(sum[:12])+".jsonl")
}

// Add writes an entry and returns its ID. For a run, End follows.
func (l *Log) Add(owner string, e Entry) (string, error) {
	b := make([]byte, 12)
	rand.Read(b)
	e.ID, e.Time = hex.EncodeToString(b), time.Now().UTC()
	if len(e.SQL) > l.maxText {
		e.SQL, e.Cut = strings.ToValidUTF8(e.SQL[:2000], ""), true
	}
	return e.ID, l.append(owner, line{Entry: e})
}

// End writes how the run ended.
func (l *Log) End(owner, id string, r Result) error {
	return l.append(owner, line{Entry: Entry{ID: id, Result: r}, End: true})
}

func (l *Log) append(owner string, x line) error {
	b, err := json.Marshal(x)
	if err != nil {
		return err
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.MkdirAll(l.dir, 0o700); err != nil {
		return err
	}
	path := l.path(owner)
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	b = append(b, '\n')
	// A line cut short by a crash must not swallow this one.
	if last := make([]byte, 1); st.Size() > 0 {
		if _, err := f.ReadAt(last, st.Size()-1); err == nil && last[0] != '\n' {
			b = append([]byte{'\n'}, b...)
		}
	}
	if _, err := f.Write(b); err != nil {
		return err
	}
	if st.Size()+int64(len(b)) > l.maxFile {
		return l.shorten(owner)
	}
	return nil
}

// read returns the entries, oldest first. Lines it cannot read are left out.
func (l *Log) read(owner string) ([]Entry, error) {
	f, err := os.Open(l.path(owner))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	var out []Entry
	at := map[string]int{}
	r := bufio.NewReaderSize(f, 1<<16)
	for {
		b, err := r.ReadBytes('\n')
		var x line
		if len(b) > 1 && json.Unmarshal(b, &x) == nil && x.ID != "" {
			if !x.End {
				at[x.ID] = len(out)
				out = append(out, x.Entry)
			} else if i, ok := at[x.ID]; ok {
				out[i].Result = x.Result
			}
		}
		if err == io.EOF {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
	}
}

// shorten rewrites the file with the newest entries.
func (l *Log) shorten(owner string) error {
	list, err := l.read(owner)
	if err != nil {
		return err
	}
	size, from := 0, len(list)
	for from > 0 && len(list)-from < l.maxEntries {
		if size += len(list[from-1].SQL) + 300; size > l.keepFile && from < len(list) {
			break
		}
		from--
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, e := range list[from:] {
		if err := enc.Encode(line{Entry: e}); err != nil {
			return err
		}
	}
	f, err := os.CreateTemp(l.dir, ".tmp-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(buf.Bytes())
	if err = errors.Join(err, f.Sync(), f.Close()); err != nil {
		return fmt.Errorf("history: shorten: %w", err)
	}
	return os.Rename(f.Name(), l.path(owner))
}

// Find returns the newest entries whose text, server or database has every
// word of query, with only the beginning of the text, and whether there are
// more.
func (l *Log) Find(owner, query string, limit int) (out []Entry, more bool, err error) {
	l.mu.Lock()
	list, err := l.read(owner)
	l.mu.Unlock()
	if err != nil {
		return nil, false, err
	}
	words := strings.Fields(strings.ToLower(query))
	for i := len(list) - 1; i >= 0; i-- {
		e := list[i]
		if !matches(e, words) {
			continue
		}
		if len(out) == limit {
			return out, true, nil
		}
		e.SQL = preview(e.SQL)
		out = append(out, e)
	}
	return out, false, nil
}

func matches(e Entry, words []string) bool {
	if len(words) == 0 {
		return true
	}
	text := strings.ToLower(e.SQL + "\n" + e.Server + "\n" + e.Database)
	for _, w := range words {
		if !strings.Contains(text, w) {
			return false
		}
	}
	return true
}

// preview is the beginning of a script on one line.
func preview(s string) string {
	if len(s) > 1000 {
		s = strings.ToValidUTF8(s[:1000], "")
	}
	r := []rune(strings.Join(strings.Fields(s), " "))
	if len(r) > 200 {
		r = append(r[:199], '…')
	}
	return string(r)
}

// Get returns one entry with its whole text.
func (l *Log) Get(owner, id string) (Entry, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	list, err := l.read(owner)
	if err != nil {
		return Entry{}, err
	}
	for _, e := range list {
		if e.ID == id {
			return e, nil
		}
	}
	return Entry{}, ErrNotFound
}

// Clear deletes the owner's history.
func (l *Log) Clear(owner string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if err := os.Remove(l.path(owner)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}
