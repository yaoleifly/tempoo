package app

// ThreadResourcesButton: the thread's "Outputs & Sources" — files it
// wrote, sites and local servers it produced, pages it read and files the
// user gave it — in a popover off a ListTree button at the window's
// top-right corner, or in the dock header's slot while the dock is open.

import (
	"encoding/json"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// srcOutput is an AssistantEndResource.
type srcOutput struct {
	Type        string `json:"type"`
	Path        string `json:"path"`
	Target      string `json:"target"`
	Title       string `json:"title"`
	Description string `json:"description"`
}

func (o *srcOutput) key() string {
	if o.Path != "" {
		return o.Path
	}
	return o.Target
}

// srcSource is a ThreadSourceItem.
type srcSource struct {
	url, kind, title, filename, mediaType, thumb string
}

// srcMsgRes is one message's contribution, kept while its parts hold.
type srcMsgRes struct {
	sig     uint64
	ws      string
	outputs []srcOutput
	sources []srcSource
}

type srcResKey struct {
	thread, last, ws string
	n                int
	sig              uint64
}

type srcResState struct {
	perMsg  map[string]*srcMsgRes
	key     srcResKey
	outputs []srcOutput
	sources []srcSource

	open                   bool
	pres                   presence
	showAllOut, showAllSrc bool
	// menu is the row whose actions menu is open ("o3", "s1").
	menu     string
	menuPres presence
	menuItem any
}

func (r *srcResState) init() { r.perMsg = map[string]*srcMsgRes{} }

var (
	srcServerURL  = lazyre.New("(?i)(?:https?://)?(?:localhost|127\\.0\\.0\\.1|0\\.0\\.0\\.0)(?::\\d{2,5})(?:/[^\\s\"'`)\\]]*)?")
	srcSSH        = lazyre.New(`\bssh\s`)
	srcNetDiag    = lazyre.New(`\b(ss|netstat|lsof|nmap)\b`)
	srcHTTPScheme = lazyre.New(`(?i)^https?://`)
	srcWinAbs     = lazyre.New(`^[A-Za-z]:[/\\]`)
)

// srcHosts are the hosts srcServerURL names; localhost in any case.
var srcHosts = [...]string{"localhost", "127.0.0.1", "0.0.0.0"}

// srcLocalHost is h one of srcHosts.
func srcLocalHost(h string) bool {
	for _, x := range srcHosts {
		if strings.EqualFold(h, x) {
			return true
		}
	}
	return false
}

// srcHostIndex is where in s, from at on, the first of srcHosts starts,
// or -1.
func srcHostIndex(s string, at int) int {
	var next [len(srcHosts)]int
	return srcNextHost(s, at, &next)
}

// srcNextHost is srcHostIndex keeping each host's next place in next
// (0: not looked for yet), so a scan over many lines finds each host's
// places in one pass instead of looking again past every line.
func srcNextHost(s string, at int, next *[len(srcHosts)]int) int {
	best := -1
	for k, h := range srcHosts {
		if n := next[k]; n == 0 || (n > 0 && n-1 < at) {
			i := -1
			if k == 0 {
				i = srcFoldIndex(s[at:], h)
			} else {
				i = strings.Index(s[at:], h)
			}
			if i < 0 {
				next[k] = -1
			} else {
				next[k] = at + i + 1
			}
		}
		if n := next[k]; n > 0 && (best < 0 || n-1 < best) {
			best = n - 1
		}
	}
	return best
}

// srcFoldIndex is strings.Index for a lower-case ASCII word, in any case.
func srcFoldIndex(s, word string) int {
	first := word[0]
	set := string([]byte{first, first - 'a' + 'A'})
	for at := 0; ; {
		i := strings.IndexAny(s[at:], set)
		if i < 0 {
			return -1
		}
		i += at
		if len(s)-i < len(word) {
			return -1
		}
		if strings.EqualFold(s[i:i+len(word)], word) {
			return i
		}
		at = i + 1
	}
}

// srcServerURLs is srcServerURL.FindAllString(text, -1), run only over the
// lines that name a local host. A match holds no whitespace, so none spans
// two lines; the regexp alone ran its machine over every byte of every
// Bash output (nothing anchors it), and entering a chat of build logs and
// test runs took 100 ms and more on that scan (alma-releases#340).
func srcServerURLs(text string) []string {
	var out []string
	var next [len(srcHosts)]int
	for at := 0; at < len(text); {
		i := srcNextHost(text, at, &next)
		if i < 0 {
			break
		}
		ls := strings.LastIndexByte(text[:i], '\n') + 1
		le := len(text)
		if j := strings.IndexByte(text[i:], '\n'); j >= 0 {
			le = i + j
		}
		out = append(out, srcServerURL.FindAllString(text[ls:le], -1)...)
		at = le + 1
	}
	return out
}

// srcEndpointURL is a local address a program talks to rather than a page
// to open: an MCP server's /mcp or /sse, an API's /api/… or /v1/…, a
// WebSocket, a health check. An agent wiring up an MCP server printed
// its address, and the thread's Outputs listed it as a site it had made
// before it had made anything (Discord: Lifesign).
func srcEndpointURL(u string) bool {
	pu, err := url.Parse(u)
	if err != nil {
		return false
	}
	path := strings.ToLower(strings.TrimRight(pu.Path, "/"))
	for _, seg := range strings.Split(path, "/") {
		switch seg {
		case "mcp", "sse", "api", "v1", "v2", "ws", "wss", "rpc", "jsonrpc", "graphql", "health", "healthz", "livez", "readyz", "metrics":
			return true
		}
	}
	return false
}

// srcToolName is getToolName.
func srcToolName(pt *api.Part) string {
	if pt.Type == "dynamic-tool" {
		return pt.ToolName
	}
	return strings.TrimPrefix(pt.Type, "tool-")
}

// srcAbsPath is deriveEndResources' toAbsolutePath.
func srcAbsPath(p, ws string) string {
	if p == "" {
		return ""
	}
	if strings.HasPrefix(p, "/") || srcWinAbs.MatchString(p) {
		return p
	}
	if ws == "" {
		return ""
	}
	rel := strings.TrimLeft(strings.TrimPrefix(p, "./"), "/\\")
	sep := "/"
	if strings.Contains(ws, "\\") && !strings.Contains(ws, "/") {
		sep = "\\"
	}
	joined := ws + sep + rel
	if strings.HasSuffix(ws, sep) {
		joined = ws + rel
	}
	if c1ArtHasDotDot(rel) {
		joined = c1ArtCleanAbs(joined) // a Write outside the workspace: "../../x.md"
	}
	return joined
}

// srcBasenameFromURL is basenameFromUrl.
func srcBasenameFromURL(u string) string {
	clean := u
	if i := strings.IndexAny(clean, "?#"); i >= 0 {
		clean = clean[:i]
	}
	seg := clean
	parts := strings.Split(clean, "/")
	for i := len(parts) - 1; i >= 0; i-- {
		if parts[i] != "" {
			seg = parts[i]
			break
		}
	}
	if d, err := url.PathUnescape(seg); err == nil {
		seg = d
	}
	if seg == "" {
		return "attachment"
	}
	return seg
}

// srcOutputText is outputToText.
func srcOutputText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	switch raw[0] {
	case '"':
		var s string
		_ = json.Unmarshal(raw, &s)
		return s
	case '{':
		var o struct {
			Stdout json.RawMessage `json:"stdout"`
			Stderr json.RawMessage `json:"stderr"`
		}
		if json.Unmarshal(raw, &o) == nil {
			so, se := srcJSONRawString(o.Stdout), srcJSONRawString(o.Stderr)
			if so != nil || se != nil {
				var a, b string
				if so != nil {
					a = *so
				}
				if se != nil {
					b = *se
				}
				return a + "\n" + b
			}
		}
	}
	return string(raw)
}

