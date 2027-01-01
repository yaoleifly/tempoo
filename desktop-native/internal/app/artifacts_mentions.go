package app

// The Mentions tab: MentionInspector. What the draft has attached with
// `@`, one tab each, showing the object's content or how to use it.
//
// The composer owns the draft, so it drives this page through the hooks
// below (artMentionsSetDraft, artMentionArm, artMentionOpenEphemeral,
// artMentionsAfterSend); each keeps s.mentionsVisible as
// mentionPageVisibleAtom: armed, or a tab, or something being read.

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// artMentionToken is ComposerReferenceToken.
type artMentionToken struct {
	URI   string `json:"uri"`
	Label string `json:"label"`
	Kind  string `json:"kind"`
}

// artMentionTab is MentionTab.
type artMentionTab struct {
	tok      artMentionToken
	pinned   bool
	attached bool
}

const (
	artMentionPinsKey = "alma:mention-pins"
	artMentionPinsMax = 32
)

// artMentionsState is the tab's own state. It is not the workspace's:
// the strip outlives a workspace switch, as the atoms do.
type artMentionsState struct {
	loaded    bool
	armed     bool
	tabs      []artMentionTab
	ephemeral *artMentionToken
	requested string

	resURI   string // the uri resolved (or being resolved)
	resolved *api.ArtResolvedRef
	loading  bool
	err      string
	seq      int

	renaming   bool
	renameText string
	confirmDel bool
	busy       bool
}

func (st *artMentionsState) bind(a *App, s *artState) {
	st.load(s)
	st.resURI = "" // the thread may differ: resolve again
}

func (st *artMentionsState) leave(a *App, s *artState) {}

func (st *artMentionsState) fileChanged(a *App, s *artState, path, event string) {}

// load seeds the strip with the pins kept from the last run.
func (st *artMentionsState) load(s *artState) {
	if st.loaded {
		return
	}
	st.loaded = true
	var pins []artMentionToken
	if artPrefGet(artMentionPinsKey, &pins) {
		seen := map[string]bool{}
		for _, t := range pins {
			if t.URI == "" || t.Kind == "" || seen[t.URI] {
				continue
			}
			seen[t.URI] = true
			st.tabs = append(st.tabs, artMentionTab{tok: t, pinned: true})
			if len(st.tabs) >= artMentionPinsMax {
				break
			}
		}
	}
	st.sync(s)
}

// sync is mentionPageVisibleAtom.
func (st *artMentionsState) sync(s *artState) {
	s.mentionsVisible = st.armed || len(st.tabs) > 0 || st.ephemeral != nil
}

// setTabs replaces the strip and writes its pinned subset back.
func (st *artMentionsState) setTabs(s *artState, next []artMentionTab) {
	was, now := artMentionPins(st.tabs), artMentionPins(next)
	st.tabs = next
	if !artMentionPinsEqual(was, now) {
		if len(now) > artMentionPinsMax {
			now = now[len(now)-artMentionPinsMax:]
		}
		artPrefSet(artMentionPinsKey, now)
	}
	st.sync(s)
}

func artMentionPins(tabs []artMentionTab) []artMentionToken {
	out := []artMentionToken{}
	for _, t := range tabs {
		if t.pinned {
			out = append(out, t.tok)
		}
	}
	return out
}

func artMentionPinsEqual(a, b []artMentionToken) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// artMentionReconcile is reconcileMentionTabs: a token opens a tab,
// removing it closes the tab unless pinned.
func artMentionReconcile(open []artMentionTab, tokens []artMentionToken) []artMentionTab {
	live := map[string]artMentionToken{}
	for _, t := range tokens {
		live[t.URI] = t
	}
	var out []artMentionTab
	seen := map[string]bool{}
	for _, tab := range open {
		_, ok := live[tab.tok.URI]
		if !tab.pinned && !ok {
			continue
		}
		tab.attached = ok
		out = append(out, tab)
		seen[tab.tok.URI] = true
	}
	for _, t := range tokens {
		if !seen[t.URI] {
			seen[t.URI] = true
			out = append(out, artMentionTab{tok: t, attached: true})
		}
	}
	return out
}

