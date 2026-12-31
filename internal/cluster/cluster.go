// Package cluster runs the few commands that GODBManager may give to a
// Pacemaker cluster, over SSH (ADR-0025). The key is tied to one script on
// each server of the cluster, which checks what it is asked.
package cluster

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	_ "embed"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"regexp"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
)

// User is the account on the servers of the cluster.
const User = "godbmanager"

//go:embed install.sh
var installTemplate string

// Node is a server of a cluster. HostKey is what it showed when the user
// accepted it, as in known_hosts without the name.
type Node struct {
	Server  string `json:"server"`  // its name in SQL Server
	Address string `json:"address"` // host or host:port
	HostKey string `json:"hostKey"`
}

// ErrHostKey means that a server is not the one the user accepted.
var ErrHostKey = errors.New("this server shows another SSH key than the one that was accepted. If it was installed anew, set up the access again; if not, somebody may be in between")

var name = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)

// NewKey makes a private key, in PEM.
func NewKey() (string, error) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return "", err
	}
	b, err := ssh.MarshalPrivateKey(priv, User)
	if err != nil {
		return "", err
	}
	return string(pem.EncodeToMemory(b)), nil
}

// InstallScript prepares a server of the cluster. It is run there once, as root.
func InstallScript(key string) (string, error) {
	s, err := ssh.ParsePrivateKey([]byte(key))
	if err != nil {
		return "", err
	}
	pub := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(s.PublicKey())))
	return strings.ReplaceAll(installTemplate, "@PUBLIC_KEY@", pub), nil
}

// Fingerprint is how ssh-keygen -l writes a host key.
func Fingerprint(hostKey string) string {
	k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(hostKey))
	if err != nil {
		return ""
	}
	return ssh.FingerprintSHA256(k)
}

// Status asks a server for the state of the cluster. With an empty HostKey
// any server is let in, and seen is the key to show to the user.
func Status(ctx context.Context, key string, n Node, group string) (out, seen string, err error) {
	return run(ctx, key, n, "status", group)
}

// Move makes target the primary. It ends when the cluster has settled.
func Move(ctx context.Context, key string, n Node, group, target string) (string, error) {
	if n.HostKey == "" {
		return "", ErrHostKey
	}
	out, _, err := run(ctx, key, n, "move", group, target)
	return out, err
}

// output takes stdout and stderr, which come at the same time.
type output struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (o *output) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.b.Len() < 1<<20 {
		o.b.Write(p)
	}
	return len(p), nil
}

func run(ctx context.Context, key string, n Node, words ...string) (out, seen string, err error) {
	for _, w := range words {
		if !name.MatchString(w) {
			return "", "", fmt.Errorf("%q has characters that are not allowed here", w)
		}
	}
	signer, err := ssh.ParsePrivateKey([]byte(key))
	if err != nil {
		return "", "", err
	}
	addr := n.Address
	if _, _, err := net.SplitHostPort(addr); err != nil {
		addr = net.JoinHostPort(strings.Trim(addr, "[]"), "22")
	}
	cfg := &ssh.ClientConfig{User: User, Auth: []ssh.AuthMethod{ssh.PublicKeys(signer)}}
	cfg.HostKeyCallback = func(_ string, _ net.Addr, k ssh.PublicKey) error {
		seen = strings.TrimSpace(string(ssh.MarshalAuthorizedKey(k)))
		if n.HostKey != "" && seen != n.HostKey {
			return ErrHostKey
		}
		return nil
	}
	if n.HostKey != "" {
		// Ask for the kind of key that was accepted.
		if k, _, _, _, err := ssh.ParseAuthorizedKey([]byte(n.HostKey)); err == nil {
			cfg.HostKeyAlgorithms = []string{k.Type()}
			if k.Type() == ssh.KeyAlgoRSA {
				cfg.HostKeyAlgorithms = []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256}
			}
		}
	}
	d := net.Dialer{Timeout: 6 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", addr)
	if err != nil {
		return "", "", err
	}
	defer conn.Close()
	stop := context.AfterFunc(ctx, func() { conn.Close() })
	defer stop()
	conn.SetDeadline(time.Now().Add(15 * time.Second))
	c, chans, reqs, err := ssh.NewClientConn(conn, addr, cfg)
	if err != nil {
		if errors.Is(err, ErrHostKey) || strings.Contains(err.Error(), ErrHostKey.Error()) {
			return "", seen, ErrHostKey
		}
		if strings.Contains(err.Error(), "unable to authenticate") {
			return "", seen, errors.New("it did not accept the key of GODBManager: run the script on it first")
		}
		return "", seen, err
	}
	conn.SetDeadline(time.Time{})
	client := ssh.NewClient(c, chans, reqs)
	defer client.Close()
	s, err := client.NewSession()
	if err != nil {
		return "", seen, err
	}
	defer s.Close()
	both := &output{}
	s.Stdout, s.Stderr = both, both
	err = s.Run(strings.Join(words, " "))
	out = strings.TrimSpace(both.b.String())
	if ctx.Err() != nil {
		return out, seen, ctx.Err()
	}
	var exit *ssh.ExitError
	if errors.As(err, &exit) && out != "" {
		return out, seen, errors.New(out)
	}
	return out, seen, err
}
