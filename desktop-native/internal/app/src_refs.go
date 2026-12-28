package app

// References: ReferenceChip (an @[label](alma://…) mention, in a user
// bubble or a reply) with its HoverCard, and AlmaLink (the alma://
// deep-link cards: new chat, compose, settings).

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ---- parsing ----

// srcRefKinds are REFERENCE_KINDS with REFERENCE_KIND_META's labels.
var srcRefKinds = map[string]string{
	"date": "Date", "file": "File", "project": "Project", "host": "Host", "agent": "Subagent", "skill": "Skill",
	"prompt": "Prompt", "thread": "Thread", "message": "Message", "snippet": "Snippet", "mission": "Mission",
	"plan": "Plan", "mcp": "MCP Server", "model": "Model", "memory": "Memory", "artifact": "Artifact",
	"tool": "Tool Call", "task": "Task", "provider": "Provider", "cron": "Scheduled Task", "module": "Module",
	"mail": "Email", "rearview": "Rearview", "bundle": "Record Bundle", "crystal": "Crystal",
	"scratch": "Temporary reference",
}

func srcKindLabel(kind string) string {
	return i18n.T("references.kinds."+kind, srcRefKinds[kind])
}

// srcRef is a parsed reference URI (parseReferenceUri).
type srcRef struct {
	kind, id string
}

// srcParseRef is parseReferenceUri: alma://<kind>/<segments>, the kind
// one of REFERENCE_KINDS and the segments as that kind needs.
func srcParseRef(raw string) (srcRef, bool) {
	t := strings.TrimSpace(raw)
	if t == "" || len(raw) > 4096 || !strings.HasPrefix(strings.ToLower(t), "alma://") {
		return srcRef{}, false
	}
	rest := t[len("alma://"):]
	if i := strings.IndexAny(rest, "?#"); i >= 0 {
		rest = rest[:i]
	}
	raws := strings.Split(rest, "/")
	host := strings.ToLower(raws[0])
	var segs []string
	for _, s := range raws[1:] {
		if s == "" {
			continue
		}
		if d, err := url.PathUnescape(s); err == nil {
			s = d
		}
		segs = append(segs, s)
	}
	if _, ok := srcRefKinds[host]; !ok {
		return srcRef{}, false
	}
	switch host {
	case "thread":
		if len(segs) == 0 || segs[0] == "new" {
			return srcRef{}, false
		}
		if len(segs) >= 3 && segs[1] == "message" {
			return srcRef{"message", segs[0] + "/" + segs[2]}, true
		}
		return srcRef{"thread", segs[0]}, true
	case "message":
		if len(segs) < 2 {
			return srcRef{}, false
		}
		return srcRef{"message", segs[0] + "/" + segs[1]}, true
	case "file", "plan", "mcp":
		if len(segs) < 1 {
			return srcRef{}, false
		}
		return srcRef{host, strings.Join(segs, "/")}, true
	case "model":
		if len(segs) < 2 {
			return srcRef{}, false
		}
		return srcRef{host, segs[0] + ":" + strings.Join(segs[1:], "/")}, true
	case "artifact":
		if len(segs) < 3 {
			return srcRef{}, false
		}
		return srcRef{host, strings.Join(segs, "/")}, true
	case "tool":
		if len(segs) < 2 {
			return srcRef{}, false
		}
		return srcRef{host, strings.Join(segs, "/")}, true
	}
	if len(segs) != 1 {
		return srcRef{}, false
	}
	return srcRef{host, segs[0]}, true
}

// srcSettingsSections are almaUri's VALID_SETTINGS_SECTIONS.
var srcSettingsSections = map[string]bool{
	"general": true, "providers": true, "agents": true, "channels": true, "workspace": true, "chat": true,
	"rtkSavings": true, "prompts": true, "memory": true, "activity": true, "computer-use": true, "mcp": true,
	"skills": true, "plugins": true, "hooks": true, "whisper": true, "tts": true, "people": true,
	"websearch": true, "chromeRelay": true, "ui": true, "themeConfig": true, "network": true,
	"keybindings": true, "data": true, "permissions": true, "usage": true, "about": true,
}

// srcCard is AlmaLink's CardData for the navigation namespaces.
type srcCard struct {
	icon            *ui.SVG
	title, subtitle string
	open            func()
}

