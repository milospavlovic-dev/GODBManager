package mssql

import "testing"

func TestTypeLabel(t *testing.T) {
	cases := []struct {
		name, base   string
		udt, special bool
		maxLen, p, s int
		want         string
	}{
		{"int", "int", false, false, 4, 10, 0, "int"},
		{"nvarchar", "nvarchar", false, false, 100, 0, 0, "nvarchar(50)"},
		{"nvarchar", "nvarchar", false, false, -1, 0, 0, "nvarchar(max)"},
		{"varbinary", "varbinary", false, false, -1, 0, 0, "varbinary(max)"},
		{"char", "char", false, false, 3, 0, 0, "char(3)"},
		{"decimal", "decimal", false, false, 9, 19, 4, "decimal(19,4)"},
		{"datetime2", "datetime2", false, false, 8, 27, 7, "datetime2(7)"},
		{"Name", "nvarchar", true, false, 100, 0, 0, "Name(nvarchar(50))"},
		{"Flag", "bit", true, false, 1, 1, 0, "Flag(bit)"},
		{"hierarchyid", "hierarchyid", false, true, 892, 0, 0, "hierarchyid"},
		{"OrderLines", "OrderLines", true, true, -1, 0, 0, "OrderLines"},
	}
	for _, c := range cases {
		if got := typeLabel(c.name, c.udt, c.special, c.base, c.maxLen, c.p, c.s); got != c.want {
			t.Errorf("typeLabel(%s) = %q, want %q", c.name, got, c.want)
		}
	}
}

func TestIndexLabel(t *testing.T) {
	cases := []struct {
		typ              int
		unique, pk, pxml bool
		want             string
	}{
		{1, true, true, false, "Clustered"},
		{2, true, true, false, "Non-Clustered"},
		{1, true, false, false, "Unique, Clustered"},
		{2, false, false, false, "Non-Unique, Non-Clustered"},
		{2, true, false, false, "Unique, Non-Clustered"},
		{3, false, false, true, "Primary XML"},
		{3, false, false, false, "XML"},
		{4, false, false, false, "Spatial"},
		{5, false, false, false, "Clustered Columnstore"},
		{6, false, false, false, "Non-Clustered Columnstore"},
	}
	for _, c := range cases {
		if got := indexLabel(c.typ, c.unique, c.pk, c.pxml); got != c.want {
			t.Errorf("indexLabel(%d,%v,%v) = %q, want %q", c.typ, c.unique, c.pk, got, c.want)
		}
	}
}

func TestDBSuffix(t *testing.T) {
	cases := []struct {
		state, access string
		ro            bool
		want          string
	}{
		{"ONLINE", "MULTI_USER", false, ""},
		{"OFFLINE", "MULTI_USER", false, " (Offline)"},
		{"RESTORING", "MULTI_USER", false, " (Restoring...)"},
		{"ONLINE", "SINGLE_USER", false, " (Single User)"},
		{"ONLINE", "MULTI_USER", true, " (Read-Only)"},
		{"RECOVERY_PENDING", "MULTI_USER", false, " (Recovery Pending)"},
	}
	for _, c := range cases {
		if got := dbSuffix(c.state, c.access, c.ro); got != c.want {
			t.Errorf("dbSuffix(%s,%s,%v) = %q, want %q", c.state, c.access, c.ro, got, c.want)
		}
	}
}

func TestQuoteName(t *testing.T) {
	if got := quoteName("a]b"); got != "[a]]b]" {
		t.Fatal(got)
	}
}
