package server

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"godbmanager/internal/auth"
	"godbmanager/internal/engine"
	"godbmanager/internal/store"
	"godbmanager/internal/ws"
)

func upgrade(w http.ResponseWriter, r *http.Request) (*ws.Conn, error) { return ws.Upgrade(w, r, nil) }

// profileJSON is a profile as the browser sees it: never the password,
// only whether one is saved.
type profileJSON struct {
	store.Profile
	HasPassword bool `json:"hasPassword"`
}

func toJSON(p store.Profile) profileJSON {
	return profileJSON{Profile: p, HasPassword: p.HasPassword()}
}

// profileInput is what the connection dialog sends.
type profileInput struct {
	Engine                 string  `json:"engine"` // empty = mssql
	Name                   string  `json:"name"`
	Server                 string  `json:"server"`
	Auth                   string  `json:"auth"`
	Login                  string  `json:"login"`
	Password               *string `json:"password"` // null = keep saved password
	RememberPassword       bool    `json:"rememberPassword"`
	Database               string  `json:"database"`
	Encrypt                string  `json:"encrypt"`
	TrustServerCertificate bool    `json:"trustServerCertificate"`
	HostNameInCertificate  string  `json:"hostNameInCertificate"`
	ConnectTimeout         int     `json:"connectTimeout"`
	AppName                string  `json:"appName"`
	Environment            string  `json:"environment"`
	// ProfileID is the saved connection chosen in the dialog, if any. Its
	// saved password is used when Password is null.
	ProfileID string `json:"profileId,omitempty"`
}

func (in profileInput) profile() store.Profile {
	eng := in.Engine
	if eng == "" {
		eng = "mssql"
	}
	return store.Profile{Name: in.Name, Engine: eng, Server: in.Server, Auth: in.Auth, Login: in.Login,
		RememberPassword: in.RememberPassword, Database: in.Database, Encrypt: in.Encrypt,
		TrustServerCertificate: in.TrustServerCertificate, HostNameInCertificate: in.HostNameInCertificate,
		ConnectTimeout: in.ConnectTimeout, AppName: in.AppName, Environment: in.Environment}
}

func engineProfile(p store.Profile, password string) engine.Profile {
	return engine.Profile{Engine: p.Engine, Server: p.Server, Auth: p.Auth, Login: p.Login, Password: password, Database: p.Database,
		Encrypt: p.Encrypt, TrustServerCertificate: p.TrustServerCertificate, HostNameInCertificate: p.HostNameInCertificate,
		ConnectTimeout: p.ConnectTimeout, AppName: p.AppName}
}

func (s *Server) listProfiles(w http.ResponseWriter, r *http.Request) {
	out := []profileJSON{}
	for _, p := range s.cfg.Store.Profiles(ownerFrom(r).ID) {
		out = append(out, toJSON(p))
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) deleteProfile(w http.ResponseWriter, r *http.Request) {
	err := s.cfg.Store.DeleteProfile(ownerFrom(r).ID, r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		apiError(w, http.StatusNotFound, "Connection not found.")
		return
	}
	if err != nil {
		apiError(w, http.StatusInternalServerError, "Cannot delete the connection.")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// dialError is a failed connection attempt, for the dialog to show.
func dialError(w http.ResponseWriter, err error) {
	writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": err.Error()})
}

// tryDialog opens a connection with the dialog's values and reports the
// server. It returns the checked profile, not saved yet. On failure the
// response is written and ok is false.
func (s *Server) tryDialog(w http.ResponseWriter, r *http.Request) (p store.Profile, in profileInput, info engine.ServerInfo, ok bool) {
	if err := readJSON(w, r, &in); err != nil {
		apiError(w, http.StatusBadRequest, "Malformed request.")
		return
	}
	p = in.profile()
	p.ID = in.ProfileID
	if _, err := s.cfg.Engines.Get(p.Engine); err != nil {
		apiError(w, http.StatusBadRequest, "Unsupported engine: "+p.Engine)
		return
	}
	if err := store.Normalize(&p); err != nil {
		apiError(w, http.StatusBadRequest, err.Error())
		return
	}
	owner := ownerFrom(r)
	if p.ID != "" {
		old, err := s.cfg.Store.Profile(owner.ID, p.ID)
		if err != nil {
			apiError(w, http.StatusNotFound, "Connection not found.")
			return
		}
		// One server must not see the password of another.
		if in.Password == nil && old.HasPassword() && !s.sameServer(old, p) {
			dialError(w, errOtherServer)
			return
		}
	}
	password := ""
	switch {
	case in.Password != nil:
		password = *in.Password
	case p.ID != "":
		pw, _, err := s.cfg.Store.ProfilePassword(owner, p.ID)
		if err != nil {
			apiError(w, http.StatusBadRequest, err.Error())
			return
		}
		password = pw
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Duration(p.ConnectTimeout+5)*time.Second)
	defer cancel()
	srv, err := s.dial(ctx, clientIP(r), p, password)
	if err != nil {
		dialError(w, err)
		return
	}
	defer srv.Close()
	if info, err = srv.Info(ctx); err != nil {
		dialError(w, err)
		return
	}
	return p, in, info, true
}

// testConnection is the Test Connection button: nothing is saved.
func (s *Server) testConnection(w http.ResponseWriter, r *http.Request) {
	if _, _, info, ok := s.tryDialog(w, r); ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "server": info})
	}
}