func srcJSONRawString(raw json.RawMessage) *string {
	if len(raw) == 0 || raw[0] != '"' {
		return nil
	}
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return nil
	}
	return &s
}

// srcCollectMessage is collectMessageResources.
func (a *App) srcCollectMessage(m *api.Message, ws string) *srcMsgRes {
	s := a.srcS()
	sig := srcPartsSig(m)
	if mr := s.res.perMsg[m.ID]; mr != nil && mr.sig == sig && mr.ws == ws {
		return mr
	}
	mr := &srcMsgRes{sig: sig, ws: ws}
	parts := m.Message.Parts
	if m.Role() == "user" {
		for i := range parts {
			pt := &parts[i]
			if pt.Type != "file" || pt.URL == "" {
				continue
			}
			fn := pt.Filename
			if fn == "" {
				fn = srcBasenameFromURL(pt.URL)
			}
			src := srcSource{url: pt.URL, kind: "attachment", filename: fn, mediaType: pt.MediaType}
			if strings.Contains(pt.MediaType, "image") {
				src.thumb = pt.URL
			}
			mr.sources = append(mr.sources, src)
		}
	}
	var end []srcOutput
	if msgMeta(m, "endResources", &end) {
		mr.outputs = append(mr.outputs, end...)
	}
	seen := map[string]bool{}
	for i := range parts {
		pt := &parts[i]
		if pt.Type != "tool-Write" && pt.Type != "tool-Edit" {
			continue
		}
		if pt.State != "output-available" && pt.State != "done" {
			continue
		}
		var out, in struct {
			FilePath json.RawMessage `json:"file_path"`
		}
		_ = json.Unmarshal(pt.Output, &out)
		_ = json.Unmarshal(pt.Input, &in)
		cand := ""
		if v := srcJSONRawString(out.FilePath); v != nil {
			cand = *v
		} else if v := srcJSONRawString(in.FilePath); v != nil {
			cand = *v
		}
		abs := srcAbsPath(cand, ws)
		if abs == "" || seen[abs] {
			continue
		}
		seen[abs] = true
		mr.outputs = append(mr.outputs, srcOutput{Type: "file", Path: abs})
	}
	for i := range parts {
		pt := &parts[i]
		if !(strings.HasPrefix(pt.Type, "tool-") || pt.Type == "dynamic-tool") || !srcIsWebSearch(pt) {
			continue
		}
		if _, items, ok := srcParseOutput(pt.Output); ok {
			for _, it := range items {
				if it.URL != "" {
					mr.sources = append(mr.sources, srcSource{url: it.URL, title: it.Title, kind: "web"})
				}
			}
		}
	}
	for i := range parts {
		pt := &parts[i]
		if !(strings.HasPrefix(pt.Type, "tool-") || pt.Type == "dynamic-tool") {
			continue
		}
		switch srcToolName(pt) {
		case "WebFetch":
			var in struct {
				URL json.RawMessage `json:"url"`
			}
			_ = json.Unmarshal(pt.Input, &in)
			if v := srcJSONRawString(in.URL); v != nil {
				mr.sources = append(mr.sources, srcSource{url: *v, kind: "web"})
			}
		case "Bash", "run_script":
			var in struct {
				Command json.RawMessage `json:"command"`
				Code    json.RawMessage `json:"code"`
			}
			_ = json.Unmarshal(pt.Input, &in)
			var cmd []string
			for _, r := range []json.RawMessage{in.Command, in.Code} {
				if v := srcJSONRawString(r); v != nil {
					cmd = append(cmd, *v)
				}
			}
			ct := strings.Join(cmd, "\n")
			if srcSSH.MatchString(ct) || srcNetDiag.MatchString(ct) {
				continue
			}
			// An output naming no local host has no server URL: skip its
			// decode and scan (JSON leaves these ASCII words unescaped).
			if srcHostIndex(string(pt.Output), 0) < 0 {
				continue
			}
			text := srcOutputText(pt.Output)
			if text == "" {
				continue
			}
			ms := srcServerURLs(text)
			if len(ms) == 0 {
				continue
			}
			var distinct []string
			dseen := map[string]bool{}
			for _, mt := range ms {
				u := strings.TrimRight(mt, ").,")
				if !srcHTTPScheme.MatchString(u) {
					u = "http://" + u
				}
				if srcEndpointURL(u) {
					continue
				}
				if !dseen[u] {
					dseen[u] = true
					distinct = append(distinct, u)
				}
			}
			if len(distinct) >= 4 {
				continue
			}
			for _, u := range distinct {
				mr.outputs = append(mr.outputs, srcOutput{Type: "website", Target: strings.Replace(u, "//0.0.0.0", "//localhost", 1)})
			}
		}
	}
	s.res.perMsg[m.ID] = mr
	return mr
}

