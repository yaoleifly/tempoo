package app

// A page an agent in a herdr pane sends with `alma send widget` (electron/
// herdr/send-skill.ts) shows in the herdr chat as Alma's own chat shows a
// widgetRenderer call: drawn inline, sized to itself, in the app's theme
// (bpWidgetFor). Its send-prompt goes to the pane's agent.
//
// The page is a file on the computer the agent runs on. This computer's
// pane reads it here; another computer's pane (or a pane on one of hc's
// machines) has it brought over through that computer's server, as the
// phones do: GET /api/herdr/sent, which serves only what the pane's own
// `alma send` calls sent (server-go/internal/herdr/sent.go), or
// /api/herdr/machine/read for an hc machine's. Reading the path here
// instead found nothing, and the widget vanished without a word (email:
// a MacBook driving a Mac mini's herdr).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdcWidgetLimit is the most a widget page may be, as `alma send widget` allows.
const hdcWidgetLimit = 2 << 20

// What a widget's place in the chat shows.
const (
	hdcWidgetLoading = iota // another computer's page, not here yet
	hdcWidgetReady
	hdcWidgetMissing // gone, not a file, or empty
	hdcWidgetTooBig  // over hdcWidgetLimit
	hdcWidgetFailed  // the other computer could not be asked
)

// hdcWidgetFile is a widget page as last read, looked at again every
// hdcWidgetRecheck (hdcWidgetRemoteRecheck for another computer's) so an
// edit shows without a stat or a request in every frame.
type hdcWidgetFile struct {
	html    string
	mod     time.Time // this computer's: the file's mtime
	stamp   string    // another computer's: the Last-Modified it came with
	state   int
	checked time.Time
	busy    bool // a request for it is out
}

const (
	hdcWidgetRecheck       = 2 * time.Second
	hdcWidgetRemoteRecheck = 10 * time.Second
)

var (
	hdcWidgetFilesMu sync.Mutex
	// hdcWidgetFiles is keyed by hdcWidgetSrc.key: computer, machine and
	// path, so two computers' pages at the same path stay apart.
	hdcWidgetFiles = map[string]*hdcWidgetFile{}
)

// hdcWidgetSrc is where a widget page is read.
type hdcWidgetSrc struct {
	host    string // herdr.LocalHostID, or the other computer's id
	machine string // the hc machine the pane runs on, "" for the host's own
	pane    string
	path    string
	// far: the file is on another computer, reached through b (nil when
	// there is no way there, which never reads this computer's file).
	far bool
	b   *herdr.ChatBackend
}

func (s hdcWidgetSrc) key() string { return s.host + "\x00" + s.machine + "\x00" + s.path }

// hdcWidgetSrcOf is where the page s sent is, for the pane ps shows.
func hdcWidgetSrcOf(sel *hdcSel, path string) hdcWidgetSrc {
	src := hdcWidgetSrc{host: herdr.LocalHostID, path: path}
	if sel == nil {
		return src
	}
	if sel.HostID != "" {
		src.host = sel.HostID
	}
	src.machine, src.pane = sel.Machine, sel.Pane.ID
	if sel.Remote || sel.Machine != "" {
		src.far, src.b = true, sel.Backend
	}
	return src
}

