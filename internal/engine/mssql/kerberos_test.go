package mssql

import (
	"errors"
	"net/url"
	"strings"
	"testing"

	"github.com/microsoft/go-mssqldb/msdsn"

	"godbmanager/internal/engine"
)

func TestKerberosDSN(t *testing.T) {
	p := engine.Profile{Server: "sql01.corp.lan", Auth: "windows", Login: "ana@corp.lan", Password: "p@:/x"}
	d, err := BuildDSN(p)
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(d)
	if q := u.Query(); u.User.Username() != "ana" || q.Get("authenticator") != "krb5" || q.Get("krb5-realm") != "CORP.LAN" {
		t.Fatalf("dsn %s", u.Redacted())
	}
	if c, err := msdsn.Parse(d); err != nil || c.User != "ana" || c.Password != p.Password || c.Parameters["krb5-realm"] != "CORP.LAN" {
		t.Fatalf("the driver reads it differently: %v", err)
	}
	for _, server := range []string{"192.168.1.5", "192.168.1.5,1433", "::1", "."} {
		p.Server = server
		if _, err := BuildDSN(p); err == nil || !strings.Contains(err.Error(), "name of the server") {
			t.Errorf("%s: %v", server, err)
		}
	}
	for _, login := range []string{"ana@corp.lan", `CORP\ana`} {
		if _, err := BuildDSN(engine.Profile{Server: "sql01.corp.lan", Auth: "windows", Login: login}); err == nil || !strings.Contains(err.Error(), "password") {
			t.Errorf("%s without a password: %v", login, err)
		}
	}
	for _, login := range []string{"ana@", "@corp.lan", "ana"} {
		p.Server, p.Login = "h", login
		if _, err := BuildDSN(p); err == nil {
			t.Errorf("%s was accepted", login)
		}
	}
}

func TestKerberosErrors(t *testing.T) {
	for code, refused := range map[string]bool{"KDC_ERR_PREAUTH_FAILED": true, "KDC_ERR_CLIENT_REVOKED": true, "KDC_ERR_S_PRINCIPAL_UNKNOWN": false, "clock skew with KDC too large": false, "no KDC SRV records found for realm X": false} {
		err := connectError(errors.New("[Root cause: KDC_Error] KRB Error: (24) " + code))
		if strings.HasPrefix(err.Error(), "mssql:") || errors.Is(err, engine.ErrLoginRefused) != refused {
			t.Errorf("%s: %v", code, err)
		}
		if errors.Is(err, engine.ErrRefusedForNow) != (code == "KDC_ERR_CLIENT_REVOKED") {
			t.Errorf("%s: will it pass?", code)
		}
	}
}
