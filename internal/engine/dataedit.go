package engine

import "context"

// ---- Table data editing (ADR-0017) ----

// DataColumn is a column of an editable grid.
type DataColumn struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Nullable   bool   `json:"nullable"`
	Identity   bool   `json:"identity,omitempty"`
	HasDefault bool   `json:"hasDefault,omitempty"`
	Key        bool   `json:"key,omitempty"`      // part of the key that names a row
	Text       bool   `json:"text,omitempty"`     // an empty value is an empty string, not NULL
	ReadOnly   string `json:"readOnly,omitempty"` // why it cannot be edited
}

// TableData is the first rows of a table, ready for editing.
type TableData struct {
	ID int64 `json:"id"` // of the table now; see NodeRef.Object
	TableName
	Columns []DataColumn `json:"columns"`
	Rows    [][]*string  `json:"rows"` // display values, nil for NULL
	Long    [][2]int     `json:"long"` // row and column of values that were cut
	Limit   int          `json:"limit"`
	// Keyed is false when no key names a row; then rows are only shown.
	Keyed bool `json:"keyed"`
	// NoPermission is a hint: the server will probably refuse changes.
	NoPermission bool `json:"noPermission,omitempty"`
}

// Kinds of DataChange.
const (
	ChangeInsert = "insert"
	ChangeUpdate = "update"
	ChangeDelete = "delete"
)

// DataChange is one changed row.
type DataChange struct {
	Kind string             `json:"kind"`
	Old  []*string          `json:"old,omitempty"`  // the row as it was read (update, delete)
	Long []int              `json:"long,omitempty"` // columns of Old that were cut
	Set  map[string]*string `json:"set,omitempty"`  // new values by column (insert, update)
}

// ChangeError is a refused change; Index is its place in the list, or -1.
type ChangeError struct {
	Index int
	Msg   string
}

func (e *ChangeError) Error() string { return e.Msg }

// DataEditor edits the rows of a table through a script the user sees first.
type DataEditor interface {
	EditRows(ctx context.Context, ref NodeRef) (TableData, error)
	// ChangeScript writes the script for the changes; it runs nothing.
	ChangeScript(ctx context.Context, db string, id int64, changes []DataChange) (string, error)
	// ApplyChanges runs the changes, all or none. script is what the user
	// approved: if it no longer matches, nothing runs.
	ApplyChanges(ctx context.Context, db string, id int64, changes []DataChange, script string) error
}
