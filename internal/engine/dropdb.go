package engine

import "context"

// ---- Drop Database (ADR-0026) ----

// DropDatabaseRequest is a database to be deleted with its files.
type DropDatabaseRequest struct {
	Name    string `json:"name"`
	Close   bool   `json:"close"`   // end its connections; what they have not committed is rolled back
	History bool   `json:"history"` // also delete the history of its backups
}

// DatabaseDropper deletes databases.
type DatabaseDropper interface {
	DropDatabasePlan(ctx context.Context, r DropDatabaseRequest) (*DropPlan, error)
	// DropDatabaseInfo is what to know before it: size, sessions, backups.
	// It can take long on a slow server, and nothing waits for it.
	DropDatabaseInfo(ctx context.Context, name string) []string
	// DropDatabase refuses a script other than the one that was shown.
	DropDatabase(ctx context.Context, r DropDatabaseRequest, script string) error
}