// strip is the tabs shown: the attached ones, then the one being read.
func (st *artMentionsState) strip() []artMentionTab {
	if st.ephemeral == nil {
		return st.tabs
	}
	for _, t := range st.tabs {
		if t.tok.URI == st.ephemeral.URI {
			return st.tabs
		}
	}
	return append(append([]artMentionTab(nil), st.tabs...), artMentionTab{tok: *st.ephemeral})
}

// active is resolveActiveMention.
func (st *artMentionsState) active(tabs []artMentionTab) string {
	if len(tabs) == 0 {
		return ""
	}
	for _, t := range tabs {
		if st.requested != "" && t.tok.URI == st.requested {
			return st.requested
		}
	}
	return tabs[len(tabs)-1].tok.URI
}

// --- the composer's hooks ---

// artMentionsSetDraft reconciles the strip with the draft's tokens; the
// composer calls it on every draft change.
func (a *App) artMentionsSetDraft(tokens []artMentionToken) {
	s := a.artS()
	st := &s.ment
	st.load(s)
	st.setTabs(s, artMentionReconcile(st.tabs, tokens))
}

// artMentionArm is mentionArmedAtom: a bare `@` opens the empty page.
func (a *App) artMentionArm(on bool) {
	s := a.artS()
	s.ment.load(s)
	s.ment.armed = on
	s.ment.sync(s)
}

// artMentionOpenEphemeral reads a reference from a sent message (nil puts
// it away); opening one brings the dock to the Mentions tab.
func (a *App) artMentionOpenEphemeral(tok *artMentionToken) {
	s := a.artS()
	st := &s.ment
	st.load(s)
	st.ephemeral = tok
	if tok != nil {
		st.requested = tok.URI
	}
	st.sync(s)
	if tok != nil {
		a.artSetTab(artTabMentions)
		a.artSetOpen(true)
	}
}

// artMentionsAfterSend is tabsAfterSend: only pins survive a send.
func (a *App) artMentionsAfterSend() {
	s := a.artS()
	st := &s.ment
	st.load(s)
	var next []artMentionTab
	for _, t := range st.tabs {
		if t.pinned {
			t.attached = false
			next = append(next, t)
		}
	}
	st.armed = false
	st.setTabs(s, next)
}

// --- the page ---

// artMentionResolve fetches the active reference when it changes.
func (a *App) artMentionResolve(s *artState, uri string, force bool) {
	st := &s.ment
	if uri == "" {
		st.resURI, st.resolved, st.loading, st.err = "", nil, false, ""
		return
	}
	if !force && st.resURI == uri {
		return
	}
	st.resURI, st.loading, st.err = uri, true, ""
	st.renaming, st.confirmDel = false, false
	st.seq++
	seq, th := st.seq, s.threadID
	if a.client == nil {
		st.loading = false
		return
	}
	go func() {
		r, err := a.client.ArtRefResolve(a.ctx, uri, th, true)
		a.update(func() {
			if st.seq != seq {
				return
			}
			st.loading = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.resolved = r
		})
	}()
}

func (a *App) artMentionsTab(c *ui.Context, p *theme.Palette, s *artState) {
	st := &s.ment
	st.load(s)
	a.w1SnipDialogs(c, p, s) // w1_mentions.go: the rename / delete dialogs
	tabs := st.strip()
	if len(tabs) == 0 {
		a.artMentionResolve(s, "", false)
		ui.Column(c.Key("art-ment-empty")).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Padding(0, 19.5).Children(func() {
			ui.Text(c, i18n.T("mentions.emptyHint", "Pick something with @ and it opens here — with its content, or how to use it.")).
				FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center).FillWidth()
		})
		return
	}
	activeURI := st.active(tabs)
	a.artMentionResolve(s, activeURI, false)
	var active *artMentionTab
	for i := range tabs {
		if tabs[i].tok.URI == activeURI {
			active = &tabs[i]
		}
	}
	ui.Column(c.Key("art-ment")).Grow(1).FillWidth().MinHeight(0).Children(func() {
		ui.ScrollHorizontal(c.Key("ment-strip")).FillWidth().Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
			ui.Row(c).Padding(3.25, 6.5).Gap(3.25).AlignItems(ui.Center).Children(func() {
				for _, t := range tabs {
					a.artMentionTabChip(c.Key("mt-"+t.tok.URI), p, s, t, t.tok.URI == activeURI)
				}
			})
		})
		a.w1MentBody(ui.Scroll(c.Key("ment-body")).Grow(1).FillWidth().MinHeight(0).Children(func() { // w1_selection.go
			ui.Column(c).FillWidth().Padding(9.75, 13).Children(func() {
				a.artMentionBody(c, p, s, active)
			})
		}))
	})
}

