package app

// WebSearch results: collectWebSearchResults, cleanCitationText, and the
// "Used N sources" list (WebSearchSources) under a finished reply and in
// the WebSearch tool's result.

import (
	"cmp"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// srcIsWebSearch is isWebSearchTool.
func srcIsWebSearch(pt *api.Part) bool {
	if pt.Type == "dynamic-tool" {
		return pt.ToolName == "WebSearch" || pt.ToolName == "web_search"
	}
	return pt.Type == "tool-WebSearch" || pt.Type == "tool-web_search" || pt.Type == "tool-websearch"
}

// srcParseOutput is parseWebSearchOutput: an object with a string query
// and a results array, keeping the items with a string title and url.
func srcParseOutput(raw json.RawMessage) (string, []srcResult, bool) {
	if len(raw) == 0 || raw[0] != '{' {
		return "", nil, false
	}
	var o struct {
		Query   json.RawMessage   `json:"query"`
		Results []json.RawMessage `json:"results"`
	}
	if json.Unmarshal(raw, &o) != nil || len(o.Query) == 0 || o.Query[0] != '"' || o.Results == nil {
		return "", nil, false
	}
	var q string
	_ = json.Unmarshal(o.Query, &q)
	items := make([]srcResult, 0, len(o.Results))
	for _, it := range o.Results {
		var probe struct {
			Title json.RawMessage `json:"title"`
			URL   json.RawMessage `json:"url"`
		}
		if json.Unmarshal(it, &probe) != nil || len(probe.Title) == 0 || probe.Title[0] != '"' || len(probe.URL) == 0 || probe.URL[0] != '"' {
			continue
		}
		var r srcResult
		if json.Unmarshal(it, &r) != nil {
			// A field of another type (a numeric snippet): keep what reads.
			_ = json.Unmarshal(probe.Title, &r.Title)
			_ = json.Unmarshal(probe.URL, &r.URL)
		}
		items = append(items, r)
	}
	return q, items, true
}

// srcPartsSig changes when a tool part's state or output does: what the
// message's results hang on. It walks the parts without allocating.
func srcPartsSig(m *api.Message) uint64 {
	h := uint64(len(m.Message.Parts))
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		if pt.Type == "text" || pt.Type == "reasoning" {
			continue
		}
		h = h*1099511628211 + uint64(len(pt.Output))*31 + uint64(len(pt.State)) + uint64(i)
	}
	return h
}

// srcCites returns the message's WebSearch results by citation number
// (citationIndex, else its place + 1), parsed once per change of its parts.
func (a *App) srcCites(m *api.Message) *srcMsgCites {
	if m.Role() != "assistant" {
		return nil
	}
	s := a.srcS()
	sig := srcPartsSig(m)
	if mc := s.cites[m.ID]; mc != nil && mc.sig == sig {
		return mc
	}
	mc := &srcMsgCites{sig: sig}
	var found []srcResult
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		if !(strings.HasPrefix(pt.Type, "tool-") || pt.Type == "dynamic-tool") {
			continue
		}
		if !srcIsWebSearch(pt) {
			mc.pages = append(mc.pages, srcSearchPages(pt)...)
			continue
		}
		if _, items, ok := srcParseOutput(pt.Output); ok {
			found = append(found, items...)
		}
	}
	mc.results = srcLinked(found)
	if len(mc.results) > 0 {
		mc.byIndex = make(map[int]*srcResult, len(mc.results))
		at := 0
		for i := range found {
			if !found[i].linked() {
				continue
			}
			n := i + 1
			if ci := found[i].CitationIndex; ci != nil {
				n = *ci
			}
			mc.byIndex[n] = &mc.results[at]
			at++
		}
	}
	s.cites[m.ID] = mc
	return mc
}

