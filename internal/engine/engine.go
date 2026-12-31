// Package engine defines the contract between GODBManager and database engines
// (ADR-0006). The UI and the HTTP layer only know these types; engine packages
// such as engine/mssql implement them.
//
// Every Server reports its Capabilities; the rest is optional interfaces
// (Explorer, Scripter, Splitter, ...) found by type assertion, the way
// net/http finds http.Flusher. The UI never asks "is this mssql?", only
// "can this connection do X?".
package engine

import (
	"context"
	"errors"
)

// ErrUnsupported is returned when an engine lacks a feature.
var ErrUnsupported = errors.New("engine: unsupported")

// Profile describes how to reach a server, with the same fields as the
// SSMS connection dialog (ADR-0013). DSN, when set, is used as is instead of
// the fields (integration tests).
type Profile struct {
	Engine                 string
	Server                 string // host, host,port, host\instance, tcp:host,port
	Auth                   string // sql (default) or windows (DOMAIN\user and password)
	Login                  string
	Password               string
	Database               string
	Encrypt                string // mandatory, optional, strict
	TrustServerCertificate bool
	HostNameInCertificate  string
	ConnectTimeout         int // seconds
	AppName                string

	DSN string
}

// Engine opens servers of one kind (mssql, postgres, ...).
type Engine interface {
	Name() string
	Open(ctx context.Context, p Profile) (Server, error)
}

// ErrLoginRefused is wrapped by Open when the server refused the login
// (wrong password, disabled login), as opposed to not being reachable.
var ErrLoginRefused = errors.New("login refused")

// ErrRefusedForNow is wrapped too when the same password can work later: the
// login is locked or disabled, or its domain is not reached.
var ErrRefusedForNow = errors.New("login refused for now")

// Targeter is implemented by engines that can name the network target of a
// server name in one canonical form, so different spellings compare equal.
type Targeter interface {
	Target(server string) (string, error)
}

// Server is an open connection target. It owns the connection pool.
type Server interface {
	Info(ctx context.Context) (ServerInfo, error)
	// Capabilities says what this connection can do: the engine, the
	// server's version and edition, and the login's rights (ADR-0006 §3.3).
	// It is computed when the connection opens. On a failed check it
	// reports the feature as missing, never as present.
	Capabilities(ctx context.Context) Capabilities
	// Session opens a dedicated connection for one editor tab. It keeps
	// session state (SET options, #temp tables, open transactions, USE)
	// until Close.
	Session(ctx context.Context) (Session, error)
	Close() error
}

// ServerInfo is shown in the status bar and drives capabilities later.
type ServerInfo struct {
	Engine     string `json:"engine"`
	Product    string `json:"product"` // "SQL Server", shown in Object Explorer
	ServerName string `json:"serverName"`
	Version    string `json:"version"`
	Edition    string `json:"edition"`
	Login      string `json:"login"`
	// Listener is the availability group listener this connection goes
	// through. It moves with the primary, so ServerName does not stay.
	Listener string `json:"listener,omitempty"`
}

// Session is one editor tab's connection.
type Session interface {
	// ID is the server-side session id (SPID for SQL Server).
	ID() string
	// Database is the current database of the session.
	Database(ctx context.Context) (string, error)
	// Execute runs one batch (the caller splits scripts, see lang/tsql).
	// Results stream into sink; nothing is buffered whole. Cancelling ctx
	// cancels the batch on the server and keeps the session usable.
	Execute(ctx context.Context, req Request, sink ResultSink) error
	Close() error
}

// ErrSessionLost: the connection of a session broke, and with it went its
// temporary tables, settings and open transaction.
var ErrSessionLost = errors.New("The connection to the server was lost.")

// LossReporter is a Session that knows whether its connection is broken.
type LossReporter interface {
	Lost() bool
}

// Request is one batch to run.
type Request struct {
	Text string
	// Plan asks for execution plans (Features.Plans): PlanEstimated
	// compiles the batch without running it, PlanActual runs it and adds
	// the plan of each statement. Plans go to ResultSink.Plan.
	// PlanParse (Features.Parse) only checks the syntax; nothing runs.
	Plan string
}

// Plan kinds for Request.Plan.
const (
	PlanEstimated = "estimated" // SSMS: Display Estimated Execution Plan (Ctrl+L)
	PlanActual    = "actual"    // SSMS: Include Actual Execution Plan (Ctrl+M)
	PlanParse     = "parse"     // SSMS: Parse (Ctrl+F5); it gives no plan
)

