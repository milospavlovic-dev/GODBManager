// Package jobs runs long operations that do not depend on the browser
// (ADR-0007 §2, ADR-0019 §2), and keeps how they ended.
package jobs

import (
	"bufio"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"
)

// States of a job.
const (
	Queued      = "queued"
	Running     = "running"
	OK          = "ok"
	Failed      = "failed"
	Cancelled   = "cancelled"
	Interrupted = "interrupted" // the application stopped before the job ended
)

// Spec is what a job does and where.
type Spec struct {
	Owner   string `json:"owner"`
	Kind    string `json:"kind"`
	Title   string `json:"title"`
	Profile string `json:"profile,omitempty"`
	Server  string `json:"server,omitempty"`
	Login   string `json:"login,omitempty"`
	Script  string `json:"script,omitempty"`
}

// Line is one message of a job.
type Line struct {
	Time  time.Time `json:"time"`
	Error bool      `json:"error,omitempty"`
	Text  string    `json:"text"`
}

// Job is a job with its state now. Lists leave out Script and Log.
type Job struct {
	ID string `json:"id"`
	Spec
	State   string     `json:"state"`
	Created time.Time  `json:"created"`
	Started *time.Time `json:"started,omitempty"`
	Ended   *time.Time `json:"ended,omitempty"`
	Found   *time.Time `json:"found,omitempty"` // when the start after a crash saw that it was interrupted
	Error   string     `json:"error,omitempty"`
	Percent int        `json:"percent,omitempty"` // of the operation that runs now
	Phase   string     `json:"phase,omitempty"`
	Log     []Line     `json:"log,omitempty"`
	Cut     int        `json:"cut,omitempty"` // messages left out of Log
}

// Done says whether the job has ended.
func (j *Job) Done() bool { return j.State != Queued && j.State != Running }

// Run is what a running job reports to.
type Run struct {
	m *Manager
	e *entry
}

// Message adds a message to the log. One that is not an error is also what
// the job is doing now.
func (r *Run) Message(isError bool, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	r.m.mu.Lock()
	defer r.m.mu.Unlock()
	j := &r.e.job
	if !isError {
		j.Phase = firstLine(text)
	}
	// Errors are kept longer: a damaged database can have very many.
	limit := maxLines
	if isError {
		limit += maxLines
	}
	if len(j.Log) >= limit || r.e.size > maxLog {
		j.Cut++
		return
	}
	if len(text) > maxText {
		text = strings.ToValidUTF8(text[:maxText], "") + "…"
	}
	r.e.size += len(text)
	j.Log = append(j.Log, Line{Time: time.Now().UTC(), Error: isError, Text: text})
}

// Percent says how far the current operation is.
func (r *Run) Percent(n int) {
	r.m.mu.Lock()
	r.e.job.Percent = min(max(n, 0), 100)
	r.m.mu.Unlock()
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	if r := []rune(s); len(r) > 200 {
		s = string(r[:199]) + "…"
	}
	return s
}

const (
	maxLines = 1000
	maxText  = 8000
	maxLog   = 2 << 20
	keep     = 200 // ended jobs of each owner
)

// ErrNotFound means there is no such job of this owner.
var ErrNotFound = errors.New("jobs: no such job")

var errStopped = errors.New("the application stopped")

type entry struct {
	job    Job
	size   int
	cancel context.CancelCauseFunc
	user   bool // cancelled by the user
}

// Manager is safe for concurrent use.
type Manager struct {
	path  string
	limit int
	log   *slog.Logger
	ctx   context.Context
	stop  context.CancelCauseFunc
	wg    sync.WaitGroup

	mu      sync.Mutex
	closed  bool
	entries []*entry // oldest first
	slots   map[string]chan struct{}

	fileMu sync.Mutex
}

// Open reads the jobs kept in path. At most limit jobs run on one server at
// the same time.
func Open(path string, limit int, log *slog.Logger) (*Manager, error) {
	m := &Manager{path: path, limit: max(limit, 1), log: log, slots: map[string]chan struct{}{}}
	m.ctx, m.stop = context.WithCancelCause(context.Background())
	if err := m.load(); err != nil {
		return nil, fmt.Errorf("jobs: %w", err)
	}
	return m, nil
}

// Start runs a job in the background and returns it. run gets a context that
// ends when the job is cancelled; end is always called once, after run or
// instead of it.
func (m *Manager) Start(spec Spec, run func(context.Context, *Run) error, end func(Job)) (Job, error) {
	b := make([]byte, 12)
	rand.Read(b)
	ctx, cancel := context.WithCancelCause(m.ctx)
	e := &entry{cancel: cancel, job: Job{ID: hex.EncodeToString(b), Spec: spec, State: Queued, Created: time.Now().UTC()}}
	m.mu.Lock()
	if m.closed {
		m.mu.Unlock()
		cancel(nil)
		return Job{}, errors.New("GODBManager is stopping.")
	}
	m.entries = append(m.entries, e)
	slot := m.slots[spec.Server]
	if slot == nil {
		slot = make(chan struct{}, m.limit)
		m.slots[spec.Server] = slot
	}
	m.wg.Add(1)
	first := e.job
	m.mu.Unlock()
	m.write(first)

	go func() {
		defer m.wg.Done()
		defer cancel(nil)
		var err error
		select {
		case slot <- struct{}{}:
			if err = ctx.Err(); err == nil {
				m.mu.Lock()
				now := time.Now().UTC()
				e.job.State, e.job.Started = Running, &now
				m.mu.Unlock()
				err = safely(func() error { return run(ctx, &Run{m, e}) })
			}
			<-slot
		case <-ctx.Done():
			err = ctx.Err()
		}
		m.mu.Lock()
		now := time.Now().UTC()
		j := &e.job
		j.Ended, j.Percent, j.Phase = &now, 0, ""
		switch {
		case err == nil:
			j.State = OK // also when Cancel came too late
		case e.user:
			j.State = Cancelled
		case errors.Is(context.Cause(ctx), errStopped):
			j.State, j.Error = Interrupted, "GODBManager was stopped while the job was running."
		default:
			j.State, j.Error = Failed, err.Error()
		}
		last := copyOf(j, true)
		m.prune(j.Owner)
		m.mu.Unlock()
		m.write(last)
		if end != nil {
			end(last)
		}
	}()
	return copyOf(&first, false), nil
}

