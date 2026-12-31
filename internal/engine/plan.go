package engine

import "context"

// ---- Maintenance plans (ADR-0019 §3) ----

// Plan is a maintenance plan: subplans, each with its own schedule. The
// server's own scheduler runs them, with or without GODBManager.
type Plan struct {
	ID       string    `json:"id"` // a GUID, made by the one who creates the plan
	Name     string    `json:"name"`
	Subplans []Subplan `json:"subplans"`
	Notify   string    `json:"notify"` // the operator who gets a mail when a subplan fails, "" is nobody
	// Rev is the state on the server the plan was read from, "" for a new one.
	Rev string `json:"rev,omitempty"`
	// Problems says what was changed outside the designer and would be
	// lost by saving.
	Problems []string `json:"problems,omitempty"`
}

// Subplan is one job of the scheduler.
type Subplan struct {
	JobID    string   `json:"jobId,omitempty"` // "" is not saved yet
	Name     string   `json:"name"`
	Enabled  bool     `json:"enabled"`
	GoOn     bool     `json:"goOn"` // after a failed step go on with the next; the job still fails at its end
	Schedule Schedule `json:"schedule"`
	Steps    []Task   `json:"steps"`
}

// Kinds of Schedule.
const (
	ScheduleManual  = "manual" // only when somebody starts it
	ScheduleDaily   = "daily"
	ScheduleWeekly  = "weekly"
	ScheduleMonthly = "monthly"
	ScheduleCustom  = "custom" // made elsewhere, stays as it is
)

// Schedule says when a subplan runs, in the time of the server.
type Schedule struct {
	Kind   string `json:"kind"`
	Every  int    `json:"every,omitempty"`  // days, weeks or months
	Days   []int  `json:"days,omitempty"`   // weekly: 0 is Sunday
	Day    int    `json:"day,omitempty"`    // monthly: 1 to 28, or 0 for the last day
	Time   string `json:"time,omitempty"`   // HH:MM
	Repeat int    `json:"repeat,omitempty"` // minutes between runs on such a day, 0 is once
	Until  string `json:"until,omitempty"`  // HH:MM, with Repeat; "" is the end of the day
}

// PlanInfo is a plan in a list.
type PlanInfo struct {
	ID      string
	Name    string
	Enabled int // how many of its subplans
	Total   int
}

// Planner keeps maintenance plans on the server.
type Planner interface {
	Plans(ctx context.Context) ([]PlanInfo, error)
	Plan(ctx context.Context, id string) (*Plan, error)
	// PlanScript is what SavePlan runs. It fails when the plan is not valid
	// or was changed on the server after p was read.
	PlanScript(ctx context.Context, p Plan) (string, error)
	// SavePlan runs script, which must be the one PlanScript writes now.
	SavePlan(ctx context.Context, p Plan, script string) error
	DeletePlan(ctx context.Context, id string) error
	// StartPlanJob runs a subplan now.
	StartPlanJob(ctx context.Context, jobID string) error
}
