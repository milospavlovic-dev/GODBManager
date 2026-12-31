package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"godbmanager/internal/auth"
)

func newStore(t *testing.T) (*Store, string) {
	t.Helper()
	dir := t.TempDir()
	s, err := Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	return s, dir
}

func owner(id string) auth.Owner { return auth.Owner{ID: id} }

func TestTrustedBrowsers(t *testing.T) {
	s, dir := newStore(t)
	if err := s.TrustBrowser("b0"); err != nil {
		t.Fatal(err)
	}
	s2, err := Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if !s2.BrowserTrusted("b0") || s2.BrowserTrusted("other") {
		t.Fatal("wrong browsers trusted after reload")
	}
	for i := 1; i <= maxBrowsers; i++ {
		s2.TrustBrowser(fmt.Sprintf("b%d", i))
	}
	if s2.BrowserTrusted("b0") || !s2.BrowserTrusted("b1") {
		t.Fatal("the oldest browser must be dropped")
	}
}

func TestOwnerKeyIsNeededToDecrypt(t *testing.T) {
	s, _ := newStore(t)
	o := auth.Owner{ID: "browser:x", Key: []byte("key of the browser")}
	pw := "pw"
	p, err := s.SaveProfile(o, Profile{Server: "h", Login: "l", RememberPassword: true}, &pw)
	if err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.ProfilePassword(o, p.ID); got != pw {
		t.Fatal("cannot decrypt with the owner's key")
	}
	if _, ok, err := s.ProfilePassword(auth.Owner{ID: o.ID}, p.ID); ok || err == nil {
		t.Fatal("decrypted without the owner's key")
	}
}

func TestMigrateV1(t *testing.T) {
	s, dir := newStore(t)
	pw := "Db-Pass"
	p, _ := s.SaveProfile(owner("u1"), Profile{Name: "HVD01", Server: "h", Login: "l", RememberPassword: true}, &pw)
	path := filepath.Join(dir, fileName)
	b, _ := os.ReadFile(path)
	var m map[string]any
	json.Unmarshal(b, &m)
	m["version"] = 1
	m["users"] = []map[string]any{{"id": "u1", "name": "ana", "passwordHash": "x"}}
	delete(m, "browsers")
	v1, _ := json.Marshal(m)
	os.WriteFile(path, v1, 0o600)

	for i := 0; i < 2; i++ { // the second time it is already converted
		s2, err := Open(dir, "")
		if err != nil {
			t.Fatal(err)
		}
		if got, ok, err := s2.ProfilePassword(auth.LocalOwner, p.ID); !ok || got != pw {
			t.Fatalf("password after conversion: %q %v %v", got, ok, err)
		}
	}
	if b, _ := os.ReadFile(path); strings.Contains(string(b), "passwordHash") {
		t.Fatal("the account is still in the file")
	}
	if b, _ := os.ReadFile(path + ".v1.bak"); string(b) != string(v1) {
		t.Fatal("no backup of the old file")
	}
}

func TestMigrateV1WrongKeyChangesNothing(t *testing.T) {
	s, dir := newStore(t)
	pw := "x"
	s.SaveProfile(owner("u1"), Profile{Server: "h", Login: "l", RememberPassword: true}, &pw)
	path := filepath.Join(dir, fileName)
	b, _ := os.ReadFile(path)
	v1 := strings.Replace(string(b), `"version": 2`, `"version": 1`, 1)
	os.WriteFile(path, []byte(v1), 0o600)
	if _, err := Open(dir, "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY="); err == nil {
		t.Fatal("converted with the wrong key")
	}
	if b, _ := os.ReadFile(path); string(b) != v1 {
		t.Fatal("the file was changed")
	}
}

func TestFilesArePrivate(t *testing.T) {
	s, dir := newStore(t)
	s.TrustBrowser("b")
	for _, f := range []string{fileName, keyFileName} {
		st, err := os.Stat(filepath.Join(dir, f))
		if err != nil {
			t.Fatal(err)
		}
		if st.Mode().Perm() != 0o600 {
			t.Errorf("%s mode %v, want 0600", f, st.Mode().Perm())
		}
	}
}

func TestProfilePasswords(t *testing.T) {
	s, dir := newStore(t)
	pw := "Db-Pass-Ž"
	p, err := s.SaveProfile(owner("u1"), Profile{Server: "sql01,1433", Login: "app", RememberPassword: true}, &pw)
	if err != nil {
		t.Fatal(err)
	}
	if p.Encrypt != EncryptMandatory || p.ConnectTimeout != 30 || p.Name == "" {
		t.Errorf("defaults not applied: %+v", p)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, fileName))
	if strings.Contains(string(raw), pw) {
		t.Fatal("password stored in clear text")
	}
	got, ok, err := s.ProfilePassword(owner("u1"), p.ID)
	if err != nil || !ok || got != pw {
		t.Fatalf("password = %q %v %v", got, ok, err)
	}
	// Another user cannot see or use it.
	if _, err := s.Profile("u2", p.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("other user sees profile: %v", err)
	}
	if len(s.Profiles("u2")) != 0 {
		t.Fatal("other user lists profile")
	}
	// Update without password keeps it; turning Remember off deletes it.
	p.Database = "master"
	if _, err := s.SaveProfile(owner("u1"), p, nil); err != nil {
		t.Fatal(err)
	}
	if got, _, _ := s.ProfilePassword(owner("u1"), p.ID); got != pw {
		t.Fatal("password lost on update")
	}
	p.RememberPassword = false
	p, _ = s.SaveProfile(owner("u1"), p, nil)
	if p.HasPassword() {
		t.Fatal("password kept after Remember off")
	}
}

