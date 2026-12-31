// Package mssql implements the engine contract for Microsoft SQL Server.
// It is the only package that imports go-mssqldb (ADR-0002).
package mssql

import (
	"context"
	"crypto/x509"
	"database/sql"
	_ "embed"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	mssqldb "github.com/microsoft/go-mssqldb"
	_ "github.com/microsoft/go-mssqldb/integratedauth/ntlm" // Windows Authentication, on every OS

	"godbmanager/internal/engine"
)

//go:embed queries/session_defaults.sql
var sessionDefaults string

// Engine is the SQL Server engine.
type Engine struct{}

// New returns the SQL Server engine.
func New() *Engine { return &Engine{} }

// Name implements engine.Engine.
func (*Engine) Name() string { return "mssql" }

// Open implements engine.Engine.
func (*Engine) Open(ctx context.Context, p engine.Profile) (engine.Server, error) {
	raw := p.DSN
	if raw == "" {
		var err error
		if raw, err = BuildDSN(p); err != nil {
			return nil, err
		}
	}
	dsn, err := tabDSN(raw)
	if err != nil {
		return nil, err
	}
	if p.ConnectTimeout > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, time.Duration(p.ConnectTimeout)*time.Second)
		defer cancel()
	}
	conn, err := mssqldb.NewConnector(dsn)
	if err != nil {
		return nil, fmt.Errorf("mssql: parse connection string: %w", err)
	}
	conn.Dialer = &linkDialer{net.Dialer{KeepAlive: 30 * time.Second}}
	db := sql.OpenDB(conn)
	// Tab connections are never reused: closing a tab closes its connection
	// (and the server rolls back what the tab left open), so no session
	// state can leak into another tab through the pool.
	db.SetMaxIdleConns(0)
	if err := db.PingContext(ctx); err != nil {
		db.Close()
		return nil, connectError(err)
	}
	// Catalog queries (Object Explorer) use their own small pool: they use
	// three-part names and change no session state, so reuse is safe there.
	// After a restart of the server its idle connections are dead; a retry on
	// a new one loses nothing.
	metaDSN, err := withRetry(dsn)
	if err != nil {
		db.Close()
		return nil, err
	}
	metaConn, err := mssqldb.NewConnector(metaDSN)
	if err != nil {
		db.Close()
		return nil, fmt.Errorf("mssql: parse connection string: %w", err)
	}
	metaConn.Dialer = &calmDialer{net.Dialer{KeepAlive: 30 * time.Second}}
	meta := sql.OpenDB(&calmConnector{Connector: metaConn, now: time.Now})
	meta.SetMaxIdleConns(2)
	meta.SetMaxOpenConns(4)
	meta.SetConnMaxIdleTime(5 * time.Minute)
	return &server{db: db, meta: meta}, nil
}

// connectError adds the SSMS explanation to certificate failures, the most
// common first-connect error (SQL Server's own self-signed certificate).
// The driver formats the TLS error into text, so it is matched by message.
func connectError(err error) error {
	msg := err.Error()
	var host x509.HostnameError
	var unknown x509.UnknownAuthorityError
	switch {
	case errors.As(err, &host) || strings.Contains(msg, "x509: cannot validate certificate for") ||
		strings.Contains(msg, "x509: certificate is valid for") || strings.Contains(msg, "x509: certificate is not valid for any names"):
		return fmt.Errorf("The server certificate does not match the server name, or it is self-signed.\n"+
			"Check Trust server certificate, or set Host name in certificate to the name the certificate was issued for.\n(%w)", err)
	case errors.As(err, &unknown) || strings.Contains(msg, "x509: certificate signed by unknown authority"):
		return fmt.Errorf("The certificate chain was issued by an authority that is not trusted.\n"+
			"Check Trust server certificate, or install a certificate the client trusts on the server.\n(%w)", err)
	case strings.Contains(msg, "x509:"):
		return fmt.Errorf("The server certificate could not be verified.\n"+
			"Check Trust server certificate to connect anyway.\n(%w)", err)
	}
	// Server errors (wrong password, unknown database, ...) as SSMS shows them.
	if m, ok := sqlError(err); ok {
		// The database is not there or not open now: SQL Server adds 18456 to
		// that, although the password was right.
		var all mssqldb.Error
		if errors.As(err, &all) {
			for _, e := range all.All {
				if e.Number == 4060 || e.Number == 4064 {
					return fmt.Errorf("%s (Microsoft SQL Server, Error: %d)", strings.TrimPrefix(e.Message, "login error: "), e.Number)
				}
			}
		}
		text := fmt.Sprintf("%s (Microsoft SQL Server, Error: %d)", strings.TrimPrefix(m.Text, "login error: "), m.Number)
		if loginRefused[m.Number] {
			return &refusedError{text, m.Number == 18452 || m.Number == 18470 || m.Number == 18486}
		}
		return errors.New(text)
	}
	if k := kerberosError(err); k != nil {
		return k
	}
	return fmt.Errorf("mssql: connect: %w", err)
}

