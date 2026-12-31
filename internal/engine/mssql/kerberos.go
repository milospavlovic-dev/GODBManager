package mssql

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"strings"

	_ "github.com/microsoft/go-mssqldb/integratedauth/krb5" // Windows Authentication as user@domain
)

// useKerberos signs in as user@domain (ADR-0031). The domain controllers
// come from the DNS of the domain, so no krb5.conf is needed; one that the
// machine has is used.
func useKerberos(q url.Values, host, user, domain string) error {
	if _, err := netip.ParseAddr(host); err == nil || strings.EqualFold(host, "localhost") {
		return fmt.Errorf("A login written as user@domain (Kerberos) needs the name of the server, such as sql01.%s, not %s.", strings.ToLower(domain), host)
	}
	q.Set("authenticator", "krb5")
	q.Set("krb5-realm", strings.ToUpper(domain))
	if os.Getenv("KRB5_CONFIG") == "" {
		if _, err := os.Stat("/etc/krb5.conf"); err != nil {
			q.Set("krb5-configfile", os.DevNull) // the defaults
		}
	}
	return nil
}

// kerberosError says what the answers of a domain controller mean. The
// library gives them as text.
func kerberosError(err error) error {
	msg := err.Error()
	has := func(codes ...string) bool {
		for _, c := range codes {
			if strings.Contains(msg, c) {
				return true
			}
		}
		return false
	}
	switch {
	case has("KDC_ERR_PREAUTH_FAILED", "KDC_ERR_C_PRINCIPAL_UNKNOWN"):
		return &refusedError{"The domain refused the login: the user name or the password is wrong.", false}
	case has("KDC_ERR_CLIENT_REVOKED"):
		return &refusedError{"The domain refused the login: the account is disabled or locked out.", true}
	case has("KDC_ERR_KEY_EXPIRED"):
		return &refusedError{"The domain refused the login: the password has expired.", false}
	case has("KDC_ERR_S_PRINCIPAL_UNKNOWN"):
		return fmt.Errorf("The domain does not know SQL Server under this name. Register it (setspn -S MSSQLSvc/name:port account), or connect with the full name of the server.\n(%w)", err)
	case has("KRB_AP_ERR_SKEW", "clock skew"):
		return fmt.Errorf("The clock of this computer and of the domain differ too much.\n(%w)", err)
	case has("no KDC", "communicate with KDC", "communication error with KDC", "sending to a KDC"):
		return fmt.Errorf("No domain controller was found. This computer must use the DNS of the domain.\n(%w)", err)
	}
	return nil
}
