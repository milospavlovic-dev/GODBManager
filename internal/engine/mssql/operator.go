package mssql

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"godbmanager/internal/engine"
)

var _ engine.OperatorKeeper = (*server)(nil)

var errNoOperator = errors.New("This operator is no longer on the server.")

// Operators implements engine.OperatorKeeper.
func (s *server) Operators(ctx context.Context) (*engine.OperatorList, error) {
	out := &engine.OperatorList{Operators: []engine.Operator{}}
	err := s.each(ctx, "", `SELECT id, name, COALESCE(email_address, N''), CAST(enabled AS bit) FROM msdb.dbo.sysoperators ORDER BY name`, nil, func(scan func(...any) error) error {
		var o engine.Operator
		err := scan(&o.ID, &o.Name, &o.Email, &o.Enabled)
		out.Operators = append(out.Operators, o)
		return err
	})
	if err != nil {
		return nil, err
	}
	err = s.each(ctx, "", `SELECT notify_email_operator_id, name FROM msdb.dbo.sysjobs WHERE notify_level_email > 0 AND notify_email_operator_id > 0 ORDER BY name`, nil, func(scan func(...any) error) error {
		var id int
		var job string
		err := scan(&id, &job)
		for i := range out.Operators {
			if out.Operators[i].ID == id {
				out.Operators[i].Jobs = append(out.Operators[i].Jobs, job)
			}
		}
		return err
	})
	if err != nil {
		return nil, err
	}
	out.Mail, err = s.mailProblems(ctx)
	return out, err
}

const mailServerState = `SET NOCOUNT ON;
DECLARE @p nvarchar(256);
IF CHARINDEX(N'Linux', @@VERSION) = 0
    EXEC master.dbo.xp_instance_regread N'HKEY_LOCAL_MACHINE', N'SOFTWARE\Microsoft\MSSQLServer\SQLServerAgent', N'DatabaseMailProfile', @p OUTPUT, N'no_output';
SELECT CAST((SELECT value_in_use FROM sys.configurations WHERE name = N'Database Mail XPs') AS bit),
       (SELECT COUNT(*) FROM msdb.dbo.sysmail_profile), COALESCE(@p, N''),
       CAST(CHARINDEX(N'Linux', @@VERSION) AS bit)`

// mailProblems says what keeps Agent from sending mail. The profile Agent
// uses is in the registry; on Linux it is a setting of mssql-conf that T-SQL
// does not show.
func (s *server) mailProblems(ctx context.Context) ([]string, error) {
	var on, linux bool
	var profiles int
	var profile string
	err := s.meta.QueryRowContext(ctx, mailServerState).Scan(&on, &profiles, &profile, &linux)
	if err != nil {
		return nil, serverError(err)
	}
	return mailProblems(on, linux, profiles, profile), nil
}

func mailProblems(on, linux bool, profiles int, profile string) (out []string) {
	if !on {
		out = append(out, "Database Mail is turned off. It is set up under Management, Database Mail.")
	}
	if profiles == 0 {
		out = append(out, "Database Mail has no profile. One is made under Management, Database Mail.")
	}
	switch {
	case linux:
		out = append(out, "On Linux the mail profile of SQL Server Agent is the setting sqlagent.databasemailprofile of mssql-conf. It cannot be checked from here.")
	case profile == "":
		out = append(out, "SQL Server Agent has no mail profile.")
	}
	return out
}

func (s *server) operator(ctx context.Context, id int) (*engine.Operator, error) {
	list, err := s.Operators(ctx)
	if err != nil {
		return nil, err
	}
	for i := range list.Operators {
		if list.Operators[i].ID == id {
			return &list.Operators[i], nil
		}
	}
	return nil, errNoOperator
}

// OperatorScript implements engine.OperatorKeeper.
func (s *server) OperatorScript(ctx context.Context, o engine.Operator) (string, error) {
	if o.ID == 0 {
		return operatorScript(o, "")
	}
	old, err := s.operator(ctx, o.ID)
	if err != nil {
		return "", err
	}
	return operatorScript(o, old.Name)
}

func operatorScript(o engine.Operator, old string) (string, error) {
	good := func(s string, max int) bool {
		return s != "" && s == oneLine(strings.TrimSpace(s)) && len([]rune(s)) <= max
	}
	if !good(o.Name, 128) {
		return "", errors.New("Enter a name for the operator.")
	}
	if !good(o.Email, 100) {
		return "", errors.New("Enter the e-mail address, of up to 100 characters.")
	}
	for _, a := range strings.Split(o.Email, ";") {
		if user, host, ok := strings.Cut(strings.TrimSpace(a), "@"); !ok || user == "" || host == "" || strings.ContainsAny(host, "@ ,") {
			return "", errors.New("The e-mail address is not valid. Put ; between several.")
		}
	}
	enabled := 0
	if o.Enabled {
		enabled = 1
	}
	if old == "" {
		return fmt.Sprintf("EXEC msdb.dbo.sp_add_operator @name = %s, @enabled = %d, @email_address = %s;\n", nstr(o.Name), enabled, nstr(o.Email)), nil
	}
	rename := ""
	if o.Name != old {
		rename = ", @new_name = " + nstr(o.Name)
	}
	return fmt.Sprintf("EXEC msdb.dbo.sp_update_operator @name = %s%s, @enabled = %d, @email_address = %s;\n", nstr(old), rename, enabled, nstr(o.Email)), nil
}

// SaveOperator implements engine.OperatorKeeper.
func (s *server) SaveOperator(ctx context.Context, o engine.Operator, script string) error {
	now, err := s.OperatorScript(ctx, o)
	if err != nil {
		return err
	}
	if now != script {
		return errors.New("The script is not the one that was shown. Look at it again.")
	}
	_, err = s.meta.ExecContext(ctx, script)
	return serverErrorOrNil(err)
}

// DeleteOperator implements engine.OperatorKeeper. Its jobs stay and tell
// nobody.
func (s *server) DeleteOperator(ctx context.Context, id int) error {
	o, err := s.operator(ctx, id)
	if err != nil {
		return err
	}
	_, err = s.meta.ExecContext(ctx, "EXEC msdb.dbo.sp_delete_operator @name = "+nstr(o.Name))
	return serverErrorOrNil(err)
}