// connect is the Connect button: like SSMS it connects first and remembers
// the connection only when that worked. In network mode this is also how a
// user gets in: SQL Server has just authenticated them.
func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	owner, sess := ownerFrom(r), sessionFrom(r)
	var browser auth.Browser
	newBrowser := owner.ID == ""
	if newBrowser {
		var ok bool
		if browser, ok = auth.NewBrowserAt(r); !ok {
			apiError(w, http.StatusBadRequest, errOldPage)
			return
		}
		owner = browser.Owner()
	}
	p, in, info, ok := s.tryDialog(w, r)
	if !ok {
		return
	}
	// Another server or login is another connection, as in the SSMS list: tabs
	// that are open on the old one keep its name, color and questions.
	if p.ID != "" {
		if old, err := s.cfg.Store.Profile(owner.ID, p.ID); err == nil && !s.sameServer(old, p) {
			if p.Name == old.Name {
				p.Name = ""
			}
			p.ID = ""
		}
	}
	saved, err := s.cfg.Store.SaveProfile(owner, p, in.Password)
	if err != nil {
		s.log.Error("save connection", "err", err)
		apiError(w, http.StatusInternalServerError, "Cannot save the connection.")
		return
	}
	s.pools.mu.Lock()
	delete(s.pools.refused, poolKey(owner, saved.ID)) // it works now
	s.pools.mu.Unlock()
	if newBrowser {
		auth.SetBrowserCookie(w, browser, secureCookie(r))
	}
	if sess == nil {
		var tok string
		tok, sess = s.cfg.Sessions.Create(owner)
		auth.SetCookie(w, tok, secureCookie(r))
		s.log.Info("session started", "server", saved.Server, "login", info.Login, "remote", clientIP(r))
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "profile": toJSON(saved), "state": s.stateFor(sess)})
}

// sameServer reports whether two profiles log in to one server as one user.
func (s *Server) sameServer(a, b store.Profile) bool {
	x, errX := s.target(a)
	y, errY := s.target(b)
	return errX == nil && errY == nil && a.Engine == b.Engine && x == y && a.Auth == b.Auth && strings.EqualFold(a.Login, b.Login)
}

var errOtherServer = errors.New("The saved password belongs to another server or login. Type the password for this one.")

var errTooManyAttempts = errors.New("Too many failed logins. Try again in 15 minutes.")

