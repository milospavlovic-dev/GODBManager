package mssql

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"

	"godbmanager/internal/engine"
)

// Database Mail (ADR-0021).

var _ engine.Mailer = (*server)(nil)

var errNoMailProfile = errors.New("This profile is no longer on the server.")

// Mail implements engine.Mailer.
func (s *server) Mail(ctx context.Context) (*engine.MailState, error) {
	x := &engine.MailState{Profiles: []engine.MailProfile{}, Mails: []engine.MailItem{}}
	var linux bool
	var agent string
	if err := s.meta.QueryRowContext(ctx, mailServerState).Scan(&x.Enabled, new(int), &agent, &linux); err != nil {
		return nil, serverError(err)
	}
	x.AgentSet = !linux
	err := s.each(ctx, "", `SELECT p.profile_id, p.name, COALESCE(a.account_id, 0), (SELECT COUNT(*) FROM msdb.dbo.sysmail_profileaccount AS n WHERE n.profile_id = p.profile_id),
       COALESCE(a.email_address, N''), COALESCE(a.display_name, N''), COALESCE(a.servername, N''), COALESCE(a.port, 25), COALESCE(a.enable_ssl, 0),
       CASE WHEN a.use_default_credentials = 1 THEN 'service' WHEN a.credential_id IS NOT NULL THEN 'password' ELSE 'none' END, COALESCE(a.username, N'')
  FROM msdb.dbo.sysmail_profile AS p
 OUTER APPLY (SELECT TOP (1) a.account_id, a.email_address, a.display_name, v.servername, v.port, v.enable_ssl, v.use_default_credentials, v.credential_id, v.username
                FROM msdb.dbo.sysmail_profileaccount AS l
                JOIN msdb.dbo.sysmail_account AS a ON a.account_id = l.account_id
                JOIN msdb.dbo.sysmail_server AS v ON v.account_id = a.account_id
               WHERE l.profile_id = p.profile_id ORDER BY l.sequence_number) AS a
 ORDER BY p.name`, nil, func(scan func(...any) error) error {
		var p engine.MailProfile
		err := scan(&p.ID, &p.Name, &p.AccountID, &p.Accounts, &p.Email, &p.Display, &p.Server, &p.Port, &p.TLS, &p.Auth, &p.User)
		p.Agent = agent != "" && strings.EqualFold(agent, p.Name)
		x.Profiles = append(x.Profiles, p)
		return err
	})
	if err != nil {
		return nil, err
	}
	return x, s.each(ctx, "", `SELECT TOP (30) m.mailitem_id, CONVERT(varchar(19), m.send_request_date, 120), COALESCE(p.name, N''), COALESCE(m.recipients, N''), COALESCE(m.subject, N''),
       m.sent_status, COALESCE(e.description, N'')
  FROM msdb.dbo.sysmail_allitems AS m
  LEFT JOIN msdb.dbo.sysmail_profile AS p ON p.profile_id = m.profile_id
 OUTER APPLY (SELECT TOP (1) l.description FROM msdb.dbo.sysmail_event_log AS l
               WHERE l.mailitem_id = m.mailitem_id AND l.event_type = 'error' AND m.sent_status <> 'sent' ORDER BY l.log_id DESC) AS e
 ORDER BY m.mailitem_id DESC`, nil, func(scan func(...any) error) error {
		var m engine.MailItem
		err := scan(&m.ID, &m.Time, &m.Profile, &m.To, &m.Subject, &m.State, &m.Error)
		m.Error = mailReason(m.Error)
		x.Mails = append(x.Mails, m)
		return err
	})
}

// mailReason is what the log of Database Mail says without its stack traces.
func mailReason(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if m, ok := strings.CutPrefix(strings.TrimSpace(l), "Message: "); ok && !slices.Contains(out, m) {
			out = append(out, m)
		}
	}
	if len(out) == 0 {
		return strings.TrimSpace(s)
	}
	return strings.Join(out, "\n")
}

func (s *server) mailProfile(ctx context.Context, id int) (*engine.MailState, *engine.MailProfile, error) {
	x, err := s.Mail(ctx)
	if err != nil {
		return nil, nil, err
	}
	for i := range x.Profiles {
		if x.Profiles[i].ID == id {
			return x, &x.Profiles[i], nil
		}
	}
	if id == 0 {
		return x, nil, nil
	}
	return nil, nil, errNoMailProfile
}

// MailScript implements engine.Mailer.
func (s *server) MailScript(ctx context.Context, p engine.MailProfile, password string) (string, error) {
	x, old, err := s.mailProfile(ctx, p.ID)
	if err != nil {
		return "", err
	}
	return mailScript(p, password != "", x, old)
}