// Column describes a result set column.
type Column struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable"`
	// Kind says what the display strings of the column hold, so that an
	// export can write real numbers and dates: "number", "bool" (0 or 1),
	// "date", "time", "datetime", "datetimeoffset", or "" for text.
	Kind string `json:"kind,omitempty"`
}

// Message is an informational message or an error from the server.
// Line is relative to the batch; the caller adds the batch offset.
type Message struct {
	Error  bool   `json:"error"`
	Number int    `json:"number,omitempty"`
	Class  int    `json:"class,omitempty"`
	State  int    `json:"state,omitempty"`
	Line   int    `json:"line,omitempty"`
	Proc   string `json:"proc,omitempty"`
	Text   string `json:"text"`
	// Stats has the numbers of a message about what a statement cost.
	Stats *Statistics `json:"stats,omitempty"`
}

// Kinds of Statistics.
const (
	StatIO      = "io"      // reads of one table
	StatTime    = "time"    // the times of one statement
	StatCompile = "compile" // the time to parse and compile
)

// Statistics is what a statement cost, as the server says it in messages
// (SQL Server: SET STATISTICS IO and TIME).
type Statistics struct {
	Kind    string            `json:"kind"`
	Table   string            `json:"table,omitempty"`
	Values  []StatisticsValue `json:"values,omitempty"` // of Table, in the server's words and order
	Reads   int64             `json:"reads,omitempty"`  // the one of Values to compare tables by
	CPU     int64             `json:"cpu,omitempty"`    // ms
	Elapsed int64             `json:"elapsed,omitempty"`
}

// StatisticsValue is one number with its name.
type StatisticsValue struct {
	Name  string `json:"name"`
	Value int64  `json:"value"`
}

// ResultSink receives results in the order the server sends them.
// Values are display strings (nil for NULL), formatted like the SSMS grid.
type ResultSink interface {
	ResultSet(rs int, cols []Column) error
	Rows(rs int, rows [][]*string) error
	Message(m Message) error
	RowsAffected(n int64) error
	// Plan is an execution plan in the engine's own format (SQL Server:
	// showplan XML), in the order the server sends it.
	Plan(plan string) error
}

// ---- Scripts and batches ----

// Batch is one part of a script, run as one Request.
type Batch struct {
	Text      string
	StartLine int // 1-based line in the script where the batch starts
	Repeat    int // run this many times (T-SQL "GO 5")
}

// ScriptError is a problem with the script itself, found before anything
// runs (an invalid batch separator line).
type ScriptError struct {
	Line int
	Msg  string
}

func (e *ScriptError) Error() string { return e.Msg }

// Splitter splits a script into batches with the engine's own rules (GO
// for SQL Server). A server without it runs the whole script as one batch.
type Splitter interface {
	Split(script string) ([]Batch, error)
}

// Risk is a statement worth a question on a production server.
type Risk struct {
	Line   int    `json:"line"` // in the script
	Text   string `json:"text"` // the beginning of the statement
	Reason string `json:"reason"`
	Loss   bool   `json:"loss,omitempty"` // data can be lost for good
	// Database is set when the script changes to another one before it.
	Database string `json:"database,omitempty"`
}

// RiskFinder finds the dangerous statements of a script. It is a help for
// the user, not a protection: the database server decides what a login may
// do (ADR-0009).
type RiskFinder interface {
	Risks(script string) []Risk
}

// ---- Capabilities (ADR-0006 §3.3) ----

// Capabilities drive the menus, toolbar and tab kinds of a connection.
type Capabilities struct {
	Engine      string     `json:"engine"`
	Languages   []Language `json:"languages"`
	Features    Features   `json:"features"`
	TabKinds    []string   `json:"tabKinds"`
	ResultKinds []string   `json:"resultKinds"`
	// RootActions are the actions of the connection's own node in Object
	// Explorer; the engine gives the actions of every other node with it.
	RootActions []string `json:"rootActions,omitempty"`
	// Options are the session settings a tab can change (OptionSetter).
	Options       []Option       `json:"options,omitempty"`
	OptionPresets []OptionPreset `json:"optionPresets,omitempty"`
}