func TestSecretBoundToOwner(t *testing.T) {
	s, dir := newStore(t)
	pw := "pw"
	p, _ := s.SaveProfile(owner("u1"), Profile{Server: "h", Login: "l", RememberPassword: true}, &pw)
	// Tamper: move the record to another owner directly in the file.
	path := filepath.Join(dir, fileName)
	var fd fileData
	b, _ := os.ReadFile(path)
	json.Unmarshal(b, &fd)
	fd.Profiles[0].Owner = "u2"
	b, _ = json.Marshal(fd)
	os.WriteFile(path, b, 0o600)
	s2, err := Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s2.ProfilePassword(owner("u2"), p.ID); ok || err == nil {
		t.Fatal("moved secret decrypted under another owner")
	}
}

func TestMasterKeyFromEnv(t *testing.T) {
	dir := t.TempDir()
	if _, err := Open(dir, "short"); err == nil {
		t.Fatal("bad key accepted")
	}
	key := "MDEyMzQ1Njc4OWFiY2RlZjAxMjM0NTY3ODlhYmNkZWY=" // 32 bytes
	s, err := Open(dir, key)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, keyFileName)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("key file written although the key came from env")
	}
	pw := "x"
	p, _ := s.SaveProfile(owner("u"), Profile{Server: "h", Login: "l", RememberPassword: true}, &pw)
	if _, err := Open(dir, ""); err != nil {
		t.Fatal(err)
	}
	s3, _ := Open(dir, key)
	if got, _, _ := s3.ProfilePassword(owner("u"), p.ID); got != "x" {
		t.Fatal("cannot decrypt with the same env key")
	}
}

func TestEnvironment(t *testing.T) {
	s, dir := newStore(t)
	p, err := s.SaveProfile(owner("u"), Profile{Server: "h", Login: "l", Environment: EnvProd}, nil)
	if err != nil {
		t.Fatal(err)
	}
	s2, err := Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	if got, _ := s2.Profile("u", p.ID); got.Environment != EnvProd {
		t.Errorf("environment %q after a restart", got.Environment)
	}
}

func TestValidation(t *testing.T) {
	s, _ := newStore(t)
	for _, p := range []Profile{{Login: "x"}, {Server: "h"}, {Server: "h", Login: "l", Encrypt: "maybe"}, {Server: "h", Login: "l", Auth: "windows"}, {Server: "h", Login: `\u`, Auth: "windows"}, {Server: "h", Login: "l", Auth: "kerberos"}, {Server: "h", Login: "l", Environment: "live"}} {
		var ve *ValidationError
		if _, err := s.SaveProfile(owner("u"), p, nil); !errors.As(err, &ve) {
			t.Errorf("%+v accepted (err %v)", p, err)
		}
	}
}

func TestGroupsAndKey(t *testing.T) {
	dir := t.TempDir()
	s, err := Open(dir, "")
	if err != nil {
		t.Fatal(err)
	}
	key, err := s.SSHKey()
	if err != nil || !strings.Contains(key, "PRIVATE KEY") {
		t.Fatal(err)
	}
	if err := s.ChangeGroup("local", "1", func(g *GroupCare) { g.Name, g.Repair, g.Profiles = "ag", true, []string{"p"} }); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(filepath.Join(dir, fileName))
	if strings.Contains(string(raw), "PRIVATE") {
		t.Error("the key is not encrypted")
	}
	if s, err = Open(dir, ""); err != nil {
		t.Fatal(err)
	}
	if again, err := s.SSHKey(); err != nil || again != key {
		t.Error("another key", err)
	}
	if g := s.Group("local", "1"); !g.Repair || g.Name != "ag" || len(g.Profiles) != 1 {
		t.Errorf("%+v", g)
	}
	if g := s.Group("other", "1"); g.Repair {
		t.Error("the group of another owner")
	}
	s.ChangeGroup("local", "1", func(g *GroupCare) { g.Repair = false })
	if len(s.Groups()) != 0 {
		t.Error("an empty record stays")
	}
}

// What cannot be written to the file is not kept in memory either.
func TestProfilesStayWhenTheFileCannotBeWritten(t *testing.T) {
	s, dir := newStore(t)
	a, _ := s.SaveProfile(owner("u1"), Profile{Name: "A", Server: "a", Login: "l"}, nil)
	b, err := s.SaveProfile(owner("u1"), Profile{Name: "B", Server: "b", Login: "l"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(dir); err != nil {
		t.Fatal(err)
	}
	changed := a
	changed.Name = "changed"
	if _, err := s.SaveProfile(owner("u1"), changed, nil); err == nil {
		t.Error("saved without a folder")
	}
	if _, err := s.SaveProfile(owner("u1"), Profile{Name: "C", Server: "c", Login: "l"}, nil); err == nil {
		t.Error("added without a folder")
	}
	if err := s.DeleteProfile("u1", a.ID); err == nil {
		t.Error("deleted without a folder")
	}
	got := s.Profiles("u1")
	if len(got) != 2 || got[0].ID != a.ID || got[0].Name != "A" || got[1].ID != b.ID {
		t.Errorf("the connections are now %+v", got)
	}
}
