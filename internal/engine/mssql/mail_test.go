package mssql

import (
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestMailScript(t *testing.T) {
	base := engine.MailProfile{Name: "O'Ops", Email: "sql@example.invalid", Server: "smtp.example.invalid", Port: 587, TLS: true, Auth: engine.MailPassword, User: "me"}
	off, on := &engine.MailState{AgentSet: true}, &engine.MailState{Enabled: true, Profiles: []engine.MailProfile{{ID: 9, Name: "Taken"}}}
	old := base
	old.ID, old.AccountID = 3, 4
	for name, c := range map[string]struct {
		change    func(*engine.MailProfile)
		password  bool
		now       *engine.MailState
		old       *engine.MailProfile
		want, not string // want "" is refused
	}{
		"new":               {password: true, now: off, want: "sysmail_add_account_sp", not: "sp_set_sqlagent"},
		"turned on":         {password: true, now: off, want: "N'Database Mail XPs', 1"},
		"is on":             {password: true, now: on, want: "@username = N'me', @password = @password", not: "sp_configure"},
		"no password":       {now: on},
		"kept":              {now: on, old: &old, want: "@account_id = 4, @email_address", not: "@password"},
		"kept, says so":     {now: on, old: &old, want: "@no_credential_change = 1"},
		"kept, other host":  {now: on, old: &old, change: func(p *engine.MailProfile) { p.Server = "evil.example.invalid" }},
		"kept, other user":  {now: on, old: &old, change: func(p *engine.MailProfile) { p.User = "you" }},
		"for Agent":         {password: true, now: off, change: func(p *engine.MailProfile) { p.Agent = true }, want: "@databasemail_profile = N'O''Ops'"},
		"for Agent, Linux":  {password: true, now: on, change: func(p *engine.MailProfile) { p.Agent = true }, want: "COMMIT", not: "sp_set_sqlagent"},
		"no login":          {now: on, change: func(p *engine.MailProfile) { p.Auth = "none" }, want: "@use_default_credentials = 0", not: "@username"},
		"name taken":        {password: true, now: on, change: func(p *engine.MailProfile) { p.Name = "taken" }},
		"port 465":          {password: true, now: on, change: func(p *engine.MailProfile) { p.Port = 465 }},
		"port in the name":  {password: true, now: on, change: func(p *engine.MailProfile) { p.Server = "smtp:587" }},
		"no sender":         {password: true, now: on, change: func(p *engine.MailProfile) { p.Email = "x" }},
		"lines in the name": {password: true, now: on, change: func(p *engine.MailProfile) { p.Name = "a\nb" }},
	} {
		p := base
		if c.old != nil {
			p.ID = c.old.ID
		}
		if c.change != nil {
			c.change(&p)
		}
		got, err := mailScript(p, c.password, c.now, c.old)
		if (err != nil) != (c.want == "") || !strings.Contains(got, c.want) || c.not != "" && strings.Contains(got, c.not) {
			t.Errorf("%s: %v\n%s", name, err, got)
		}
	}
}
