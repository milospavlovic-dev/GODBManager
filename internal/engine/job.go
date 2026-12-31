package engine

import "context"

// AgentJob is a job of the server's own scheduler, as it is edited.
type AgentJob struct {
	ID          string    `json:"id"` // "" is a new one
	Name        string    `json:"name"`
	Enabled     bool      `json:"enabled"`
	Description string    `json:"description"`
	Owner       string    `json:"owner"`
	Notify      string    `json:"notify"` // the operator who gets a mail when it fails, "" is nobody
	Schedule    Schedule  `json:"schedule"`
	Steps       []JobStep `json:"steps"`
	// Fixed steps jump to one another: they are edited, but not moved,
	// added or removed.
	Fixed  bool     `json:"fixed"`
	Rev    string   `json:"rev"` // the state on the server it was read from
	Owners []string `json:"owners,omitempty"`
}

// What a job does after a step, as SQL Server Agent numbers it.
const (
	StepEndsWell = 1
	StepEndsBad  = 2
	StepGoesOn   = 3
	StepJumps    = 4
)

// JobStep is a step of an AgentJob.
type JobStep struct {
	ID        int    `json:"id"` // its number on the server, 0 is a new one
	Name      string `json:"name"`
	Subsystem string `json:"subsystem"` // TSQL, CmdExec, PowerShell, ...
	Database  string `json:"database"`  // of a TSQL step
	Command   string `json:"command"`
	OnFail    int    `json:"onFail"`
	Retries   int    `json:"retries"`
	RetryWait int    `json:"retryWait"` // minutes
}

// JobRun is one run of a job, or of a step of it.
type JobRun struct {
	Time    string   `json:"time"`
	Seconds int      `json:"seconds"`
	State   string   `json:"state"` // succeeded, failed, retried, cancelled, running, interrupted
	Name    string   `json:"name,omitempty"`
	Message string   `json:"message"`
	Steps   []JobRun `json:"steps,omitempty"`
}

// JobKeeper changes the jobs of the server's scheduler. A job of a
// maintenance plan is only started, stopped and looked at: the rest is
// changed in the plan.
type JobKeeper interface {
	AgentJob(ctx context.Context, id string) (*AgentJob, error)
	JobScript(ctx context.Context, j AgentJob) (string, error)
	SaveJob(ctx context.Context, j AgentJob, script string) error
	DeleteJob(ctx context.Context, id string) error
	EnableJob(ctx context.Context, id string, on bool) error
	StartJob(ctx context.Context, id string) error
	StopJob(ctx context.Context, id string) error
	JobHistory(ctx context.Context, id string) ([]JobRun, error)
}