// srcResources is aggregateThreadResources over the current thread, kept
// while its messages hold.
func (a *App) srcResources() ([]srcOutput, []srcSource) {
	s := a.srcS()
	ts := a.states[a.current]
	if ts == nil || ts.data == nil {
		return nil, nil
	}
	msgs := ts.data.Messages
	ws := ""
	if w := a.cvThreadWorkspace(); w != nil {
		ws = w.Path
	}
	k := srcResKey{thread: a.current, n: len(msgs), ws: ws}
	if len(msgs) > 0 {
		last := &msgs[len(msgs)-1]
		k.last, k.sig = last.ID, srcPartsSig(last)
	}
	if k == s.res.key {
		return s.res.outputs, s.res.sources
	}
	s.res.key = k
	var outs []srcOutput
	var srcs []srcSource
	ok, sk := map[string]bool{}, map[string]bool{}
	for i := range msgs {
		mr := a.srcCollectMessage(&msgs[i], ws)
		for _, sr := range mr.sources {
			if sr.url != "" && !sk[sr.url] {
				sk[sr.url] = true
				srcs = append(srcs, sr)
			}
		}
		for _, o := range mr.outputs {
			if key := o.key(); key != "" && !ok[key] {
				ok[key] = true
				outs = append(outs, o)
			}
		}
	}
	s.res.outputs, s.res.sources = outs, srcs
	return outs, srcs
}