// artMentionTabChip is one tab of the strip.
func (a *App) artMentionTabChip(c *ui.Context, p *theme.Palette, s *artState, t artMentionTab, isActive bool) {
	st := &s.ment
	g := ui.Row(c).MaxWidth(180).Shrink(0).Padding(3.25, 6.5).Gap(3.25).Radius(radiusMd).AlignItems(ui.Center)
	hover := g.Hovered()
	fg := p.MutedForeground
	switch {
	case isActive:
		g.Background(p.Muted)
		fg = p.Foreground
	case hover:
		g.Background(p.Muted.Alpha(0.5))
		fg = p.Foreground
	}
	g.Transition(colorFade(150 * time.Millisecond))
	g.Children(func() {
		lb := ui.ButtonBase(c.Key("lb")).Shrink(1).MinWidth(0).Label(t.tok.Label)
		if lb.Clicked() {
			st.requested = t.tok.URI
		}
		lb.Children(func() {
			ui.Text(c, t.tok.Label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).SingleLine().TextAlign(ui.Start)
		})
		pinLabel := i18n.T("mentions.pin", "Keep this open")
		icon := artXIPinOff
		if t.pinned {
			pinLabel, icon = i18n.T("mentions.unpin", "Stop keeping this open"), artXIPin
		}
		pin := ui.ButtonBase(c.Key("pin")).Shrink(0).Label(pinLabel).
			Description(i18n.T("mentions.pinHint", "Keeps the tab open. It does not attach the object to later messages."))
		if !hover && !t.pinned {
			pin.Opacity(0)
		}
		if pin.Clicked() {
			a.artMentionTogglePin(s, t)
		}
		pin.Children(func() { ui.Icon(c, icon).Size(9.75, 9.75).TextColor(fg) })
		if !t.attached {
			x := ui.ButtonBase(c.Key("x")).Shrink(0).Label(i18n.T("common.close", "Close"))
			if !hover {
				x.Opacity(0)
			}
			if x.Clicked() {
				if st.ephemeral != nil && st.ephemeral.URI == t.tok.URI {
					st.ephemeral = nil
				}
				var next []artMentionTab
				for _, o := range st.tabs {
					if o.tok.URI != t.tok.URI {
						next = append(next, o)
					}
				}
				st.setTabs(s, next)
			}
			x.Children(func() { ui.Icon(c, artXIX).Size(9.75, 9.75).TextColor(fg) })
		}
	})
}

// artMentionTogglePin pins a tab; pinning the one being read keeps it.
func (a *App) artMentionTogglePin(s *artState, t artMentionTab) {
	st := &s.ment
	if st.ephemeral != nil && st.ephemeral.URI == t.tok.URI {
		st.ephemeral = nil
		for _, o := range st.tabs {
			if o.tok.URI == t.tok.URI {
				st.sync(s)
				return
			}
		}
		st.setTabs(s, append(append([]artMentionTab(nil), st.tabs...), artMentionTab{tok: t.tok, pinned: true}))
		return
	}
	next := append([]artMentionTab(nil), st.tabs...)
	for i := range next {
		if next[i].tok.URI == t.tok.URI {
			next[i].pinned = !next[i].pinned
		}
	}
	st.setTabs(s, next)
}