// dial opens a server with a password the user gave: every such connection
// goes through here. In network mode refused logins are limited.
func (s *Server) dial(ctx context.Context, ip string, p store.Profile, password string) (engine.Server, error) {
	if err := s.allowed(p); err != nil {
		return nil, err
	}
	if s.cfg.Link != nil {
		return s.cfg.Engines.Open(ctx, engineProfile(p, password))
	}
	target, err := s.target(p)
	if err != nil {
		return nil, err
	}
	done, ok := s.cfg.Limiter.Begin(ip, target+"\x00"+strings.ToLower(p.Login))
	if !ok {
		return nil, errTooManyAttempts
	}
	srv, err := s.cfg.Engines.Open(ctx, engineProfile(p, password))
	done(errors.Is(err, engine.ErrLoginRefused))
	return srv, err
}

func (s *Server) target(p store.Profile) (string, error) {
	e, err := s.cfg.Engines.Get(p.Engine)
	if err != nil {
		return "", err
	}
	return targetOf(e, p.Server)
}

func (s *Server) allowed(p store.Profile) error {
	if s.cfg.Allowed == nil {
		return nil
	}
	target, err := s.target(p)
	if err != nil {
		return err
	}
	if !s.cfg.Allowed.has(p.Engine, target) {
		return fmt.Errorf("The server %s is not on the list of servers this GODBManager may connect to (-servers).", p.Server)
	}
	if _, domain, ok := strings.Cut(p.Login, "@"); ok && p.Auth == "windows" && !s.cfg.Allowed.hasDomain(domain) {
		return fmt.Errorf("The domain %s is not one this GODBManager may ask for a login. It takes the domains of the servers in -servers, written with their full names, and those in -domains.", domain)
	}
	return nil
}

// ---- connection pools ----

// pools shares one engine.Server per (owner, profile) among that owner's tabs
// and closes it when the last tab is gone.
type pools struct {
	eng *engine.Registry
	mu  sync.Mutex
	m   map[string]*poolEntry
	// opening makes tabs of one profile wait for the first one to connect
	// instead of all logging in at once (the limiter counts attempts).
	opening map[string]chan struct{}
	// refused has the saved logins that the server refused. They are not
	// tried again until the connection changes or works in the Connect
	// dialog: every open tab would try, and lock the login.
	refused map[string]refusal
}

type refusal struct {
	made [sha256.Size]byte
	err  error
	at   time.Time
}

// refusedFor is when a login that was refused for now (locked, no domain
// controller) is tried again. A wrong password never is.
const refusedFor = 30 * time.Minute

// environment is the one the profile has now; it may have been changed
// while its tabs are open. When the profile was deleted under them, it is the
// last one that is known.
func (s *Server) environment(owner auth.Owner, profileID string, e *poolEntry) string {
	p, err := s.cfg.Store.Profile(owner.ID, profileID)
	if err != nil {
		env, _ := e.env.Load().(string)
		return env
	}
	e.env.Store(p.Environment)
	return p.Environment
}

type poolEntry struct {
	srv  engine.Server
	at   atomic.Pointer[engine.ServerInfo] // see info and locate
	env  atomic.Value                      // a string, see environment
	caps engine.Capabilities
	refs int
	name string
	key  string
	// made is what the pool was opened with. When the connection was edited
	// since, the next tab gets a new pool, and the open ones keep this one.
	made [sha256.Size]byte
	// password is a hash of the one the user typed; nil when it was a saved one.
	password []byte
}

// madeFrom names the settings of a profile that a connection depends on.
func madeFrom(p store.Profile, saved string) [sha256.Size]byte {
	ep := engineProfile(p, saved)
	b, _ := json.Marshal([]any{ep.Engine, ep.Server, ep.Auth, ep.Login, ep.Password, ep.Database, ep.Encrypt,
		ep.TrustServerCertificate, ep.HostNameInCertificate, ep.ConnectTimeout, ep.AppName})
	return sha256.Sum256(b)
}

// serves reports whether a new tab can use the pool.
func (e *poolEntry) serves(made [sha256.Size]byte, typed *string) bool {
	if e.made != made {
		return false
	}
	if typed == nil || e.password == nil {
		return typed == nil
	}
	sum := sha256.Sum256([]byte(*typed))
	return bytes.Equal(sum[:], e.password)
}