// ---- the button ----

type srcResRightKey struct{}

// srcResourcesButton is the button at the window's top-right corner while
// no dock is open (built in the title row, which spans to the window's
// right edge then).
func (a *App) srcResourcesButton(c *ui.Context, p *theme.Palette) {
	if a.current == "" || a.artS().open {
		return
	}
	outs, srcs := a.srcResources()
	if len(outs)+len(srcs) == 0 {
		a.srcS().res.open = false
		return
	}
	rr, _ := a.srcResRight()
	box := ui.Box(c.Key("src-res-corner")).Absolute().Top(titleLineTop(22.75))
	box.Right(box.AnimateWith(srcResRightKey{}, rr, 300*time.Millisecond, twEaseOut))
	box.Children(func() { a.srcResourcesTrigger(c, p, outs, srcs) })
}

// srcResRight is the Outputs & Sources button's right offset in the title
// row, and whether the button shows there.
func (a *App) srcResRight() (float32, bool) {
	if a.current == "" || a.artS().open {
		return 0, false
	}
	if outs, srcs := a.srcResources(); len(outs)+len(srcs) == 0 {
		return 0, false
	}
	// right = (isMac || windowControlsHidden ? 4 : 116), the box's pr-2 on
	// top; clear of the crew pill with an 8px gap when the two would meet.
	rr := a.titleCornerRight(4) + 8
	if d := a.crew.cache[a.current]; d != nil && len(d.missions) > 0 && a.crew.pillW > 0 {
		pl, pr := a.cvCrewPillRight()+a.crew.pillW, a.cvCrewPillRight()
		if rr < pl+8 && rr+22.75 > pr-8 {
			rr = pl + 8 + 8
		}
	}
	return rr, true
}

// srcResourcesDockSlot is the button in the dock header's slot
// ([data-dock-header-slot], flex items-center pr-1).
// srcResourcesDockSlotW is the room the dock header's slot takes: the
// button and its 3.25 right padding, or 0 while it is empty. The tab bar
// subtracts it before deciding what fits, as Electron's ResizeObserver
// on the strip does; leaving it out clipped the last tab under the
// button's count badge instead of folding it into "…".
func (a *App) srcResourcesDockSlotW() float32 {
	if a.current == "" {
		return 0
	}
	if outs, srcs := a.srcResources(); len(outs)+len(srcs) == 0 {
		return 0
	}
	return 22.75 + 3.25
}

func (a *App) srcResourcesDockSlot(c *ui.Context, p *theme.Palette) {
	if a.srcResourcesDockSlotW() == 0 {
		return
	}
	outs, srcs := a.srcResources()
	ui.Row(c.Key("src-res-slot")).AlignItems(ui.Center).Padding(0, 3.25, 0, 0).Shrink(0).Children(func() {
		a.srcResourcesTrigger(c, p, outs, srcs)
	})
}

