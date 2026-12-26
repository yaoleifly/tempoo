package app

// `alma iab export --format mhtml`: IabManager.exportPage's
// Page.captureSnapshot({format:'mhtml'}). WebView2 answers that command
// itself. On WebKit the archive is written here, as Blink writes it: a
// multipart/related message whose first part is the page's live DOM
// serialized as HTML and whose other parts are its stylesheets, images,
// icons and the url(...) resources of those stylesheets, each fetched with
// the tab's session cookies, user agent and referrer.

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

const (
	brIabMhtMaxParts = 300
	brIabMhtMaxBytes = 64 << 20
)

var brIabCSSURL = lazyre.New(`url\(\s*(?:"([^"]*)"|'([^']*)'|([^)'"\s]*))\s*\)|@import\s+(?:"([^"]*)"|'([^']*)')`)

type brIabMhtPart struct {
	url, ctype string
	data       []byte
}

// brIabExportMHTML answers /api/iab/export for format "mhtml".
func (a *App) brIabExportMHTML(b brIabTarget, out string) (int, any) {
	title, _ := brIabEval(b.page, "document.title")
	ts, _ := title.(string)
	name := regexp.MustCompile(`[^\w.-]+`).ReplaceAllString(ts, "_")
	if len(name) > 80 {
		name = name[:80]
	}
	if name == "" {
		name = "page"
	}
	var data []byte
	if brIabHasCDP(b.page) {
		snap, err := brIabSend(b.page, "Page.captureSnapshot", map[string]any{"format": "mhtml"})
		if err != nil {
			return brIabFail(err)
		}
		s, _ := snap["data"].(string)
		data = []byte(s)
	} else {
		var err error
		if data, err = brIabMHTML(b); err != nil {
			return brIabFail(err)
		}
	}
	dest, err := brIabOutPath(out, name+".mhtml")
	if err != nil {
		return brIabFail(err)
	}
	if err := os.WriteFile(dest, data, 0o644); err != nil {
		return brIabFail(err)
	}
	return brIabOK(map[string]any{"path": dest, "format": "mhtml", "url": b.page.URL()})
}

// brIabMHTML serializes the page and its subresources.
func brIabMHTML(b brIabTarget) ([]byte, error) {
	v, err := brIabEval(b.page, `(() => {
  const abs = u => { try { return new URL(u, document.baseURI).href } catch { return '' } };
  const res = new Set();
  const add = u => { u = abs(u); if (/^https?:/.test(u)) res.add(u.split('#')[0]) };
  document.querySelectorAll('link[rel~="stylesheet"][href], link[rel~="icon"][href], link[rel="apple-touch-icon"][href]').forEach(l => add(l.getAttribute('href')));
  document.querySelectorAll('img').forEach(i => { if (i.currentSrc || i.src) add(i.currentSrc || i.src) });
  document.querySelectorAll('picture source[srcset], img[srcset]').forEach(s => (s.getAttribute('srcset') || '').split(',').forEach(c => { const u = c.trim().split(/\s+/)[0]; if (u) add(u) }));
  document.querySelectorAll('video[poster], input[type=image][src], image[href], use[href]').forEach(e => add(e.getAttribute('poster') || e.getAttribute('src') || e.getAttribute('href')));
  const inline = [];
  document.querySelectorAll('style').forEach(s => inline.push(s.textContent || ''));
  document.querySelectorAll('[style]').forEach(e => inline.push(e.getAttribute('style') || ''));
  const dt = document.doctype ? '<!DOCTYPE ' + document.doctype.name + '>' : '<!DOCTYPE html>';
  return { url: location.href, title: document.title, html: dt + '\n' + document.documentElement.outerHTML, res: [...res], css: inline.join('\n') };
})()`)
	if err != nil {
		return nil, err
	}
	m, _ := v.(map[string]any)
	if m == nil {
		return nil, errors.New("could not read the page")
	}
	pageURL, _ := m["url"].(string)
	title, _ := m["title"].(string)
	html, _ := m["html"].(string)
	css, _ := m["css"].(string)
	var urls []string
	if arr, ok := m["res"].([]any); ok {
		for _, x := range arr {
			if s, ok := x.(string); ok {
				urls = append(urls, s)
			}
		}
	}
	base, _ := url.Parse(pageURL)
	urls = append(urls, brIabCSSRefs(base, css)...)

	ua := ""
	if x, _ := brIabEval(b.page, "navigator.userAgent"); x != nil {
		ua, _ = x.(string)
	}
	f := &brIabMhtFetcher{sess: b.sess, ua: ua, ref: pageURL, seen: map[string]bool{pageURL: true}}
	parts := f.fetchAll(urls)
	// One level of the stylesheets' own url(...) and @import references.
	var more []string
	for _, p := range parts {
		if strings.HasPrefix(p.ctype, "text/css") {
			if pu, err := url.Parse(p.url); err == nil {
				more = append(more, brIabCSSRefs(pu, string(p.data))...)
			}
		}
	}
	parts = append(parts, f.fetchAll(more)...)
	return brIabMhtWrite(pageURL, title, html, parts), nil
}

