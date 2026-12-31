package engine

import "context"

// ---- Availability groups (ADR-0024) ----

// AvailabilityGroup is the state of a group as one of its servers sees it.
// Only the primary knows everything; a secondary knows itself.
type AvailabilityGroup struct {
	ID       string                 `json:"id"`
	Seq      int64                  `json:"-"`        // grows with each failover, so the larger of two primaries is the new one
	Headless bool                   `json:"headless"` // no server is the primary, and the secondaries have lost theirs
	Old      string                 `json:"old"`      // a server that still believes it is the primary after a forced failover
	Whole    bool                   `json:"whole"`    // the state is that of the primary, which knows everything
	Name     string                 `json:"name"`
	Cluster  string                 `json:"cluster"`  // wsfc, external, none
	Server   string                 `json:"server"`   // the replica that was asked
	Role     string                 `json:"role"`     // its role: primary, secondary, resolving or ""
	Primary  string                 `json:"primary"`  // "" when the server does not know
	Health   string                 `json:"health"`   // healthy, partial, bad or "" when unknown
	Backup   string                 `json:"backup"`   // where backups are preferred: primary, secondary_only, secondary, none
	Required int                    `json:"required"` // secondaries that must have a commit before it ends
	Replicas []AvailabilityReplica  `json:"replicas"`
	Copies   []AvailabilityDatabase `json:"copies"`
	Problems []string               `json:"problems"`
	Asked    []string               `json:"asked"` // the connected servers that answered
	Next     []string               `json:"next"`  // servers that can take over now without loss: for a cluster, by themselves
}

// AvailabilityReplica is one server of a group. Known is false when the
// server that was asked has no state of it.
type AvailabilityReplica struct {
	Name      string `json:"name"`
	Known     bool   `json:"known"`
	Role      string `json:"role"`
	Sync      bool   `json:"sync"` // synchronous commit
	Automatic bool   `json:"automatic"`
	Connected bool   `json:"connected"`
	Health    string `json:"health"`
	Read      string `json:"read"` // what a secondary lets in: no, read_only, all
	Priority  int    `json:"priority"`
	Error     string `json:"error"` // of the last attempt to connect
	// Down says that the server is away: "silent" when it did not answer
	// GODBManager, "lost" when the group has no connection to it.
	Down string `json:"down"`
	// Stuck: connected, but it does not know its role or receives nothing.
	// That is normal for a moment after a change of roles.
	Stuck bool `json:"stuck"`
}

// AvailabilityChange is a server that became the primary, by its own clock.
type AvailabilityChange struct {
	Server string `json:"server"`
	At     string `json:"at"`
}

// AvailabilityPast is what the error logs say of the primaries of a group.
type AvailabilityPast struct {
	Changes []AvailabilityChange `json:"changes"`
	Read    []string             `json:"read"` // the servers whose error log was read: each knows only of itself
	// Failback says that the Windows cluster takes the group back to the
	// server it prefers. Nil when that is not known.
	Failback *bool `json:"failback"`
}

// AvailabilityDatabase is the copy of a database on one replica. The
// numbers are nil when they are not known.
type AvailabilityDatabase struct {
	Replica   string `json:"replica"`
	Database  string `json:"database"`
	Known     bool   `json:"known"`
	Primary   bool   `json:"primary"`
	Joined    bool   `json:"joined"`
	State     string `json:"state"` // as SQL Server says it: SYNCHRONIZED, ...
	Health    string `json:"health"`
	Suspended bool   `json:"suspended"`
	Reason    string `json:"reason"`   // why it is suspended
	Ready     bool   `json:"ready"`    // failover to it loses nothing
	Stale     bool   `json:"stale"`    // the replica is away: the numbers are the last known
	SendKB    *int64 `json:"sendKB"`   // log not sent yet
	RedoKB    *int64 `json:"redoKB"`   // log not applied yet
	RedoRate  *int64 `json:"redoRate"` // KB/s
	BehindMs  *int64 `json:"behindMs"` // its last commit is older than that of the primary by
	LSN       string `json:"-"`        // the end of its log
	Commit    string `json:"commit"`   // its last commit, on the clock of the server
}