func (a *App) srcResourcesTrigger(c *ui.Context, p *theme.Palette, outs []srcOutput, srcs []srcSource) {
	st := &a.srcS().res
	total := len(outs) + len(srcs)
	label := mzT("outputsSources", "Outputs & Sources")
	b := ui.ButtonBase(c.Key("src-res-btn")).Size(22.75, 22.75).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).
		Label(label).Tooltip(label).Cursor(ui.CursorPointer).Transition(colorFade(hoverDuration))
	hot := b.Hovered() || st.open
	o := float32(.6)
	if hot {
		o = 1
		b.Background(p.Muted.Alpha(.6))
	}
	b.Children(func() {
		ic := ui.Icon(c, srcIcListTree).Size(15, 15).TextColor(p.MutedForeground)
		ic.Opacity(fadeValue(ic, dimKey{}, o, hoverDuration))
		// absolute -right-0.5 -top-0.5 min-w-[14px] rounded-full
		// bg-primary/80 px-1 text-[9px] font-semibold leading-[14px]
		ui.Box(c).Absolute().Right(-1.625).Top(-1.625).MinWidth(14).Height(14).Padding(0, 3.25).Radius(7).
			Background(p.Primary.Alpha(.8)).Justify(ui.Center).AlignItems(ui.Center).IgnoreInput(true).Children(func() {
			ui.Text(c, fmt.Sprint(total)).FontSize(9).FontWeight(600).LineHeight(14.0 / 9).TextColor(p.PrimaryForeground).Unselectable()
		})
	})
	if b.Clicked() {
		st.open = !st.open
		if !st.open {
			st.showAllOut, st.showAllSrc, st.menu = false, false, ""
		}
	}
	a.srcResourcesPopover(c, p, b, outs, srcs)
}

func (a *App) srcResourcesPopover(c *ui.Context, p *theme.Palette, anchor ui.Element, outs []srcOutput, srcs []srcSource) {
	st := &a.srcS().res
	open := st.open
	shown := st.pres.shown(open)
	if !shown {
		return
	}
	_, wh := c.Size()
	close := func() {
		st.open, st.menu, st.showAllOut, st.showAllSrc = false, "", false, false
	}
	ui.PopoverBase(c, anchor, &shown, func(panel ui.Element) {
		panel.AttachTo(anchor, ui.AnchorBottomEnd, ui.AnchorTopEnd).Margin(8, 0, 0, 0)
		st.pres.radix(panel, open, 0, -slide, 1, 0)
		// max-h-[70vh] w-72 overflow-y-auto rounded-xl border bg-popover/95
		// p-1.5 shadow-lg backdrop-blur
		panel.Width(234).Radius(radiusXl).Border(1, p.Border).
			Shadow(0, 10, 15, -3, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 4, 6, -4, ui.RGBA(0, 0, 0, 0.1))
		frost(panel, !st.pres.leaving && !st.pres.entering, 8, p.Popover.Alpha(.95))
		panel.Children(func() {
			ui.Scroll(c.Key("src-res-scroll")).MaxHeight(wh * .7).FillWidth().Children(func() {
				ui.Column(c).FillWidth().Padding(4.875).Children(func() {
					if len(outs) > 0 {
						srcSectionLabel(c, p, i18n.T("threadResources.outputs", "Outputs"))
						list := outs
						if !st.showAllOut && len(list) > srcSectionLimit {
							list = list[:srcSectionLimit]
						}
						for i := range list {
							a.srcOutputRow(c, p, fmt.Sprint("o", i), &list[i], close)
						}
						if len(outs) > srcSectionLimit && srcShowMore(c, p, "more-o", st.showAllOut, len(outs)-srcSectionLimit) {
							st.showAllOut = !st.showAllOut
						}
					}
					if len(srcs) > 0 {
						srcSectionLabel(c, p, i18n.T("threadResources.sources", "Sources"))
						list := srcs
						if !st.showAllSrc && len(list) > srcSectionLimit {
							list = list[:srcSectionLimit]
						}
						for i := range list {
							a.srcSourceRow(c, p, fmt.Sprint("s", i), &list[i], close)
						}
						if len(srcs) > srcSectionLimit && srcShowMore(c, p, "more-s", st.showAllSrc, len(srcs)-srcSectionLimit) {
							st.showAllSrc = !st.showAllSrc
						}
					}
				})
			})
		})
		if open && st.menu == "" && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			close()
		}
	})
}

const srcSectionLimit = 6

