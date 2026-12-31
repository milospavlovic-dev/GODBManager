package engine

import (
	"context"
	"errors"
)

// ---- Activity Monitor (Features.Activity) ----

// Activity is the state of a server at one moment. Counters only grow, from
// the start of the server: the UI compares two moments to get rates.
type Activity struct {
	Time     int64             `json:"time"` // ms on the server's clock that never goes back
	Load     ActivityLoad      `json:"load"`
	Sessions []ActivitySession `json:"sessions"`
	Waits    []ActivityWait    `json:"waits"`
	Files    []ActivityFile    `json:"files"`
}

// ActivityLoad has the numbers of the overview.
type ActivityLoad struct {
	CPUs     int   `json:"cpus"`
	CPUMs    int64 `json:"cpuMs"`    // counter: CPU time of the server process
	Waiting  int   `json:"waiting"`  // tasks of users that wait now
	Requests int64 `json:"requests"` // counter: batches
}

// ActivitySession is one session. Start tells it from a later one with the
// same id.
type ActivitySession struct {
	ID         int    `json:"id"`
	Start      string `json:"start"`
	User       bool   `json:"user"`
	Self       bool   `json:"self,omitempty"` // a connection of this Activity Monitor
	Login      string `json:"login"`
	Host       string `json:"host"`
	App        string `json:"app"`
	Database   string `json:"database"`
	State      string `json:"state"` // of the request, or of the session when it runs nothing
	Active     bool   `json:"active"`
	Command    string `json:"command"`
	BlockedBy  int    `json:"blockedBy,omitempty"` // negative: not a session
	WaitType   string `json:"waitType"`
	WaitMs     int64  `json:"waitMs"`
	WaitFor    string `json:"waitFor"` // the resource
	OpenTran   int    `json:"openTran"`
	CPUMs      int64  `json:"cpuMs"`
	Reads      int64  `json:"reads"` // logical
	Writes     int64  `json:"writes"`
	MemoryKB   int64  `json:"memoryKB"`
	ElapsedMs  int64  `json:"elapsedMs"` // of the request, or idle since the last one
	PercentRun int    `json:"percent,omitempty"`
	Statement  string `json:"statement"` // the beginning of the running or last one
}

// ActivityWait is one wait type, without those that only mean "idle".
type ActivityWait struct {
	Type     string `json:"type"`
	Tasks    int64  `json:"tasks"`    // counter
	WaitMs   int64  `json:"waitMs"`   // counter
	SignalMs int64  `json:"signalMs"` // counter: the part spent waiting for a CPU
}

// ActivityFile is the I/O of one database file; all but the names and the
// size are counters.
type ActivityFile struct {
	ID           int    `json:"id"` // in its database; hidden databases have files without names
	Database     string `json:"database"`
	Name         string `json:"name"`
	Path         string `json:"path"`
	Log          bool   `json:"log,omitempty"`
	SizeBytes    int64  `json:"sizeBytes"`
	Reads        int64  `json:"reads"`
	ReadBytes    int64  `json:"readBytes"`
	ReadStallMs  int64  `json:"readStallMs"`
	Writes       int64  `json:"writes"`
	WriteBytes   int64  `json:"writeBytes"`
	WriteStallMs int64  `json:"writeStallMs"`
}

// SessionRef names a session for good: ids are used again.
type SessionRef struct {
	ID    int    `json:"id"`
	Start string `json:"start"`
}

// SessionDetail is what a session runs, or ran last.
type SessionDetail struct {
	Text      string `json:"text"`      // the whole batch, or the procedure
	Input     string `json:"input"`     // what the client sent
	Statement string `json:"statement"` // the running statement; empty when idle
	Plan      string `json:"plan,omitempty"`
}

// Orders of TopQueries.
const (
	TopCPU      = "cpu"
	TopDuration = "duration"
	TopReads    = "reads"
	TopWrites   = "writes"
	TopCount    = "count"
)

// TopQuery is a statement in the plan cache with its totals; the same
// statement with other literals counts as one.
type TopQuery struct {
	Text       string `json:"text"`
	Database   string `json:"database"`
	Count      int64  `json:"count"`
	CPUMs      int64  `json:"cpuMs"`
	DurationMs int64  `json:"durationMs"`
	Reads      int64  `json:"reads"`
	Writes     int64  `json:"writes"`
	Plans      int    `json:"plans"`
	Last       string `json:"last"`
	Plan       string `json:"plan"` // for CachedPlan
}

// ErrSessionGone: the session ended, or another one has its id now.
var ErrSessionGone = errors.New("This session has ended. Nothing was killed.")

// ActivitySource shows what a server is doing and can end a session.
type ActivitySource interface {
	Activity(ctx context.Context) (*Activity, error)
	SessionDetail(ctx context.Context, ref SessionRef, plan bool) (*SessionDetail, error)
	// TopQueries lists the most expensive statements, by the total or by
	// the average of one execution.
	TopQueries(ctx context.Context, order string, average bool) ([]TopQuery, error)
	// CachedPlan is the plan of TopQuery.Plan, or empty when it left the cache.
	CachedPlan(ctx context.Context, key string) (string, error)
	KillScript(ref SessionRef) string
	Kill(ctx context.Context, ref SessionRef) error
}