// brIabCSSRefs lists the absolute http(s) URLs a stylesheet refers to.
func brIabCSSRefs(base *url.URL, css string) []string {
	var out []string
	for _, g := range brIabCSSURL.FindAllStringSubmatch(css, -1) {
		ref := ""
		for _, s := range g[1:] {
			if s != "" {
				ref = s
				break
			}
		}
		if ref == "" || strings.HasPrefix(ref, "data:") || strings.HasPrefix(ref, "#") || base == nil {
			continue
		}
		u, err := base.Parse(strings.TrimSpace(ref))
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		u.Fragment = ""
		out = append(out, u.String())
	}
	return out
}

type brIabMhtFetcher struct {
	sess    *mygo.Session
	ua, ref string
	mu      sync.Mutex
	seen    map[string]bool
	n       int
	total   int
}

func (f *brIabMhtFetcher) fetchAll(urls []string) []brIabMhtPart {
	var todo []string
	f.mu.Lock()
	for _, u := range urls {
		if f.seen[u] || f.n >= brIabMhtMaxParts {
			continue
		}
		f.seen[u] = true
		f.n++
		todo = append(todo, u)
	}
	f.mu.Unlock()
	out := make([]*brIabMhtPart, len(todo))
	sem := make(chan struct{}, 6)
	var wg sync.WaitGroup
	for i, u := range todo {
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			out[i] = f.fetch(u)
		}()
	}
	wg.Wait()
	var parts []brIabMhtPart
	for _, p := range out {
		if p == nil {
			continue
		}
		f.mu.Lock()
		ok := f.total+len(p.data) <= brIabMhtMaxBytes
		if ok {
			f.total += len(p.data)
		}
		f.mu.Unlock()
		if ok {
			parts = append(parts, *p)
		}
	}
	return parts
}

func (f *brIabMhtFetcher) fetch(u string) *brIabMhtPart {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil
	}
	if f.sess != nil {
		if cs, err := f.sess.Cookies.List(mygo.CookieFilter{URL: u}); err == nil {
			for _, c := range cs {
				req.AddCookie(&http.Cookie{Name: c.Name, Value: c.Value})
			}
		}
	}
	if f.ua != "" {
		req.Header.Set("User-Agent", f.ua)
	}
	if strings.HasPrefix(f.ref, "http") {
		req.Header.Set("Referer", f.ref)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		return nil
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, brIabMhtMaxBytes))
	if err != nil {
		return nil
	}
	ct := resp.Header.Get("Content-Type")
	if mt, _, err := mime.ParseMediaType(ct); err == nil {
		ct = mt
	} else {
		ct = http.DetectContentType(data)
		if mt, _, err := mime.ParseMediaType(ct); err == nil {
			ct = mt
		}
	}
	return &brIabMhtPart{url: u, ctype: ct, data: data}
}

// brIabMhtWrite is Blink's MHTML layout (CRLF lines; text parts
// quoted-printable, the rest base64).
func brIabMhtWrite(pageURL, title, html string, parts []brIabMhtPart) []byte {
	var rnd [16]byte
	_, _ = rand.Read(rnd[:])
	boundary := "----MultipartBoundary--" + hex.EncodeToString(rnd[:]) + "----"
	var buf bytes.Buffer
	w := func(format string, args ...any) { fmt.Fprintf(&buf, format+"\r\n", args...) }
	w("From: <Saved by Alma>")
	w("Snapshot-Content-Location: %s", pageURL)
	w("Subject: %s", mime.QEncoding.Encode("utf-8", title))
	w("Date: %s", time.Now().Format("Mon, 2 Jan 2006 15:04:05 -0700"))
	w("MIME-Version: 1.0")
	w("Content-Type: multipart/related;")
	w("\ttype=\"text/html\";")
	w("\tboundary=\"%s\"", boundary)
	w("")
	w("")
	part := func(ctype, loc string, data []byte, id string) {
		w("--%s", boundary)
		text := strings.HasPrefix(ctype, "text/") || strings.Contains(ctype, "javascript") || strings.Contains(ctype, "svg") || strings.HasSuffix(ctype, "json")
		w("Content-Type: %s", ctype)
		if id != "" {
			w("Content-ID: <%s>", id)
		}
		if text {
			w("Content-Transfer-Encoding: quoted-printable")
		} else {
			w("Content-Transfer-Encoding: base64")
		}
		w("Content-Location: %s", loc)
		w("")
		if text {
			qp := quotedprintable.NewWriter(&buf)
			_, _ = qp.Write(data)
			_ = qp.Close()
			w("")
		} else {
			enc := base64.StdEncoding.EncodeToString(data)
			for len(enc) > 76 {
				w("%s", enc[:76])
				enc = enc[76:]
			}
			w("%s", enc)
		}
		w("")
	}
	part("text/html", pageURL, []byte(html), "frame-"+hex.EncodeToString(rnd[:8])+"@mhtml.blink")
	for _, p := range parts {
		part(p.ctype, p.url, p.data, "")
	}
	w("--%s--", boundary)
	return buf.Bytes()
}
