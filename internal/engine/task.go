package engine

import "context"

// ---- Maintenance tasks (ADR-0019) ----

// Kinds of Task.
const (
	TaskCheckDB = "checkdb"
	TaskBackup  = "backup"
	TaskIndexes = "indexes"
	TaskCleanup = "cleanup"
	TaskSQL     = "sql" // a script of the user, only in plans
)

// Which databases a task is for. The script looks for them when it runs.
const (
	SetAll    = "all"
	SetSystem = "system"
	SetUser   = "user"
	SetList   = "list"   // only Names
	SetExcept = "except" // user databases without Names
)

// DatabaseSet chooses databases.
type DatabaseSet struct {
	Mode  string   `json:"mode"`
	Names []string `json:"names,omitempty"`
}

// Task is one maintenance operation: run at once, or a step of a plan. The
// options are those of its kind.
type Task struct {
	Kind      string         `json:"kind"`
	Databases DatabaseSet    `json:"databases"`
	CheckDB   CheckDBOptions `json:"checkdb"`
	Backup    BackupOptions  `json:"backup"`
	Indexes   IndexOptions   `json:"indexes"`
	Cleanup   CleanupOptions `json:"cleanup"`
	SQL       *SQLOptions    `json:"sql,omitempty"`
}

// SQLOptions are the options of TaskSQL. It does not use the databases of
// the task.
type SQLOptions struct {
	Name     string `json:"name"`
	Database string `json:"database"`
	Text     string `json:"text"` // one batch
}

// CleanupOptions are the options of TaskCleanup. The databases of the task
// are for the files; the history is that of the whole server. 0 days leaves
// that part alone.
type CleanupOptions struct {
	FileDays   int    `json:"fileDays"`   // full and differential: the last full one before these days and all newer stay
	LogHours   int    `json:"logHours"`   // the same for log backups, in hours; 0 is as FileDays
	Folder     string `json:"folder"`     // only files in it and below it
	BackupDays int    `json:"backupDays"` // backup and restore history
	JobDays    int    `json:"jobDays"`    // job history, and jobs made for single tasks
	DryRun     bool   `json:"dryRun"`     // only say what would be deleted
}

// Which statistics IndexOptions updates.
const (
	StatsModified = "modified" // rows were changed since the last update
	StatsAll      = "all"
)

// IndexOptions are the options of TaskIndexes.
type IndexOptions struct {
	Reorganize   int    `json:"reorganize"` // from this fragmentation in percent; 0 is never
	Rebuild      int    `json:"rebuild"`    // the same
	MinPages     int    `json:"minPages"`   // smaller indexes are left alone
	Online       bool   `json:"online"`     // what cannot be rebuilt online is reorganized
	SortInTempdb bool   `json:"sortInTempdb"`
	Statistics   string `json:"statistics"` // "" is none
	FullScan     bool   `json:"fullScan"`
	MaxDOP       int    `json:"maxDop"`  // 0 is the setting of the server
	Minutes      int    `json:"minutes"` // no new work after this long; 0 is no limit
}

// Types of a backup.
const (
	BackupFull = "full"
	BackupDiff = "diff"
	BackupLog  = "log"
)

// BackupOptions are the options of TaskBackup. Each database gets a new file
// with its name, the type and the time.
type BackupOptions struct {
	Type        string `json:"type"`
	Folder      string `json:"folder"`      // on the server
	Subfolders  bool   `json:"subfolders"`  // one for each database
	CopyOnly    bool   `json:"copyOnly"`    // outside the chain of the other backups
	Compression string `json:"compression"` // "on", "off" or "" for the setting of the server
	Checksum    bool   `json:"checksum"`
	Verify      bool   `json:"verify"`      // read the file back
	FullFirst   bool   `json:"fullFirst"`   // log: make a full backup when there is none to start from
	Certificate string `json:"certificate"` // encrypts with it; "" does not encrypt
}

// BackupInfo is what one needs to know before a backup.
type BackupInfo struct {
	Folder       string        `json:"folder"`       // the default one of the server
	Compression  bool          `json:"compression"`  // the setting of the server
	Certificates []string      `json:"certificates"` // that can encrypt a backup
	Databases    []BackupState `json:"databases"`
}

// BackupState is when a database had its last backups, in the time of the
// server; "" is never.
type BackupState struct {
	Name     string `json:"name"`
	Recovery string `json:"recovery"` // the recovery model
	Full     string `json:"full"`
	Diff     string `json:"diff"`
	Log      string `json:"log"`
}

// BackupInformer is a server that knows its backups.
type BackupInformer interface {
	BackupInfo(ctx context.Context) (*BackupInfo, error)
}

// CheckDBOptions are the options of TaskCheckDB.
type CheckDBOptions struct {
	PhysicalOnly bool `json:"physicalOnly"` // faster, without the logical checks
	NoIndex      bool `json:"noIndex"`      // without the nonclustered indexes of user tables
	Extended     bool `json:"extended"`     // indexed views, XML and spatial indexes too
	DataPurity   bool `json:"dataPurity"`   // values out of range
	TabLock      bool `json:"tabLock"`      // locks instead of a snapshot
	MaxDOP       int  `json:"maxDop"`       // 0 is the setting of the server
}

// TaskScripter writes the script of a task. The script needs nothing from
// GODBManager, fails when any part of the work failed, and says what it is
// doing in messages.
type TaskScripter interface {
	TaskScript(t Task) (string, error)
}

// ProgressReader says how far the request of a session is, in percent, or 0
// when the server does not know.
type ProgressReader interface {
	Progress(ctx context.Context, sessionID string) (int, error)
}

// AgentTask is a task that the job scheduler of the server runs (SQL Server
// Agent): it does not need GODBManager once it has started. The states are
// those of package jobs; times are UTC, as RFC 3339.
type AgentTask struct {
	ID      string     `json:"id"`
	Title   string     `json:"title"`
	Login   string     `json:"login"` // the owner of the job
	State   string     `json:"state"`
	Created string     `json:"created"`
	Started string     `json:"started,omitempty"`
	Ended   string     `json:"ended,omitempty"`
	Error   string     `json:"error,omitempty"`
	Percent int        `json:"percent,omitempty"`
	Phase   string     `json:"phase,omitempty"`
	Plan    bool       `json:"plan,omitempty"`   // a subplan, which runs again
	Script  string     `json:"script,omitempty"` // AgentTask only, not the list
	Log     []AgentLog `json:"log,omitempty"`    // the same; it is there when the job has ended
}

// AgentLog is one line of what a job wrote.
type AgentLog struct {
	Error bool   `json:"error,omitempty"`
	Text  string `json:"text"`
}

// TaskAgent runs tasks as jobs of the server's own scheduler.
type TaskAgent interface {
	// AgentReady says why the scheduler cannot run a job now, or "".
	AgentReady(ctx context.Context) (string, error)
	// AgentScript is what StartAgentTask runs to make the job.
	AgentScript(title, script string) (string, error)
	StartAgentTask(ctx context.Context, title, script string) (id string, err error)
	// AgentTasks lists the jobs made by StartAgentTask, by any user, and
	// the subplans that have run.
	AgentTasks(ctx context.Context) ([]AgentTask, error)
	AgentTask(ctx context.Context, id string) (*AgentTask, error)
	StopAgentTask(ctx context.Context, id string) error
	// DeleteAgentTask deletes a job that has ended, with its history.
	DeleteAgentTask(ctx context.Context, id string) error
}
