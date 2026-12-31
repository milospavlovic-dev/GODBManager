package terminal

import (
	"errors"
	"strings"
	"testing"
)

func TestPick(t *testing.T) {
	only := func(names ...string) func(string) (string, error) {
		return func(n string) (string, error) {
			for _, x := range names {
				if x == n {
					return "/usr/bin/" + n, nil
				}
			}
			return "", errors.New("no")
		}
	}
	if got := strings.Join(pick(only("xterm", "konsole")), " "); got != "/usr/bin/konsole -e" {
		t.Error(got)
	}
	if pick(only()) != nil {
		t.Error("a terminal that is not installed")
	}
}