// srcAlmaCard is parseAlmaUri + resolveCard for what is not a
// reference: thread/new, compose and settings. Nil is an invalid link.
func (a *App) srcAlmaCard(href, child string) *srcCard {
	if len(href) > 8192 {
		return nil
	}
	u, err := url.Parse(href)
	if err != nil {
		return nil
	}
	var segs []string
	for _, s := range strings.Split(u.Path, "/") {
		if s != "" {
			segs = append(segs, s)
		}
	}
	switch strings.ToLower(u.Host) {
	case "thread":
		if len(segs) == 0 || segs[0] == "new" {
			t := child
			if t == "" {
				t = "New chat"
			}
			return &srcCard{icon: srcIcMessageSquarePlus, title: t, open: func() { a.navigate("") }}
		}
	case "compose":
		q := u.Query()
		text, hasText := q.Get("text"), q.Has("text")
		thread := q.Get("thread")
		if len(text) > 4096 || len(thread) > 128 {
			return nil
		}
		preview := ""
		if text != "" {
			preview = srcClip(text, 60)
			if utf8.RuneCountInString(text) > 60 {
				preview += "…"
			}
		}
		title := child
		if title == "" {
			title = "Compose"
			if text != "" {
				title = "Draft message"
			}
		}
		sub := ""
		switch {
		case child != "" && preview != "" && child != preview:
			sub = preview
		case child == "":
			sub = preview
		}
		return &srcCard{icon: srcIcPencilLine, title: title, subtitle: sub, open: func() {
			target := a.current
			switch {
			case thread == "new":
				target = ""
			case thread != "":
				target = thread
			}
			if hasText && text != "" && a.draft != nil {
				a.draft[target] = text
			}
			if thread != "" {
				a.navigate(target)
			}
		}}
	case "settings":
		section, anchor := "", u.Fragment
		if len(segs) > 0 {
			section = segs[0]
			if !srcSettingsSections[section] {
				return nil
			}
		}
		label := section
		if label == "" {
			label = "general"
		}
		t := child
		if t == "" {
			t = "Settings · " + label
		}
		return &srcCard{icon: srcIcSettings, title: t, open: func() {
			if section == "" {
				a.openSettingsTab("general", "")
				return
			}
			a.openSettingsTab(section, anchor)
		}}
	}
	return nil
}

// ---- resolving (useSWR's caches) ----

// srcResolveRef starts resolving uri once; the chip's label and the
// card's facts read it.
func (a *App) srcResolveRef(uri, threadID string) *srcResolve {
	s := a.srcS()
	r := s.resolved[uri]
	if r != nil {
		return r
	}
	r = &srcResolve{loading: true}
	s.resolved[uri] = r
	if a.client == nil {
		r.loading = false
		return r
	}
	cl := a.client
	go func() {
		res, err := cl.ArtRefResolve(a.ctx, uri, threadID, false)
		a.update(func() {
			r.loading = false
			if err == nil {
				r.r = res
			}
			s.gen++
		})
	}()
	return r
}

func (a *App) srcLoadBacklinks(uri string) *srcBacklinks {
	s := a.srcS()
	b := s.backlinks[uri]
	if b == nil {
		b = &srcBacklinks{}
		s.backlinks[uri] = b
	}
	if b.loaded || b.loading || a.client == nil {
		return b
	}
	b.loading = true
	cl := a.client
	go func() {
		list, err := cl.PjBacklinks(a.ctx, uri, 8)
		a.update(func() {
			b.loading = false
			if err == nil {
				b.list, b.loaded = list, true
			}
		})
	}()
	return b
}

func (a *App) srcLoadRelated(uri string, again bool) *srcRelated {
	s := a.srcS()
	r := s.related[uri]
	if r == nil {
		r = &srcRelated{}
		s.related[uri] = r
	}
	if (r.loaded && !again) || r.loading || a.client == nil {
		return r
	}
	r.loading = true
	cl := a.client
	go func() {
		list, err := cl.PjRelatedRefs(a.ctx, uri)
		a.update(func() {
			r.loading = false
			if err == nil {
				r.list, r.loaded = list, true
			}
		})
	}()
	return r
}