// Option is a session setting for the Query Options dialog: one of Choices,
// or a whole number from Min to Max.
type Option struct {
	ID      string   `json:"id"`
	Label   string   `json:"label"`
	Group   string   `json:"group"`
	Default string   `json:"default"`
	Choices []Choice `json:"choices,omitempty"`
	Min     int      `json:"min"`
	Max     int      `json:"max"`
	Hint    string   `json:"hint,omitempty"`
}

// Choice is one value of an Option.
type Choice struct {
	Value string `json:"value"`
	Label string `json:"label"`
}

// OptionPreset sets several options at once; the others get their default.
type OptionPreset struct {
	Label  string            `json:"label"`
	Hint   string            `json:"hint,omitempty"`
	Values map[string]string `json:"values"`
}

// OptionSetter is implemented by sessions with Capabilities.Options.
// SetOptions sets the given ones and returns all others to their default.
type OptionSetter interface {
	SetOptions(ctx context.Context, values map[string]string) error
}

// Language is a query language of the engine. ID also selects the editor's
// syntax coloring ("tsql").
type Language struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	BatchSeparator string `json:"batchSeparator,omitempty"`
}

// Features lists what GODBManager can do on this connection. The first
// group depends on the engine, the second on the server's version and
// edition and on the login's rights; those are hints for the UI only, the
// database server still decides every action (ADR-0009).
type Features struct {
	Databases    bool   `json:"databases"`
	Schemas      bool   `json:"schemas"`
	Transactions string `json:"transactions,omitempty"` // "sql", "multi-exec", or empty
	Cancel       bool   `json:"cancel"`
	Explorer     bool   `json:"explorer"`
	Search       bool   `json:"search"` // find objects (Searcher)
	Scripting    bool   `json:"scripting"`
	Plans        bool   `json:"plans"`
	Parse        bool   `json:"parse"` // check the syntax without running (PlanParse)
	DataEdit     bool   `json:"dataEdit"`
	Diagrams     bool   `json:"diagrams"`   // database diagrams (Diagrammer, ADR-0015)
	Completion   bool   `json:"completion"` // IntelliSense (NameSource, ADR-0008)

	Activity    bool `json:"activity"`    // sessions and load (SQL Server: VIEW SERVER STATE)
	Kill        bool `json:"kill"`        // end sessions (SQL Server: ALTER ANY CONNECTION)
	Agent       bool `json:"agent"`       // job scheduler (SQL Server Agent, not in Express or Azure SQL Database)
	QueryStore  bool `json:"queryStore"`  // SQL Server 2016+
	AlwaysOn    bool `json:"alwaysOn"`    // availability groups enabled on the instance
	Maintenance bool `json:"maintenance"` // maintenance tasks (TaskScripter, ADR-0019)
	OnlineIndex bool `json:"onlineIndex"` // indexes can be rebuilt online (Enterprise, Developer and Azure SQL)
	ServerAdmin bool `json:"serverAdmin"` // full server rights (sysadmin)
}

// Tab kinds (ADR-0006 §3.2).
const (
	TabQuery     = "query"
	TabTableData = "table-data"
	TabActivity  = "activity"
)

// Result kinds (ADR-0006 §3.4).
const (
	ResultTable   = "table"
	ResultMessage = "message"
	ResultText    = "text"
)

// ---- Object Explorer ----

