//go:build integration

package mssql

import (
	"context"
	"errors"
	"net/url"
	"os"
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

// Without Trust server certificate the dev server's self-signed certificate
// is refused with the SSMS explanation.
func TestUntrustedCertificateMessage(t *testing.T) {
	dsn := os.Getenv("GODBM_TEST_DSN")
	if dsn == "" {
		t.Skip("GODBM_TEST_DSN not set")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := url.Values{}
	for k, v := range u.Query() {
		if !strings.EqualFold(k, "TrustServerCertificate") && !strings.EqualFold(k, "encrypt") {
			q[k] = v
		}
	}
	q.Set("encrypt", "true")
	u.RawQuery = q.Encode()
	_, err = New().Open(context.Background(), engine.Profile{Engine: "mssql", DSN: u.String()})
	if err == nil {
		t.Fatal("connected without trusting the self-signed certificate")
	}
	if !strings.Contains(err.Error(), "Trust server certificate") {
		t.Fatalf("no hint in: %v", err)
	}
	t.Log(err)
}

// A wrong password reads like SSMS: message and error number, no prefixes.
func TestLoginFailedMessage(t *testing.T) {
	dsn := os.Getenv("GODBM_TEST_DSN")
	if dsn == "" {
		t.Skip("GODBM_TEST_DSN not set")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	u.User = url.UserPassword(u.User.Username(), "definitely-wrong")
	_, err = New().Open(context.Background(), engine.Profile{Engine: "mssql", DSN: u.String()})
	want := "Login failed for user '" + u.User.Username() + "'. (Microsoft SQL Server, Error: 18456)"
	if err == nil || err.Error() != want {
		t.Fatalf("got %v, want %q", err, want)
	}
}

// The password is right, so it must not be blocked as a wrong one.
func TestDatabaseNotOpenIsNoRefusedLogin(t *testing.T) {
	dsn := os.Getenv("GODBM_TEST_DSN")
	if dsn == "" {
		t.Skip("GODBM_TEST_DSN not set")
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	q := u.Query()
	q.Set("database", "godbm_not_there")
	u.RawQuery = q.Encode()
	_, err = New().Open(context.Background(), engine.Profile{Engine: "mssql", DSN: u.String()})
	if err == nil || !strings.Contains(err.Error(), "Error: 406") || errors.Is(err, engine.ErrLoginRefused) {
		t.Fatalf("%v", err)
	}
}