// srcRewriteAlma titles the alma:// links that carry only their URI
// ([uri](uri), <uri>) once the reference resolves, so the chip reads
// the object's name, as the eager resolve does in ReferenceChip.
func (a *App) srcRewriteAlma(text string) string {
	var b strings.Builder
	last, changed := 0, false
	for i := 0; i < len(text); {
		j := strings.Index(text[i:], "alma://")
		if j < 0 {
			break
		}
		at := i + j
		end := at
		for end < len(text) && !strings.ContainsRune(" \t\n()<>[]\"'`", rune(text[end])) {
			end++
		}
		uri := text[at:end]
		i = end
		var start, stop int
		switch {
		case at > 0 && text[at-1] == '<' && end < len(text) && text[end] == '>':
			start, stop = at-1, end+1
		case at >= 2 && text[at-1] == '(' && text[at-2] == ']' && end < len(text) && text[end] == ')':
			// [label](uri): only when the label is the uri itself.
			if !strings.HasSuffix(text[:at-2], "["+uri) {
				continue
			}
			start, stop = at-2-len(uri)-1, end+1
		default:
			continue
		}
		if start < last {
			continue
		}
		if _, ok := srcParseRef(uri); !ok {
			continue
		}
		r := a.srcResolveRef(uri, a.current)
		if r.r == nil || r.r.Title == "" {
			continue
		}
		b.WriteString(text[last:start])
		b.WriteString("[")
		b.WriteString(pjEscapeLabel(srcStripInline(r.r.Title)))
		b.WriteString("](")
		b.WriteString(uri)
		b.WriteString(")")
		last, changed = stop, true
	}
	if !changed {
		return text
	}
	b.WriteString(text[last:])
	return b.String()
}

// srcStripInline is stripInlineReferences: @[label](alma://…) as @label.
func srcStripInline(t string) string {
	if !strings.Contains(t, "@[") {
		return t
	}
	var b strings.Builder
	for i := 0; i < len(t); {
		if t[i] == '@' {
			if m := cmpRefInline.FindStringSubmatchIndex(t[i:]); m != nil {
				if _, ok := srcParseRef(t[i+m[4] : i+m[5]]); ok {
					b.WriteString("@")
					b.WriteString(t[i+m[2] : i+m[3]])
					i += m[1]
					continue
				}
			}
		}
		b.WriteByte(t[i])
		i++
	}
	return b.String()
}

// ---- the chip ----

// srcChip is what a chip shows: its label, kind, and whether its object
// is gone (missing) or a temporary reference that ran out (expired).
type srcChip struct {
	uri, label, kind string
	missing, expired bool
}

func (a *App) srcChipOf(uri, label string) srcChip {
	ref, _ := srcParseRef(uri)
	ch := srcChip{uri: uri, label: label, kind: ref.kind}
	if ch.kind == "" {
		ch.kind = "file"
	}
	var res *srcResolve
	if label == "" || ref.kind == "scratch" {
		res = a.srcResolveRef(uri, a.current)
	} else {
		res = a.srcS().resolved[uri]
	}
	if ch.label == "" {
		switch {
		case res != nil && res.r != nil && res.r.Title != "":
			ch.label = res.r.Title
		case ref.id != "":
			ch.label = ref.id
		default:
			ch.label = uri
		}
	}
	if res != nil && res.r != nil && !res.r.Exists {
		ch.missing = true
		if ref.kind == "scratch" {
			var pl struct {
				Expired bool `json:"expired"`
			}
			_ = json.Unmarshal(res.r.Payload, &pl)
			ch.expired = pl.Expired
		}
	}
	return ch
}

// srcChipGeom is the chip's box for text of size sz: inline-flex
// items-baseline gap-1 rounded-[4px] border px-1.5 py-px text-[0.92em]
// leading-[1.35], the label on the line's baseline, the 12px icon centered.
type srcChipGeom struct {
	f, lh, w, h, ascent, textTop, labelW, suffixW float32
	label, suffix                                 string
}

func (a *App) srcMeasure(text string, size float32, weight int) (float32, float32) {
	s := a.srcS()
	if s.ctx != nil {
		if w, h := s.ctx.MeasureText(0, ui.Span{Text: text, Size: size, Weight: weight}); w > 0 || h > 0 {
			return w, h
		}
	}
	return float32(utf8.RuneCountInString(text)) * size * .56, size * 1.19
}

