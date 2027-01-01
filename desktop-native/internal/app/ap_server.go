package app

// A loopback file server for the panel's web pages: the bundled pdf.js,
// mammoth and mermaid, the preview pages themselves, and the workspace
// file bytes, proxied from the Alma server with their ranges (so media
// seek and pdf.js fetches same-origin). Every path sits under a random
// token, so other local pages cannot read through it.

import (
	"crypto/rand"
	"crypto/sha1"
	"encoding/hex"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

const (
	apMaxPages = 64
	apMaxDirs  = 128
)

type apServer struct {
	base     string // http://127.0.0.1:port/<token>
	mu       sync.Mutex
	seq      uint64
	pages    map[string]string
	pageUsed map[string]uint64
	dirs     map[string]apDir // /d/<id>/…: a folder outside the workspace (apServer.absPageURL)
	dirUsed  map[string]uint64
	client   func() *api.Client
	// clientFor is the client whose server u is on: this computer's
	// (client), or a remote herdr pane's (artState.hdClients); nil: none.
	clientFor func(u string) *api.Client
}

var (
	apSrvMu sync.Mutex
	apSrv   *apServer
)

func apSrvNow() *apServer {
	apSrvMu.Lock()
	defer apSrvMu.Unlock()
	return apSrv
}

// apServe starts the server on first use; nil when it cannot listen.
func (a *App) apServe() *apServer {
	apSrvMu.Lock()
	defer apSrvMu.Unlock()
	if apSrv != nil {
		return apSrv
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil
	}
	var tok [16]byte
	_, _ = rand.Read(tok[:])
	s := &apServer{
		base:     "http://" + ln.Addr().String() + "/" + hex.EncodeToString(tok[:]),
		pages:    map[string]string{},
		pageUsed: map[string]uint64{},
		dirs:     map[string]apDir{},
		dirUsed:  map[string]uint64{},
	}
	s.client = func() *api.Client {
		done := make(chan *api.Client, 1)
		a.update(func() { done <- a.client })
		select {
		case c := <-done:
			return c
		case <-time.After(2 * time.Second):
			return nil
		}
	}
	s.clientFor = func(u string) *api.Client {
		done := make(chan *api.Client, 1)
		a.update(func() { done <- a.apClientFor(u) })
		select {
		case c := <-done:
			return c
		case <-time.After(2 * time.Second):
			return nil
		}
	}
	prefix := strings.TrimPrefix(s.base, "http://"+ln.Addr().String())
	mux := http.NewServeMux()
	mux.HandleFunc(prefix+"/a/", s.asset)
	mux.HandleFunc(prefix+"/p/", s.page)
	mux.HandleFunc(prefix+"/f", s.file)
	mux.HandleFunc(prefix+"/d/", s.dir)
	go func() { _ = http.Serve(ln, mux) }()
	apSrv = s
	return s
}

// clFor is clientFor, or client where there is none (tests).
func (s *apServer) clFor(u string) *api.Client {
	if s.clientFor != nil {
		return s.clientFor(u)
	}
	return s.client()
}

// pageURL keeps doc and returns where it is served.
func (s *apServer) pageURL(doc string) string {
	h := sha1.Sum([]byte(doc))
	id := hex.EncodeToString(h[:8])
	s.mu.Lock()
	if s.pages == nil {
		s.pages = map[string]string{}
	}
	if s.pageUsed == nil {
		s.pageUsed = map[string]uint64{}
	}
	s.seq++
	s.pages[id] = doc
	s.pageUsed[id] = s.seq
	for len(s.pages) > apMaxPages {
		var oldest string
		var oldestUsed uint64
		first := true
		for k := range s.pages {
			if k == id {
				continue
			}
			u := s.pageUsed[k]
			if first || u < oldestUsed {
				oldest, oldestUsed, first = k, u, false
			}
		}
		if first {
			break
		}
		delete(s.pages, oldest)
		delete(s.pageUsed, oldest)
	}
	s.mu.Unlock()
	return s.base + "/p/" + id
}

// fileURL is where the page fetches u (an Alma server URL) from.
func (s *apServer) fileURL(u string) string { return s.base + "/f?u=" + url.QueryEscape(u) }

func (s *apServer) asset(w http.ResponseWriter, r *http.Request) {
	name := r.URL.Path[strings.LastIndex(r.URL.Path, "/a/")+3:]
	b, err := apAssets.ReadFile("ap_assets/" + name)
	if err != nil || strings.Contains(name, "/") {
		http.NotFound(w, r)
		return
	}
	ct := "application/octet-stream"
	switch {
	case strings.HasSuffix(name, ".mjs"), strings.HasSuffix(name, ".js"):
		ct = "text/javascript; charset=utf-8"
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "max-age=86400")
	_, _ = w.Write(b)
}

func (s *apServer) page(w http.ResponseWriter, r *http.Request) {
	id := r.URL.Path[strings.LastIndex(r.URL.Path, "/")+1:]
	s.mu.Lock()
	doc, ok := s.pages[id]
	if ok && s.pageUsed != nil {
		s.seq++
		s.pageUsed[id] = s.seq
	}
	s.mu.Unlock()
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = io.WriteString(w, doc)
}

func (s *apServer) file(w http.ResponseWriter, r *http.Request) {
	u := r.URL.Query().Get("u")
	c := s.clFor(u)
	if c == nil || !strings.HasPrefix(u, c.Base+"/") {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}
	// A preview fetches its file again when it opens again; a cached
	// response would show the file as it was.
	w.Header().Set("Cache-Control", "no-store")
	s.proxy(w, r, c, u, "")
}

// absPageURL is where an HTML file outside the workspace (abs, a path on
// the Alma server's disk) renders, with the files beside and below it
// served from the same folder so its relative CSS, scripts and images
// load (Discord, Lifesign). Nothing above that folder is reachable.
func (s *apServer) absPageURL(abs string) string { return s.absPageURLOn(nil, abs) }

// apDir is a folder absPageURLOn serves, and the base URL of the server
// whose computer it is on ("": this one's).
type apDir struct{ path, base string }

// absPageURLOn is absPageURL for a folder on cl's computer (nil: this
// one's Alma server), as a remote herdr pane's is.
func (s *apServer) absPageURLOn(cl *api.Client, abs string) string {
	norm := strings.ReplaceAll(abs, `\`, "/")
	i := strings.LastIndex(norm, "/")
	dir, name := abs[:i], norm[i+1:]
	base := ""
	if cl != nil {
		base = cl.Base
	}
	h := sha1.Sum([]byte(base + "\x00" + dir))
	if base == "" {
		h = sha1.Sum([]byte(dir))
	}
	id := hex.EncodeToString(h[:8])
	s.mu.Lock()
	if s.dirs == nil {
		s.dirs = map[string]apDir{}
	}
	if s.dirUsed == nil {
		s.dirUsed = map[string]uint64{}
	}
	s.seq++
	s.dirs[id] = apDir{path: dir, base: base}
	s.dirUsed[id] = s.seq
	for len(s.dirs) > apMaxDirs {
		var oldest string
		var oldestUsed uint64
		first := true
		for k := range s.dirs {
			if k == id {
				continue
			}
			u := s.dirUsed[k]
			if first || u < oldestUsed {
				oldest, oldestUsed, first = k, u, false
			}
		}
		if first {
			break
		}
		delete(s.dirs, oldest)
		delete(s.dirUsed, oldest)
	}
	s.mu.Unlock()
	return s.base + "/d/" + id + "/" + url.PathEscape(name)
}

// apDirTarget is the file a /d/<id>/<rest> request names inside dir, or
// "" when rest would leave it.
func apDirTarget(dir, rest string) string {
	for _, seg := range strings.Split(rest, "/") {
		if seg == ".." || strings.Contains(seg, `\`) {
			return ""
		}
	}
	rest = strings.TrimPrefix(path.Clean("/"+rest), "/")
	if rest == "" || rest == "." {
		rest = "index.html"
	}
	return strings.TrimRight(dir, `/\`) + "/" + rest
}

func (s *apServer) dir(w http.ResponseWriter, r *http.Request) {
	rest := r.URL.Path[strings.LastIndex(r.URL.Path, "/d/")+3:]
	id, rest, _ := strings.Cut(rest, "/")
	s.mu.Lock()
	dir, ok := s.dirs[id]
	if ok && s.dirUsed != nil {
		s.seq++
		s.dirUsed[id] = s.seq
	}
	s.mu.Unlock()
	target := ""
	if ok {
		target = apDirTarget(dir.path, rest)
	}
	c := s.client()
	if ok && dir.base != "" {
		// Another computer's folder is read there or not at all: never
		// this computer's file of the same path.
		if c = s.clFor(dir.base + "/"); c != nil && c.Base != dir.base {
			c = nil
		}
	}
	if target == "" || c == nil {
		http.NotFound(w, r)
		return
	}
	s.proxy(w, r, c, c.ArtExternalBinaryURL(target), mime.TypeByExtension(strings.ToLower(path.Ext(target))))
}

// proxy streams u from the Alma server, with the request's range; ct,
// when set, replaces the server's content type (its absolute-file route
// types only media and documents, so a page's HTML, CSS and scripts would
// come as octet-stream and not render).
func (s *apServer) proxy(w http.ResponseWriter, r *http.Request, c *api.Client, u, ct string) {
	method := http.MethodGet
	if r.Method == http.MethodHead {
		method = http.MethodHead
	}
	req, err := http.NewRequestWithContext(r.Context(), method, u, nil)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if rg := r.Header.Get("Range"); rg != "" {
		req.Header.Set("Range", rg)
	}
	// Media streams outlive the client's request timeout.
	var hc http.Client
	if c.HTTP != nil {
		hc = *c.HTTP
	}
	hc.Timeout = 0
	resp, err := hc.Do(req)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	for _, k := range []string{"Content-Type", "Content-Length", "Content-Range", "Accept-Ranges", "Last-Modified", "ETag"} {
		if v := resp.Header.Get(k); v != "" {
			w.Header().Set(k, v)
		}
	}
	if ct != "" && resp.StatusCode < 300 {
		w.Header().Set("Content-Type", ct)
	}
	if ct != "" {
		w.Header().Set("Cache-Control", "no-store")
	}
	w.WriteHeader(resp.StatusCode)
	_, _ = io.Copy(w, resp.Body)
}