// passwordNote stands in the script for the password, which is a parameter.
const passwordNote = "-- @password is what was typed in. To run this somewhere else, first: DECLARE @password sysname = N'...';\n"

func mailScript(p engine.MailProfile, password bool, now *engine.MailState, old *engine.MailProfile) (string, error) {
	good := func(s string, max int) bool { return s == oneLine(strings.TrimSpace(s)) && len([]rune(s)) <= max }
	user, host, ok := strings.Cut(p.Email, "@")
	switch {
	case p.Name == "" || !good(p.Name, 128):
		return "", errors.New("Enter a name for the profile.")
	case !ok || user == "" || host == "" || !good(p.Email, 128) || strings.ContainsAny(p.Email, "; ,"):
		return "", errors.New("Enter the address mails are sent from.")
	case !good(p.Display, 128):
		return "", errors.New("The name of the sender is not valid.")
	case p.Server == "" || !good(p.Server, 128) || strings.ContainsAny(p.Server, " /:,"):
		return "", errors.New("Enter the name of the mail server, without the port.")
	case p.Port < 1 || p.Port > 65535:
		return "", errors.New("The port must be from 1 to 65535.")
	case p.Port == 465:
		return "", errors.New("Database Mail cannot use port 465, where TLS starts at once. Use 587, which most mail servers have too.")
	}
	keep := false // the password that is on the server
	login := ", @use_default_credentials = 0"
	switch p.Auth {
	case engine.MailAnonymous:
	case engine.MailService:
		login = ", @use_default_credentials = 1"
	case engine.MailPassword:
		if p.User == "" || !good(p.User, 128) {
			return "", errors.New("Enter the user name for the mail server.")
		}
		// A password that is kept must not go to another server.
		keep = !password && old != nil && old.Auth == engine.MailPassword && old.User == p.User && strings.EqualFold(old.Server, p.Server)
		if !password && !keep {
			return "", errors.New("Enter the password for the mail server.")
		}
		if keep {
			login += ", @no_credential_change = 1"
		} else {
			login += ", @username = " + nstr(p.User) + ", @password = @password"
		}
	default:
		return "", errors.New("Choose how to log in to the mail server.")
	}
	for _, o := range now.Profiles {
		if o.ID != p.ID && strings.EqualFold(o.Name, p.Name) {
			return "", fmt.Errorf("There is a profile with the name %s.", o.Name)
		}
	}

	var w strings.Builder
	w.WriteString("SET NOCOUNT ON;\n")
	if p.Auth == engine.MailPassword && !keep {
		w.WriteString(passwordNote)
	}
	if !now.Enabled {
		w.WriteString(`
-- Turn on Database Mail.
DECLARE @advanced int = (SELECT CAST(value AS int) FROM sys.configurations WHERE name = N'show advanced options');
EXEC sys.sp_configure N'show advanced options', 1;
RECONFIGURE;
EXEC sys.sp_configure N'Database Mail XPs', 1;
RECONFIGURE;
EXEC sys.sp_configure N'show advanced options', @advanced;
RECONFIGURE;
`)
	}
	tls := 0
	if p.TLS {
		tls = 1
	}
	account := fmt.Sprintf("@email_address = %s, @display_name = %s,\n     @mailserver_name = %s, @port = %d, @enable_ssl = %d%s", nstr(p.Email), nstr(p.Display), nstr(p.Server), p.Port, tls, login)
	w.WriteString("\nDECLARE @account int, @profile int;\nBEGIN TRY\nBEGIN TRANSACTION;\n")
	if old != nil && old.AccountID != 0 {
		fmt.Fprintf(&w, "EXEC msdb.dbo.sysmail_update_account_sp @account_id = %d, %s;\n", old.AccountID, account)
	} else {
		fmt.Fprintf(&w, `DECLARE @name sysname = %s, @n int = 1; -- the name of the account must be free
WHILE EXISTS (SELECT 1 FROM msdb.dbo.sysmail_account WHERE name = @name)
    SELECT @n += 1, @name = LEFT(%[1]s, 120) + N' ' + CAST(@n AS nvarchar(6));
EXEC msdb.dbo.sysmail_add_account_sp @account_name = @name, %[2]s,
     @account_id = @account OUTPUT;
`, nstr(p.Name), account)
	}
	if old != nil {
		fmt.Fprintf(&w, "EXEC msdb.dbo.sysmail_update_profile_sp @profile_id = %d, @profile_name = %s;\nSET @profile = %[1]d;\n", old.ID, nstr(p.Name))
	} else {
		fmt.Fprintf(&w, "EXEC msdb.dbo.sysmail_add_profile_sp @profile_name = %s, @profile_id = @profile OUTPUT;\n", nstr(p.Name))
	}
	w.WriteString("IF @account IS NOT NULL\n    EXEC msdb.dbo.sysmail_add_profileaccount_sp @profile_id = @profile, @account_id = @account, @sequence_number = 1;\nCOMMIT;\nEND TRY\nBEGIN CATCH\n    IF @@TRANCOUNT > 0 ROLLBACK;\n    THROW;\nEND CATCH;\n")
	if p.Agent && now.AgentSet && (old == nil || !old.Agent || old.Name != p.Name) {
		fmt.Fprintf(&w, "\n-- SQL Server Agent sends with it, after Agent is started again.\nEXEC msdb.dbo.sp_set_sqlagent_properties @use_databasemail = 1, @databasemail_profile = %s;\n", nstr(p.Name))
	}
	return w.String(), nil
}