func (a *App) srcChipGeom(ch *srcChip, sz float32) srcChipGeom {
	g := srcChipGeom{f: .92 * sz}
	g.lh = 1.35 * g.f
	g.label = srcClip(ch.label, 80)
	g.labelW, _ = a.srcMeasure(g.label, g.f, 0)
	_, hn := a.srcMeasure("Ag", g.f, 0)
	g.h = g.lh + 4
	g.textTop = 2 + (g.lh-hn)/2
	g.ascent = g.textTop + (hn-1.19*g.f)/2 + .95*g.f
	g.w = 2 + 4.875*2 + 12 + 3.25 + g.labelW
	if ch.expired {
		g.suffix = "· " + i18n.T("references.chip.expired", "reference expired")
		g.suffixW, _ = a.srcMeasure(g.suffix, g.f*.85, 0)
		g.w += 3.25 + g.suffixW
	}
	return g
}

// srcPaintChip paints a chip in r. cur is the inline variant's current
// color (its border, wash and text); a zero cur is the card variant.
func srcPaintChip(p *ui.Painter, pal *theme.Palette, r ui.Rect, ch *srcChip, g *srcChipGeom, cur ui.Color, hov float32) {
	fa1ChipPainted(ch.uri, r, cur, g.f, hov) // fa1_dnd.go: the drag copy's look
	alpha := float32(1)
	if ch.missing {
		alpha = .6
	}
	fg := cur
	if cur == (ui.Color{}) {
		fg = pal.Foreground
		bg := srcMix(pal.Muted.Alpha(.4), pal.Muted, hov)
		bd := srcMix(pal.Border.Alpha(.6), pal.Border, hov)
		p.Fill(r, bg.Alpha(alpha), 4)
		p.Stroke(r, bd.Alpha(alpha), 4, 1)
	} else {
		p.Fill(r, cur.Alpha((.08+.06*hov)*alpha), 4)
		p.Stroke(r, cur.Alpha(.25*alpha), 4, 1)
	}
	fg = fg.Alpha(alpha)
	x := r.X + 1 + 4.875
	p.Icon(cmpRefIcon(ch.kind), ui.Rect{X: x, Y: r.Y + (r.H-12)/2, W: 12, H: 12}, fg.Alpha(.8))
	x += 12 + 3.25
	strike := ch.missing && !ch.expired || ch.expired
	p.RichText(x, r.Y+g.textTop, 0, ui.Span{Text: g.label, Size: g.f, Color: fg, Strikethrough: strike})
	if g.suffix != "" {
		_, hs := p.MeasureText(0, ui.Span{Text: g.suffix, Size: g.f * .85})
		p.RichText(x+g.labelW+3.25, r.Y+g.ascent-(hs-1.19*g.f*.85)/2-.95*g.f*.85, 0, ui.Span{Text: g.suffix, Size: g.f * .85, Color: fg})
	}
}

func srcMix(a, b ui.Color, t float32) ui.Color { return a.Mix(b, t) }

// srcAlmaObject is the chip an alma:// link in a reply shows: a
// reference's card-variant ReferenceChip, else AlmaLink's card, else the
// struck-through invalid link.
func (a *App) srcAlmaObject(dest, text string, size float32) (markdown.InlineObject, bool) {
	o, ok := a.srcAlmaBox(dest, text, size)
	return srcChipRoom(o, mzOccTouch(dest)), ok
}

