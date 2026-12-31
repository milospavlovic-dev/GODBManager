package cluster

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestSetupCommand(t *testing.T) {
	key, _ := NewKey()
	for _, bad := range [][2]string{{"-oProxyCommand=x", "a"}, {"a b", "a"}, {"", "-oProxyCommand=x"}, {"", "a;b"}, {"", "$(x)"}, {"", ""}, {"", "a:x y"}} {
		if _, err := SetupCommand(key, "", bad[0], []string{bad[1]}); err == nil {
			t.Errorf("%q", bad)
		}
	}
	if _, err := SetupCommand(key, "", "", nil); err == nil {
		t.Error("no servers")
	}

	// A false ssh lets only "ana" in, and shows what it was given.
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/bash\necho \"SSH ${*:1:$#-1}\"\n[[ \" $* \" == *' -l ana '* ]] || exit 255\neval \"${*: -1}\"\n"), 0o755)
	os.WriteFile(filepath.Join(dir, "sudo"), []byte("#!/bin/bash\necho \"SUDO $1 $(head -1 \"$2\")\"\n"), 0o755)
	mark := filepath.Join(dir, "mark")
	os.WriteFile(mark, nil, 0o600)
	cmd, err := SetupCommand(key, mark, "bob", []string{"h1", "h2:2222", "[fe80::1]:22"})
	if err != nil {
		t.Fatal(err)
	}
	run := func(in string) string {
		c := exec.Command(cmd[0], cmd[1:]...)
		c.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		c.Stdin = strings.NewReader(in)
		out, _ := c.CombinedOutput()
		return string(out)
	}
	out := run("-x\nana\n\n")
	if _, err := os.Stat(mark); err == nil {
		t.Error("the mark is still there")
	}
	for _, want := range []string{"-p 22 -l bob -- h1", "could not log in to h1", "not an account", "-p 22 -l ana -- h1", "SUDO bash #!/bin/bash", "-p 2222 -l ana -- h2", "-l ana -- fe80::1", "All servers are ready"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if out := run("-\n-\n-\n\n"); !strings.Contains(out, "left out") || strings.Contains(out, "All servers") {
		t.Error(out)
	}
}