// loginRefused lists the errors for a refused login: wrong login or
// password, untrusted domain, disabled, locked out, password expired or to
// be changed.
var loginRefused = map[int]bool{18456: true, 18452: true, 18470: true, 18486: true, 18487: true, 18488: true}

type refusedError struct {
	text   string
	forNow bool
}

func (e *refusedError) Error() string { return e.text }
func (e *refusedError) Is(err error) bool {
	return err == engine.ErrLoginRefused || e.forNow && err == engine.ErrRefusedForNow
}

// Target implements engine.Targeter: "host:port", or "host\instance" when
// SQL Server Browser gives the port.
func (*Engine) Target(server string) (string, error) {
	host, port, instance, err := parseServer(server)
	if err != nil {
		return "", err
	}
	host = strings.ToLower(host)
	switch {
	case port != "":
		n, _ := strconv.Atoi(port)
		return net.JoinHostPort(host, strconv.Itoa(n)), nil
	case instance != "":
		return host + `\` + strings.ToLower(instance), nil
	}
	return net.JoinHostPort(host, "1433"), nil
}

// BuildDSN turns SSMS-style connection fields into a go-mssqldb URL.
// Server accepts what the SSMS "Server name" box accepts: host, host,port,
// host\instance, tcp:host,port, "." and "(local)".
func BuildDSN(p engine.Profile) (string, error) {
	host, port, instance, err := parseServer(p.Server)
	if err != nil {
		return "", err
	}
	u := &url.URL{Scheme: "sqlserver", User: url.UserPassword(p.Login, p.Password), Host: host}
	if port != "" {
		u.Host = net.JoinHostPort(host, port)
	} else if strings.Contains(host, ":") {
		u.Host = "[" + host + "]"
	}
	if instance != "" {
		u.Path = "/" + instance
	}
	q := url.Values{}
	if p.Auth == "windows" {
		user, domain, _ := strings.Cut(p.Login, "@")
		if p.Password == "" {
			// The driver would sign in with a Kerberos ticket of this computer.
			return "", errors.New("Type the password: Windows Authentication does not work without one.")
		}
		switch {
		case strings.Contains(p.Login, `\`):
			q.Set("authenticator", "ntlm")
		case user != "" && domain != "":
			if err := useKerberos(q, host, user, domain); err != nil {
				return "", err
			}
			u.User = url.UserPassword(user, p.Password)
		default:
			return "", errors.New(`For Windows Authentication enter the login as user@domain or DOMAIN\user.`)
		}
	}
	if p.Database != "" {
		q.Set("database", p.Database)
	}
	switch p.Encrypt {
	case "", "mandatory":
		q.Set("encrypt", "true")
	case "optional":
		q.Set("encrypt", "false")
	case "strict":
		q.Set("encrypt", "strict")
	default:
		return "", fmt.Errorf("mssql: unknown encrypt option %q", p.Encrypt)
	}
	q.Set("TrustServerCertificate", strconv.FormatBool(p.TrustServerCertificate))
	if p.HostNameInCertificate != "" {
		q.Set("hostNameInCertificate", p.HostNameInCertificate)
	}
	if p.ConnectTimeout > 0 {
		q.Set("dial timeout", strconv.Itoa(p.ConnectTimeout))
	}
	if p.AppName != "" {
		q.Set("app name", p.AppName)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func parseServer(s string) (host, port, instance string, err error) {
	s = strings.TrimSpace(s)
	if len(s) > 4 && strings.EqualFold(s[:4], "tcp:") {
		s = s[4:]
	}
	if i := strings.LastIndex(s, ","); i >= 0 {
		port = strings.TrimSpace(s[i+1:])
		s = strings.TrimSpace(s[:i])
		if n, convErr := strconv.Atoi(port); convErr != nil || n < 1 || n > 65535 {
			return "", "", "", fmt.Errorf("The port %s is not valid. It is a number from 1 to 65535.", port)
		}
	}
	// host/1433 and host:1433, as other programs write it. More than one
	// colon is an IPv6 address.
	if i := strings.IndexAny(s, "/:"); i >= 0 && (s[i] == '/' || strings.Count(s, ":") == 1) {
		if after := strings.TrimSpace(s[i+1:]); i > 0 && port == "" && after != "" && strings.Trim(after, "0123456789") == "" {
			return "", "", "", fmt.Errorf("The port goes after a comma: %s,%s", strings.TrimSpace(s[:i]), after)
		}
		return "", "", "", fmt.Errorf("The server name %s is not valid. Write host, host,port or host\\instance.", s)
	}
	if i := strings.Index(s, `\`); i >= 0 {
		instance = s[i+1:]
		s = s[:i]
	}
	s = strings.TrimSuffix(strings.TrimPrefix(s, "["), "]")
	switch strings.ToLower(s) {
	case ".", "(local)", "(localdb)":
		s = "localhost"
	}
	if s == "" {
		return "", "", "", errors.New("Enter the name of the server.")
	}
	return s, port, instance, nil
}

// tabDSN adds the options every tab connection needs.
func tabDSN(dsn string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil || u.Scheme != "sqlserver" {
		return "", errors.New("mssql: connection string must be a sqlserver:// URL")
	}
	q := u.Query()
	// A silent retry on a new connection would lose the tab's session
	// state (#temp tables, open transaction) without telling the user.
	q.Set("disableretry", "true")
	if q.Get("app name") == "" {
		q.Set("app name", "GODBManager")
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func withRetry(dsn string) (string, error) {
	u, err := url.Parse(dsn)
	if err != nil {
		return "", errors.New("mssql: connection string must be a sqlserver:// URL")
	}
	q := u.Query()
	q.Set("disableretry", "false")
	u.RawQuery = q.Encode()
	return u.String(), nil
}

type server struct {
	db   *sql.DB
	meta *sql.DB

	major atomic.Int64 // see majorVersion

	names nameCache // IntelliSense

	// last has the last batch of each open session by its id. After a run the
	// tab asks for its state, and the server then knows only that question.
	last sync.Map

	asking sync.Map // the groups the server is being asked about
}

func (s *server) Info(ctx context.Context) (engine.ServerInfo, error) {
	var i engine.ServerInfo
	i.Engine, i.Product = "mssql", "SQL Server"
	// Through the kept connection: a listener is asked every few seconds, and
	// on s.db each question would be a new sign-in (ADR-0030). A listener that
	// moves closes the connections it had, so the answer is never old.
	var name, version, edition, login sql.NullString // a login may not be told all of it
	err := s.meta.QueryRowContext(ctx, `SELECT
		CAST(SERVERPROPERTY('ServerName') AS nvarchar(256)),
		CAST(SERVERPROPERTY('ProductVersion') AS nvarchar(128)),
		CAST(SERVERPROPERTY('Edition') AS nvarchar(128)),
		SUSER_SNAME()`).Scan(&name, &version, &edition, &login)
	if err != nil {
		return i, fmt.Errorf("mssql: server info: %w", err)
	}
	if name.String == "" {
		return i, errors.New("the server did not say its name")
	}
	i.ServerName, i.Version, i.Edition, i.Login = name.String, version.String, edition.String, login.String
	// Without the views (before 2012) or the column (before 2017) there is
	// nothing to find, or the second query finds it. In a group without a
	// cluster (1) the listener is the server's own address and does not move.
	for _, only := range []string{" AND g.cluster_type <> 1", ""} {
		name, err := s.listenerHere(ctx, only)
		if err == nil {
			i.Listener = name
			break
		}
	}
	return i, nil
}

// listenerHere is the listener whose address this connection came in on.
func (s *server) listenerHere(ctx context.Context, only string) (string, error) {
	var name sql.NullString
	err := s.meta.QueryRowContext(ctx, `SELECT MAX(l.dns_name)
  FROM sys.availability_group_listener_ip_addresses a
  JOIN sys.availability_group_listeners l ON l.listener_id = a.listener_id
  JOIN sys.availability_groups g ON g.group_id = l.group_id
 WHERE a.ip_address = CONVERT(nvarchar(48), CONNECTIONPROPERTY('local_net_address'))`+only).Scan(&name)
	return name.String, err
}

func (s *server) Session(ctx context.Context) (engine.Session, error) {
	l := newLink()
	c, err := s.db.Conn(withLink(ctx, l))
	if err != nil {
		return nil, fmt.Errorf("mssql: open session: %w", err)
	}
	if _, err := c.ExecContext(ctx, sessionDefaults); err != nil {
		c.Close()
		return nil, fmt.Errorf("mssql: apply session options: %w", err)
	}
	var spid int
	if err := c.QueryRowContext(ctx, "SELECT @@SPID").Scan(&spid); err != nil {
		c.Close()
		return nil, fmt.Errorf("mssql: read session id: %w", err)
	}
	return &session{conn: c, spid: fmt.Sprint(spid), link: l, srv: s}, nil
}

func (s *server) Close() error {
	s.meta.Close()
	return s.db.Close()
}

// sqlError converts a driver error into an engine message, if it is one.
func sqlError(err error) (engine.Message, bool) {
	var e mssqldb.Error
	if !errors.As(err, &e) {
		return engine.Message{}, false
	}
	return engine.Message{
		Error:  true,
		Number: int(e.Number),
		Class:  int(e.Class),
		State:  int(e.State),
		Line:   int(e.LineNo),
		Proc:   e.ProcName,
		Text:   strings.TrimSpace(e.Message),
	}, true
}