// artMentionBody is the active tab's page.
func (a *App) artMentionBody(c *ui.Context, p *theme.Palette, s *artState, active *artMentionTab) {
	st := &s.ment
	if st.loading {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			ic := ui.Icon(c.Key("ment-spin"), artXILoader2).Size(9.75, 9.75).TextColor(p.MutedForeground)
			ic.TransformOrigin(0.5, 0.5).Spinning("spin", time.Second)
			ui.Text(c, i18n.T("common.loading", "Loading…")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
	}
	if st.err != "" {
		ui.Text(c, st.err).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).FillWidth()
	}
	r := st.resolved
	if r == nil || st.loading {
		return
	}
	isThread := r.Kind == "thread"
	ui.Column(c).FillWidth().Gap(9.75).Children(func() {
		ui.Column(c).FillWidth().Children(func() {
			ui.Row(c).FillWidth().Gap(4.875).AlignItems(ui.Center).Children(func() {
				ui.Text(c, r.Title).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground).SingleLine().Shrink(1).MinWidth(0)
				if r.Kind == "snippet" {
					if a.artMentionIconBtn(c.Key("ren"), p, artXIPencil, i18n.T("references.renameSnippet.action", "Rename"), p.Foreground) {
						st.renaming, st.renameText, st.confirmDel = !st.renaming, r.Title, false
					}
					if a.artMentionIconBtn(c.Key("del"), p, artXITrash2, i18n.T("references.deleteSnippet.action", "Delete"), p.Destructive) {
						st.confirmDel, st.renaming = !st.confirmDel, false
					}
				}
			})
			if r.Subtitle != "" && !isThread {
				ui.Text(c, r.Subtitle).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).FillWidth().Margin(1.625, 0, 0, 0)
			}
		})
		a.e1MentionActions(c, p, s, r) // e1_mentions.go: a thread's MentionThreadView
		if r.Summary != "" && !isThread {
			a.w5SelBox(c, func() { // w5_select.go: the selection toolbar
				ui.Text(c, artNoSlashBreak(r.Summary)).FontSize(textXs).LineHeight(1.625).TextColor(p.MutedForeground).FillWidth().Selectable()
			})
		}
		if active != nil {
			if md, ok := artKindTutorials[active.tok.Kind]; ok {
				artMentionTutorial(c, p, md)
			}
		}
		if r.Body != "" && !isThread {
			ui.Column(c).FillWidth().Radius(8.125).Border(1, p.Border.Alpha(0.6)).Background(p.Muted.Alpha(0.2)).Padding(9.75).Children(func() {
				ui.Scroll(c.Key("ment-pre")).FillWidth().MaxHeight(400).Children(func() {
					a.w5SelBox(c, func() { // w5_select.go: the selection toolbar
						ui.Text(c, r.Body).Font(theme.FontMono).FontSize(11).LineHeight(1.625).TextColor(p.Foreground.Alpha(0.9)).FillWidth().Selectable()
					})
				})
			})
		}
	})
}

// artMentionIconBtn is the rounded p-1 icon button beside the title.
func (a *App) artMentionIconBtn(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, hoverFg ui.Color) bool {
	b := ui.ButtonBase(c).Shrink(0).Padding(3.25).Radius(radiusSm).Label(label)
	fg := p.MutedForeground
	if b.Hovered() {
		b.Background(p.Muted)
		fg = hoverFg
	}
	b.Children(func() { ui.Icon(c, icon).Size(11.375, 11.375).TextColor(fg) })
	return b.Clicked()
}

// artMentionRename is the rename form (the TSX's dialog, inline).
func (a *App) artMentionRename(c *ui.Context, p *theme.Palette, s *artState, r *api.ArtResolvedRef) {
	st := &s.ment
	ui.Column(c.Key("ment-rename")).FillWidth().Gap(9.75).Children(func() {
		ui.Text(c, i18n.T("references.snippetDialog.nameLabel", "Name")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground)
		ui.Row(c).FillWidth().Gap(4.875).AlignItems(ui.Center).Children(func() {
			in := ui.TextInputBase(c.Key("in"), &st.renameText).Grow(1).Height(26).Padding(0, 8.125).Radius(radiusMd).
				Border(1, p.Border).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
				Placeholder(i18n.T("references.renameSnippet.placeholder", "Snippet name"))
			save := a.artBrowserSmall(c.Key("save"), p, artXIPencil, i18n.T("common.save", "Save"))
			if (in.Submitted() || save.Clicked()) && !st.busy {
				a.artMentionDoRename(s, r)
			}
		})
	})
}

