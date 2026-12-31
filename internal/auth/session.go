// Package auth holds browser sessions, browser keys, CSRF tokens and the
// limit on password guessing. There are no application accounts: SQL Server
// authenticates the user (ADR-0016).
package auth

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"net/http"
	"sync"
	"time"
)

// CookieName is the session cookie.
const CookieName = "godbm_session"

// Session is a browser that may use the application.
type Session struct {
	Owner Owner
	CSRF  string

	persistent bool // no timeouts (local mode)

	created  time.Time
	lastSeen time.Time
	ctx      context.Context
	cancel   context.CancelFunc
}

// Context ends when the session ends (logout, expiry); WebSockets and
// running queries of the session use it.
func (s *Session) Context() context.Context { return s.ctx }

// Sessions keeps sessions in memory; a restart logs everybody out, which
// also ends all tab connections anyway.
type Sessions struct {
	mu       sync.Mutex
	byToken  map[string]*Session
	Idle     time.Duration
	Absolute time.Duration
	now      func() time.Time
}

// NewSessions creates a session manager with default timeouts.
func NewSessions() *Sessions {
	return &Sessions{byToken: map[string]*Session{}, Idle: 8 * time.Hour, Absolute: 7 * 24 * time.Hour, now: time.Now}
}

func randomBytes(n int) []byte {
	b := make([]byte, n)
	rand.Read(b)
	return b
}

func token() string { return base64.RawURLEncoding.EncodeToString(randomBytes(32)) }

func (m *Sessions) newSession(owner Owner) *Session {
	ctx, cancel := context.WithCancel(context.Background())
	now := m.now()
	return &Session{Owner: owner, CSRF: token(), created: now, lastSeen: now, ctx: ctx, cancel: cancel}
}

// Local returns the session of a trusted browser in local mode, starting it
// if needed. It is keyed by the browser id, so all windows of the browser
// share it, and it has no timeouts: like SSMS, an open window stays connected.
func (m *Sessions) Local(browserID string, owner Owner) *Session {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := "local:" + browserID
	s, ok := m.byToken[key]
	if !ok {
		s = m.newSession(owner)
		s.persistent = true
		m.byToken[key] = s
	}
	return s
}

func (m *Sessions) expired(s *Session, now time.Time) bool {
	return !s.persistent && (now.Sub(s.lastSeen) > m.Idle || now.Sub(s.created) > m.Absolute)
}

// Create starts a session and returns its token. A new token is issued
// every time (session id rotation).
func (m *Sessions) Create(owner Owner) (string, *Session) {
	s := m.newSession(owner)
	t := token()
	m.mu.Lock()
	m.byToken[t] = s
	m.mu.Unlock()
	return t, s
}

// Get returns a live session and refreshes its idle timer.
func (m *Sessions) Get(token string) (*Session, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.byToken[token]
	if !ok {
		return nil, false
	}
	now := m.now()
	if m.expired(s, now) {
		delete(m.byToken, token)
		s.cancel()
		return nil, false
	}
	s.lastSeen = now
	return s, true
}

// Touch keeps a session alive while it has activity that does not go
// through HTTP requests (an open WebSocket).
func (m *Sessions) Touch(s *Session) {
	m.mu.Lock()
	s.lastSeen = m.now()
	m.mu.Unlock()
}

// Delete ends a session (logout).
func (m *Sessions) Delete(token string) {
	m.mu.Lock()
	s, ok := m.byToken[token]
	delete(m.byToken, token)
	m.mu.Unlock()
	if ok {
		s.cancel()
	}
}

// Sweep removes expired sessions; call it periodically.
func (m *Sessions) Sweep() {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := m.now()
	for t, s := range m.byToken {
		if m.expired(s, now) {
			delete(m.byToken, t)
			s.cancel()
		}
	}
}

// FromRequest returns the session of a request's cookie.
func (m *Sessions) FromRequest(r *http.Request) (*Session, string, bool) {
	c, err := r.Cookie(CookieName)
	if err != nil || c.Value == "" {
		return nil, "", false
	}
	s, ok := m.Get(c.Value)
	return s, c.Value, ok
}

// SetCookie writes the session cookie. secure is false only on plain HTTP
// to a loopback address.
func SetCookie(w http.ResponseWriter, token string, secure bool) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: token, Path: "/", HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode})
}

// ClearCookie removes the session cookie.
func ClearCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{Name: CookieName, Value: "", Path: "/", MaxAge: -1, HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode})
}

// CheckCSRF compares the request's X-CSRF-Token header with the session's.
func CheckCSRF(r *http.Request, s *Session) bool {
	got := r.Header.Get("X-CSRF-Token")
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.CSRF)) == 1
}