// Node actions: the engine says which ones a node has, the UI shows them.
const (
	ActNewQuery      = "query.new"         // new query tab, in the node's database
	ActSelectTop     = "script.select-top" // new query tab with ScriptSelectTop, run at once
	ActIndexList     = "script.index-list" // new query tab with ScriptIndexList, run at once
	ActEditTop       = "data.edit"         // edit the first rows of the table Node.ID
	ActScriptAs      = "script.as"         // the Script As menu with Node.Scripts
	ActScriptAll     = "script.database"   // Generate Scripts: everything in the database
	ActActivity      = "activity.open"     // Activity Monitor of the server
	ActBackup        = "task.backup"       // Back Up, of the node's database or of several
	ActIndexes       = "task.indexes"      // Indexes and Statistics, of the node's database or of several
	ActCleanup       = "task.cleanup"      // Clean Up, of the server
	ActPlanNew       = "plan.new"          // new maintenance plan
	ActPlanOpen      = "plan.open"         // open the plan Node.Name in the designer
	ActPlanDelete    = "plan.delete"       // delete the plan Node.Name
	ActOperatorNew   = "operator.new"      // new operator
	ActOperatorOpen  = "operator.open"     // change the operator Node.ID
	ActOperatorDel   = "operator.delete"   // delete the operator Node.ID
	ActAGDashboard   = "ag.dashboard"      // state of the availability group Node.Name
	ActAGFailover    = "ag.failover"       // make another server its primary
	ActAGNew         = "ag.new"            // make an availability group
	ActAGListener    = "ag.listener"       // add a listener to the group Node.Name
	ActAGDelete      = "ag.delete"         // delete the group
	ActAGProps       = "ag.props"          // change the settings of the group
	ActRestore       = "restore.open"      // restore a database, or the one of the node
	ActDropDB        = "database.drop"     // delete the database Node.Name
	ActJobNew        = "job.new"           // new job of the server's scheduler
	ActJobOpen       = "job.open"          // change the job Node.Name, which is its id
	ActJobStart      = "job.start"
	ActJobStop       = "job.stop"
	ActJobEnable     = "job.enable"
	ActJobDisable    = "job.disable"
	ActJobHistory    = "job.history"
	ActJobDelete     = "job.delete"
	ActLoginNew      = "login.new"      // new login
	ActLoginOpen     = "login.open"     // change the login Node.ID
	ActLoginDel      = "login.delete"   // delete the login Node.ID
	ActUserNew       = "user.new"       // new user in Node.DB
	ActUserOpen      = "user.open"      // change the user Node.ID of Node.DB
	ActUserDel       = "user.delete"    // delete the user Node.ID of Node.DB
	ActMail          = "mail.open"      // set up the mail of the server
	ActCheckDB       = "task.checkdb"   // Check Database Integrity, of the node's database or of several
	ActCopyName      = "copy.name"      // copy Node.Copy
	ActDiagramNew    = "diagram.new"    // new database diagram in the node's database
	ActDiagramOpen   = "diagram.open"   // open the diagram Node.ID
	ActDiagramDelete = "diagram.delete" // delete the diagram Node.ID
)

