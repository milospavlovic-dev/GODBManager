package engine

import "context"

// Operator is somebody the server's scheduler can send mail to.
type Operator struct {
	ID      int      `json:"id"` // 0 is a new one
	Name    string   `json:"name"`
	Email   string   `json:"email"` // several with ; between them
	Enabled bool     `json:"enabled"`
	Jobs    []string `json:"jobs,omitempty"` // that tell this operator how they ended
}

// OperatorList has the operators, and in Mail what keeps the server from
// sending mail, as far as it can be seen.
type OperatorList struct {
	Operators []Operator `json:"operators"`
	Mail      []string   `json:"mail,omitempty"`
}

// OperatorKeeper changes the operators of the server.
type OperatorKeeper interface {
	Operators(ctx context.Context) (*OperatorList, error)
	OperatorScript(ctx context.Context, o Operator) (string, error)
	// SaveOperator runs script, which must be the one OperatorScript writes now.
	SaveOperator(ctx context.Context, o Operator, script string) error
	DeleteOperator(ctx context.Context, id int) error
}
