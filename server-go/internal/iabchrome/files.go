package iabchrome

import (
	"context"
	"encoding/json"
	"io"
	"mime"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/net/http/httpproxy"
)

// jar answers a download with the browser's cookies, asked for at every hop
// of a redirect, and those the hops set on the way.
type jar struct {
	ctx context.Context
	p   *page
	mem *cookiejar.Jar
}

func newJar(ctx context.Context, p *page) *jar {
	mem, _ := cookiejar.New(nil)
	return &jar{ctx, p, mem}
}

func (j *jar) SetCookies(u *url.URL, c []*http.Cookie) { j.mem.SetCookies(u, c) }

func (j *jar) Cookies(u *url.URL) []*http.Cookie {
	out := j.mem.Cookies(u)
	raw, err := j.p.l.c.call(j.ctx, j.p.session, "Network.getCookies", map[string]any{"urls": []string{u.String()}})
	var v struct {
		Cookies []struct{ Name, Value string }
	}
	if err != nil || json.Unmarshal(raw, &v) != nil {
		return out
	}
	have := map[string]bool{}
	for _, c := range out {
		have[c.Name] = true
	}
	for _, c := range v.Cookies {
		if !have[c.Name] {
			out = append(out, &http.Cookie{Name: c.Name, Value: c.Value})
		}
	}
	return out
}

// transport goes the way the browser goes.
func (b *Browser) transport(ctx context.Context) *http.Transport {
	t := &http.Transport{Proxy: http.ProxyFromEnvironment, ForceAttemptHTTP2: true, TLSHandshakeTimeout: 15 * time.Second}
	if b.cfg.Proxy != nil {
		if proxy, bypass := b.cfg.Proxy(ctx); proxy != "" {
			pick := (&httpproxy.Config{HTTPProxy: proxy, HTTPSProxy: proxy, NoProxy: bypass}).ProxyFunc()
			t.Proxy = func(r *http.Request) (*url.URL, error) { return pick(r.URL) }
		}
	}
	return t
}

// fileName is the name a download asks for, without any folder.
func fileName(res *http.Response) string {
	if _, params, err := mime.ParseMediaType(res.Header.Get("Content-Disposition")); err == nil && params["filename"] != "" {
		return params["filename"]
	}
	if name := path.Base(res.Request.URL.Path); name != "." && name != "/" {
		return name
	}
	return "download"
}

func exportName(title string) string {
	var b strings.Builder
	bad := false
	for _, r := range title {
		if r == '_' || r == '.' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			b.WriteRune(r)
			bad = false
		} else if !bad {
			b.WriteByte('_')
			bad = true
		}
	}
	s := b.String()
	if len(s) > 80 {
		s = s[:80]
	}
	if s == "" {
		return "page"
	}
	return s
}

// outPath is where a file goes: the path asked for, a folder that exists or
// ends in "/", else Downloads.
func outPath(out, name string) (string, error) {
	name = strings.Join(strings.FieldsFunc(name, func(r rune) bool { return r == '/' || r == '\\' }), "_")
	if name == "" || name == "." || name == ".." {
		name = "download"
	}
	if out == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		out = filepath.Join(home, "Downloads") + "/"
	}
	p, err := filepath.Abs(out)
	if err != nil {
		return "", err
	}
	if st, err := os.Stat(p); strings.HasSuffix(out, "/") || err == nil && st.IsDir() {
		p = filepath.Join(p, name)
	}
	return p, os.MkdirAll(filepath.Dir(p), 0o755)
}

// save writes the file whole or not at all.
func save(to string, r io.Reader) (int64, error) {
	f, err := os.CreateTemp(filepath.Dir(to), ".alma-download-*")
	if err != nil {
		return 0, err
	}
	defer os.Remove(f.Name())
	n, err := io.Copy(f, r)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return 0, err
	}
	_ = os.Chmod(f.Name(), 0o644)
	return n, os.Rename(f.Name(), to)
}
