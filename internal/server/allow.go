package server

import (
	"fmt"
	"slices"
	"strings"

	"godbmanager/internal/engine"
)

// AllowList is the servers the application may connect to. In network mode
// people reach the Connect dialog before anyone has authenticated them, so
// without the list the application could be used to probe the network.
type AllowList struct {
	any     bool
	targets map[string]bool
	// domains are those of Windows logins. For user@domain the application
	// asks the DNS where the domain controllers are and connects to them, so
	// an own domain would lead it anywhere.
	domains []string
}

// AllowDomains adds domains of Windows logins, separated by semicolons.
func (a *AllowList) AllowDomains(list string) {
	for _, d := range strings.Split(list, ";") {
		if d = strings.ToLower(strings.Trim(d, " .")); d != "" {
			a.domains = append(a.domains, d)
		}
	}
}

// hasDomain reports whether a login of the domain may be tried: a server on
// the list is in it, or it was given by itself.
func (a *AllowList) hasDomain(domain string) bool {
	d := strings.ToLower(strings.Trim(domain, " ."))
	if a.any || slices.Contains(a.domains, d) {
		return true
	}
	for t := range a.targets {
		_, target, _ := strings.Cut(t, "\x00")
		host := target[:len(target)-len(strings.TrimLeft(target, hostChars))]
		if d != "" && strings.HasSuffix(host, "."+d) {
			return true
		}
	}
	return false
}

const hostChars = "abcdefghijklmnopqrstuvwxyz0123456789-_."

// ParseAllowList reads server names as written in the Connect dialog,
// separated by semicolons (a comma separates the port). "*" allows all.
func ParseAllowList(list string, e engine.Engine) (*AllowList, error) {
	a := &AllowList{targets: map[string]bool{}}
	for _, name := range strings.Split(list, ";") {
		name = strings.TrimSpace(name)
		switch name {
		case "":
			continue
		case "*":
			a.any = true
			continue
		}
		t, err := targetOf(e, name)
		if err != nil {
			return nil, fmt.Errorf("server list: %w", err)
		}
		a.targets[e.Name()+"\x00"+t] = true
	}
	if !a.any && len(a.targets) == 0 {
		return nil, fmt.Errorf("server list is empty")
	}
	return a, nil
}

func (a *AllowList) has(engineName, target string) bool {
	return a.any || a.targets[engineName+"\x00"+target]
}

func targetOf(e engine.Engine, server string) (string, error) {
	if t, ok := e.(engine.Targeter); ok {
		return t.Target(server)
	}
	return strings.ToLower(strings.TrimSpace(server)), nil
}