// srcSectionLabel is SectionLabel: px-2 pb-1 pt-2 text-[11px] font-medium
// uppercase tracking-wide text-muted-foreground/70; the leading is the
// body's 1.4, inherited.
func srcSectionLabel(c *ui.Context, p *theme.Palette, t string) {
	ui.Text(c, strings.ToUpper(t)).FontSize(11).LineHeight(1.4).FontWeight(500).LetterSpacing(.275).
		TextColor(p.MutedForeground.Alpha(.7)).Padding(6.5, 6.5, 3.25, 6.5).Unselectable()
}

// srcShowMore is ShowMore.
func srcShowMore(c *ui.Context, p *theme.Palette, key string, expanded bool, hidden int) bool {
	t := mzShowMore(hidden)
	if expanded {
		t = mzT("showLess", "Show less")
	}
	b := ui.ButtonBase(c.Key(key)).FillWidth().Padding(4.875, 6.5).Radius(radiusMd).Label(t).Cursor(ui.CursorPointer).
		Transition(colorFade(hoverDuration))
	fg := p.MutedForeground.Alpha(.8)
	if b.Hovered() {
		b.Background(p.Muted)
		fg = p.Foreground
	}
	b.Children(func() {
		tx := ui.Text(c, t).FontSize(textXs).LineHeight(lhXs).Padding(0, 0, 0, 30.875).Unselectable()
		tx.TextColor(fadeColor(tx, fgKey{}, fg, hoverDuration))
	})
	return b.Clicked()
}

// srcRow is the rows' shared shape: flex items-center gap-2.5 rounded-md
// px-2 py-1.5 hover:bg-muted data-[state=open]:bg-muted, a size-7 muted
// icon box, the label and an optional subtitle.
func (a *App) srcRow(c *ui.Context, p *theme.Palette, key, label, sub, tip string, menuOpen bool, icon func()) ui.Element {
	b := ui.ButtonBase(c.Key(key)).FillWidth().Gap(8.125).AlignItems(ui.Center).Padding(4.875, 6.5).Radius(radiusMd).
		Label(label).Tooltip(tip).Cursor(ui.CursorPointer).Transition(colorFade(hoverDuration))
	if b.Hovered() || menuOpen {
		b.Background(p.Muted)
	}
	b.Children(func() {
		ui.Box(c).Size(22.75, 22.75).Shrink(0).Radius(radiusMd).Background(p.Muted).Clip().Justify(ui.Center).AlignItems(ui.Center).
			Children(icon)
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).SingleLine().FillWidth().Unselectable()
			if sub != "" {
				ui.Text(c, sub).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().FillWidth().Unselectable()
			}
		})
	})
	return b
}

func srcIsHTTP(u string) bool { return srcHTTPScheme.MatchString(u) }

func (a *App) srcOutputRow(c *ui.Context, p *theme.Palette, key string, r *srcOutput, done func()) {
	st := &a.srcS().res
	isFile := r.Type == "file" && r.Path != ""
	target := r.key()
	label, sub := r.Title, r.Description
	switch {
	case isFile:
		if label == "" {
			label = msgBasename(r.Path)
		}
		if sub == "" {
			sub = filepath.Dir(r.Path)
		}
	case srcIsHTTP(target):
		// A local server is told apart by its port: two of them both
		// read "127.0.0.1".
		host := srcHostname(target)
		if pu, err := url.Parse(target); err == nil && pu.Port() != "" && srcLocalHost(pu.Hostname()) {
			host = pu.Host
		}
		if label == "" {
			label = host
		}
		if sub == "" {
			sub = target
		}
	default:
		if label == "" {
			label = target
		}
	}
	row := a.srcRow(c, p, key, label, sub, target, st.menu == key, func() {
		// FILE_TYPE_ICONS / GlobeIcon: the Material glyphs keep their colors.
		ic := msgFileIcon("website")
		if isFile {
			ic = msgFileIcon(msgFileKind(r.Path))
		}
		ui.Image(c, ic).Size(13, 13)
	})
	if row.Clicked() {
		a.srcToggleMenu(key)
	}
	a.srcRowMenu(c, p, key, row, func() {
		if isFile {
			if a.artS().wsID != "" && !a.srcIsExternalLocalDir(r.Path) && srcMenuAction(c, p, "pv", srcIcPanelRight, mzT("previewSidebar", "Preview in Artifacts Sidebar")) {
				a.srcOpenInSidebar(r.Path)
				done()
			}
			if webFileUI {
				if srcMenuAction(c, p, "download", apIDownload, webDownloadLabel()) {
					a.webDownloadPath(a.rcSide(), r.Path)
					done()
				}
			} else {
				if srcMenuAction(c, p, "open", srcIcAppWindow, mzT("openDefault", "Open with default app")) {
					srcOpenPath(a, r.Path)
					done()
				}
				if srcMenuAction(c, p, "reveal", srcIcFolderOpen, artRevealLabel()) {
					if mygo.App.IsReady() {
						a.rcReveal(r.Path)
					}
					done()
				}
			}
			if srcMenuAction(c, p, "copy", srcIcCopy, mzT("copyPath", "Copy path")) {
				c.WriteClipboard(r.Path)
				done()
			}
			return
		}
		if srcMenuAction(c, p, "browser", srcIcGlobe, mzT("openBrowser", "Open in browser")) {
			openExternal(target)
			done()
		}
		if srcMenuAction(c, p, "copy", srcIcCopy, mzT("copyLink", "Copy link")) {
			c.WriteClipboard(target)
			done()
		}
	})
}