func (a *App) artMentionDoRename(s *artState, r *api.ArtResolvedRef) {
	st := &s.ment
	if a.client == nil {
		return
	}
	st.busy = true
	id, uri, th, title := r.ID, st.resURI, s.threadID, strings.TrimSpace(st.renameText)
	title, _ = clipChars(title, 80) // ux21_clip.go
	go func() {
		err := a.client.ArtRefRenameSnippet(a.ctx, id, title)
		var fresh *api.ArtResolvedRef
		if err == nil {
			fresh, err = a.client.ArtRefResolve(a.ctx, uri, th, true)
		}
		a.update(func() {
			st.busy = false
			if err != nil {
				st.err = err.Error()
				return
			}
			st.renaming = false
			if st.resURI == uri {
				st.resolved = fresh
			}
			next := append([]artMentionTab(nil), st.tabs...)
			for i := range next {
				if next[i].tok.URI == uri {
					next[i].tok.Label = fresh.Title
				}
			}
			if st.ephemeral != nil && st.ephemeral.URI == uri {
				e := *st.ephemeral
				e.Label = fresh.Title
				st.ephemeral = &e
			}
			st.setTabs(s, next)
		})
	}()
}

// artMentionDelete is the delete confirmation (the TSX's alert dialog,
// inline).
func (a *App) artMentionDelete(c *ui.Context, p *theme.Palette, s *artState, r *api.ArtResolvedRef) {
	st := &s.ment
	ui.Column(c.Key("ment-del")).FillWidth().Gap(6.5).Padding(9.75).Radius(8.125).Border(1, p.Destructive.Alpha(0.4)).Children(func() {
		ui.Text(c, i18n.T("references.deleteSnippet.title", "Delete this snippet?")).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground)
		ui.Row(c).Gap(6.5).Children(func() {
			cancel := a.artBrowserSmall(c.Key("cancel"), p, artXIX, i18n.T("common.cancel", "Cancel"))
			if cancel.Clicked() {
				st.confirmDel = false
			}
			ok := mgBtn(c.Key("ok"), p, btnOpt{V: btnDestructive, Sm: true, Label: i18n.T("references.deleteSnippet.confirm", "Delete"), Disabled: st.busy})
			if ok.Clicked() && !st.busy && a.client != nil {
				st.busy = true
				id, uri := r.ID, st.resURI
				go func() {
					err := a.client.ArtRefDeleteSnippet(a.ctx, id)
					a.update(func() {
						st.busy = false
						if err != nil {
							st.err = err.Error()
							return
						}
						st.confirmDel = false
						if st.ephemeral != nil && st.ephemeral.URI == uri {
							st.ephemeral = nil
						}
						var next []artMentionTab
						for _, o := range st.tabs {
							if o.tok.URI != uri {
								next = append(next, o)
							}
						}
						st.setTabs(s, next)
					})
				}()
			}
		})
	})
}

// artMentionSurfaceActions is SurfaceActionRow.
func (a *App) artMentionSurfaceActions(c *ui.Context, p *theme.Palette, s *artState, r *api.ArtResolvedRef) {
	if len(r.SurfaceActions) == 0 {
		return
	}
	ui.Row(c.Key("ment-acts")).FillWidth().Wrap().Gap(4.875).Children(func() {
		for _, act := range r.SurfaceActions {
			icon := artXIArrowRight
			switch act.Surface {
			case "terminal-ssh":
				icon = artXISquareTerminal
			case "settings":
				icon = artXISettings2
			case "files":
				icon = artXIFileText
			case "browser":
				icon = artXIGlobe
			}
			label := i18n.T("references.surfaceActions."+act.LabelKey, act.LabelKey)
			b := ui.ButtonBase(c.Key("act-"+act.Surface+act.LabelKey)).Padding(3.25, 8.125).Gap(4.875).Radius(radiusMd).
				Border(1, p.Border.Alpha(0.7)).Background(p.Background).AlignItems(ui.Center).Label(label)
			fg := p.Foreground.Alpha(0.8)
			if b.Hovered() {
				b.Background(p.Muted)
				fg = p.Foreground
			}
			b.Children(func() {
				ui.Icon(c, icon).Size(11.375, 11.375).TextColor(p.MutedForeground)
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).NoWrap()
			})
			if b.Clicked() {
				a.e1MentionSurface(s, act, r) // e1_mentions.go
			}
		}
	})
}

