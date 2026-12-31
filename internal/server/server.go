// Package server is the HTTP layer: static frontend, access, connection
// profiles and the query WebSocket.
package server

import (
	"context"
	"encoding/json"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"godbmanager/internal/audit"
	"godbmanager/internal/auth"
	"godbmanager/internal/engine"
	"godbmanager/internal/history"
	"godbmanager/internal/jobs"
	"godbmanager/internal/store"
)

// Config wires the server's dependencies.
type Config struct {
	Store    *store.Store
	History  *history.Log
	Audit    *audit.Log
	Jobs     *jobs.Manager
	Sessions *auth.Sessions
	Limiter  *auth.Limiter
	Engines  *engine.Registry
	Static   fs.FS
	Log      *slog.Logger
	// Link lets browsers in when the server listens on loopback only (local
	// mode). Without it (network mode) a user gets in by connecting to one
	// of the allowed SQL Servers (ADR-0016).
	Link *auth.OpenLink
	// Version is the application's version, for the "new version" notice.
	Version string
	// Allowed limits the servers the application connects to.
	Allowed *AllowList
}

// Server is the HTTP application.
type Server struct {
	cfg   Config
	log   *slog.Logger
	ctx   context.Context
	pools *pools
	build string // changes with the version or any frontend file
	// failovers has the groups whose roles are being changed.
	failovers sync.Map
	care      carer
	changes   changes
}

// New creates the server. ctx ends all WebSocket sessions when done.
func New(ctx context.Context, cfg Config) *Server {
	return &Server{cfg: cfg, log: cfg.Log, ctx: ctx, pools: newPools(cfg.Engines), build: buildID(cfg.Version, cfg.Static)}
}

type ctxKey int

const (
	sessionKey ctxKey = 1
	ownerKey   ctxKey = 2
)

// sessionFrom returns the request's session; behind authed there always is one.
func sessionFrom(r *http.Request) *auth.Session {
	s, _ := r.Context().Value(sessionKey).(*auth.Session)
	return s
}

// ownerFrom returns whose connections the request may use. It is empty for
// a browser that has never connected (network mode, behind gated).
func ownerFrom(r *http.Request) auth.Owner {
	o, _ := r.Context().Value(ownerKey).(auth.Owner)
	return o
}

// Handler returns the root handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.Write([]byte("ok\n"))
	})
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("POST /api/open", s.openLink)
	mux.Handle("POST /api/logout", s.authed(s.logout))
	mux.Handle("GET /api/profiles", s.gated(s.listProfiles))
	mux.Handle("DELETE /api/profiles/{id}", s.gated(s.deleteProfile))
	mux.Handle("POST /api/connection-test", s.gated(s.testConnection))
	mux.Handle("POST /api/connect", s.gated(s.connect))
	mux.Handle("GET /api/history", s.authed(s.listHistory))
	mux.Handle("GET /api/history/{id}", s.authed(s.historyEntry))
	mux.Handle("POST /api/history", s.authed(s.keepClosed))
	mux.Handle("DELETE /api/history", s.authed(s.clearHistory))
	mux.Handle("GET /api/jobs", s.authed(s.listJobs))
	mux.Handle("GET /api/jobs/{id}", s.authed(s.getJob))
	mux.Handle("POST /api/jobs/{id}/cancel", s.authed(s.cancelJob))
	mux.Handle("GET /ws/query", s.authed(s.query))
	mux.Handle("GET /", newStatic(s.cfg.Static))
	return securityHeaders(recoverer(s.log, sameOriginWrites(mux)))
}

// session returns the request's session. In local mode a trusted browser
// always has one.
func (s *Server) session(r *http.Request) (*auth.Session, bool) {
	if s.cfg.Link == nil {
		// The cookie of a session is not enough either: see auth.Browser.
		b, known := auth.BrowserFromRequest(r)
		if !known {
			return nil, false // before the session counts as used
		}
		sess, _, ok := s.cfg.Sessions.FromRequest(r)
		if !ok || sess.Owner.ID != b.Owner().ID {
			return nil, false
		}
		return sess, true
	}
	b, ok := auth.BrowserFromRequest(r)
	if !ok || !s.cfg.Store.BrowserTrusted(b.ID) {
		return nil, false
	}
	return s.cfg.Sessions.Local(b.ID, auth.LocalOwner), true
}

// authed requires a session; state-changing requests also need the CSRF token.
func (s *Server) authed(h http.HandlerFunc) http.Handler { return s.access(h, false) }

// gated is authed for what the Connect dialog needs. In network mode it
// also works before the first connection, when there is no session yet: the
// browser then sees only its own saved connections, and connecting is held
// back by the allowed servers and the limiter.
func (s *Server) gated(h http.HandlerFunc) http.Handler { return s.access(h, s.cfg.Link == nil) }

func (s *Server) access(h http.HandlerFunc, beforeSession bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var owner auth.Owner
		sess, ok := s.session(r)
		switch {
		case ok:
			if r.Method != http.MethodGet && !auth.CheckCSRF(r, sess) {
				apiError(w, http.StatusForbidden, "Missing or wrong CSRF token. Reload the page.")
				return
			}
			owner = sess.Owner
		case beforeSession:
			if b, known := auth.BrowserFromRequest(r); known {
				owner = b.Owner()
			}
		default:
			apiError(w, http.StatusUnauthorized, "Not connected.")
			return
		}
		ctx := context.WithValue(r.Context(), ownerKey, owner)
		if ok {
			ctx = context.WithValue(ctx, sessionKey, sess)
		}
		h(w, r.WithContext(ctx))
	})
}

