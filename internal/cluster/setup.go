package cluster

import (
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
)

//go:embed setup.sh
var setupScript string

// account is a login name of Linux, also one of a domain: DOM\ana, ana@dom.
var account = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@\\+-]{0,127}$`)

// host is a name or an address. It must not look like an option of ssh.
var host = regexp.MustCompile(`^[A-Za-z0-9:_][A-Za-z0-9.:%_-]*$`)

// SetupCommand is a command for a terminal of the user. It logs in to the
// servers with ssh, which asks for the passwords itself, and runs the
// install script with sudo. user may be empty: then ssh decides. The file
// mark is removed when it is done with the servers, or was closed.
func SetupCommand(key, mark, user string, addresses []string) ([]string, error) {
	script, err := InstallScript(key)
	if err != nil {
		return nil, err
	}
	if user != "" && !account.MatchString(user) {
		return nil, fmt.Errorf("%q is not an account for SSH", user)
	}
	if len(addresses) == 0 {
		return nil, errors.New("no servers")
	}
	cmd := []string{"bash", "-c", setupScript, "godbmanager", mark, base64.StdEncoding.EncodeToString([]byte(script)), user}
	for _, a := range addresses {
		h, port, err := net.SplitHostPort(a)
		if err != nil {
			h, port = strings.Trim(a, "[]"), "22"
		}
		if _, err := net.LookupPort("tcp", port); err != nil || !host.MatchString(h) {
			return nil, fmt.Errorf("%q is not an address for SSH", a)
		}
		cmd = append(cmd, h, port)
	}
	return cmd, nil
}
