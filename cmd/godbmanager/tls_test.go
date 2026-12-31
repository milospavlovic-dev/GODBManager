package main

import (
	"bytes"
	"crypto/tls"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestSelfSignedIsRenewed(t *testing.T) {
	dir, now := t.TempDir(), time.Now()
	cert, key, created, err := ensureSelfSigned(dir, now)
	if err != nil || !created {
		t.Fatal("not made", err)
	}
	read := func() []byte { b, _ := os.ReadFile(cert); return b }
	first := read()
	if _, _, created, err = ensureSelfSigned(dir, now.AddDate(2, 0, -70)); err != nil || created || !bytes.Equal(first, read()) {
		t.Fatal("a new one was made too early", err)
	}

	// A folder nobody can write to: the old one still serves.
	soon := now.AddDate(2, 0, -50)
	if err := os.Mkdir(cert+".new", 0o700); err != nil {
		t.Fatal(err)
	}
	c, k, created, err := ensureSelfSigned(dir, soon)
	if err == nil || created || c != cert || k != key || !bytes.Equal(first, read()) {
		t.Errorf("renewal that fails: %q %q %v %v", c, k, created, err)
	}
	os.Remove(cert + ".new")

	if _, _, created, err = ensureSelfSigned(dir, soon); err != nil || !created || bytes.Equal(first, read()) {
		t.Fatal("not renewed", err)
	}
	if _, err := tls.LoadX509KeyPair(cert, key); err != nil {
		t.Error("the certificate and the key do not match: ", err)
	}
	if _, _, created, _ = ensureSelfSigned(dir, soon); created {
		t.Error("renewed twice")
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "tls", "*")); len(left) != 2 {
		t.Errorf("files: %v", left)
	}

	own := []byte("someone's own file")
	os.WriteFile(cert, own, 0o644)
	if _, _, created, _ = ensureSelfSigned(dir, now.AddDate(3, 0, 0)); created || !bytes.Equal(own, read()) {
		t.Error("another certificate was replaced")
	}
}
