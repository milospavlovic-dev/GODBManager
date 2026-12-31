package auth

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestSessionLifecycle(t *testing.T) {
	m := NewSessions()
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	tok, s := m.Create(Owner{ID: "u1"})
	tok2, _ := m.Create(Owner{ID: "u1"})
	if tok == tok2 || len(tok) < 40 {
		t.Fatal("tokens must be unique and long")
	}
	if got, ok := m.Get(tok); !ok || got != s {
		t.Fatal("session not found")
	}
	now = now.Add(7 * time.Hour)
	if _, ok := m.Get(tok); !ok {
		t.Fatal("expired too early")
	}
	now = now.Add(9 * time.Hour) // idle > 8h since last Get
	if _, ok := m.Get(tok); ok {
		t.Fatal("idle session still valid")
	}
	if s.Context().Err() == nil {
		t.Fatal("expired session context not cancelled")
	}
	m.Delete(tok2)
	if _, ok := m.Get(tok2); ok {
		t.Fatal("deleted session still valid")
	}
}

func TestAbsoluteTimeout(t *testing.T) {
	m := NewSessions()
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	tok, _ := m.Create(Owner{ID: "u"})
	for i := 0; i < 30; i++ { // active every 6h for a week+
		now = now.Add(6 * time.Hour)
		m.Get(tok)
	}
	if _, ok := m.Get(tok); ok {
		t.Fatal("session outlived the absolute timeout")
	}
}

func TestCSRF(t *testing.T) {
	_, s := NewSessions().Create(Owner{ID: "u"})
	r := httptest.NewRequest("POST", "/", nil)
	if CheckCSRF(r, s) {
		t.Fatal("missing token accepted")
	}
	r.Header.Set("X-CSRF-Token", "nope")
	if CheckCSRF(r, s) {
		t.Fatal("wrong token accepted")
	}
	r.Header.Set("X-CSRF-Token", s.CSRF)
	if !CheckCSRF(r, s) {
		t.Fatal("right token refused")
	}
}

func TestLocalSession(t *testing.T) {
	m := NewSessions()
	now := time.Unix(1_800_000_000, 0)
	m.now = func() time.Time { return now }
	s := m.Local("b1", LocalOwner)
	if m.Local("b1", LocalOwner) != s || m.Local("b2", LocalOwner) == s {
		t.Fatal("a local session belongs to one browser")
	}
	now = now.Add(30 * 24 * time.Hour)
	m.Sweep()
	if s.Context().Err() != nil || m.Local("b1", LocalOwner) != s {
		t.Fatal("local session expired")
	}
}

func browserRequest(host, page string, cookies ...*http.Cookie) *http.Request {
	r := httptest.NewRequest("GET", "/", nil)
	r.Host = host
	r.Header.Set("X-Page-Key", page)
	for _, c := range cookies {
		r.AddCookie(c)
	}
	return r
}

func TestBrowserKeys(t *testing.T) {
	const host = "127.0.0.1:7080"
	page := token()
	if _, ok := NewBrowserAt(browserRequest(host, "")); ok {
		t.Error("a browser without the key of the page")
	}
	b, ok := NewBrowserAt(browserRequest(host, page))
	if !ok {
		t.Fatal("no browser")
	}
	w := httptest.NewRecorder()
	SetBrowserCookie(w, b, true)
	c := w.Result().Cookies()[0]
	if !c.HttpOnly || !c.Secure || c.MaxAge <= 0 || c.Name != BrowserCookie+"_7080" {
		t.Fatalf("cookie: %+v", c)
	}
	got, ok := BrowserFromRequest(browserRequest(host, page, c))
	if !ok || got.ID != b.ID || string(got.Owner().Key) != string(b.key) {
		t.Fatal("browser not recognized by its keys")
	}
	r := browserRequest(host, "", c)
	r.Header.Set("Sec-WebSocket-Protocol", "godbm, key."+page)
	if got, ok := BrowserFromRequest(r); !ok || got.ID != b.ID {
		t.Error("not recognized in a WebSocket")
	}
	if got, ok := BrowserFromRequest(browserRequest(host, token(), c)); ok && got.ID == b.ID {
		t.Error("the cookie is enough")
	}
	for name, r := range map[string]*http.Request{
		"no page key": browserRequest(host, "", c), "short page key": browserRequest(host, "c2hvcnQ", c), "another port": browserRequest("127.0.0.1:7090", page, c),
		"short cookie": browserRequest(host, page, &http.Cookie{Name: c.Name, Value: "c2hvcnQ"})} {
		if _, ok := BrowserFromRequest(r); ok {
			t.Error("accepted:", name)
		}
	}
}

func TestOpenLinkWorksOnce(t *testing.T) {
	var last string
	l := NewOpenLink(func(s string) { last = s })
	first := last
	if l.Use("") || l.Use("nope") || !l.Use(first) || l.Use(first) {
		t.Fatal("the link must work exactly once")
	}
	if last == first || !l.Use(last) {
		t.Fatal("no new link after use")
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter()
	now := time.Unix(1_800_000_000, 0)
	l.now = func() time.Time { return now }
	try := func(ip, login string, refused bool) bool {
		done, ok := l.Begin(ip, login)
		if ok {
			done(refused)
		}
		return ok
	}
	for i := 0; i < 5; i++ {
		if !try("1.2.3.4", "sa", true) {
			t.Fatalf("blocked after %d failures", i)
		}
	}
	if try("1.2.3.4", "sa", true) {
		t.Fatal("6th attempt allowed")
	}
	if !try("1.2.3.4", "other", false) || !try("5.6.7.8", "sa", false) {
		t.Fatal("another login or address blocked")
	}
	now = now.Add(16 * time.Minute)
	l.Sweep()
	if len(l.fails) != 0 || !try("1.2.3.4", "sa", false) {
		t.Fatal("still blocked after the window")
	}
}

func TestLimiterCountsParallelAttempts(t *testing.T) {
	l := NewLimiter()
	n := 0
	for i := 0; i < 50; i++ {
		if _, ok := l.Begin("1.2.3.4", "sa"); ok {
			n++
		}
	}
	if n != l.MaxLogin {
		t.Fatalf("%d parallel attempts allowed, want %d", n, l.MaxLogin)
	}
}