func srcOpenPath(a *App, path string) {
	if !mygo.App.IsReady() {
		return
	}
	if err := a.rcOpenPath(path); err != nil { // rc_files.go
		a.showError(err.Error())
	}
}

func (a *App) srcSourceRow(c *ui.Context, p *theme.Palette, key string, s *srcSource, done func()) {
	st := &a.srcS().res
	att := s.kind == "attachment"
	label, tip := s.title, s.url
	if att {
		label = s.filename
		if s.filename != "" {
			tip = s.filename
		}
	} else if label == "" {
		label = srcHostname(s.url)
	}
	row := a.srcRow(c, p, key, label, "", tip, st.menu == key, func() {
		switch {
		case s.thumb != "":
			if pic := a.msgPic(s.thumb); pic.src != nil {
				ui.Image(c, pic.src).Size(22.75, 22.75).Fit(ui.Cover)
				return
			}
			ui.Image(c, msgFileIcon("image")).Size(13, 13)
		case att:
			ui.Image(c, msgFileIcon(msgFileKind(s.filename))).Size(13, 13)
		default:
			ui.Image(c, msgFileIcon("website")).Size(13, 13)
		}
	})
	if row.Clicked() {
		a.srcToggleMenu(key)
	}
	full := a.client.Own(s.url)
	if strings.HasPrefix(full, "/") && a.client != nil {
		full = a.client.Base + full
	}
	a.srcRowMenu(c, p, key, row, func() {
		if att {
			if a.artS().wsID != "" && strings.Contains(s.url, "/api/gallery/cache/") &&
				srcMenuAction(c, p, "pv", srcIcPanelRight, mzT("previewSidebar", "Preview in Artifacts Sidebar")) {
				a.srcPreviewAttachment(s.url, full)
				done()
			}
			if srcMenuAction(c, p, "open", srcIcAppWindow, mzT("open", "Open")) {
				openExternal(full)
				done()
			}
			if srcMenuAction(c, p, "copy", srcIcCopy, mzT("copyLink", "Copy link")) {
				c.WriteClipboard(s.url)
				done()
			}
			return
		}
		if srcMenuAction(c, p, "browser", srcIcGlobe, mzT("openBrowser", "Open in browser")) {
			srcOpenHTTP(s.url)
			done()
		}
		if srcMenuAction(c, p, "copy", srcIcCopy, mzT("copyLink", "Copy link")) {
			c.WriteClipboard(s.url)
			done()
		}
	})
}

func (a *App) srcToggleMenu(key string) {
	st := &a.srcS().res
	if st.menu == key {
		st.menu = ""
		return
	}
	if st.menu != "" {
		st.menuPres = presence{}
	}
	st.menu = key
}