// AvailabilityKeeper looks after availability groups.
type AvailabilityKeeper interface {
	Availability(ctx context.Context, group string) (*AvailabilityGroup, error)
	// AvailabilityView is the state of the whole group from any of its
	// servers, when the primary is among peers. Without it, it is what the
	// server and its peers know of themselves. name is the server that is
	// asked; when it is away the peers answer, if id says which group it is.
	AvailabilityView(ctx context.Context, group, id, name string, peers map[string]Server) (*AvailabilityGroup, error)
	// AvailabilityHistory says who became the primary and when, the last
	// first, from the error logs of the servers. It needs sysadmin.
	AvailabilityHistory(ctx context.Context, group, id, name string, peers map[string]Server) (*AvailabilityPast, error)
	// FailoverPlan is asked of the primary. peers are the other servers
	// there is a connection to, by name. An empty target only lists them.
	FailoverPlan(ctx context.Context, group, target string, peers map[string]Server) (*FailoverPlan, error)
	// Failover does the plan, if its script is still the one given. Do not
	// cancel ctx in the middle: the group has no primary for a moment.
	Failover(ctx context.Context, group, target, script string, peers map[string]Server, progress func(done, total int)) (*FailoverResult, error)
}

// AvailabilityRescuer helps when the primary is gone. The servers are all
// there is a connection to, by name; id is that of the group. What a plan
// does can lose data, so confirm is the name of the server, typed by the user.
type AvailabilityRescuer interface {
	// ForcePlan makes target the primary without the old one.
	ForcePlan(ctx context.Context, group, id, target string, servers map[string]Server) (*FailoverPlan, error)
	Force(ctx context.Context, group, id, target, script, confirm string, servers map[string]Server, progress func(done, total int)) (*FailoverResult, error)
	// RepairPlan makes a stuck secondary follow the primary. Nothing is lost.
	RepairPlan(ctx context.Context, group, id, name string, servers map[string]Server) (*FailoverPlan, error)
	Repair(ctx context.Context, group, id, name, script string, servers map[string]Server, progress func(done, total int)) (*FailoverResult, error)
	// RejoinPlan makes the old primary follow the new one. Its own changes
	// are lost; save first makes a backup of its databases.
	RejoinPlan(ctx context.Context, group, id, old string, save bool, servers map[string]Server) (*FailoverPlan, error)
	Rejoin(ctx context.Context, group, id, old string, save bool, script, confirm string, servers map[string]Server, progress func(done, total int)) (*FailoverResult, error)
}

// Pinger says whether the server answers.
type Pinger interface {
	Ping(ctx context.Context) error
}

// FailoverPlan is a failover without loss of data (ADR-0024).
type FailoverPlan struct {
	Primary  string           `json:"primary"`
	Targets  []FailoverTarget `json:"targets"`
	Steps    []FailoverStep   `json:"steps"`
	Script   string           `json:"script"`
	Cluster  bool             `json:"cluster"` // Pacemaker does it
	ByHand   bool             `json:"byHand"`  // the script is for a shell on a server of the cluster, not for GODBManager
	Warnings []string         `json:"warnings"`
	Risk     bool             `json:"risk"` // another server is away: the user has to type the name of the target
}

// FailoverTarget is a secondary. Why says what keeps it from taking over
// without loss; "" when nothing does.
type FailoverTarget struct {
	Name string `json:"name"`
	Why  string `json:"why"`
	Note string `json:"note"` // how fresh its data is, for a forced failover
}

type FailoverStep struct {
	Kind   string   `json:"-"`
	Server string   `json:"server"`
	Text   string   `json:"text"`
	SQL    []string `json:"sql"`
}

// FailoverResult says who the primary is now, and what is left to do.
type FailoverResult struct {
	Primary string   `json:"primary"`
	Left    []string `json:"left"`
	Failed  []int    `json:"failed"` // the steps that are left, from 0
}

// AvailabilityProps are the settings of a group that can be changed. ID,
// Cluster and Primary only say which group it is.
type AvailabilityProps struct {
	ID       string         `json:"id"`
	Name     string         `json:"name"`
	Cluster  string         `json:"cluster"`
	Primary  string         `json:"primary"`
	Backup   string         `json:"backup"`
	Required int            `json:"required"`
	Replicas []ReplicaProps `json:"replicas"`
}

type ReplicaProps struct {
	Name      string `json:"name"`
	Sync      bool   `json:"sync"`
	Automatic bool   `json:"automatic"`
	Read      string `json:"read"`
	Priority  int    `json:"priority"`
	Timeout   int    `json:"timeout"` // seconds
}

