package server

import (
	"encoding/json"

	"godbmanager/internal/engine"
)

// Messages on the query WebSocket (ARCHITECTURE §3.2). Every message names
// the editor tab it belongs to, so one socket serves all tabs of a browser
// window.

// inMsg is any client → server message.
type inMsg struct {
	Type string `json:"type"` // open, execute, use, cancel, close, ack
	Tab  string `json:"tab"`
	SQL  string `json:"sql,omitempty"`
	// Line is the editor line where SQL starts (for "execute selection"),
	// so error lines point into the editor, not into the selection.
	Line int `json:"line,omitempty"`
	// Profile and Password are for "open"; Password only when the profile
	// has no saved password. It is used to connect and never stored.
	Profile  string  `json:"profile,omitempty"`
	Password *string `json:"password,omitempty"`
	// Database is for "open": start in this database (New Query on a
	// database node in Object Explorer), and for "use": change to it.
	Database string `json:"database,omitempty"`
	// Object Explorer: "oe-children" asks for the children of Node; Req is
	// echoed in the answer so the client can match it.
	Node *engine.NodeRef `json:"node,omitempty"`
	Req  int             `json:"req,omitempty"`
	// Script is the script kind for "oe-script" (engine.ScriptCreate, ...).
	Script string `json:"script,omitempty"`
	// Plan is for "execute": engine.PlanEstimated, engine.PlanActual
	// or engine.PlanParse.
	Plan string `json:"plan,omitempty"`
	// Timeout is for "execute": the most seconds a batch may run; 0 is no
	// limit.
	Timeout int `json:"timeout,omitempty"`
	// Options are for "open" and "options": the session settings that are
	// not at their default (engine.OptionSetter).
	Options map[string]string `json:"options,omitempty"`
	// Confirmed is for "execute": the user has seen the dangerous
	// statements (confirmMsg).
	Confirmed bool `json:"confirmed,omitempty"`
	// Call, DB and Data are for "oe-call": an operation on the explorer
	// connection (diagram.model, diagram.save, ...) and its arguments.
	Call string          `json:"call,omitempty"`
	DB   string          `json:"db,omitempty"`
	Data json.RawMessage `json:"data,omitempty"`
}

// oeResultMsg answers "oe-call". Code names errors the client handles:
// "nostore" (the database has no diagram store; Data has its script).
type oeResultMsg struct {
	Type  string `json:"type"` // oe-result
	Tab   string `json:"tab"`
	Req   int    `json:"req"`
	Data  any    `json:"data,omitempty"`
	Error string `json:"error,omitempty"`
	Code  string `json:"code,omitempty"`
}

// oeProgressMsg reports how far a long oe-call is.
type oeProgressMsg struct {
	Type  string `json:"type"` // oe-progress
	Tab   string `json:"tab"`
	Req   int    `json:"req"`
	Done  int    `json:"done"`
	Total int    `json:"total"`
}

// Object Explorer messages. An explorer connection is addressed like a tab
// (Tab "oe:<profile>") and shares the owner's pool for the profile.

type oeConnectedMsg struct {
	Type    string              `json:"type"` // oe-connected
	Tab     string              `json:"tab"`
	Profile string              `json:"profile"`
	Name    string              `json:"name"`
	Env     string              `json:"env,omitempty"`
	Server  engine.ServerInfo   `json:"server"`
	Caps    engine.Capabilities `json:"caps"`
}

// oeMovedMsg: the listener of this connection leads to another server now.
type oeMovedMsg struct {
	Type   string            `json:"type"` // oe-moved
	Tab    string            `json:"tab"`
	Server engine.ServerInfo `json:"server"`
}

type oeNodesMsg struct {
	Type  string        `json:"type"` // oe-nodes
	Tab   string        `json:"tab"`
	Req   int           `json:"req"`
	Nodes []engine.Node `json:"nodes"`
	Error string        `json:"error,omitempty"`
}

type oeScriptMsg struct {
	Type  string `json:"type"` // oe-script
	Tab   string `json:"tab"`
	Req   int    `json:"req"`
	Text  string `json:"text,omitempty"`
	Error string `json:"error,omitempty"`
}

type openedMsg struct {
	Type     string `json:"type"` // opened
	Tab      string `json:"tab"`
	Profile  string `json:"profile"`
	Name     string `json:"name"`
	SPID     string `json:"spid"`
	Env      string `json:"env,omitempty"` // store.EnvProd, ...
	Database string `json:"database"`
	// DatabaseError says why Database is not the one asked for.
	DatabaseError string `json:"databaseError,omitempty"`
	// OptionsError says why the options asked for are not set.
	OptionsError string              `json:"optionsError,omitempty"`
	Server       engine.ServerInfo   `json:"server"`
	Caps         engine.Capabilities `json:"caps"`
}

// optionsMsg answers "options". With an error the session keeps the options
// it had.
type optionsMsg struct {
	Type  string `json:"type"` // options
	Tab   string `json:"tab"`
	Error string `json:"error,omitempty"`
}

// databaseMsg answers "use": the database the tab is in now, and why it did
// not change.
type databaseMsg struct {
	Type     string `json:"type"` // database
	Tab      string `json:"tab"`
	Database string `json:"database"`
	Error    string `json:"error,omitempty"`
}

// confirmMsg answers "execute" on a production connection when the script
// has dangerous statements: nothing has run. The client asks the user and
// sends the script again with Confirmed.
type confirmMsg struct {
	Type  string        `json:"type"` // confirm
	Tab   string        `json:"tab"`
	Risks []engine.Risk `json:"risks"`
}

type batchMsg struct {
	Type   string `json:"type"` // batch
	Tab    string `json:"tab"`
	Batch  int    `json:"batch"`
	Line   int    `json:"line"`
	Repeat int    `json:"repeat"`
}

type resultSetMsg struct {
	Type    string          `json:"type"` // resultset
	Tab     string          `json:"tab"`
	RS      int             `json:"rs"`
	Columns []engine.Column `json:"columns"`
}

type rowsMsg struct {
	Type string      `json:"type"` // rows; the client answers each with ack
	Tab  string      `json:"tab"`
	RS   int         `json:"rs"`
	Rows [][]*string `json:"rows"`
}

type messageMsg struct {
	Type string `json:"type"` // message
	Tab  string `json:"tab"`
	engine.Message
}

// planMsg carries one execution plan (SQL Server: showplan XML); it
// belongs to the batch of the last batch message.
type planMsg struct {
	Type string `json:"type"` // plan
	Tab  string `json:"tab"`
	Plan string `json:"plan"`
}

type affectedMsg struct {
	Type  string `json:"type"` // affected
	Tab   string `json:"tab"`
	Count int64  `json:"count"`
}

type doneMsg struct {
	Type      string `json:"type"` // done
	Tab       string `json:"tab"`
	ElapsedMs int64  `json:"elapsedMs"`
	Database  string `json:"database,omitempty"`
	Cancelled bool   `json:"cancelled,omitempty"`
	Errors    int    `json:"errors"`
	OpenTran  int    `json:"openTran,omitempty"` // transactions left open in the tab
	// Failure is a client-side or connection problem, not a SQL error
	// (SQL errors arrive as message with error=true).
	Failure string `json:"failure,omitempty"`
}

type closedMsg struct {
	Type string `json:"type"` // closed, or lost: the connection broke
	Tab  string `json:"tab"`
}

type failMsg struct {
	Type string `json:"type"` // fail
	Tab  string `json:"tab,omitempty"`
	Code string `json:"code,omitempty"` // "password": ask for the password and open again
	Text string `json:"text"`
}
