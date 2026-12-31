// Package store keeps connection profiles and trusted browsers in one JSON
// file in the data directory, written atomically (ARCHITECTURE §3.6).
// Saved database passwords are encrypted with AES-256-GCM; the owner and
// profile ids are bound to the ciphertext as additional data (ADR-0013,
// ADR-0016).
package store

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"godbmanager/internal/auth"
)

const (
	fileName    = "godbmanager.json"
	keyFileName = "master.key"
	formatVer   = 2
)

// Errors.
var (
	ErrNotFound = errors.New("store: not found")
)

// maxBrowsers bounds the trusted browsers; the oldest one is dropped.
const maxBrowsers = 50

// trustedBrowser may use the application in local mode. ID is a hash.
type trustedBrowser struct {
	ID      string    `json:"id"`
	Created time.Time `json:"created"`
}

// Authentication kinds of a profile.
const (
	AuthSQL     = "sql"
	AuthWindows = "windows" // user@domain (Kerberos) or DOMAIN\user (NTLM), and password
)

// Encrypt options, as in the SSMS connection dialog.
const (
	EncryptMandatory = "mandatory"
	EncryptOptional  = "optional"
	EncryptStrict    = "strict"
)

// Environments of a connection (ADR-0007): the color of its tabs, and on
// production a question before dangerous statements.
const (
	EnvDev  = "dev"
	EnvTest = "test"
	EnvProd = "prod"
)

// Profile is a saved connection. It belongs to exactly one owner.
type Profile struct {
	ID                     string    `json:"id"`
	Owner                  string    `json:"owner"`
	Name                   string    `json:"name"`
	Engine                 string    `json:"engine"`
	Server                 string    `json:"server"` // host, host,port or host\instance
	Auth                   string    `json:"auth"`   // AuthSQL or AuthWindows
	Login                  string    `json:"login"`
	RememberPassword       bool      `json:"rememberPassword"`
	Database               string    `json:"database,omitempty"`
	Encrypt                string    `json:"encrypt"`
	TrustServerCertificate bool      `json:"trustServerCertificate"`
	HostNameInCertificate  string    `json:"hostNameInCertificate,omitempty"`
	ConnectTimeout         int       `json:"connectTimeout"` // seconds
	AppName                string    `json:"appName,omitempty"`
	Environment            string    `json:"environment,omitempty"` // EnvDev, EnvTest, EnvProd or not set
	Created                time.Time `json:"created"`
	Updated                time.Time `json:"updated"`

	secret []byte // nonce || ciphertext of the saved password
}

// HasPassword reports whether a password is saved for the profile.
func (p Profile) HasPassword() bool { return len(p.secret) > 0 }

// storedProfile is the file representation (the secret is exported there).
type storedProfile struct {
	Profile
	Secret []byte `json:"secret,omitempty"`
}

type fileData struct {
	Version  int              `json:"version"`
	Browsers []trustedBrowser `json:"browsers"`
	Profiles []storedProfile  `json:"profiles"`
	Groups   []GroupCare      `json:"groups,omitempty"`
	SSHKey   []byte           `json:"sshKey,omitempty"` // nonce || ciphertext of the private key
}

// Store is safe for concurrent use.
type Store struct {
	mu   sync.Mutex
	dir  string
	data fileData
	key  []byte // master key
}

// Open loads (or creates) the store in dir. masterKey is a base64 32-byte
// key; when empty, dir/master.key is used and created if missing.
func Open(dir, masterKey string) (*Store, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("store: create data dir: %w", err)
	}
	key, err := loadKey(dir, masterKey)
	if err != nil {
		return nil, err
	}
	s := &Store{dir: dir, key: key, data: fileData{Version: formatVer}}
	b, err := os.ReadFile(filepath.Join(dir, fileName))
	switch {
	case errors.Is(err, os.ErrNotExist):
		return s, nil
	case err != nil:
		return nil, fmt.Errorf("store: read: %w", err)
	}
	if err := json.Unmarshal(b, &s.data); err != nil {
		return nil, fmt.Errorf("store: parse %s: %w", fileName, err)
	}
	for i := range s.data.Profiles {
		s.data.Profiles[i].secret = s.data.Profiles[i].Secret
	}
	switch s.data.Version {
	case formatVer:
	case 1:
		if err := s.migrateV1(b); err != nil {
			return nil, err
		}
	default:
		return nil, fmt.Errorf("store: unsupported format version %d", s.data.Version)
	}
	return s, nil
}