// hdcWidgetPage is the page src names and what its place shows. Another
// computer's is asked for in the background; wake runs when it comes.
func hdcWidgetPage(src hdcWidgetSrc, wake func()) (string, int) {
	hdcWidgetFilesMu.Lock()
	defer hdcWidgetFilesMu.Unlock()
	key := src.key()
	f := hdcWidgetFiles[key]
	if f == nil {
		f = &hdcWidgetFile{state: hdcWidgetLoading}
		hdcWidgetFiles[key] = f
	}
	if !src.far {
		if time.Since(f.checked) >= hdcWidgetRecheck {
			f.checked = time.Now()
			hdcWidgetReadLocal(f, src.path)
		}
		return f.html, f.state
	}
	if f.busy || !f.checked.IsZero() && time.Since(f.checked) < hdcWidgetRemoteRecheck {
		return f.html, f.state
	}
	f.busy, f.checked = true, time.Now()
	stamp := f.stamp
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		html, nstamp, state := hdcWidgetFetch(ctx, src, stamp)
		cancel()
		hdcWidgetFilesMu.Lock()
		f.busy, f.checked = false, time.Now()
		switch {
		case state == hdcWidgetReady && html == "" && f.state == hdcWidgetReady:
			// Not modified: the copy held is the page.
		case state == hdcWidgetFailed && f.state == hdcWidgetReady:
			// A blip on the way there: keep showing the page it had.
		default:
			f.html, f.stamp, f.state = html, nstamp, state
			if state == hdcWidgetReady && html == "" {
				f.state = hdcWidgetFailed // a 304 for a page this app never had
			}
		}
		hdcWidgetFilesMu.Unlock()
		if wake != nil {
			wake()
		}
	}()
	return f.html, f.state
}

// hdcWidgetReadLocal reads this computer's file into f.
func hdcWidgetReadLocal(f *hdcWidgetFile, abs string) {
	st, err := os.Stat(abs)
	switch {
	case err != nil || !st.Mode().IsRegular():
		f.html, f.state = "", hdcWidgetMissing
		return
	case st.Size() > hdcWidgetLimit:
		f.html, f.state = "", hdcWidgetTooBig
		return
	case f.state == hdcWidgetReady && st.ModTime().Equal(f.mod):
		return
	}
	b, err := os.ReadFile(abs)
	switch {
	case err != nil || len(b) == 0:
		f.html, f.state = "", hdcWidgetMissing
	case len(b) > hdcWidgetLimit:
		f.html, f.state = "", hdcWidgetTooBig
	default:
		f.html, f.mod, f.state = string(b), st.ModTime(), hdcWidgetReady
	}
}

// hdcWidgetRoute is the pane's computer's route for the page.
func hdcWidgetRoute(src hdcWidgetSrc) string {
	if src.machine != "" {
		q := url.Values{"machine": {src.machine}, "path": {src.path}}
		return "/api/herdr/machine/read?" + q.Encode()
	}
	return "/api/herdr/sent?pane=" + herdr.EncodeURIComponent(src.pane) + "&path=" + herdr.EncodeURIComponent(src.path)
}

// hdcWidgetFetch asks the pane's computer for the page: its html and
// Last-Modified, or the state its place shows. A page not modified since
// stamp comes back ready with no html.
func hdcWidgetFetch(ctx context.Context, src hdcWidgetSrc, stamp string) (string, string, int) {
	if src.b == nil || src.b.HTTP == nil {
		return "", "", hdcWidgetFailed
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, src.b.URL(hdcWidgetRoute(src)), nil)
	if err != nil {
		return "", "", hdcWidgetFailed
	}
	if stamp != "" {
		req.Header.Set("If-Modified-Since", stamp)
	}
	res, err := src.b.HTTP.Do(req)
	if err != nil {
		return "", "", hdcWidgetFailed
	}
	defer res.Body.Close()
	switch {
	case res.StatusCode == http.StatusNotModified:
		return "", stamp, hdcWidgetReady
	case res.StatusCode == http.StatusRequestEntityTooLarge:
		return "", "", hdcWidgetTooBig
	case res.StatusCode == http.StatusNotFound:
		// Gone, or never one this pane's agent sent. An Alma there from
		// before the route answers "Route not found": that one cannot be
		// asked, which is not the file missing.
		var e struct {
			Error string `json:"error"`
		}
		b, _ := io.ReadAll(io.LimitReader(res.Body, 4096))
		if json.Unmarshal(b, &e) == nil && e.Error == "Route not found" {
			return "", "", hdcWidgetFailed
		}
		return "", "", hdcWidgetMissing
	case res.StatusCode < 200 || res.StatusCode > 299:
		return "", "", hdcWidgetFailed
	case res.ContentLength > hdcWidgetLimit:
		return "", "", hdcWidgetTooBig
	}
	b, err := io.ReadAll(io.LimitReader(res.Body, hdcWidgetLimit+1))
	switch {
	case err != nil:
		return "", "", hdcWidgetFailed
	case len(b) > hdcWidgetLimit:
		return "", "", hdcWidgetTooBig
	case len(b) == 0:
		return "", "", hdcWidgetMissing
	}
	return string(b), res.Header.Get("Last-Modified"), hdcWidgetReady
}

