package server

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"io/fs"
	"net/http"
	"path"
	"strings"
	"sync"
	"time"
)

// modTime is zero: embedded files have none, the ETag does the work.
var modTime time.Time

// buildID names this build of the application: its version and a hash of
// the frontend, so two builds of the same version differ too.
func buildID(version string, fsys fs.FS) string {
	sum := sha256.New()
	fs.WalkDir(fsys, ".", func(name string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		b, err := fs.ReadFile(fsys, name)
		if err == nil {
			io.WriteString(sum, name+"\x00")
			sum.Write(b)
		}
		return err
	})
	return version + "-" + hex.EncodeToString(sum.Sum(nil)[:6])
}

// static serves the embedded frontend. Every file gets an ETag from its
// content, so the browser revalidates (Cache-Control: no-cache) and gets a
// 304 instead of the file again. A file stored only as NAME.gz (the 2 MB
// lexer WASM) is sent compressed, or unpacked for a client without gzip.
type static struct {
	fsys  fs.FS
	files http.Handler
	mu    sync.Mutex
	etags map[string]string
}

func newStatic(fsys fs.FS) *static {
	return &static{fsys: fsys, files: http.FileServerFS(fsys), etags: map[string]string{}}
}

func (s *static) etag(name string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if e, ok := s.etags[name]; ok {
		return e
	}
	b, err := fs.ReadFile(s.fsys, name)
	if err != nil {
		return "" // not kept: anyone can ask for any number of names
	}
	sum := sha256.Sum256(b)
	e := `"` + hex.EncodeToString(sum[:12]) + `"`
	s.etags[name] = e
	return e
}

func (s *static) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(path.Clean("/"+r.URL.Path), "/")
	if name == "" {
		name = "index.html"
	}
	if _, err := fs.Stat(s.fsys, name); err != nil && !strings.HasSuffix(name, ".gz") {
		if e := s.etag(name + ".gz"); e != "" {
			s.serveGzip(w, r, name, e)
			return
		}
	}
	if e := s.etag(name); e != "" {
		w.Header().Set("ETag", e)
	}
	s.files.ServeHTTP(w, r)
}

func (s *static) serveGzip(w http.ResponseWriter, r *http.Request, name, etag string) {
	b, err := fs.ReadFile(s.fsys, name+".gz")
	if err != nil {
		http.NotFound(w, r)
		return
	}
	h := w.Header()
	h.Set("Vary", "Accept-Encoding")
	if t := mimeType(name); t != "" {
		h.Set("Content-Type", t)
	}
	if strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		h.Set("ETag", etag)
		h.Set("Content-Encoding", "gzip")
		http.ServeContent(w, r, "", modTime, bytes.NewReader(b))
		return
	}
	zr, err := gzip.NewReader(bytes.NewReader(b))
	if err != nil {
		http.Error(w, "corrupt asset", http.StatusInternalServerError)
		return
	}
	plain, err := io.ReadAll(zr)
	if err != nil {
		http.Error(w, "corrupt asset", http.StatusInternalServerError)
		return
	}
	h.Set("ETag", strings.TrimSuffix(etag, `"`)+`-id"`)
	http.ServeContent(w, r, "", modTime, bytes.NewReader(plain))
}

func mimeType(name string) string {
	switch path.Ext(name) {
	case ".wasm":
		return "application/wasm"
	case ".js":
		return "text/javascript; charset=utf-8"
	}
	return ""
}