// AvailabilityEditor changes the settings of a group, on its primary.
type AvailabilityEditor interface {
	AvailabilityProps(ctx context.Context, group string) (*AvailabilityProps, error)
	// AvailabilityPropsScript is what makes the group as p is, with what to
	// know before it runs.
	AvailabilityPropsScript(ctx context.Context, p AvailabilityProps) (script string, warnings []string, err error)
	// SaveAvailabilityProps runs it, if it is still the script given.
	SaveAvailabilityProps(ctx context.Context, p AvailabilityProps, script string) error
}

// AvailabilityChoices is what a new group can be made of: the servers there
// is a connection to, and the databases of the one that becomes the primary.
type AvailabilityChoices struct {
	Cluster   string                  `json:"cluster"` // the name of the Windows cluster; "" without one
	Servers   []AvailabilityServer    `json:"servers"` // the primary is the first
	Databases []AvailabilityCandidate `json:"databases"`
}

// AvailabilityServer can be in a new group, unless Why says what is wrong.
type AvailabilityServer struct {
	Name     string `json:"name"`
	Host     string `json:"host"`     // how the others are to reach it
	Endpoint string `json:"endpoint"` // the port it listens on for them; "" is one to be made
	Why      string `json:"why"`
}

type AvailabilityCandidate struct {
	Name   string `json:"name"`
	SizeMB int64  `json:"sizeMB"`
	Why    string `json:"why"`    // it cannot be in a group
	Full   bool   `json:"full"`   // its recovery model has to be set to FULL first
	Backup bool   `json:"backup"` // it has to be backed up first
}

// NewAvailability is a group to be made. The first replica is the primary.
type NewAvailability struct {
	Name      string       `json:"name"`
	Databases []string     `json:"databases"`
	Replicas  []NewReplica `json:"replicas"`
}

type NewReplica struct {
	Name      string `json:"name"`
	Host      string `json:"host"`
	Sync      bool   `json:"sync"`
	Automatic bool   `json:"automatic"`
	Read      string `json:"read"`
}

// AvailabilityCreator makes a new group. It is asked of the server that
// becomes the primary; peers are the others there is a connection to.
type AvailabilityCreator interface {
	AvailabilityChoices(ctx context.Context, peers map[string]Server) (*AvailabilityChoices, error)
	AvailabilityCreatePlan(ctx context.Context, n NewAvailability, peers map[string]Server) (*FailoverPlan, error)
	// CreateAvailability does the plan, if its script is still the one given.
	CreateAvailability(ctx context.Context, n NewAvailability, script string, peers map[string]Server, progress func(done, total int)) (*FailoverResult, error)
}

// AvailabilityRemover deletes a group. It is asked of the primary, which
// keeps its databases.
type AvailabilityRemover interface {
	// AvailabilityDeletePlan with copies also deletes the databases the
	// secondaries are left with, which cannot be used without the group.
	AvailabilityDeletePlan(ctx context.Context, group string, copies bool, peers map[string]Server) (*FailoverPlan, error)
	DeleteAvailability(ctx context.Context, group string, copies bool, script string, peers map[string]Server, progress func(done, total int)) (*FailoverResult, error)
}

// ListenerChoices is what a listener of a group can be.
type ListenerChoices struct {
	Primary  string            `json:"primary"`
	Cluster  string            `json:"cluster"`
	Exists   string            `json:"exists"`   // the one there is; a group has one
	Networks []ListenerAddress `json:"networks"` // of the Windows cluster
}

type ListenerAddress struct {
	IP   string `json:"ip"`
	Mask string `json:"mask"` // "" for IPv6
}

type NewListener struct {
	Group     string            `json:"group"`
	Name      string            `json:"name"`
	Port      int               `json:"port"`
	Addresses []ListenerAddress `json:"addresses"`
}

// ListenerMaker adds the name the applications connect to, on the primary.
type ListenerMaker interface {
	ListenerChoices(ctx context.Context, group string) (*ListenerChoices, error)
	ListenerScript(ctx context.Context, n NewListener) (script string, warnings []string, err error)
	// AddListener runs it, if it is still the script given, and waits until
	// the listener is online.
	AddListener(ctx context.Context, n NewListener, script string) error
}
