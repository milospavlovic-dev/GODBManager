package engine

import "context"

// ---- Restore (ADR-0020) ----

// RestoreSource is where the backups are: the history of a database, or
// files on the server. With files, Database chooses one of those in them.
type RestoreSource struct {
	Database string   `json:"database"`
	Files    []string `json:"files,omitempty"`
}

// BackupSet is one backup. Times are those of the server, YYYY-MM-DD HH:MM:SS.
type BackupSet struct {
	ID       string `json:"id"`   // its GUID
	Type     string `json:"type"` // BackupFull, BackupDiff or BackupLog
	Start    string `json:"start"`
	Finish   string `json:"finish"`
	File     string `json:"file"` // the first one, when it is striped
	CopyOnly bool   `json:"copyOnly,omitempty"`
	Problem  string `json:"problem,omitempty"` // why it cannot be used
}

// RestoreSets is what a source has, the newest first.
type RestoreSets struct {
	Databases []string    `json:"databases"`
	Database  string      `json:"database"` // the one Sets are of
	Sets      []BackupSet `json:"sets"`
}

// To what a database is restored.
const (
	RestoreLatest = "latest" // as far as the backups go
	RestoreTime   = "time"
	RestoreSet    = "set" // to the end of one backup
)

// RestoreRequest is a restore to be planned.
type RestoreRequest struct {
	Source     RestoreSource     `json:"source"`
	To         string            `json:"to"`
	Time       string            `json:"time"` // RestoreTime
	Set        string            `json:"set"`  // RestoreSet
	Target     string            `json:"target"`
	Overwrite  bool              `json:"overwrite"`  // Target may exist, and is replaced
	Tail       bool              `json:"tail"`       // first back up the log of the database that is replaced
	Verify     bool              `json:"verify"`     // read all the files before anything is changed
	NoRecovery bool              `json:"noRecovery"` // leave it ready for more backups
	Moves      map[string]string `json:"moves"`      // logical name -> path; the others go to their default place
}

// RestoreFile is a file of the database.
type RestoreFile struct {
	Name string `json:"name"` // logical
	Path string `json:"path"` // where it will be
	From string `json:"from"` // where it was
}

// RestorePlan is what a restore will do.
type RestorePlan struct {
	Script   string        `json:"script"`
	Steps    []BackupSet   `json:"steps"`
	Files    []RestoreFile `json:"files"`
	Reaches  string        `json:"reaches"` // the time the database will be at
	Replaces bool          `json:"replaces"`
	Warnings []string      `json:"warnings,omitempty"`
}

// Restorer restores databases.
type Restorer interface {
	RestoreSets(ctx context.Context, src RestoreSource) (*RestoreSets, error)
	RestorePlan(ctx context.Context, r RestoreRequest) (*RestorePlan, error)
}
