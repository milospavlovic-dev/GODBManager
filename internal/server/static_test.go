package server

import (
	"bytes"
	"compress/gzip"
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"
)

func TestStaticETagAndGzip(t *testing.T) {
	var gz bytes.Buffer
	zw := gzip.NewWriter(&gz)
	zw.Write([]byte("\x00asm-payload"))
	zw.Close()
	h := newStatic(fstest.MapFS{
		"index.html":        {Data: []byte("<!doctype html>")},
		"js/app.js":         {Data: []byte("export {}")},
		"wasm/tsql.wasm.gz": {Data: gz.Bytes()},
	})
	get := func(path string, hdr ...string) *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", path, nil)
		for i := 0; i+1 < len(hdr); i += 2 {
			r.Header.Set(hdr[i], hdr[i+1])
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w
	}

	w := get("/js/app.js")
	etag := w.Header().Get("ETag")
	if w.Code != 200 || etag == "" {
		t.Fatalf("app.js: %d etag %q", w.Code, etag)
	}
	if w := get("/js/app.js", "If-None-Match", etag); w.Code != http.StatusNotModified {
		t.Fatalf("revalidate: %d", w.Code)
	}

	w = get("/wasm/tsql.wasm", "Accept-Encoding", "gzip, br")
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Content-Type") != "application/wasm" || !bytes.Equal(w.Body.Bytes(), gz.Bytes()) {
		t.Fatalf("gzip wasm: %d %v", w.Code, w.Header())
	}
	if w2 := get("/wasm/tsql.wasm", "Accept-Encoding", "gzip", "If-None-Match", w.Header().Get("ETag")); w2.Code != http.StatusNotModified {
		t.Fatalf("wasm revalidate: %d", w2.Code)
	}
	w = get("/wasm/tsql.wasm")
	if w.Code != 200 || w.Header().Get("Content-Encoding") != "" || w.Body.String() != "\x00asm-payload" {
		t.Fatalf("plain wasm: %d %q", w.Code, w.Body.String())
	}
	if w := get("/wasm/nothing.wasm"); w.Code != 404 {
		t.Fatalf("missing: %d", w.Code)
	}
	if w := get("/"); w.Code != 200 || w.Header().Get("ETag") == "" {
		t.Fatalf("index: %d %v", w.Code, w.Header())
	}
}

func TestBuildIDChangesWithTheFrontend(t *testing.T) {
	a := fstest.MapFS{"index.html": {Data: []byte("1")}}
	b := fstest.MapFS{"index.html": {Data: []byte("2")}}
	if buildID("v1", a) != buildID("v1", a) || buildID("v1", a) == buildID("v1", b) || buildID("v1", a) == buildID("v2", a) {
		t.Fatal("build id must follow the version and the files")
	}
}