// hdcWidgetOwner is the owner of the widgets of the pane on screen, "" for none.
func (a *App) hdcWidgetOwner() string {
	hdcStatesMu.Lock()
	s := hdcStates[a]
	hdcStatesMu.Unlock()
	if s == nil || s.key == "" {
		return ""
	}
	return "hdc:" + s.key
}

var hdcAssetAttrRe = regexp.MustCompile(`(?i)\b(src|poster)\s*=\s*(?:"([^"]*)"|'([^']*)')`)

// hdcRewriteLocalAssets rewrites local relative/file media paths inside a
// Herdr sent widget to the pane's host /api/cards/herdr/asset route so images
// render inline without base64 bloat.
func (a *App) hdcRewriteLocalAssets(rawHTML string, src hdcWidgetSrc) string {
	if rawHTML == "" || src.pane == "" || src.path == "" {
		return rawHTML
	}
	baseURL := ""
	if src.far && src.b != nil {
		baseURL = strings.TrimRight(src.b.URL(""), "/")
	} else if a.client != nil {
		baseURL = strings.TrimRight(a.client.Base, "/")
	}
	if baseURL == "" {
		return rawHTML
	}
	htmlDir := filepath.Dir(src.path)
	return hdcAssetAttrRe.ReplaceAllStringFunc(rawHTML, func(m string) string {
		sub := hdcAssetAttrRe.FindStringSubmatch(m)
		if len(sub) < 4 {
			return m
		}
		attr, quote, val := sub[1], `"`, sub[2]
		if val == "" && sub[3] != "" {
			quote, val = `'`, sub[3]
		}
		v := strings.TrimSpace(val)
		lv := strings.ToLower(v)
		if v == "" || strings.HasPrefix(v, "#") || strings.HasPrefix(v, "//") ||
			strings.HasPrefix(lv, "http://") || strings.HasPrefix(lv, "https://") ||
			strings.HasPrefix(lv, "data:") || strings.HasPrefix(lv, "blob:") ||
			strings.HasPrefix(v, "/api/") {
			return m
		}
		if strings.HasPrefix(lv, "file://") {
			if u, err := url.Parse(v); err == nil && u.Path != "" {
				v = u.Path
			}
		}
		ref := v
		if !filepath.IsAbs(ref) {
			ref = filepath.Join(htmlDir, filepath.FromSlash(ref))
		}
		u := baseURL + "/api/cards/herdr/asset?pane=" + url.QueryEscape(src.pane) +
			"&path=" + url.QueryEscape(src.path) + "&ref=" + url.QueryEscape(ref)
		return attr + "=" + quote + u + quote
	})
}