// prune forgets the jobs of an owner that ended first; m.mu is held. The
// file loses them at the next start.
func (m *Manager) prune(owner string) {
	var ended []*entry
	for _, e := range m.entries {
		if e.job.Owner == owner && e.job.Done() {
			ended = append(ended, e)
		}
	}
	if len(ended) <= keep {
		return
	}
	slices.SortStableFunc(ended, func(a, b *entry) int { return a.job.over().Compare(b.job.over()) })
	drop := map[*entry]bool{}
	for _, e := range ended[:len(ended)-keep] {
		drop[e] = true
	}
	m.entries = slices.DeleteFunc(m.entries, func(e *entry) bool { return drop[e] })
}

// over is when the job ended. Of one that a crash interrupted it is not known,
// and when that was found counts: its user must have time to see it.
func (j *Job) over() time.Time {
	if j.Ended != nil {
		return *j.Ended
	}
	if j.Found != nil {
		return *j.Found
	}
	return j.Created
}

func safely(f func() error) (err error) {
	defer func() {
		if v := recover(); v != nil {
			err = fmt.Errorf("internal error: %v", v)
		}
	}()
	return f()
}

func copyOf(j *Job, whole bool) Job {
	c := *j
	if whole {
		c.Log = append([]Line(nil), j.Log...)
	} else {
		c.Script, c.Log = "", nil
	}
	return c
}

// List returns the jobs of an owner, newest first.
func (m *Manager) List(owner string) []Job {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := []Job{}
	for i := len(m.entries) - 1; i >= 0; i-- {
		if e := m.entries[i]; e.job.Owner == owner {
			out = append(out, copyOf(&e.job, false))
		}
	}
	return out
}

func (m *Manager) find(owner, id string) *entry {
	for _, e := range m.entries {
		if e.job.ID == id && e.job.Owner == owner {
			return e
		}
	}
	return nil
}

// Get returns a job with its script and messages.
func (m *Manager) Get(owner, id string) (Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if e := m.find(owner, id); e != nil {
		return copyOf(&e.job, true), nil
	}
	return Job{}, ErrNotFound
}

// Cancel stops a job; one that has ended stays as it is.
func (m *Manager) Cancel(owner, id string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	e := m.find(owner, id)
	if e == nil {
		return ErrNotFound
	}
	if !e.job.Done() {
		e.user = true
		e.cancel(context.Canceled)
	}
	return nil
}

// Close stops all jobs and waits until they are written, but not longer
// than ctx.
func (m *Manager) Close(ctx context.Context) error {
	m.mu.Lock()
	m.closed = true
	m.mu.Unlock()
	m.stop(errStopped)
	done := make(chan struct{})
	go func() { m.wg.Wait(); close(done) }()
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ---- the file: a line when a job starts, and one when it ends ----

func (m *Manager) write(j Job) {
	if err := m.append(j); err != nil {
		m.log.Error("write jobs", "err", err)
	}
}

func (m *Manager) append(j Job) error {
	b, err := json.Marshal(j)
	if err != nil {
		return err
	}
	m.fileMu.Lock()
	defer m.fileMu.Unlock()
	if err := os.MkdirAll(filepath.Dir(m.path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(m.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return err
	}
	// The line starts with a new line: one cut short by a crash must not
	// swallow it.
	_, err = f.Write(append(append([]byte{'\n'}, b...), '\n'))
	return errors.Join(err, f.Close())
}

// load reads the file, and writes it again without the oldest jobs.
func (m *Manager) load() error {
	f, err := os.Open(m.path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	at := map[string]*entry{}
	r := bufio.NewReaderSize(f, 1<<16)
	for {
		b, err := r.ReadBytes('\n')
		var j Job
		if len(b) > 1 && json.Unmarshal(b, &j) == nil && j.ID != "" {
			if e := at[j.ID]; e != nil {
				e.job = j
			} else {
				e := &entry{job: j}
				at[j.ID] = e
				m.entries = append(m.entries, e)
			}
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
	}
	owners := map[string]bool{}
	for _, e := range m.entries {
		owners[e.job.Owner] = true
	}
	for o := range owners {
		m.prune(o)
	}
	now := time.Now().UTC()
	for _, e := range m.entries { // after prune, so that each of them is seen once
		if !e.job.Done() {
			e.job.Found = &now
			e.job.State, e.job.Error = Interrupted, "GODBManager stopped while the job was running. SQL Server ends the work when the connection is gone, so check the result there."
		}
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for _, e := range m.entries {
		if err := enc.Encode(e.job); err != nil {
			return err
		}
	}
	tmp, err := os.CreateTemp(filepath.Dir(m.path), ".tmp-*") // mode 0600
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(buf.Bytes())
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), m.path)
}
