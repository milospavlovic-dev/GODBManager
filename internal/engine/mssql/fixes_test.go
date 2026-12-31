package mssql

import (
	"errors"
	"strings"
	"testing"

	mssqldb "github.com/microsoft/go-mssqldb"

	"godbmanager/internal/engine"
)

// A group made by a script can name its servers in other letters than they
// have themselves.
func TestServerNamesInOtherLetters(t *testing.T) {
	all := func(string) bool { return true }
	g := failoverGroup()
	g.Server = "A"
	p, err := failoverPlan(g, "b", all)
	if err != nil || len(p.Targets) != 2 {
		t.Fatalf("%v %+v", err, p)
	}
	if d, err := agDeletePlan(g, nil, true, all); err != nil || strings.Count(d.Script, "DROP AVAILABILITY GROUP") != 3 {
		t.Errorf("%v %+v", err, d)
	}
	g.Copies[1].Suspended = true
	if following(g, "B") == nil {
		t.Error("a paused copy follows")
	}
	props := &engine.AvailabilityProps{Primary: "A", Replicas: []engine.ReplicaProps{{Name: "a", Sync: true}, {Name: "b", Sync: true}}}
	if got := agTakers(props, false); len(got) != 1 || got[0] != "b" {
		t.Error(got)
	}
}

func TestEndpointsThatDoNotAccept(t *testing.T) {
	for _, x := range []struct {
		a, b string // "" is no endpoint
		fit  bool
	}{{"", "", true}, {"", "CERTIFICATE", false}, {"CERTIFICATE", "", false}, {"CERTIFICATE", "CERTIFICATE", true},
		{"NEGOTIATE", "CERTIFICATE", false}, {"NEGOTIATE, CERTIFICATE", "CERTIFICATE", true}, {"KERBEROS", "", true}} {
		h := agTestHosts()
		for name, auth := range map[string]string{"W1": x.a, "W2": x.b} {
			if h[name].auth = auth; auth != "" {
				h[name].endpoint = "e"
			}
		}
		if why := h["W2"].agUnfit(h["W1"]); (why == "") != x.fit {
			t.Errorf("%q and %q: %s", x.a, x.b, why)
		}
	}
}

// SQL Server adds 18456 also when only the database cannot be opened.
func TestRefusedOnlyWhenTheLoginIs(t *testing.T) {
	e := func(numbers ...int32) error {
		var all []mssqldb.Error
		for _, n := range numbers {
			all = append(all, mssqldb.Error{Number: n, Message: "m"})
		}
		last := all[len(all)-1]
		last.All = all
		return connectError(last)
	}
	for _, x := range []struct {
		err             error
		refused, forNow bool
	}{{e(18456), true, false}, {e(18486), true, true}, {e(4060, 18456), false, false}, {e(4064, 18456), false, false}} {
		if errors.Is(x.err, engine.ErrLoginRefused) != x.refused || errors.Is(x.err, engine.ErrRefusedForNow) != x.forNow {
			t.Errorf("%v: %+v", x.err, x)
		}
	}
}
