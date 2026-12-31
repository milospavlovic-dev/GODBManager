package engine

import (
	"context"
	"reflect"
	"testing"
)

type named string

func (n named) Name() string                                  { return string(n) }
func (n named) Open(context.Context, Profile) (Server, error) { return nil, nil }

func TestRegistry(t *testing.T) {
	r := NewRegistry(named("mssql"), named("postgres"))
	if got := r.Names(); !reflect.DeepEqual(got, []string{"mssql", "postgres"}) {
		t.Fatalf("names %v", got)
	}
	if e, err := r.Get("mssql"); err != nil || e.Name() != "mssql" {
		t.Fatalf("get: %v %v", e, err)
	}
	if _, err := r.Open(context.Background(), Profile{Engine: "redis"}); err == nil || err.Error() != `unsupported engine "redis"` {
		t.Fatalf("unknown engine: %v", err)
	}
	defer func() {
		if recover() == nil {
			t.Fatal("duplicate register did not panic")
		}
	}()
	r.Register(named("mssql"))
}