// artMentionRunSurface is useSurfaceAction for the surfaces the dock owns
// (the browser and the files); the others are the app's to route.
func (a *App) artMentionRunSurface(s *artState, act api.ArtRefSurfaceAction) {
	switch act.Surface {
	case "browser":
		if u, _ := act.Params["url"].(string); u != "" {
			s.brw.url, s.brw.address = u, u
			a.artSetTab(artTabPreview)
		}
	case "files":
		a.artSetTab(artTabFiles)
	default:
		if artMentionSurfaceHook != nil {
			artMentionSurfaceHook(a, act)
		}
	}
}

// artMentionSurfaceHook routes the surfaces outside the dock (terminal
// login, settings, routes). Nil leaves those buttons inert.
var artMentionSurfaceHook func(a *App, act api.ArtRefSurfaceAction)

// artMentionTutorial renders a kind tutorial: `## ` headings, paragraphs
// and `- ` lists, with *em* and `code` inline (the prose-sm Streamdown).
func artMentionTutorial(c *ui.Context, p *theme.Palette, md string) {
	ui.Column(c.Key("ment-tut")).FillWidth().Children(func() {
		prev := ""
		first := true
		for _, block := range strings.Split(md, "\n\n") {
			lines := strings.Split(strings.TrimSpace(block), "\n")
			for i := 0; i < len(lines); i++ {
				ln := lines[i]
				switch {
				case strings.HasPrefix(ln, "## "):
					top := float32(13)
					if first {
						top = 3.25
					}
					ui.Text(c, strings.TrimPrefix(ln, "## ")).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground).
						FillWidth().Margin(top, 0, 0, 0)
					prev = "h"
				case strings.HasPrefix(ln, "- "):
					top := float32(6.5)
					if prev == "li" {
						top = 1.625
					} else if prev == "p" {
						top = 6.5
					}
					// list-inside: the disc sits in the first line and wrapped
					// lines start under it.
					azMentionDrawDisc(artMentionInlineWith(c, p, strings.TrimPrefix(ln, "- "), func() {
						azMentionDisc(c) // az_mentions.go
					}), p.Foreground).FillWidth().Padding(3.25, 0).Margin(top, 0, 0, 6.5)
					prev = "li"
				default:
					text := ln
					for i+1 < len(lines) && !strings.HasPrefix(lines[i+1], "## ") && !strings.HasPrefix(lines[i+1], "- ") {
						i++
						text += " " + lines[i]
					}
					top := float32(6.5)
					if prev == "" {
						top = 0
					} else if prev == "p" || prev == "li" {
						top = 6.5
					}
					artMentionInline(c, p, text).FillWidth().Margin(top, 0, 0, 0)
					prev = "p"
				}
				first = false
			}
		}
	})
}

// artMentionInline is one paragraph with *em* and `code`.
func artMentionInline(c *ui.Context, p *theme.Palette, text string) ui.Element {
	return artMentionInlineWith(c, p, text, nil)
}

// artMentionInlineWith is artMentionInline after the runs lead adds.
func artMentionInlineWith(c *ui.Context, p *theme.Palette, text string, lead func()) ui.Element {
	return ui.RichText(c).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).Selectable().Children(func() {
		if lead != nil {
			lead()
		}
		for text != "" {
			i := strings.IndexAny(text, "*`")
			if i < 0 {
				ui.Text(c, text)
				return
			}
			mark := text[i]
			j := strings.IndexByte(text[i+1:], mark)
			if j < 0 {
				ui.Text(c, text)
				return
			}
			if i > 0 {
				ui.Text(c, text[:i])
			}
			inner := text[i+1 : i+1+j]
			if mark == '`' {
				// px-1.5: padding runs, which a word joiner keeps attached.
				pad := "\u2004\u200a\u2060"
				ui.Text(c, pad).Background(p.Muted)
				ui.Text(c, inner).Font(theme.FontMono).Background(p.Muted)
				ui.Text(c, "\u2060\u200a\u2004").Background(p.Muted)
			} else {
				ui.Text(c, inner).Italic()
			}
			text = text[i+2+j:]
		}
	})
}

// artNoSlashBreak keeps a line from breaking after a slash, which the
// platform breaker allows and CSS does not: a word joiner follows each one.
func artNoSlashBreak(s string) string {
	return strings.ReplaceAll(s, "/", "/\u2060")
}