// SaveMail implements engine.Mailer.
func (s *server) SaveMail(ctx context.Context, p engine.MailProfile, password, script string) error {
	now, err := s.MailScript(ctx, p, password)
	if err != nil {
		return err
	}
	if now != script {
		return errors.New("The script is not the one that was shown. Look at it again.")
	}
	c, err := s.meta.Conn(ctx)
	if err != nil {
		return serverError(err)
	}
	defer c.Close()
	var args []any
	if strings.Contains(script, passwordNote) {
		args = append(args, sql.Named("password", password))
	}
	if _, err := c.ExecContext(ctx, script, args...); err != nil {
		c.ExecContext(context.WithoutCancel(ctx), "IF @@TRANCOUNT > 0 ROLLBACK")
		return serverError(err)
	}
	return nil
}

// DeleteMail implements engine.Mailer. Accounts that no other profile uses
// go with it, and with them their passwords.
func (s *server) DeleteMail(ctx context.Context, id int) error {
	if _, p, err := s.mailProfile(ctx, id); err != nil || p == nil {
		return cmpErr(err, errNoMailProfile)
	}
	c, err := s.meta.Conn(ctx)
	if err != nil {
		return serverError(err)
	}
	defer c.Close()
	_, err = c.ExecContext(ctx, `SET NOCOUNT ON;
DECLARE @accounts TABLE (id int);
DECLARE @id int;
BEGIN TRY
BEGIN TRANSACTION;
INSERT @accounts SELECT account_id FROM msdb.dbo.sysmail_profileaccount WHERE profile_id = @p1;
EXEC msdb.dbo.sysmail_delete_profile_sp @profile_id = @p1;
WHILE 1 = 1
BEGIN
    SET @id = (SELECT MIN(a.id) FROM @accounts AS a WHERE NOT EXISTS (SELECT 1 FROM msdb.dbo.sysmail_profileaccount AS l WHERE l.account_id = a.id));
    IF @id IS NULL BREAK;
    EXEC msdb.dbo.sysmail_delete_account_sp @account_id = @id;
    DELETE @accounts WHERE id = @id;
END;
COMMIT;
END TRY
BEGIN CATCH
    IF @@TRANCOUNT > 0 ROLLBACK;
    THROW;
END CATCH;`, id)
	return serverErrorOrNil(err)
}

func cmpErr(err, other error) error {
	if err != nil {
		return err
	}
	return other
}

// TestMail implements engine.Mailer. The mail is only put in the queue: Mail
// says what became of it.
func (s *server) TestMail(ctx context.Context, profileID int, to string) (int, error) {
	x, p, err := s.mailProfile(ctx, profileID)
	if err != nil || p == nil {
		return 0, cmpErr(err, errNoMailProfile)
	}
	if !x.Enabled {
		return 0, errors.New("Database Mail is turned off.")
	}
	if !strings.Contains(to, "@") || to != oneLine(to) {
		return 0, errors.New("Enter the address to send the test to.")
	}
	var id int
	err = s.meta.QueryRowContext(ctx, `SET NOCOUNT ON;
DECLARE @id int, @subject nvarchar(255) = N'Test mail from ' + @@SERVERNAME,
        @body nvarchar(max) = N'Database Mail works. This mail was sent from GODBManager with the profile ' + @p1 + N'.';
EXEC msdb.dbo.sp_send_dbmail @profile_name = @p1, @recipients = @p2, @subject = @subject, @body = @body, @mailitem_id = @id OUTPUT;
SELECT @id`, p.Name, to).Scan(&id)
	return id, serverErrorOrNil(err)
}
