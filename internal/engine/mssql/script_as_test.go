package mssql

import (
	"strings"
	"testing"
)

func TestModuleHeader(t *testing.T) {
	for _, c := range []struct {
		def, want string
		alter     bool
	}{
		{"CREATE PROC dbo.p AS SELECT 1", "CREATE PROC dbo.p AS SELECT 1", false},
		{"CREATE PROC dbo.p AS SELECT 1", "ALTER PROC dbo.p AS SELECT 1", true},
		{"-- CREATE PROC x\n/* CREATE */ create  or alter\tprocedure [dbo] . [p];1 as -- c", "-- CREATE PROC x\n/* CREATE */ ALTER\tprocedure [dbo] . [p];1 as -- c", true},
		{"CREATE OR ALTER VIEW p AS SELECT 'CREATE'", "CREATE OR ALTER VIEW [dbo].[p] AS SELECT 'CREATE'", false},
		{"CREATE FUNCTION dbo.old(@a int)", "ALTER FUNCTION [dbo].[p](@a int)", true},
		{"CREATE TRIGGER \"dbo\".\"p\" ON dbo.t", "CREATE TRIGGER \"dbo\".\"p\" ON dbo.t", false},
		{"CREATE VIEW sales.p AS", "CREATE VIEW [dbo].[p] AS", false},
	} {
		got, err := moduleHeader(c.def, "dbo", "p", c.alter)
		if err != nil || got != c.want {
			t.Errorf("%q:\n got  %q %v\n want %q", c.def, got, err, c.want)
		}
	}
	for _, bad := range []string{"", "SELECT 1", "CREATE", "CREATE TABLE dbo.p", "CREATE VIEW", "CREATE VIEW dbo."} {
		if got, err := moduleHeader(bad, "dbo", "p", true); err == nil {
			t.Errorf("%q gave %q, want an error", bad, got)
		}
	}
}

func TestScriptKinds(t *testing.T) {
	for _, c := range []struct {
		kind   string
		system bool
		want   string
	}{
		{"table", false, "create drop drop-create select insert update delete"},
		{"view", false, "create alter drop drop-create select insert update delete"},
		{"procedure", false, "create alter drop drop-create execute"},
		{"function", false, "create alter drop drop-create select"},
		{"table", true, "select"},
		{"procedure", true, "create execute"},
	} {
		if got := strings.Join(scriptKinds(c.kind, c.system), " "); got != c.want {
			t.Errorf("%s %v: %s", c.kind, c.system, got)
		}
	}
}
