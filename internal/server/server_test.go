package server

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"godbmanager/internal/auth"
	"godbmanager/internal/engine"
	"godbmanager/internal/history"
	"godbmanager/internal/store"
)

type fakeEngine struct{}

func (fakeEngine) Name() string { return "mssql" }
func (fakeEngine) Open(ctx context.Context, p engine.Profile) (engine.Server, error) {
	if p.Password != goodPassword {
		return nil, fmt.Errorf("%w for %s", engine.ErrLoginRefused, p.Login)
	}
	return fakeServer{}, nil
}

type fakeServer struct{ engine.Server }

func (fakeServer) Info(context.Context) (engine.ServerInfo, error) {
	return engine.ServerInfo{ServerName: "SQL01"}, nil
}
func (fakeServer) Close() error { return nil }

type client struct {
	t    *testing.T
	base string
	hc   *http.Client
	csrf string
	page string // the key in localStorage
}

const goodPassword = "Good-1"

// newTestServer starts a server in local mode, or in network mode with sql01
// as the only allowed server. link gets the current open token.
func newTestServer(t *testing.T, local bool) (c *client, link *string) {
	t.Helper()
	st, err := store.Open(t.TempDir(), "")
	if err != nil {
		t.Fatal(err)
	}
	link = new(string)
	cfg := Config{Store: st, History: history.New(t.TempDir()), Sessions: auth.NewSessions(), Limiter: auth.NewLimiter(),
		Engines: engine.NewRegistry(fakeEngine{}), Static: fstest.MapFS{"index.html": {Data: []byte("<html>")}},
		Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if local {
		cfg.Link = auth.NewOpenLink(func(tok string) { *link = tok })
	} else if cfg.Allowed, err = ParseAllowList("sql01", fakeEngine{}); err != nil {
		t.Fatal(err)
	}
	ts := httptest.NewServer(New(context.Background(), cfg).Handler())
	t.Cleanup(ts.Close)
	return newClient(t, ts.URL), link
}

func newPage() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func newClient(t *testing.T, base string) *client {
	jar, _ := cookiejar.New(nil)
	return &client{t: t, base: base, hc: &http.Client{Jar: jar}, page: newPage()}
}

func (c *client) do(method, path string, body any, origin bool) (int, map[string]any) {
	c.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, c.base+path, rd)
	if origin {
		req.Header.Set("Origin", c.base)
	}
	if c.page != "" {
		req.Header.Set("X-Page-Key", c.page)
	}
	if c.csrf != "" {
		req.Header.Set("X-CSRF-Token", c.csrf)
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	var out map[string]any
	if len(raw) > 0 && raw[0] == '{' {
		json.Unmarshal(raw, &out)
	} else if len(raw) > 0 && raw[0] == '[' {
		var arr []any
		json.Unmarshal(raw, &arr)
		out = map[string]any{"list": arr, "raw": string(raw)}
	}
	if out == nil {
		out = map[string]any{}
	}
	out["_raw"] = string(raw)
	return resp.StatusCode, out
}

func login(password string, extra ...any) map[string]any {
	m := map[string]any{"server": "sql01", "login": "app", "password": password, "rememberPassword": true}
	for i := 0; i+1 < len(extra); i += 2 {
		m[extra[i].(string)] = extra[i+1]
	}
	return m
}

func (c *client) csrfFrom(st any) { c.csrf, _ = st.(map[string]any)["csrf"].(string) }

func TestLocalMode(t *testing.T) {
	c, link := newTestServer(t, true)
	if _, st := c.do("GET", "/api/state", nil, false); st["mode"] != "local" || st["ready"] != false {
		t.Fatalf("unknown browser: %v", st)
	}
	// Another user of the machine reaches nothing, not even Connect.
	for _, x := range [][2]string{{"GET", "/api/profiles"}, {"POST", "/api/connect"}, {"POST", "/api/connection-test"}, {"DELETE", "/api/profiles/x"}, {"GET", "/ws/query"}} {
		if code, _ := c.do(x[0], x[1], login(goodPassword), true); code != 401 {
			t.Errorf("%s %s without the link -> %d", x[0], x[1], code)
		}
	}
	first := *link
	if code, _ := c.do("POST", "/api/open", map[string]string{"token": "bad"}, true); code != 403 {
		t.Fatalf("wrong link -> %d", code)
	}
	code, st := c.do("POST", "/api/open", map[string]string{"token": first}, true)
	if code != 200 || st["ready"] != true || st["csrf"] == "" {
		t.Fatalf("link -> %d %v", code, st)
	}
	other := newClient(t, c.base)
	if code, _ := other.do("POST", "/api/open", map[string]string{"token": first}, true); code != 403 {
		t.Fatalf("used link -> %d", code)
	}

	// Writes need the CSRF token and the same origin.
	if code, _ := c.do("POST", "/api/connect", login(goodPassword), true); code != 403 {
		t.Fatalf("no csrf -> %d", code)
	}
	c.csrfFrom(map[string]any(st))
	if code, _ := c.do("POST", "/api/connect", login(goodPassword), false); code != 403 {
		t.Fatalf("no origin -> %d", code)
	}
	if code, _ := c.do("POST", "/api/connect", login(goodPassword, "engine", "redis"), true); code != 400 {
		t.Fatalf("unknown engine -> %d", code)
	}

	// A failed connection is not saved; a good one is, without leaking.
	if _, r := c.do("POST", "/api/connect", login("bad"), true); r["ok"] != false {
		t.Fatalf("bad password: %v", r)
	}
	if _, l := c.do("GET", "/api/profiles", nil, false); len(l["list"].([]any)) != 0 {
		t.Fatal("failed connection saved")
	}
	_, r := c.do("POST", "/api/connect", login(goodPassword), true)
	if r["ok"] != true || strings.Contains(r["_raw"].(string), goodPassword) {
		t.Fatalf("connect: %v", r)
	}
	id := r["profile"].(map[string]any)["id"]
	_, l := c.do("GET", "/api/profiles", nil, false)
	if raw := l["_raw"].(string); strings.Contains(raw, goodPassword) || strings.Contains(raw, "secret") {
		t.Fatalf("profile list leaks the password: %s", raw)
	}
	// null uses the saved password, and updates the same connection.
	if _, r = c.do("POST", "/api/connect", login("", "password", nil, "profileId", id), true); r["ok"] != true {
		t.Fatalf("saved password: %v", r)
	}
	if _, l = c.do("GET", "/api/profiles", nil, false); len(l["list"].([]any)) != 1 {
		t.Fatalf("connection duplicated: %v", l)
	}

	// A second browser of the same user sees the same connections.
	_, st = other.do("POST", "/api/open", map[string]string{"token": *link}, true)
	if _, l = other.do("GET", "/api/profiles", nil, false); st["ready"] != true || len(l["list"].([]any)) != 1 {
		t.Fatalf("second browser: %v %v", st, l)
	}
}

func TestNetworkMode(t *testing.T) {
	c, _ := newTestServer(t, false)
	if _, st := c.do("GET", "/api/state", nil, false); st["mode"] != "network" || st["ready"] != false {
		t.Fatalf("initial state: %v", st)
	}
	if code, _ := c.do("GET", "/ws/query", nil, false); code != 401 {
		t.Fatalf("websocket before connecting -> %d", code)
	}
	if code, _ := c.do("POST", "/api/open", map[string]string{"token": ""}, true); code != 404 {
		t.Fatalf("open link in network mode -> %d", code)
	}
	// Servers not on the list are never dialed.
	if _, r := c.do("POST", "/api/connection-test", login(goodPassword, "server", "sql02"), true); r["ok"] != false || !strings.Contains(r["error"].(string), "not on the list") {
		t.Fatalf("server not allowed: %v", r)
	}
	if _, r := c.do("POST", "/api/connection-test", login(goodPassword), true); r["ok"] != true {
		t.Fatalf("test: %v", r)
	}
	if _, st := c.do("GET", "/api/state", nil, false); st["ready"] != false {
		t.Fatal("Test Connection must not start a session")
	}
	_, r := c.do("POST", "/api/connect", login(goodPassword), true)
	if r["ok"] != true {
		t.Fatalf("connect: %v", r)
	}
	c.csrfFrom(r["state"])
	id := r["profile"].(map[string]any)["id"]
	if _, st := c.do("GET", "/api/state", nil, false); st["ready"] != true {
		t.Fatal("no session after connecting")
	}

	// Another browser sees and uses nothing of it.
	other := newClient(t, c.base)
	if _, l := other.do("GET", "/api/profiles", nil, false); len(l["list"].([]any)) != 0 {
		t.Fatal("another browser lists the connection")
	}
	if code, _ := other.do("POST", "/api/connect", login("", "password", nil, "profileId", id), true); code != 404 {
		t.Fatalf("another browser uses the saved password -> %d", code)
	}

	// After logout the browser still has its connection and gets back in with it.
	if code, _ := c.do("POST", "/api/logout", nil, true); code != 200 {
		t.Fatalf("logout -> %d", code)
	}
	c.csrf = ""
	if code, _ := c.do("GET", "/ws/query", nil, false); code != 401 {
		t.Fatalf("websocket after logout -> %d", code)
	}
	if _, r = c.do("POST", "/api/connect", login("", "password", nil, "profileId", id), true); r["ok"] != true {
		t.Fatalf("reconnect with the saved password: %v", r)
	}
}

// Any program on the computer gets the cookies, and can plant its own. They
// are of no use without the key of the page.
func TestCookiesAreNotEnough(t *testing.T) {
	for _, local := range []bool{true, false} {
		c, link := newTestServer(t, local)
		page := c.page
		if c.page = ""; local {
			if code, _ := c.do("POST", "/api/open", map[string]string{"token": *link}, true); code != 400 {
				t.Errorf("link without the key of the page -> %d", code)
			}
			c.page = page
			if code, _ := c.do("POST", "/api/open", map[string]string{"token": *link}, true); code != 200 {
				t.Fatal(code)
			}
		} else {
			if code, _ := c.do("POST", "/api/connect", login(goodPassword), true); code != 400 {
				t.Errorf("connect without the key of the page -> %d", code)
			}
			c.page = page
			if _, r := c.do("POST", "/api/connect", login(goodPassword), true); r["ok"] != true {
				t.Fatal(r)
			}
		}
		for _, key := range []string{"", newPage(), page} {
			c.page = key
			_, st := c.do("GET", "/api/state", nil, false)
			code, _ := c.do("GET", "/api/history", nil, false)
			if mine := key == page; (st["ready"] == true) != mine || (st["csrf"] != nil) != mine || (code == 200) != mine {
				t.Errorf("local %v, key %q: %v, history %d", local, key, st, code)
			}
			if _, l := c.do("GET", "/api/profiles", nil, false); key != page && l["list"] != nil && len(l["list"].([]any)) != 0 {
				t.Errorf("another page sees the connections: %v", l)
			}
		}
	}
}

func TestNetworkModeLimitsGuessing(t *testing.T) {
	c, _ := newTestServer(t, false)
	for i := 0; i < 5; i++ {
		path := "/api/connect"
		if i%2 == 0 {
			path = "/api/connection-test"
		}
		if _, r := c.do("POST", path, login("nope"), true); !strings.Contains(r["error"].(string), "refused") {
			t.Fatalf("attempt %d: %v", i, r)
		}
	}
	if _, r := c.do("POST", "/api/connect", login(goodPassword, "login", "APP"), true); r["ok"] != false || !strings.Contains(r["error"].(string), "Too many") {
		t.Fatalf("6th attempt: %v", r)
	}
}

// Each user of a shared server sees only their own history.
func TestHistory(t *testing.T) {
	a, _ := newTestServer(t, false)
	if code, _ := a.do("GET", "/api/history", nil, false); code != 401 {
		t.Fatal("history before a connection:", code)
	}
	b := newClient(t, a.base)
	for _, c := range []*client{a, b} {
		code, out := c.do("POST", "/api/connect", login(goodPassword), true)
		if code != 200 || out["ok"] != true {
			t.Fatal(code, out)
		}
		c.csrfFrom(out["state"])
	}
	big := strings.Repeat("SELECT 1\n", 200_000) // over the limit of the other calls
	if code, out := a.do("POST", "/api/history", map[string]any{"sql": big, "database": "Sales"}, true); code != 204 {
		t.Fatal(code, out)
	}
	_, out := a.do("GET", "/api/history?q=sales", nil, false)
	list, _ := out["entries"].([]any)
	if len(list) != 1 {
		t.Fatal(out)
	}
	id := list[0].(map[string]any)["id"].(string)
	if _, out := a.do("GET", "/api/history/"+id, nil, false); out["sql"] != big || out["state"] != "closed" {
		t.Error("the text is not whole")
	}
	if _, out := b.do("GET", "/api/history", nil, false); len(out["entries"].([]any)) != 0 {
		t.Error("another user sees it", out)
	}
	if code, _ := b.do("GET", "/api/history/"+id, nil, false); code != 404 {
		t.Error("another user reads it", code)
	}
	if code, _ := b.do("DELETE", "/api/history", nil, true); code != 204 {
		t.Error(code)
	}
	if _, out := a.do("GET", "/api/history", nil, false); len(out["entries"].([]any)) != 1 {
		t.Error("deleted by another user")
	}
	if code, _ := a.do("DELETE", "/api/history", nil, true); code != 204 {
		t.Error(code)
	}
	if _, out := a.do("GET", "/api/history", nil, false); len(out["entries"].([]any)) != 0 {
		t.Error("not deleted")
	}
}

// Another server or login makes another connection; other settings stay with
// the one that was edited.
func TestEditedConnection(t *testing.T) {
	c, link := newTestServer(t, true)
	_, st := c.do("POST", "/api/open", map[string]string{"token": *link}, true)
	c.csrfFrom(st)
	_, r := c.do("POST", "/api/connect", login(goodPassword), true)
	first := r["profile"].(map[string]any)["id"]
	saved := func(extra ...any) any {
		t.Helper()
		_, r := c.do("POST", "/api/connect", login("", append([]any{"password", nil, "profileId", first}, extra...)...), true)
		if r["ok"] != true {
			t.Fatalf("connect with %v: %v", extra, r)
		}
		return r["profile"].(map[string]any)["id"]
	}
	if id := saved("database", "tempdb", "environment", "prod"); id != first {
		t.Errorf("another database made a new connection")
	}
	for _, other := range [][]any{{"login", "other"}, {"server", "sql02"}} {
		// The saved password is not for them; a typed one is.
		if _, r := c.do("POST", "/api/connection-test", login("", append([]any{"password", nil, "profileId", first}, other...)...), true); r["ok"] != false {
			t.Errorf("%v got the saved password", other)
		}
		_, r := c.do("POST", "/api/connect", login(goodPassword, append([]any{"profileId", first}, other...)...), true)
		if r["ok"] != true || r["profile"].(map[string]any)["id"] == first {
			t.Errorf("%v is the same connection: %v", other, r)
		}
	}
	if _, l := c.do("GET", "/api/profiles", nil, false); len(l["list"].([]any)) != 3 {
		t.Errorf("connections: %s", l["_raw"])
	}
}

// A pool serves new tabs only while the connection is as it was opened.
func TestPoolFollowsTheConnection(t *testing.T) {
	p := store.Profile{Engine: "mssql", Server: "sql01", Login: "app"}
	pw, other := "a", "b"
	e := &poolEntry{made: madeFrom(p, "saved")}
	if !e.serves(madeFrom(p, "saved"), nil) || e.serves(madeFrom(p, "new"), nil) || e.serves(madeFrom(p, "saved"), &pw) {
		t.Error("saved password")
	}
	q := p
	q.Database = "tempdb"
	if e.serves(madeFrom(q, "saved"), nil) {
		t.Error("another database")
	}
	q = p
	q.Name, q.Environment = "x", "prod"
	if !e.serves(madeFrom(q, "saved"), nil) {
		t.Error("a new name needs no new pool")
	}
	sum := sha256.Sum256([]byte(pw))
	e = &poolEntry{made: madeFrom(p, ""), password: sum[:]}
	if !e.serves(madeFrom(p, ""), &pw) || e.serves(madeFrom(p, ""), &other) {
		t.Error("typed password")
	}
}

// A client that sends its request a byte at a time is not waited for.
func TestSlowBody(t *testing.T) {
	old := bodyTime
	bodyTime = 100 * time.Millisecond
	defer func() { bodyTime = old }()
	c, _ := newTestServer(t, true)
	body, w := io.Pipe()
	defer w.Close()
	go w.Write([]byte("{"))
	req, _ := http.NewRequest("POST", c.base+"/api/open", body)
	req.Header.Set("Origin", c.base)
	start := time.Now()
	if resp, err := c.hc.Do(req); err == nil {
		resp.Body.Close()
	}
	if d := time.Since(start); d > 3*time.Second {
		t.Errorf("waited %v", d)
	}
}