// migrateV1 gives the profiles of the only application account to the local
// owner and drops the account (ADR-0016). The old file is kept as a backup.
func (s *Store) migrateV1(old []byte) error {
	var v1 struct {
		Users []struct {
			ID string `json:"id"`
		} `json:"users"`
	}
	if err := json.Unmarshal(old, &v1); err != nil {
		return fmt.Errorf("store: parse %s: %w", fileName, err)
	}
	if len(v1.Users) > 1 {
		return errors.New("store: cannot convert a data file with several accounts")
	}
	for i := range s.data.Profiles {
		p := &s.data.Profiles[i]
		if len(p.secret) > 0 {
			pw, err := s.open(auth.Owner{ID: p.Owner}, p.ID, p.secret)
			if err != nil {
				return fmt.Errorf("convert %s: connection %q: %w", fileName, p.Name, err)
			}
			p.secret = s.seal(auth.LocalOwner, p.ID, pw)
		}
		p.Owner = auth.LocalOwner.ID
	}
	if err := writeFileAtomic(filepath.Join(s.dir, fileName+".v1.bak"), old); err != nil {
		return fmt.Errorf("store: back up the old file: %w", err)
	}
	s.data.Version = formatVer
	return s.saveLocked()
}

func loadKey(dir, masterKey string) ([]byte, error) {
	if masterKey != "" {
		k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(masterKey))
		if err != nil || len(k) != 32 {
			return nil, errors.New("store: GODBM_MASTER_KEY must be 32 bytes in base64")
		}
		return k, nil
	}
	path := filepath.Join(dir, keyFileName)
	b, err := os.ReadFile(path)
	if err == nil {
		k, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(b)))
		if err != nil || len(k) != 32 {
			return nil, fmt.Errorf("store: %s is not a 32-byte base64 key", path)
		}
		return k, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("store: read key: %w", err)
	}
	k := make([]byte, 32)
	if _, err := rand.Read(k); err != nil {
		return nil, err
	}
	if err := writeFileAtomic(path, []byte(base64.StdEncoding.EncodeToString(k)+"\n")); err != nil {
		return nil, fmt.Errorf("store: write key: %w", err)
	}
	return k, nil
}