func (a *App) srcAlmaBox(dest, text string, size float32) (markdown.InlineObject, bool) {
	key, dest := mzOccSplit(dest) // mz_src.go: one hover per occurrence
	text = mzOccStrip(text)
	s := a.srcS()
	label := text
	if label == dest {
		label = ""
	}
	if _, ok := srcParseRef(dest); ok {
		ch := a.srcChipOf(dest, label)
		g := a.srcChipGeom(&ch, size)
		s.labels[dest] = ch.label
		return markdown.InlineObject{Width: g.w, Height: g.ascent, Depth: g.h - g.ascent, Draw: func(p *ui.Painter, r ui.Rect) {
			if s.pal == nil {
				return
			}
			live := ch
			if res := s.resolved[dest]; res != nil && res.r != nil && !res.r.Exists {
				live.missing = true
			}
			srcPaintChip(p, s.pal, r, &live, &g, ui.Color{}, s.hov[key])
		}}, true
	}
	card := a.srcAlmaCard(dest, label)
	if card == nil {
		// inline-flex rounded-md bg-muted/50 px-1.5 py-0.5 text-xs
		// text-muted-foreground/70 line-through
		t := text
		if t == "" {
			t = dest
		}
		t = srcClip(t, 80)
		w, hn := a.srcMeasure(t, textXs, 0)
		top := 1.625 + (13-hn)/2
		asc := top + (hn-1.19*textXs)/2 + .95*textXs
		return markdown.InlineObject{Width: w + 9.75, Height: asc, Depth: 16.25 - asc, Draw: func(p *ui.Painter, r ui.Rect) {
			if s.pal == nil {
				return
			}
			p.Fill(r, s.pal.Muted.Alpha(.5), radiusMd)
			fg := s.pal.MutedForeground.Alpha(.7)
			p.RichText(r.X+4.875, r.Y+top, 0, ui.Span{Text: t, Size: textXs, Color: fg, Strikethrough: true, DecorationColor: s.pal.MutedForeground.Alpha(.4)})
		}}, true
	}
	s.cards[dest] = card
	// inline-flex items-center gap-1.5 rounded-md border border-border/60
	// bg-muted/40 px-2 py-0.5 text-sm font-medium; the icon's bottom is the
	// box's baseline.
	title := srcClip(card.title, 28)
	tw, hn := a.srcMeasure(title, textSm, 500)
	sub := ""
	var sw float32
	if card.subtitle != "" {
		sub = srcClip("· "+card.subtitle, 22)
		sw, _ = a.srcMeasure(sub, textXs, 0)
	}
	w := 2 + 13 + 14 + 4.875 + tw + 4.875 + 12
	if sub != "" {
		w += sw + 4.875
	}
	const h, asc = 21.5, 17.75
	return markdown.InlineObject{Width: w, Height: asc, Depth: h - asc, Draw: func(p *ui.Painter, r ui.Rect) {
		pal := s.pal
		if pal == nil {
			return
		}
		hov := s.hov[key]
		p.Fill(r, srcMix(pal.Muted.Alpha(.4), pal.Muted, hov), radiusMd)
		p.Stroke(r, srcMix(pal.Border.Alpha(.6), pal.Border, hov), radiusMd, 1)
		x := r.X + 1 + 6.5
		p.Icon(card.icon, ui.Rect{X: x, Y: r.Y + (h-14)/2, W: 14, H: 14}, pal.Primary)
		x += 14 + 4.875
		ty := r.Y + 2.625 + (16.25-hn)/2
		p.RichText(x, ty, 0, ui.Span{Text: title, Size: textSm, Weight: 500, Color: pal.Foreground})
		x += tw + 4.875
		if sub != "" {
			_, hs := p.MeasureText(0, ui.Span{Text: sub, Size: textXs})
			p.RichText(x, ty+(hn-hs)/2+.5, 0, ui.Span{Text: sub, Size: textXs, Color: pal.MutedForeground})
			x += sw + 4.875
		}
		p.Icon(srcIcArrowUpRight, ui.Rect{X: x, Y: r.Y + (h-12)/2, W: 12, H: 12}, pal.MutedForeground)
	}}, true
}

// srcAlmaElement is an alma:// link's element in a reply: its hover, its
// click (a reference reads in the dock's Mentions; a card navigates), and
// the hover card's anchor.
func (a *App) srcAlmaElement(dest string, l ui.Element) {
	key, dest := mzOccSplit(dest) // mz_src.go
	s := a.srcS()
	l.Cursor(ui.CursorPointer)
	if _, ok := srcParseRef(dest); ok {
		a.srcChipElement(key, dest, s.labels[dest], l)
		return
	}
	card := s.cards[dest]
	if card == nil {
		return
	}
	v := float32(0)
	if l.Hovered() {
		v = 1
	}
	s.hov[key] = fadeValue(l, srcHovKey{}, v, hoverDuration)
	if l.Clicked() {
		card.open()
	}
}

// srcPlainElement is a plain alma:// link's click: the deep link it is
// (a reference reads in the dock's Mentions, a card navigates).
func (a *App) srcPlainElement(uri string, l ui.Element) {
	// wrap-anywhere font-medium text-primary underline
	l.Cursor(ui.CursorPointer).Tooltip(uri).Underline().FontWeight(500)
	if !l.Clicked() {
		return
	}
	if a.sessionLinkOpen(uri) { // a conversation's link goes to it
		return
	}
	if ref, ok := srcParseRef(uri); ok {
		a.artMentionOpenEphemeral(&artMentionToken{URI: uri, Kind: ref.kind})
		return
	}
	if card := a.srcAlmaCard(uri, ""); card != nil {
		card.open()
	}
}

