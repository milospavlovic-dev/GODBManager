package mssql

import "testing"

func TestPaths(t *testing.T) {
	for _, x := range []struct{ in, clean, parent string }{
		{"", "", ""},
		{"/", "/", ""},
		{"/var/", "/var", "/"},
		{"/var/opt/x.bak", "/var/opt/x.bak", "/var/opt"},
		{`/odd\name/x`, `/odd\name/x`, `/odd\name`},
		{"C:", `C:\`, ""},
		{`C:\`, `C:\`, ""},
		{` "C:\DB\Backup\" `, `C:\DB\Backup`, `C:\DB`},
		{"C:/DB/Backup", `C:\DB\Backup`, `C:\DB`},
		{`C:\DB`, `C:\DB`, `C:\`},
		{`\\nas\share\`, `\\nas\share`, ""},
		{`\\nas\share\sql`, `\\nas\share\sql`, `\\nas\share`},
	} {
		c := cleanPath(x.in)
		if c != x.clean {
			t.Errorf("cleanPath(%q) = %q, want %q", x.in, c, x.clean)
		}
		if p := parentPath(c); p != x.parent {
			t.Errorf("parentPath(%q) = %q, want %q", c, p, x.parent)
		}
	}
	for _, x := range [][3]string{{"/", "a", "/a"}, {"/a", "", "/a/"}, {`C:\`, "a", `C:\a`}, {`C:\a`, "b", `C:\a\b`}, {`\\nas\s`, "b", `\\nas\s\b`}} {
		if p := joinPath(x[0], x[1]); p != x[2] {
			t.Errorf("joinPath(%q, %q) = %q, want %q", x[0], x[1], p, x[2])
		}
	}
}