var (
	srcCleanAlma    = lazyre.New(`(?i)\.*\s*\[alma\b[^\]]*\]`)
	srcCleanImage   = lazyre.New(`!\[[^\]]*\]\([^)]*\)`)
	srcCleanLink    = lazyre.New(`\[([^\]]*)\]\([^)]*\)`)
	srcCleanHeading = lazyre.New(`(?m)^\s{0,3}#{1,6}\s+`)
	srcCleanBullet  = lazyre.New(`(?m)^\s{0,3}[-*+]\s+`)
	srcCleanQuote   = lazyre.New(`(?m)^\s{0,3}>\s?`)
	srcCleanHashes  = lazyre.New(`(^|\s)#{2,6}\s+`)
	srcCleanMarks   = lazyre.New("[*_`~]+")
	srcCleanSpace   = lazyre.New(`\s+`)
)

// srcCleanCitationText is cleanCitationText: scraped Markdown as plain
// text for a preview.
func srcCleanCitationText(t string) string {
	if t == "" {
		return ""
	}
	t = srcCleanAlma.ReplaceAllString(t, " ")
	t = y1StorageTruncatedCite.ReplaceAllString(t, " ") // y1: b1a227cd
	t = srcCleanImage.ReplaceAllString(t, "")
	t = srcCleanLink.ReplaceAllString(t, "$1")
	t = srcCleanHeading.ReplaceAllString(t, "")
	t = srcCleanBullet.ReplaceAllString(t, "")
	t = srcCleanQuote.ReplaceAllString(t, "")
	t = srcCleanHashes.ReplaceAllString(t, "$1")
	t = srcCleanMarks.ReplaceAllString(t, "")
	t = srcCleanSpace.ReplaceAllString(t, " ")
	return strings.TrimSpace(t)
}

// srcHostname is getHostname: the host without www., else the url itself.
func srcHostname(u string) string {
	pu, err := url.Parse(u)
	if err != nil || pu.Host == "" {
		return u
	}
	return strings.TrimPrefix(pu.Hostname(), "www.")
}

// srcFavicon is the favicon <img> of a result: 16px, hidden once it fails.
func (a *App) srcFavicon(c *ui.Context, u string, size float32) {
	pu, err := url.Parse(u)
	if err != nil || pu.Hostname() == "" {
		return
	}
	f := a.favicon(pu.Hostname())
	msgFaviconsMu.Lock()
	missed := f.missed
	msgFaviconsMu.Unlock()
	if missed {
		return
	}
	ui.Box(c).Size(size, size).Shrink(0).DrawOver(func(p *ui.Painter, r ui.Rect) {
		msgFaviconsMu.Lock()
		src := f.src
		msgFaviconsMu.Unlock()
		if src != nil {
			p.Image(src, r, ui.Contain)
		}
	})
}

// srcOpenHTTP is useOpenHttpLink. The dock's in-app browser is not the
// native dock's yet, so links open in the system browser.
func srcOpenHTTP(u string) { openExternal(u) }

type srcChevKey struct{}
type srcExtKey struct{}

// srcSourcesList is WebSearchSources: the collapsible "Used N sources"
// and its rows, closed at first.
func (a *App) srcSourcesList(c *ui.Context, p *theme.Palette, key string, results []srcResult, mb float32) {
	if len(results) == 0 {
		return
	}
	s := a.srcS()
	st := s.sources[key]
	if st == nil {
		st = &srcCollapsible{}
		s.sources[key] = st
	}
	// not-prose mb-4 text-primary text-xs
	ui.Column(c.Key("src-sources-"+key)).Margin(0, 0, mb, 0).AlignItems(ui.Start).Children(func() {
		trig := ui.ButtonBase(c).Gap(6.5).AlignItems(ui.Center).Label(mzUsedSources(len(results)))
		trig.Children(func() {
			ui.Text(c, mzUsedSources(len(results))).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Primary).Unselectable()
			ch := ui.Icon(c.Key(srcChevKey{}), srcIcChevronDown).Size(13, 13).TextColor(p.Primary)
			mcChevron(c, ch, st.open)
		})
		if trig.Clicked() {
			a.w5FloorLetGo(c)
			st.open = !st.open
		}
		a.msgCollapse(c, "src:"+key, st.open, func() {
			body := ui.Column(c).Margin(6.5, 0, 0, 0).Gap(2).AlignItems(ui.Start)
			body.Children(func() {
				for i := range results {
					r := &results[i]
					row := ui.ButtonBase(c.Key(fmt.Sprint("r", i))).Gap(6.5).Padding(2.5, 6).Margin(0, -6).Radius(radiusSm).
						AlignItems(ui.Center).Tooltip(r.Title).Label(r.Title).Cursor(ui.CursorPointer)
					hov := row.Hovered()
					if hov {
						row.Background(rowHover(p))
					}
					row.Transition(colorFade(hoverDuration))
					row.Children(func() {
						a.srcFavicon(c, r.URL, 13)
						ui.Text(c, r.Title).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Primary).
							MaxWidth(300).SingleLine().Unselectable()
						ui.Text(c, "("+srcHostname(r.URL)+")").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0).Unselectable()
						ic := ui.Icon(c, srcIcExternalLink).Size(9.75, 9.75).Shrink(0).TextColor(p.Primary)
						o := float32(0)
						if hov {
							o = 1
						}
						ic.Opacity(fadeValue(ic, srcExtKey{}, o, hoverDuration))
					})
					if row.Clicked() {
						a.mxOpenHTTP(r.URL, c.Modifiers())
					}
				}
			})
		})
	})
}