// sameOriginWrites refuses cross-site state-changing requests.
func sameOriginWrites(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			o := r.Header.Get("Origin")
			u, err := url.Parse(o)
			if o == "" || err != nil || !strings.EqualFold(u.Host, r.Host) {
				apiError(w, http.StatusForbidden, "Cross-origin request refused.")
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}

func apiError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(v)
}

// bodyTime is how long a client may take to send a request body. The
// server has no limit for the whole request: a connection attempt can take
// minutes.
var bodyTime = 30 * time.Second

func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(time.Now().Add(bodyTime))
	defer rc.SetReadDeadline(time.Time{})
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func secureCookie(r *http.Request) bool { return r.TLS != nil }

// ---- state, open link, logout ----

type stateJSON struct {
	Mode    string `json:"mode"`    // local or network
	Ready   bool   `json:"ready"`   // the browser has a session
	Build   string `json:"build"`   // an open page compares it to notice a new version
	Version string `json:"version"` // shown in the status bar
	CSRF    string `json:"csrf,omitempty"`
}

func (s *Server) stateFor(sess *auth.Session) stateJSON {
	st := stateJSON{Mode: "network", Build: s.build, Version: s.cfg.Version}
	if s.cfg.Link != nil {
		st.Mode = "local"
	}
	if sess != nil {
		st.Ready, st.CSRF = true, sess.CSRF
	}
	return st
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	sess, ok := s.session(r)
	if b, known := auth.BrowserFromRequest(r); ok && known {
		auth.SetBrowserCookie(w, b, secureCookie(r)) // prolong it
	}
	writeJSON(w, http.StatusOK, s.stateFor(sess))
}

// openLink trusts the browser that brings the token of the link printed at
// startup. Without it, any user of the machine could open the port and use
// the saved connections.
func (s *Server) openLink(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Token string `json:"token"`
	}
	if err := readJSON(w, r, &in); err != nil {
		apiError(w, http.StatusBadRequest, "Malformed request.")
		return
	}
	if s.cfg.Link == nil {
		apiError(w, http.StatusNotFound, "Not available.")
		return
	}
	if sess, ok := s.session(r); ok { // the link opened again in the same browser
		writeJSON(w, http.StatusOK, s.stateFor(sess))
		return
	}
	b, ok := auth.NewBrowserAt(r)
	if !ok { // before the link is used up
		apiError(w, http.StatusBadRequest, errOldPage)
		return
	}
	if !s.cfg.Link.Use(in.Token) {
		s.log.Warn("wrong or used open link", "remote", clientIP(r))
		apiError(w, http.StatusForbidden, "This link has already been used or is not valid.")
		return
	}
	if err := s.cfg.Store.TrustBrowser(b.ID); err != nil {
		s.log.Error("trust browser", "err", err)
		apiError(w, http.StatusInternalServerError, "Cannot save the browser.")
		return
	}
	auth.SetBrowserCookie(w, b, secureCookie(r))
	writeJSON(w, http.StatusOK, s.stateFor(s.cfg.Sessions.Local(b.ID, auth.LocalOwner)))
}

const errOldPage = "This page is of an older version. Reload it."

// logout ends a network session. The browser keeps its saved connections.
func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if s.cfg.Link != nil {
		apiError(w, http.StatusNotFound, "Not available.")
		return
	}
	if _, tok, ok := s.cfg.Sessions.FromRequest(r); ok {
		s.cfg.Sessions.Delete(tok)
	}
	auth.ClearCookie(w, secureCookie(r))
	writeJSON(w, http.StatusOK, s.stateFor(nil))
}

// ---- WebSocket ----

// maxScript is the largest message from the browser, which checks it before
// sending (maxScript in tab.js): a larger one ends the socket, and with it
// the sessions of all tabs.
const maxScript = 64 << 20

func (s *Server) query(w http.ResponseWriter, r *http.Request) {
	sess := sessionFrom(r)
	conn, err := upgrade(w, r)
	if err != nil {
		s.log.Info("websocket upgrade refused", "err", err, "remote", clientIP(r))
		return
	}
	conn.MaxMessage = maxScript
	ctx, cancel := context.WithCancel(sess.Context())
	defer cancel()
	stop := context.AfterFunc(s.ctx, cancel)
	defer stop()
	// Logout or shutdown closes the socket, which unblocks the reader.
	closeOnDone := context.AfterFunc(ctx, func() { conn.Close(1001, "session ended") })
	defer closeOnDone()

	q := &querySocket{conn: conn, srv: s, sess: sess, ip: clientIP(r), log: s.log, tabs: map[string]*tab{}, oe: map[string]*oeConn{}, oeSem: make(chan struct{}, 4), nmSem: make(chan struct{}, 2)}
	q.serve(ctx)
	conn.Close(1001, "")
}

// ---- middleware ----

func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self' 'wasm-unsafe-eval'; style-src 'self'; img-src 'self' data:; connect-src 'self'; frame-ancestors 'none'; base-uri 'none'; form-action 'self'")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Cache-Control", "no-cache")
		// No Strict-Transport-Security: it holds for the whole host name, and
		// other programs on it may have no HTTPS.
		next.ServeHTTP(w, r)
	})
}

func recoverer(log *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if v := recover(); v != nil {
				if v == http.ErrAbortHandler {
					panic(v)
				}
				log.Error("panic in handler", "panic", v, "path", r.URL.Path)
				http.Error(w, "internal error", http.StatusInternalServerError)
			}
		}()
		next.ServeHTTP(w, r)
	})
}

// sweepSessions removes expired sessions until ctx ends.
func (s *Server) SweepSessions(ctx context.Context) {
	t := time.NewTicker(5 * time.Minute)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			s.cfg.Sessions.Sweep()
			s.cfg.Limiter.Sweep()
		}
	}
}
