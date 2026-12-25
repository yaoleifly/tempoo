package app

// Links in the assistant's prose as web-link.tsx's WebLink shows them:
// the site's favicon in front of the text, as a glyph (1em, at most 16px,
// .35em before the text, -.15em below the baseline, rounded 3px), from
// Google's favicon service, then the site's /favicon.ico, then lucide's
// Globe at 60%; and a bare address (linkLabel.ts's isBareUrlText) shown as
// describeUrl's short host/page label.

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

const (
	linkMaxLabel = 48
	linkMaxTail  = 28
)

// msgLinkHost is the host an http(s) link belongs to, without www., or
// "" for any other link.
func msgLinkHost(href string) string {
	u, err := url.Parse(href)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return ""
	}
	return strings.TrimPrefix(u.Hostname(), "www.")
}

func linkDecode(s string) string {
	if d, err := url.PathUnescape(s); err == nil {
		return d
	}
	return s
}

var (
	linkScheme = lazyre.New(`(?i)^https?://`)
	linkWWW    = lazyre.New(`(?i)^www\.`)
	linkIndex  = lazyre.New(`(?i)^index\.[a-z]+$`)
)

// msgIsBareURLText reports whether a link's text is its own address.
func msgIsBareURLText(text, href string) bool {
	norm := func(s string) string {
		s = linkDecode(strings.TrimSpace(s))
		s = linkWWW.ReplaceAllString(linkScheme.ReplaceAllString(s, ""), "")
		return strings.ToLower(strings.TrimRight(s, "/"))
	}
	t := norm(text)
	return t != "" && t == norm(href)
}

func linkRunes(s string) int { return len([]rune(s)) }

// msgDescribeURL is a short label for a bare address: host/path, a long
// path's middle folded into …
func msgDescribeURL(href string) string {
	u, err := url.Parse(href)
	if err != nil || u.Host == "" {
		return href
	}
	host := strings.TrimPrefix(u.Hostname(), "www.")
	var segs []string
	for _, s := range strings.Split(u.EscapedPath(), "/") {
		if s == "" {
			continue
		}
		s = linkDecode(s)
		if !linkIndex.MatchString(s) {
			segs = append(segs, s)
		}
	}
	if len(segs) == 0 {
		return host
	}
	full := host + "/" + strings.Join(segs, "/")
	if linkRunes(full) <= linkMaxLabel {
		return full
	}
	tail := segs[len(segs)-1]
	if _, more := clipChars(tail, linkMaxTail); more {
		cut, _ := clipChars(tail, linkMaxTail-1)
		tail = cut + "…"
	}
	if len(segs) == 1 {
		return host + "/" + tail
	}
	head := segs[0]
	if withHead := host + "/" + head + "/…/" + tail; len(segs) > 2 && linkRunes(withHead) <= linkMaxLabel {
		return withHead
	}
	if len(segs) == 2 {
		if s := host + "/" + head + "/" + tail; linkRunes(s) <= linkMaxLabel {
			return s
		}
	}
	return host + "/…/" + tail
}

// msgLinkLabel is Options.LinkLabel.
func msgLinkLabel(dest, text string) string {
	if msgLinkHost(dest) == "" || !msgIsBareURLText(text, dest) {
		return ""
	}
	return msgDescribeURL(dest)
}

// msgFavicon is a host's favicon: loading, loaded, or missing at every
// source (the Globe from then on, as faviconMisses).
type msgFavicon struct {
	src    ui.ImageSource
	missed bool
}

var (
	msgFaviconsMu sync.Mutex
	msgFavicons   = map[string]*msgFavicon{}
	msgFaviconWeb = &http.Client{Timeout: 8 * time.Second}
)

// msgFaviconSources are faviconSources.
func msgFaviconSources(host string) []string {
	return []string{"https://www.google.com/s2/favicons?domain=" + url.QueryEscape(host) + "&sz=32", "https://" + host + "/favicon.ico"}
}

func msgFetchFavicon(ctx context.Context, u string) (ui.ImageSource, bool) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return nil, false
	}
	resp, err := msgFaviconWeb.Do(req)
	if err != nil {
		return nil, false
	}
	defer resp.Body.Close()
	// Google's s2 answers an unknown domain 404 with its default globe,
	// which <img> still shows: take any body that decodes (mx).
	if resp.StatusCode != http.StatusOK && !mxFaviconAnyStatus(u) {
		return nil, false
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil || len(b) == 0 {
		return nil, false
	}
	src, err := ui.DecodeImage(b)
	if err == nil {
		releaseBitmapPixels(src)
	}
	return src, err == nil
}

const msgFaviconsMax = 256

// favicon is host's favicon, starting its fetch the first time.
func (a *App) favicon(host string) *msgFavicon {
	msgFaviconsMu.Lock()
	defer msgFaviconsMu.Unlock()
	if f := msgFavicons[host]; f != nil {
		return f
	}
	if len(msgFavicons) >= msgFaviconsMax {
		for k := range msgFavicons {
			delete(msgFavicons, k)
			break
		}
	}
	f := &msgFavicon{}
	msgFavicons[host] = f
	ctx := a.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	go func() {
		var src ui.ImageSource
		for _, u := range msgFaviconSources(host) {
			if s, ok := msgFetchFavicon(ctx, u); ok {
				src = s
				break
			}
		}
		a.update(func() {
			msgFaviconsMu.Lock()
			f.src, f.missed = src, src == nil
			msgFaviconsMu.Unlock()
		})
	}()
	return f
}

// msgLinkIcon is Options.LinkIcon: the favicon glyph before an http(s)
// link's text, in the color of the link (the Globe's).
func (a *App) msgLinkIcon(globe ui.Color, dark bool) func(dest string, size float32) (markdown.InlineObject, bool) {
	type key struct {
		host string
		size float32
	}
	objs := map[key]markdown.InlineObject{}
	return func(dest string, size float32) (markdown.InlineObject, bool) {
		host := msgLinkHost(dest)
		if host == "" {
			return markdown.InlineObject{}, false
		}
		k := key{host, size}
		if o, ok := objs[k]; ok {
			return o, true
		}
		g := min(size, 16*0.8125) // size-[1em] max-h-4
		gap := 0.35 * size
		f := a.favicon(host)
		o := markdown.InlineObject{Width: g + gap, Height: g - 0.15*size, Depth: 0.15 * size, Draw: func(p *ui.Painter, r ui.Rect) {
			ir := ui.Rect{X: r.X, Y: r.Y + r.H - g, W: g, H: g}
			msgFaviconsMu.Lock()
			src, missed := f.src, f.missed
			msgFaviconsMu.Unlock()
			switch {
			case src != nil:
				// n1: 2d7001ac a light plate in dark mode
				n1FaviconDraw(p, ir, src, dark)
			case missed:
				p.Icon(artXIGlobe, ir, globe.Alpha(0.6))
			default: // loading: the space it will take, as an <img> lazy-loading
			}
		}}
		objs[k] = o
		return o, true
	}
}
