package auth

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"
)

// BrowserCookie, with the port, holds a random key. It outlives sessions.
const BrowserCookie = "godbm_browser"

// browserMaxAge is the longest cookie lifetime browsers accept.
const browserMaxAge = 400 * 24 * time.Hour

// Owner is whose saved connections a session may use.
type Owner struct {
	ID string
	// Key takes part in the encryption of saved passwords when set, so the
	// data directory alone cannot decrypt them (network mode).
	Key []byte
}

// LocalOwner owns the connections in local mode, whatever the browser.
var LocalOwner = Owner{ID: "local"}

// Browser is one browser, known by two keys: one in its cookie, and one that
// the page keeps in localStorage. Browsers send a cookie to all ports of a
// host, so any program on this computer can read or plant it; localStorage
// belongs to one port, but scripts can read it. The server stores only ID,
// which is a hash of both.
type Browser struct {
	ID     string
	cookie string // the name of its cookie
	value  []byte // of its cookie
	key    []byte // of both
}

const keySize = 32

// NewBrowserAt creates a browser for the page that sent the request; false
// when the page did not send its key.
func NewBrowserAt(r *http.Request) (Browser, bool) {
	page, ok := pageKey(r)
	if !ok {
		return Browser{}, false
	}
	return browserFrom(cookieAt(r), randomBytes(keySize), page), true
}

// cookieAt has the port in the name, or two GODBManagers on one computer
// would overwrite each other's.
func cookieAt(r *http.Request) string {
	if _, port, err := net.SplitHostPort(r.Host); err == nil && port != "" {
		return BrowserCookie + "_" + port
	}
	return BrowserCookie
}

// pageKey is the key from localStorage. A page cannot set headers of a
// WebSocket, so there it comes as one of the protocols.
func pageKey(r *http.Request) ([]byte, bool) {
	text := r.Header.Get("X-Page-Key")
	for _, v := range r.Header.Values("Sec-WebSocket-Protocol") {
		for p := range strings.SplitSeq(v, ",") {
			if k, ok := strings.CutPrefix(strings.TrimSpace(p), "key."); ok {
				text = k
			}
		}
	}
	key, err := base64.RawURLEncoding.DecodeString(text)
	return key, err == nil && len(key) == keySize
}

func browserFrom(cookie string, value, page []byte) Browser {
	both := append(append([]byte{}, value...), page...)
	key := sha256.Sum256(append([]byte("godbm-browser-key\x00"), both...))
	id := sha256.Sum256(append([]byte("godbm-browser-id\x00"), both...))
	return Browser{ID: hex.EncodeToString(id[:]), cookie: cookie, value: value, key: key[:]}
}

// Owner returns the owner of the browser's own connections (network mode).
func (b Browser) Owner() Owner { return Owner{ID: "browser:" + b.ID, Key: b.key} }

// BrowserFromRequest reads both keys of the browser.
func BrowserFromRequest(r *http.Request) (Browser, bool) {
	name := cookieAt(r)
	c, err := r.Cookie(name)
	if err != nil {
		return Browser{}, false
	}
	value, err := base64.RawURLEncoding.DecodeString(c.Value)
	page, ok := pageKey(r)
	if err != nil || len(value) != keySize || !ok {
		return Browser{}, false
	}
	return browserFrom(name, value, page), true
}

// SetBrowserCookie writes (or prolongs) the browser key cookie.
func SetBrowserCookie(w http.ResponseWriter, b Browser, secure bool) {
	http.SetCookie(w, &http.Cookie{Name: b.cookie, Value: base64.RawURLEncoding.EncodeToString(b.value), Path: "/",
		MaxAge: int(browserMaxAge / time.Second), HttpOnly: true, Secure: secure, SameSite: http.SameSiteStrictMode})
}

// OpenLink is the one-time token of the link that lets a browser in (local
// mode). Using it issues the next one.
type OpenLink struct {
	mu     sync.Mutex
	token  string
	notify func(token string)
}

// NewOpenLink creates a token; notify gets it and every later one.
func NewOpenLink(notify func(token string)) *OpenLink {
	l := &OpenLink{token: token(), notify: notify}
	notify(l.token)
	return l
}

// Use reports whether t is the current token and replaces it if so.
func (l *OpenLink) Use(t string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if subtle.ConstantTimeCompare([]byte(t), []byte(l.token)) != 1 {
		return false
	}
	l.token = token()
	l.notify(l.token)
	return true
}
