package cluster

import (
	"context"
	"errors"
	"net"
	"os/exec"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"
)

// sshd answers with what it was asked, and with an exit code for "bad".
func sshd(t *testing.T, client ssh.PublicKey) (addr, hostKey string) {
	pem, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	host, _ := ssh.ParsePrivateKey([]byte(pem))
	cfg := &ssh.ServerConfig{PublicKeyCallback: func(c ssh.ConnMetadata, k ssh.PublicKey) (*ssh.Permissions, error) {
		if c.User() == User && string(k.Marshal()) == string(client.Marshal()) {
			return nil, nil
		}
		return nil, errors.New("no")
	}}
	cfg.AddHostKey(host)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			go func() {
				_, chans, reqs, err := ssh.NewServerConn(c, cfg)
				if err != nil {
					return
				}
				go ssh.DiscardRequests(reqs)
				for nc := range chans {
					ch, rs, _ := nc.Accept()
					for r := range rs {
						r.Reply(true, nil)
						if r.Type != "exec" {
							continue
						}
						what := string(r.Payload[4:])
						ch.Write([]byte("did " + what))
						code := byte(0)
						if strings.Contains(what, "bad") {
							code = 2
						}
						ch.SendRequest("exit-status", false, []byte{0, 0, 0, code})
						ch.Close()
					}
				}
			}()
		}
	}()
	return l.Addr().String(), strings.TrimSpace(string(ssh.MarshalAuthorizedKey(host.PublicKey())))
}

func TestRun(t *testing.T) {
	key, _ := NewKey()
	s, _ := ssh.ParsePrivateKey([]byte(key))
	addr, hostKey := sshd(t, s.PublicKey())
	_, other := sshd(t, s.PublicKey())
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, seen, err := Status(ctx, key, Node{Address: addr}, "ag")
	if err != nil || seen != hostKey || out != "did status ag" {
		t.Fatalf("%q %q %v", out, seen, err)
	}
	if !strings.HasPrefix(Fingerprint(seen), "SHA256:") {
		t.Error(Fingerprint(seen))
	}
	if out, err := Move(ctx, key, Node{Address: addr, HostKey: hostKey}, "ag", "b"); err != nil || out != "did move ag b" {
		t.Errorf("%q %v", out, err)
	}
	if _, err := Move(ctx, key, Node{Address: addr, HostKey: hostKey}, "bad", "b"); err == nil || err.Error() != "did move bad b" {
		t.Error(err)
	}
	for name, n := range map[string]Node{"another key": {Address: addr, HostKey: other}, "not accepted": {Address: addr}} {
		if _, err := Move(ctx, key, n, "ag", "b"); !errors.Is(err, ErrHostKey) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, w := range []string{"a b", "$(x)", "a;b", "", "-x", "a\nb"} {
		if _, _, err := Status(ctx, key, Node{Address: addr}, w); err == nil || !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("%q: %v", w, err)
		}
	}
	stranger, _ := NewKey()
	if _, _, err := Status(ctx, stranger, Node{Address: addr}, "ag"); err == nil || !strings.Contains(err.Error(), "run the script") {
		t.Error(err)
	}
}

func TestInstallScript(t *testing.T) {
	key, _ := NewKey()
	s, err := InstallScript(key)
	if err != nil || strings.Contains(s, "@PUBLIC_KEY@") || !strings.Contains(s, "ssh-ed25519 ") || strings.Contains(s, "PRIVATE") {
		t.Fatal(err, s)
	}
	c := exec.Command("bash", "-n")
	c.Stdin = strings.NewReader(s)
	if out, err := c.CombinedOutput(); err != nil {
		t.Errorf("%v %s", err, out)
	}
}
