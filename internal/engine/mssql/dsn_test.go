package mssql

import (
	"net/url"
	"strings"
	"testing"

	"godbmanager/internal/engine"
)

func TestParseServer(t *testing.T) {
	tests := []struct{ in, host, port, inst string }{
		{"sql01", "sql01", "", ""},
		{"sql01,1433", "sql01", "1433", ""},
		{"tcp:sql01, 14330", "sql01", "14330", ""},
		{`sql01\PROD`, "sql01", "", "PROD"},
		{`sql01\PROD,1500`, "sql01", "1500", "PROD"},
		{".", "localhost", "", ""},
		{`(local)\SQLEXPRESS`, "localhost", "", "SQLEXPRESS"},
		{"192.168.1.7,1433", "192.168.1.7", "1433", ""},
		{"[fe80::1],1433", "fe80::1", "1433", ""},
	}
	for _, tt := range tests {
		h, p, i, err := parseServer(tt.in)
		if err != nil || h != tt.host || p != tt.port || i != tt.inst {
			t.Errorf("parseServer(%q) = %q %q %q %v", tt.in, h, p, i, err)
		}
	}
	for _, bad := range []string{"", "host,abc", "host,70000", ",1433"} {
		if _, _, _, err := parseServer(bad); err == nil {
			t.Errorf("parseServer(%q) accepted", bad)
		}
	}
}

func TestBuildDSN(t *testing.T) {
	dsn, err := BuildDSN(engine.Profile{Server: `sql01\PROD,1500`, Login: "app", Password: "p@ss:w/rd?&",
		Database: "Sales", Encrypt: "strict", TrustServerCertificate: true, HostNameInCertificate: "sql01.lan", ConnectTimeout: 15})
	if err != nil {
		t.Fatal(err)
	}
	u, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	pw, _ := u.User.Password()
	q := u.Query()
	if u.Host != "sql01:1500" || u.Path != "/PROD" || u.User.Username() != "app" || pw != "p@ss:w/rd?&" ||
		q.Get("database") != "Sales" || q.Get("encrypt") != "strict" || q.Get("TrustServerCertificate") != "true" ||
		q.Get("hostNameInCertificate") != "sql01.lan" || q.Get("dial timeout") != "15" {
		t.Fatalf("dsn %s", dsn)
	}
	for enc, want := range map[string]string{"": "true", "mandatory": "true", "optional": "false"} {
		d, _ := BuildDSN(engine.Profile{Server: "h", Login: "l", Encrypt: enc})
		u, _ := url.Parse(d)
		if got := u.Query().Get("encrypt"); got != want {
			t.Errorf("encrypt %q -> %q, want %q", enc, got, want)
		}
	}
}

func TestTarget(t *testing.T) {
	for in, want := range map[string]string{
		"SQL01": "sql01:1433", "sql01,1433": "sql01:1433", "tcp:sql01,01433": "sql01:1433", "sql01,1500": "sql01:1500",
		`SQL01\Prod`: `sql01\prod`, `sql01\PROD,1500`: "sql01:1500", ".": "localhost:1433", "[fe80::1],1433": "[fe80::1]:1433",
	} {
		if got, err := New().Target(in); err != nil || got != want {
			t.Errorf("Target(%q) = %q %v, want %q", in, got, err, want)
		}
	}
}

func TestWindowsAuthDSN(t *testing.T) {
	d, err := BuildDSN(engine.Profile{Server: "h", Auth: "windows", Login: `CORP\ana`, Password: "p"})
	if err != nil {
		t.Fatal(err)
	}
	u, _ := url.Parse(d)
	if u.User.Username() != `CORP\ana` || u.Query().Get("authenticator") != "ntlm" {
		t.Fatalf("dsn %s", d)
	}
	if _, err := BuildDSN(engine.Profile{Server: "h", Auth: "windows", Login: "ana"}); err == nil {
		t.Fatal("login without a domain accepted")
	}
}

func TestServerNameOfOtherPrograms(t *testing.T) {
	for in, want := range map[string]string{"sql01/1433": "sql01,1433", "sql01:1433": "sql01,1433", "tcp:sql01:1433": "sql01,1433", "http://sql01": "not valid", "sql01/x": "not valid"} {
		if _, _, _, err := parseServer(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", in, err)
		}
	}
	for _, in := range []string{"::1", "[::1],1433", "fe80::1%eth0", `sql01\x`} {
		if _, _, _, err := parseServer(in); err != nil {
			t.Errorf("%s: %v", in, err)
		}
	}
}