// srcMessageSources is the reply's sources summary: once it is done, its
// WebSearch results under `mt-4 pt-3 border-t border-border/50`.
func (a *App) srcMessageSources(c *ui.Context, p *theme.Palette, m *api.Message, streaming bool) {
	if streaming {
		return
	}
	mc := a.srcCites(m)
	if mc == nil || len(mc.results)+len(mc.pages) == 0 {
		return
	}
	list := mc.results
	if len(mc.pages) > 0 {
		list = append(list[:len(list):len(list)], mc.pages...)
	}
	// mt-4 sits on the parts' space-y-2 in the DOM, which the row's gap
	// and the prose's own trailing space already give here; mb-4 collapses
	// with the end resources' margin there, so it is left to that.
	ui.Column(c.Key("src-msg-sources")).FillWidth().Margin(6.5, 0, 0, 0).Padding(9.75, 0, 0, 0).
		BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.5)).Children(func() {
		a.srcSourcesList(c, p, "m:"+m.ID, list, 0)
	})
}

// srcWebSearchResult is the WebSearch tool's result: the query and its
// sources in a muted card. False leaves another tool's (or an unreadable
// output) to the default result.
func (a *App) srcWebSearchResult(c *ui.Context, p *theme.Palette, pt *api.Part) bool {
	if !srcIsWebSearch(pt) || len(pt.Output) == 0 {
		return false
	}
	s := a.srcS()
	key := pt.ToolCallID
	tr := s.tools[key]
	if tr == nil || tr.n != len(pt.Output) {
		tr = &srcToolResult{n: len(pt.Output)}
		var items []srcResult
		tr.query, items, tr.ok = srcParseOutput(pt.Output)
		tr.items = srcLinked(items)
		for _, it := range items {
			if w := strings.TrimSpace(cmp.Or(it.Snippet, it.Summary)); !it.linked() && w != "" {
				tr.words = w
				break
			}
		}
		s.tools[key] = tr
	}
	if !tr.ok {
		return false
	}
	// space-y-2 p-4 > h4 + rounded-md border border-muted bg-muted/40
	// px-4 py-3 text-sm space-y-2
	ui.Column(c).FillWidth().Padding(13).Gap(6.5).Children(func() {
		a.msgSectionTitle(c, p, "toolBlock.result", "Result")
		ui.Column(c).FillWidth().Radius(radiusMd).Border(1, p.Muted).Background(p.Muted.Alpha(.4)).
			Padding(9.75, 13).Gap(6.5).Children(func() {
			ui.Text(c, tr.query).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Selectable()
			if tr.words != "" {
				ui.Text(c, tr.words).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(12).Selectable()
			}
			a.srcSourcesList(c, p, "t:"+key, tr.items, 13)
		})
	})
	return true
}