// srcChipElement wires a reference chip's element: hover (its wash and
// the HoverCard's open delay), click.
func (a *App) srcChipElement(key, uri, label string, l ui.Element) {
	s := a.srcS()
	s.anchors[key] = l
	hovered := l.Hovered()
	v := float32(0)
	if hovered {
		v = 1
	}
	s.hov[key] = fadeValue(l, srcHovKey{}, v, hoverDuration)
	rc := &s.ref
	if hovered {
		if rc.hotDest != key {
			rc.hotDest, rc.hotSince = key, time.Time{} // srcRefCardTick stamps it
		}
		rc.hotSeen = true
		if !rc.open || rc.dest != key {
			rc.pendURI, rc.pendLabel = uri, label
		}
	}
	if l.Clicked() {
		rc.open = false
		// A conversation's chip goes to the conversation in one click, as
		// a link does; its HoverCard still reads it in place (Discord:
		// jujuxia). Other references read in the dock's Mentions.
		if a.sessionLinkOpen(uri) {
			return
		}
		ref, _ := srcParseRef(uri)
		kind := ref.kind
		if kind == "" {
			kind = "file"
		}
		a.artMentionOpenEphemeral(&artMentionToken{URI: uri, Label: label, Kind: kind})
	}
	a.w8ChipDrag(l, uri, label) // w8_dnd.go: referenceDragProps
}

// ---- the user bubble ----

type srcSeg struct {
	text       string
	uri, label string
}

// srcUserText is the user bubble's text: plain, or with its
// @[label](alma://…) tokens as inline chips (variant="inline", in the
// bubble's color).
func (a *App) srcUserText(c *ui.Context, p *theme.Palette, m *api.Message, txt string) ui.Element {
	if !strings.Contains(txt, "@[") {
		return ui.Text(c, txt)
	}
	segs := srcUserSegments(txt)
	if len(segs) == 1 && segs[0].uri == "" {
		return ui.Text(c, txt)
	}
	s := a.srcS()
	s.ctx, s.pal = c, p
	cur := p.ChatUserFg
	type obj struct {
		at  int
		ch  srcChip
		g   srcChipGeom
		key string
	}
	objs := make([]obj, 0, 4)
	el := ui.RichText(c)
	el.Children(func() {
		at := 0
		n := 0
		for _, sg := range segs {
			if sg.uri == "" {
				ui.RichText(c, ui.Span{Text: sg.text, Size: textBody, Color: cur})
				at += utf8.RuneCountInString(sg.text)
				continue
			}
			n++
			ch := a.srcChipOf(sg.uri, sg.label)
			g := a.srcChipGeom(&ch, textBody)
			key := "u:" + m.ID + ":" + sg.uri + ":" + strconv.Itoa(n)
			objs = append(objs, obj{at, ch, g, key})
			l := ui.Link(c, "", "")
			l.Children(func() {
				ui.RichText(c, ui.Span{Text: "￼", ObjectWidth: g.w, ObjectHeight: g.ascent, ObjectDescent: g.h - g.ascent})
			})
			a.srcChipElement(key, sg.uri, ch.label, l)
			l.Cursor(ui.CursorPointer)
			at++
		}
	})
	el.DrawObjects(func(pa *ui.Painter, at int, r ui.Rect) {
		for i := range objs {
			if objs[i].at == at {
				o := &objs[i]
				srcPaintChip(pa, p, r, &o.ch, &o.g, cur, s.hov[o.key])
				return
			}
		}
	})
	return el
}

// srcUserSegments splits a user text at its inline reference tokens
// (extractInlineReferences: @[label](alma://…) whose URI parses).
func srcUserSegments(t string) []srcSeg {
	var out []srcSeg
	last := 0
	for i := 0; i < len(t); {
		k := strings.IndexByte(t[i:], '@')
		if k < 0 {
			break
		}
		at := i + k
		lim := min(len(t), at+4400)
		if m := cmpRefInline.FindStringSubmatchIndex(t[at:lim]); m != nil {
			uri := t[at+m[4] : at+m[5]]
			if _, ok := srcParseRef(uri); ok {
				if at > last {
					out = append(out, srcSeg{text: t[last:at]})
				}
				out = append(out, srcSeg{uri: uri, label: t[at+m[2] : at+m[3]]})
				i = at + m[1]
				last = i
				continue
			}
		}
		i = at + 1
	}
	if last < len(t) {
		out = append(out, srcSeg{text: t[last:]})
	}
	return out
}