func newPools(eng *engine.Registry) *pools {
	return &pools{eng: eng, m: map[string]*poolEntry{}, opening: map[string]chan struct{}{}, refused: map[string]refusal{}}
}

func poolKey(owner auth.Owner, profile string) string { return owner.ID + "\x00" + profile }

// acquire returns the pool for an owner's profile, opening it if needed with
// the saved password or the one given (when the password is not saved).
func (s *Server) acquire(ctx context.Context, ip string, owner auth.Owner, profileID string, password *string) (*poolEntry, error) {
	pl := s.pools
	key := poolKey(owner, profileID)
	p, err := s.cfg.Store.Profile(owner.ID, profileID)
	if err != nil {
		return nil, errors.New("connection not found")
	}
	saved := ""
	if password == nil && p.HasPassword() {
		if saved, _, err = s.cfg.Store.ProfilePassword(owner, profileID); err != nil {
			return nil, err
		}
	}
	made := madeFrom(p, saved)
	for {
		pl.mu.Lock()
		if e, ok := pl.m[key]; ok && e.serves(made, password) {
			e.refs++
			pl.mu.Unlock()
			return e, nil
		}
		if r, ok := pl.refused[key]; ok && password == nil && r.made == made && (!errors.Is(r.err, engine.ErrRefusedForNow) || time.Since(r.at) < refusedFor) {
			pl.mu.Unlock()
			return nil, r.err
		}
		wait, busy := pl.opening[key]
		if !busy {
			break
		}
		pl.mu.Unlock()
		select {
		case <-wait:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	mine := make(chan struct{})
	pl.opening[key] = mine
	pl.mu.Unlock()
	defer func() {
		pl.mu.Lock()
		delete(pl.opening, key)
		pl.mu.Unlock()
		close(mine)
	}()

	var srv engine.Server
	switch {
	case password != nil:
		srv, err = s.dial(ctx, ip, p, *password)
	case p.HasPassword():
		// Not a guess: the password was saved after it had worked.
		if err = s.allowed(p); err != nil {
			return nil, err
		}
		srv, err = pl.eng.Open(ctx, engineProfile(p, saved))
		if errors.Is(err, engine.ErrLoginRefused) {
			when := ""
			if errors.Is(err, engine.ErrRefusedForNow) {
				when = " for half an hour"
			}
			err = fmt.Errorf("%w\nThe saved password will not be tried again by itself"+when+". Use Connect to try it, or to type a new one.", err)
			pl.mu.Lock()
			pl.refused[key] = refusal{made, err, time.Now()}
			pl.mu.Unlock()
		}
	default:
		return nil, errPasswordNeeded
	}
	if err != nil {
		return nil, err
	}
	// Without its name the server cannot be told from others, nor in the audit log.
	info, err := srv.Info(ctx)
	if err != nil {
		srv.Close()
		return nil, err
	}
	caps := srv.Capabilities(ctx)

	pl.mu.Lock()
	defer pl.mu.Unlock()
	e := &poolEntry{srv: srv, caps: caps, refs: 1, name: p.Name, key: key, made: made}
	e.at.Store(&info)
	e.env.Store(p.Environment)
	if password != nil {
		sum := sha256.Sum256([]byte(*password))
		e.password = sum[:]
	}
	pl.m[key] = e
	delete(pl.refused, key)
	return e, nil
}

// retain keeps a pool open for one more user, who must release it. It fails
// when the last one has just left.
func (s *Server) retain(e *poolEntry) bool {
	s.pools.mu.Lock()
	defer s.pools.mu.Unlock()
	if e.refs <= 0 {
		return false
	}
	e.refs++
	return true
}

func (s *Server) release(e *poolEntry) {
	pl := s.pools
	pl.mu.Lock()
	defer pl.mu.Unlock()
	if e.refs--; e.refs > 0 {
		return
	}
	if pl.m[e.key] == e {
		delete(pl.m, e.key)
	}
	go e.srv.Close()
}

var errPasswordNeeded = errors.New("password required")