// srcRowMenu is the row's DropdownMenu (side left, align start, offset 6,
// w-56 rounded-lg border bg-popover/95 p-1 shadow-lg backdrop-blur).
func (a *App) srcRowMenu(c *ui.Context, p *theme.Palette, key string, row ui.Element, items func()) {
	st := &a.srcS().res
	open := st.menu == key
	if !open && !((st.menuPres.was || st.menuPres.leaving) && st.menuItem == key) {
		return
	}
	shown := st.menuPres.shown(open)
	if open {
		st.menuItem = key
	}
	if !shown {
		return
	}
	ui.PopoverBase(c, row, &shown, func(panel ui.Element) {
		panel.AttachTo(row, ui.AnchorTopStart, ui.AnchorTopEnd).Margin(0, 6, 0, 0)
		st.menuPres.radix(panel, open, slide, 0, 1, 0)
		panel.Width(182).Radius(8.125).Border(1, p.Border).Padding(3.25).
			Shadow(0, 10, 15, -3, ui.RGBA(0, 0, 0, 0.1)).Shadow(0, 4, 6, -4, ui.RGBA(0, 0, 0, 0.1))
		frost(panel, !st.menuPres.leaving && !st.menuPres.entering, 8, p.Popover.Alpha(.95))
		panel.Children(func() {
			ui.Column(c).FillWidth().Gap(1.625).Children(items)
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			st.menu = ""
		}
	})
}

// srcMenuAction is MenuAction.
func srcMenuAction(c *ui.Context, p *theme.Palette, key string, icon *ui.SVG, label string) bool {
	b := ui.ButtonBase(c.Key("src-ma-"+key)).FillWidth().Gap(8.125).AlignItems(ui.Center).Padding(4.875, 6.5).Radius(radiusMd).
		Label(label).Cursor(ui.CursorPointer).Transition(colorFade(hoverDuration))
	if b.Hovered() {
		b.Background(p.Muted)
	}
	b.Children(func() {
		ui.Icon(c, icon).Size(13, 13).Shrink(0).TextColor(p.MutedForeground)
		ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).SingleLine().Grow(1).MinWidth(0).Unselectable()
	})
	return b.Clicked()
}

// srcIsExternalLocalDir reports whether path is a directory on this computer
// that is not in the active workspace's file tree (e.g. /Applications/Foo.app
// or an external/ignored folder), so the sidebar cannot preview or reveal it.
func (a *App) srcIsExternalLocalDir(path string) bool {
	s := a.artS()
	if a.artWorkspaceIsRemote(s) || !fileLinkIsDir(path) {
		return false
	}
	if rel, inWs := x1WorkspaceRel(path, s.wsPath); inWs {
		if rel == "" || x1TreeDir(s, rel) {
			return false
		}
		if n := artFindNode(s.files.tree, rel); n != nil {
			return false
		}
	}
	return true
}

// srcOpenInSidebar is the panel's openInSidebar: a workspace file opens by
// its relative path (the tree highlights it), an outside one by its
// absolute path; a directory only expands the tree down to it (or opens in
// Finder / File Explorer when it lives outside the tree).
func (a *App) srcOpenInSidebar(path string) {
	s := a.artS()
	if s.wsID == "" {
		return
	}
	rel, inWs := x1WorkspaceRel(path, s.wsPath) // x1_srcopen.go: workspaceRelativePath
	if inWs {
		if rel == "" {
			a.artOpen(artTabFiles)
			a.artSetExplorerCollapsed(s, false)
			return
		}
		if x1TreeDir(s, rel) { // x1_srcopen.go: isTreeDirectory, not the local disk
			a.artOpen(artTabFiles)
			a.artRevealPath(s, rel)
			return
		}
		if n := artFindNode(s.files.tree, rel); n != nil {
			a.artOpenChatFile(rel)
			a.artSetExplorerCollapsed(s, true)
			return
		}
	}
	if !a.artWorkspaceIsRemote(s) && fileLinkIsDir(path) {
		mxOpenDirOrReveal(path)
		return
	}
	target := rel
	if target == "" {
		target = path
	}
	a.artOpenChatFile(target)
	a.artSetExplorerCollapsed(s, true)
}

// srcPreviewAttachment resolves a gallery-cache attachment to its file and
// previews it in the dock, else opens the URL.
func (a *App) srcPreviewAttachment(u, full string) {
	if a.client == nil {
		openExternal(full)
		return
	}
	cl := a.client
	go func() {
		path, err := cl.SrcResolveAttachmentPath(a.ctx, u)
		a.update(func() {
			if err != nil || path == "" {
				openExternal(full)
				return
			}
			a.srcOpenInSidebar(path)
		})
	}()
}