// writeFileAtomic writes via a temp file + rename, mode 0600.
func writeFileAtomic(path string, data []byte) error {
	dir := filepath.Dir(path)
	f, err := os.CreateTemp(dir, ".tmp-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	defer os.Remove(tmp)
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

func (s *Store) saveLocked() error {
	for i := range s.data.Profiles {
		s.data.Profiles[i].Secret = s.data.Profiles[i].secret
	}
	b, err := json.MarshalIndent(s.data, "", "  ")
	if err != nil {
		return err
	}
	if err := writeFileAtomic(filepath.Join(s.dir, fileName), b); err != nil {
		return fmt.Errorf("store: save: %w", err)
	}
	return nil
}

func newID() string {
	b := make([]byte, 12)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// ---- Trusted browsers (local mode) ----

// TrustBrowser lets a browser in.
func (s *Store) TrustBrowser(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.data.Browsers
	list := append(append([]trustedBrowser{}, old...), trustedBrowser{ID: id, Created: time.Now().UTC()})
	if len(list) > maxBrowsers {
		list = list[len(list)-maxBrowsers:]
	}
	s.data.Browsers = list
	if err := s.saveLocked(); err != nil {
		s.data.Browsers = old
		return err
	}
	return nil
}

// BrowserTrusted reports whether TrustBrowser was called for id.
func (s *Store) BrowserTrusted(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, b := range s.data.Browsers {
		if b.ID == id {
			return true
		}
	}
	return false
}

// ---- Profiles ----

func aad(owner, id string) []byte { return []byte("godbm-profile\x00" + owner + "\x00" + id) }

// aead returns the cipher for an owner's passwords: the master key, or a
// key derived from it and the owner's key when the owner has one.
func (s *Store) aead(o auth.Owner) cipher.AEAD {
	key := s.key
	if len(o.Key) > 0 {
		m := hmac.New(sha256.New, s.key)
		m.Write([]byte("godbm-owner-key\x00"))
		m.Write(o.Key)
		key = m.Sum(nil)
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err) // the key is always 32 bytes
	}
	a, err := cipher.NewGCM(block)
	if err != nil {
		panic(err)
	}
	return a
}

func (s *Store) seal(o auth.Owner, id, password string) []byte {
	a := s.aead(o)
	nonce := make([]byte, a.NonceSize())
	rand.Read(nonce)
	return a.Seal(nonce, nonce, []byte(password), aad(o.ID, id))
}

func (s *Store) open(o auth.Owner, id string, secret []byte) (string, error) {
	a := s.aead(o)
	n := a.NonceSize()
	if len(secret) < n {
		return "", errors.New("store: corrupt secret")
	}
	pt, err := a.Open(nil, secret[:n], secret[n:], aad(o.ID, id))
	if err != nil {
		return "", errors.New("store: cannot decrypt saved password (wrong master key or moved record)")
	}
	return string(pt), nil
}

// Profiles lists an owner's profiles, without secrets.
func (s *Store) Profiles(owner string) []Profile {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Profile
	for _, p := range s.data.Profiles {
		if p.Owner == owner {
			out = append(out, p.Profile)
		}
	}
	return out
}

// Profile returns one of the owner's profiles.
func (s *Store) Profile(owner, id string) (Profile, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.data.Profiles {
		if p.Owner == owner && p.ID == id {
			return p.Profile, nil
		}
	}
	return Profile{}, ErrNotFound
}

// ProfilePassword decrypts the saved password of an owner's profile.
func (s *Store) ProfilePassword(owner auth.Owner, id string) (string, bool, error) {
	p, err := s.Profile(owner.ID, id)
	if err != nil {
		return "", false, err
	}
	if !p.HasPassword() {
		return "", false, nil
	}
	pw, err := s.open(owner, id, p.secret)
	return pw, err == nil, err
}

// SaveProfile creates (empty ID) or updates a profile of owner. password
// nil keeps the saved password; otherwise it is saved when
// RememberPassword is set. Turning RememberPassword off deletes it.
func (s *Store) SaveProfile(owner auth.Owner, p Profile, password *string) (Profile, error) {
	if err := Normalize(&p); err != nil {
		return Profile{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now().UTC()
	p.Owner = owner.ID
	idx := -1
	if p.ID != "" {
		for i, x := range s.data.Profiles {
			if x.ID == p.ID && x.Owner == owner.ID {
				idx = i
				break
			}
		}
		if idx < 0 {
			return Profile{}, ErrNotFound
		}
		p.Created = s.data.Profiles[idx].Created
		p.secret = s.data.Profiles[idx].secret
	} else {
		p.ID = newID()
		p.Created = now
	}
	p.Updated = now
	switch {
	case !p.RememberPassword:
		p.secret = nil
	case password != nil:
		p.secret = s.seal(owner, p.ID, *password)
	}
	sp := storedProfile{Profile: p}
	list := slices.Clone(s.data.Profiles)
	if idx < 0 {
		list = append(list, sp)
	} else {
		list[idx] = sp
	}
	if err := s.saveProfilesLocked(list); err != nil {
		return Profile{}, err
	}
	return p, nil
}

// saveProfilesLocked replaces the profiles; they stay as they were when the
// file cannot be written.
func (s *Store) saveProfilesLocked(list []storedProfile) error {
	old := s.data.Profiles
	s.data.Profiles = list
	if err := s.saveLocked(); err != nil {
		s.data.Profiles = old
		return err
	}
	return nil
}

// DeleteProfile removes one of the owner's profiles.
func (s *Store) DeleteProfile(owner, id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, p := range s.data.Profiles {
		if p.Owner == owner && p.ID == id {
			return s.saveProfilesLocked(slices.Delete(slices.Clone(s.data.Profiles), i, i+1))
		}
	}
	return ErrNotFound
}

// ValidationError is a user-facing problem with profile fields.
type ValidationError struct{ Msg string }

func (e *ValidationError) Error() string { return e.Msg }

// Normalize fills in defaults and checks the fields.
func Normalize(p *Profile) error {
	p.Name = strings.TrimSpace(p.Name)
	p.Server = strings.TrimSpace(p.Server)
	p.Login = strings.TrimSpace(p.Login)
	if p.Engine == "" {
		p.Engine = "mssql"
	}
	if p.Server == "" {
		return &ValidationError{"Server name is required."}
	}
	if p.Auth == "" {
		p.Auth = AuthSQL
	}
	if p.Login == "" {
		return &ValidationError{"Login is required."}
	}
	switch p.Auth {
	case AuthSQL:
	case AuthWindows:
		a, b, ok := strings.Cut(p.Login, `\`)
		if !ok {
			a, b, ok = strings.Cut(p.Login, "@")
		}
		if !ok || a == "" || b == "" {
			return &ValidationError{`For Windows Authentication enter the login as user@domain or DOMAIN\user.`}
		}
	default:
		return &ValidationError{"Unknown authentication."}
	}
	switch p.Encrypt {
	case "":
		p.Encrypt = EncryptMandatory
	case EncryptMandatory, EncryptOptional, EncryptStrict:
	default:
		return &ValidationError{"Encrypt must be mandatory, optional or strict."}
	}
	switch p.Environment {
	case "", EnvDev, EnvTest, EnvProd:
	default:
		return &ValidationError{"Environment must be dev, test or prod."}
	}
	if p.ConnectTimeout <= 0 {
		p.ConnectTimeout = 30
	}
	if p.ConnectTimeout > 600 {
		p.ConnectTimeout = 600
	}
	if p.Name == "" {
		p.Name = p.Server + " (" + p.Login + ")"
	}
	return nil
}