// hdcWidget draws the page s sent, or, while another computer's is on its
// way or when there is none to draw, a quiet note in its place.
func (a *App) hdcWidget(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s hdcSent) {
	key := "hdc-widget:" + ps.key + ":" + s.call + ":" + s.path
	src := hdcWidgetSrcOf(ps.sel, s.path)
	html, state := hdcWidgetPage(src, func() { a.update(func() {}) })
	if state != hdcWidgetReady {
		a.hdcWidgetNote(c, p, key, ps.sel, s, state)
		return
	}
	rewritten := a.hdcRewriteLocalAssets(html, src)
	st := a.bpg()
	in := st.inputs[key]
	if in == nil || in.html != rewritten || in.title != s.caption {
		in = &bpgInput{title: s.caption, html: rewritten}
		st.inputs[key] = in
	}
	prompt := func(text string) {
		a.hdcPrompt(ps, text, false, func(err error) {
			if err != nil {
				a.showToast(err.Error())
			}
		})
	}
	sum := sha256.Sum256([]byte(src.host + "\x00" + src.pane + "\x00" + s.path))
	meta := bpgCardMeta{
		sourceKey: "herdr:" + hex.EncodeToString(sum[:8]),
		herdrPane: src.pane,
		herdrPath: s.path,
	}
	if src.far && src.b != nil {
		meta.herdrBase = strings.TrimRight(src.b.URL(""), "/")
		meta.herdrHTTP = src.b.HTTP
	}
	ui.Column(c.Key(key)).FillWidth().Children(func() {
		a.bpWidgetWithMeta(c, p, key, in, false, "hdc:"+ps.key, prompt, meta)
	})
}

// hdcWidgetNote stands in for a page not drawn: its title over one muted
// line saying why (or a spinner while it comes from another computer).
func (a *App) hdcWidgetNote(c *ui.Context, p *theme.Palette, key string, sel *hdcSel, s hdcSent, state int) {
	name := filepath.Base(s.path)
	computer := i18n.T("herdr.widget.thisComputer", "this computer")
	if sel != nil {
		switch {
		case sel.Machine != "":
			computer = sel.Machine
		case sel.Remote && sel.HostName != "":
			computer = sel.HostName
		}
	}
	icon, text := artGICircleAlert, ""
	switch state {
	case hdcWidgetLoading:
		icon, text = bpgLoader2, name
	case hdcWidgetMissing:
		icon = artFIFileX
		text = i18n.T("herdr.widget.missing", "{{name}} is no longer on {{computer}}", "name", name, "computer", computer)
	case hdcWidgetTooBig:
		text = i18n.T("herdr.widget.tooBig", "{{name}} is over 1 MB, too big to show here", "name", name)
	default:
		text = i18n.T("herdr.widget.failed", "Couldn't get {{name}} from {{computer}}", "name", name, "computer", computer)
	}
	ui.Column(c.Key(key)).FillWidth().MaxWidth(440).Margin(9.75, 0).Children(func() {
		if s.caption != "" {
			ui.Column(c).Margin(0, 0, 16.25, 0).Padding(0, 3.25).Children(func() {
				ui.Text(c, s.caption).FontSize(13).LineHeight(19.5 / 13).FontWeight(600).TextColor(p.Foreground)
			})
		}
		// A page here that is too big still opens in its app, as a file
		// card would; the rest have nothing to open.
		here := state == hdcWidgetTooBig && sel != nil && !sel.Remote && sel.Machine == ""
		var row ui.Element
		if here {
			row = ui.ButtonBase(c.Key("hdc-widget-note")).Label(i18n.T("chat.endResource.openResource", "Open {{filename}}", "filename", name))
		} else {
			row = ui.Row(c.Key("hdc-widget-note"))
		}
		fg := p.MutedForeground
		if here && row.Hovered() {
			fg = p.Foreground
		}
		row.Padding(9.75, 13).Gap(9.75).Justify(ui.Start).AlignItems(ui.Center).
			Radius(12.125).Border(1, p.Border.Alpha(0.6)).Background(p.Muted.Alpha(0.3)).Children(func() {
			ic := ui.Icon(c, icon).Size(13, 13).Shrink(0).TextColor(fg)
			if state == hdcWidgetLoading {
				ic.TransformOrigin(0.5, 0.5).Spinning("spin", 900*time.Millisecond)
			}
			ui.Text(c, text).Shrink(1).MinWidth(0).FontSize(13).LineHeight(1.4).TextColor(fg)
		})
		if here && row.Clicked() {
			if webFileUI {
				a.webDownloadPath(a.hdcSide(), s.path)
			} else if mygo.App.IsReady() {
				_ = a.sideOpenPath(a.hdcSide(), s.path)
			}
		}
	})
}