// Node is one item of the Object Explorer tree. Folder nodes carry the
// database and object of their parent, so they can be expanded later.
type Node struct {
	Kind     string `json:"kind"`  // server, databases, database, tables, table, columns, column, ...
	Label    string `json:"label"` // as SSMS shows it: "BusinessEntityID (PK, FK, int, not null)"
	Name     string `json:"name,omitempty"`
	Schema   string `json:"schema,omitempty"`
	DB       string `json:"db,omitempty"`
	ID       int64  `json:"id,omitempty"` // object id in DB
	Leaf     bool   `json:"leaf,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
	// Type names the object in menus: "Script Table as CREATE To".
	Type    string   `json:"type,omitempty"`
	Copy    string   `json:"copy,omitempty"` // what Copy name copies: [Sales].[Order]
	Hint    string   `json:"hint,omitempty"` // tooltip: a state the icon shows, such as "Running"
	Actions []string `json:"actions,omitempty"`
	Scripts []string `json:"scripts,omitempty"` // script kinds for ActScriptAs, in menu order
}

// NodeRef names a node to expand: its kind, database and object.
type NodeRef struct {
	Kind string `json:"kind"`
	DB   string `json:"db,omitempty"`
	ID   int64  `json:"id,omitempty"`
	// Name names objects that have no numeric id, such as an availability
	// group.
	Name string `json:"name,omitempty"`
	// Schema and Object name the object of ID. A script that drops and
	// creates it again gives it another id; the name still finds it.
	Schema string `json:"schema,omitempty"`
	Object string `json:"object,omitempty"`
}

// Explorer lists the children of an Object Explorer node. What a login may
// see is decided by the database server (ADR-0009), never by GODBManager.
type Explorer interface {
	Children(ctx context.Context, ref NodeRef) ([]Node, error)
}

// Searcher finds objects by a part of their name (Features.Search).
type Searcher interface {
	Search(ctx context.Context, req SearchRequest) (*SearchResult, error)
}

// SearchRequest says what to look for. An empty DB is every database the
// login can use. Source looks in the source of procedures, functions, views
// and triggers instead of in the names of objects and columns.
type SearchRequest struct {
	Text   string `json:"text"`
	DB     string `json:"-"`
	Source bool   `json:"source"`
}

// SearchResult has the best hits first. More: there were too many. Failed
// are the databases that could not be searched.
type SearchResult struct {
	Hits   []SearchHit `json:"hits"`
	More   bool        `json:"more,omitempty"`
	Failed []string    `json:"failed,omitempty"`
}

// SearchHit is an object that was found, with the actions it has in the
// tree. Path leads to it from the server node; it is empty when the tree
// does not show such objects.
type SearchHit struct {
	Node   Node      `json:"node"`
	Path   []NodeRef `json:"path,omitempty"`
	Column string    `json:"column,omitempty"` // the column that was found
	Parent string    `json:"parent,omitempty"` // the table of a trigger
	Source string    `json:"source,omitempty"` // the line with the text
	Rank   int       `json:"-"`
}

// DatabaseSwitcher is implemented by sessions that can change their
// current database (New Query from a database node).
type DatabaseSwitcher interface {
	UseDatabase(ctx context.Context, name string) error
}

// TransactionCounter is implemented by sessions that know whether a
// transaction was left open.
type TransactionCounter interface {
	OpenTransactions(ctx context.Context) (int, error)
}

// Script kinds for Scripter.
const (
	// Script As, as SSMS writes it (ADR-0005)
	ScriptCreate     = "create"
	ScriptAlter      = "alter"
	ScriptDrop       = "drop"
	ScriptDropCreate = "drop-create"
	ScriptSelect     = "select"
	ScriptInsert     = "insert"
	ScriptUpdate     = "update"
	ScriptDelete     = "delete"
	ScriptExecute    = "execute"

	ScriptSelectTop = "select-top" // Select Top 1000 Rows
	ScriptIndexList = "index-list" // a query for the indexes of a table
)

// DatabaseScriptOptions choose what GenerateScript writes.
type DatabaseScriptOptions struct {
	Name     string `json:"name"`     // the database name in the script; empty keeps the name
	Create   bool   `json:"create"`   // CREATE DATABASE with files and options
	Security bool   `json:"security"` // users, roles, permissions
	Drop     bool   `json:"drop"`     // with Create: DROP DATABASE first
}

// DatabaseScript is the script of a whole database.
type DatabaseScript struct {
	Text    string   `json:"text"`
	Objects int      `json:"objects"` // tables, views, procedures and functions in it
	Missing []string `json:"missing"` // what could not be scripted
}

// DatabaseScripter scripts everything in a database, in an order that runs.
type DatabaseScripter interface {
	GenerateScript(ctx context.Context, db string, opt DatabaseScriptOptions, progress func(done, total int)) (*DatabaseScript, error)
}

// Scripter writes scripts for Object Explorer nodes.
type Scripter interface {
	Script(ctx context.Context, ref NodeRef, kind string) (string, error)
}

// ---- IntelliSense (ADR-0008) ----

// NameList is the objects of one database in a compact form: parallel
// slices, with one byte of Kinds for each object (T table, V view,
// S synonym, F table function, N scalar function, P procedure).
type NameList struct {
	// Version changes when an object is created, changed or dropped. Same
	// is set, and the rest left out, when the caller already has it.
	Version  string   `json:"version"`
	Same     bool     `json:"same,omitempty"`
	Schemas  []string `json:"schemas,omitempty"`
	Names    []string `json:"names,omitempty"`
	SchemaIx []int    `json:"schemaIx,omitempty"`
	Kinds    string   `json:"kinds,omitempty"`
	IDs      []int64  `json:"ids,omitempty"`
	// Keys are the foreign keys, for JOIN suggestions.
	Keys []NameKey `json:"keys,omitempty"`
}

// NameColumn is a column as the list of suggestions shows it.
type NameColumn struct {
	Name   string `json:"name"`
	Detail string `json:"detail"` // "PK, int, not null"
	PK     bool   `json:"pk,omitempty"`
	Note   string `json:"note,omitempty"` // the description of the column
	// Auto says that the server writes the column itself: "identity",
	// "computed", "rowversion" or "period". Hidden: SELECT * leaves it out.
	Auto   string `json:"auto,omitempty"`
	Hidden bool   `json:"hidden,omitempty"`
}

// NameInfo is what the hints of the editor show about an object.
type NameInfo struct {
	Rows    *int64      `json:"rows,omitempty"` // about, from the metadata; tables only
	Note    string      `json:"note,omitempty"` // the description of the object
	Params  []NameParam `json:"params,omitempty"`
	Returns string      `json:"returns,omitempty"` // the type a scalar function returns
	Base    string      `json:"base,omitempty"`    // what a synonym stands for
}

// NameParam is a parameter of a procedure or a function.
type NameParam struct {
	Name    string  `json:"name"`
	Type    string  `json:"type"`
	Output  bool    `json:"output,omitempty"`
	Default *string `json:"default,omitempty"` // as the definition has it
}

// NameKey is a foreign key: Columns of the table From refer to RefColumns
// of the table To.
type NameKey struct {
	Name       string   `json:"name"`
	From       int64    `json:"from"`
	To         int64    `json:"to"`
	Columns    []string `json:"columns"`
	RefColumns []string `json:"refColumns"`
}

// NameSource gives IntelliSense the names in the databases. It must never
// wait long for a lock: the user may have an open transaction with DDL.
type NameSource interface {
	// DatabaseNames lists the databases the login can use.
	DatabaseNames(ctx context.Context) ([]string, error)
	// ObjectNames lists the objects of db; an empty db is the system
	// objects. have is the version the caller has, or empty.
	ObjectNames(ctx context.Context, db, have string) (*NameList, error)
	// ColumnNames gives the columns of objects by object id.
	ColumnNames(ctx context.Context, db string, ids []int64) (map[int64][]NameColumn, error)
	// ObjectInfo gives the parameters and the description of objects.
	ObjectInfo(ctx context.Context, db string, ids []int64) (map[int64]*NameInfo, error)
}

// ---- Database diagrams (ADR-0015) ----

// TableName names a table in a diagram; diagrams keep names, not ids.
type TableName struct {
	Schema string `json:"schema"`
	Name   string `json:"name"`
}

// DiagramColumn is a column as a diagram shows it.
type DiagramColumn struct {
	Name     string `json:"name"`
	Type     string `json:"type"` // as Object Explorer shows it: nvarchar(50)
	PK       bool   `json:"pk,omitempty"`
	FK       bool   `json:"fk,omitempty"`
	Nullable bool   `json:"nullable,omitempty"`
	Identity bool   `json:"identity,omitempty"`
}

// DiagramTable is a table with its columns.
type DiagramTable struct {
	TableName
	Columns []DiagramColumn `json:"columns"`
}

// DiagramRelation is a foreign key between two tables of the diagram.
type DiagramRelation struct {
	Name        string    `json:"name"`
	From        TableName `json:"from"` // the referencing table (FK side)
	To          TableName `json:"to"`   // the referenced table (key side)
	FromColumns []string  `json:"fromColumns"`
	ToColumns   []string  `json:"toColumns"`
	Disabled    bool      `json:"disabled,omitempty"`
}

// DiagramModel is what a diagram draws: the tables found, the relations
// among them, and the names that no longer exist.
type DiagramModel struct {
	Tables    []DiagramTable    `json:"tables"`
	Relations []DiagramRelation `json:"relations"`
	Missing   []TableName       `json:"missing,omitempty"`
}

// Diagram is a saved diagram; Definition is the UI's own JSON.
type Diagram struct {
	ID         int64  `json:"id"`
	Name       string `json:"name"`
	Definition string `json:"definition"`
}

// ErrNoDiagramStore means the database has no place for diagrams yet;
// DiagramStoreScript shows what CreateDiagramStore would run.
var ErrNoDiagramStore = errors.New("engine: the database has no diagram store")

// Diagrammer draws and keeps database diagrams.
type Diagrammer interface {
	// DiagramTables lists the user tables of db (Add Table).
	DiagramTables(ctx context.Context, db string) ([]TableName, error)
	// RelatedTables lists the tables that reference t or that t references.
	RelatedTables(ctx context.Context, db string, t TableName) ([]TableName, error)
	DiagramModel(ctx context.Context, db string, tables []TableName) (DiagramModel, error)
	LoadDiagram(ctx context.Context, db string, id int64) (Diagram, error)
	// SaveDiagram inserts (ID 0) or updates a diagram and returns its id;
	// ErrNoDiagramStore when the store does not exist.
	SaveDiagram(ctx context.Context, db string, d Diagram) (int64, error)
	DeleteDiagram(ctx context.Context, db string, id int64) error
	DiagramStoreScript(db string) string
	CreateDiagramStore(ctx context.Context, db string) error
}
