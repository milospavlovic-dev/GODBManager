package engine

import "context"

// How a MailProfile logs in to its mail server.
const (
	MailAnonymous = "none"
	MailPassword  = "password"
	MailService   = "service" // as the account the database server runs as
)

// MailProfile is a profile of the server's mail, with the account it uses
// first.
type MailProfile struct {
	ID        int    `json:"id"` // 0 is a new one
	Name      string `json:"name"`
	AccountID int    `json:"accountId"`
	Accounts  int    `json:"accounts"` // how many it has
	Email     string `json:"email"`    // the sender
	Display   string `json:"display"`
	Server    string `json:"server"`
	Port      int    `json:"port"`
	TLS       bool   `json:"tls"`
	Auth      string `json:"auth"`
	User      string `json:"user"`
	Agent     bool   `json:"agent"` // the server's scheduler sends with it
}

// MailState is how the server's mail is set.
type MailState struct {
	Enabled  bool          `json:"enabled"`
	AgentSet bool          `json:"agentSet"` // the profile of the scheduler can be set from here
	Profiles []MailProfile `json:"profiles"`
	Mails    []MailItem    `json:"mails"` // the last ones
}

// MailItem is a mail that was sent, or not.
type MailItem struct {
	ID      int    `json:"id"`
	Time    string `json:"time"`
	Profile string `json:"profile"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	State   string `json:"state"` // sent, failed, retrying, unsent
	Error   string `json:"error,omitempty"`
}

// Mailer sets up the server's mail. A password is only ever given to
// SaveMail: it is not in the script, and is never read back.
type Mailer interface {
	Mail(ctx context.Context) (*MailState, error)
	MailScript(ctx context.Context, p MailProfile, password string) (string, error)
	SaveMail(ctx context.Context, p MailProfile, password, script string) error
	DeleteMail(ctx context.Context, id int) error
	TestMail(ctx context.Context, profileID int, to string) (int, error)
}
