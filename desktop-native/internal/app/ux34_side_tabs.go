package app

// The open side chats of one conversation: several stay open side by side
// as tabs over the dock's Side chat tab, each a chat of its own with its
// own draft, model and quotes, so one can answer while another is asked.
//
//   - A tab is a side chat's thread ID or, before its first question, a
//     draft key; "+" opens another draft;
//   - Closing a tab keeps the chat (a reply on the way goes on): the clock
//     lists the closed ones of this conversation, to open or delete again;
//   - Which ones are open, and in what order, outlives a restart
//     (ux34Side.Shown).

import (
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ux34DraftSep parts a draft key's parent from its number: a conversation's
// first draft has none, the others do.
const ux34DraftSep = "\x1f"

// ux34NameMax is how much of a question names its side chat.
const ux34NameMax = 60

var piSideHistory = lucide(`<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"></path><path d="M3 3v5h5"></path><path d="M12 7v5l4 2"></path>`)

// ux34S is the side chats' state. There is one per App, on the thread's
// dock, whichever dock (a thread's or an agent session's) shows them.
func (a *App) ux34S() *ux34DockState { return &a.artSFor(false).side }

// ux34OpenTabs is parentID's open tabs, possibly none: from the records the
// first time, then as they are opened and closed.
func (a *App) ux34OpenTabs(parentID string) []string {
	st := a.ux34S()
	if st.tabs == nil {
		st.tabs = map[string][]string{}
	}
	tabs, ok := st.tabs[parentID]
	if !ok {
		for id, sd := range ux34Load() {
			if sd != nil && sd.Parent == parentID && sd.Shown > 0 {
				tabs = append(tabs, id)
			}
		}
		sort.Slice(tabs, func(i, j int) bool {
			x, y := ux34Of(tabs[i]).Shown, ux34Of(tabs[j]).Shown
			if x != y {
				return x < y
			}
			return tabs[i] < tabs[j]
		})
		// A question typed and not sent before a restart is there again.
		var drafts []string
		for k, d := range a.uxDrafts().all {
			if p, ok := ux34DraftParent(k); ok && p == parentID && strings.TrimSpace(d.Text) != "" {
				drafts = append(drafts, k)
			}
		}
		sort.Strings(drafts)
		tabs = append(tabs, drafts...)
		st.tabs[parentID] = tabs
	}
	gone := func(k string) bool { return !ux34IsDraftKey(k) && ux34Of(k) == nil }
	if slices.ContainsFunc(tabs, gone) {
		tabs = slices.DeleteFunc(slices.Clone(tabs), gone)
		st.tabs[parentID] = tabs
	}
	return tabs
}

// ux34Tabs is parentID's tabs as shown: a blank side chat when none is open.
func (a *App) ux34Tabs(parentID string) []string {
	tabs := a.ux34OpenTabs(parentID)
	if len(tabs) == 0 {
		tabs = []string{ux34DraftKey(parentID)}
		a.ux34S().tabs[parentID] = tabs
	}
	return tabs
}

// ux34ActiveKey is the tab on screen: the side chat's thread ID, or the
// draft key of one not asked anything yet.
func (a *App) ux34ActiveKey(parentID string) string {
	tabs := a.ux34Tabs(parentID)
	if k := a.ux34S().active[parentID]; k != "" && slices.Contains(tabs, k) {
		return k
	}
	return tabs[len(tabs)-1]
}

// ux34ActiveSide returns parentID's side chat on screen, "" while that is a
// blank one.
func (a *App) ux34ActiveSide(parentID string) string {
	if parentID == "" {
		return ""
	}
	if k := a.ux34ActiveKey(parentID); !ux34IsDraftKey(k) {
		return k
	}
	return ""
}

// ux34SetActiveSide shows sideID's tab, opening it if it was closed (a
// blank side chat nobody typed in makes room for it); "" shows a blank one.
func (a *App) ux34SetActiveSide(parentID, sideID string) {
	if parentID == "" {
		return
	}
	if sideID == "" {
		sideID = a.ux34BlankKey(parentID)
	}
	tabs := a.ux34OpenTabs(parentID)
	st := a.ux34S()
	if !slices.Contains(tabs, sideID) {
		at := slices.IndexFunc(tabs, a.ux34Untouched)
		if at >= 0 && !ux34IsDraftKey(sideID) {
			a.ux34DropDraft(tabs[at])
			tabs = slices.Clone(tabs)
			tabs[at] = sideID
		} else {
			tabs = append(slices.Clone(tabs), sideID)
		}
		st.tabs[parentID] = tabs
	}
	if st.active == nil {
		st.active = map[string]string{}
	}
	if st.active[parentID] != sideID {
		st.active[parentID] = sideID
		st.reveal = sideID
	}
	if sd := ux34Of(sideID); sd != nil {
		sd.At = nowMs()
	}
	a.ux34SaveTabs(parentID)
}

// ux34BlankKey is a draft key for a fresh side chat: an open one nobody
// typed in, else one that is not open.
func (a *App) ux34BlankKey(parentID string) string {
	tabs := a.ux34OpenTabs(parentID)
	if i := slices.IndexFunc(tabs, a.ux34Untouched); i >= 0 {
		return tabs[i]
	}
	k := ux34DraftKey(parentID)
	for n := 2; slices.Contains(tabs, k) || ux34Busy[k]; n++ {
		k = ux34DraftKey(parentID) + ux34DraftSep + strconv.Itoa(n)
	}
	return k
}

// ux34Untouched reports a draft key with nothing typed, attached or quoted.
func (a *App) ux34Untouched(key string) bool {
	return ux34IsDraftKey(key) && !ux34Busy[key] && strings.TrimSpace(a.draft[key]) == "" &&
		len(a.cmp.atts[key]) == 0 && a.n3aS().pending[key] == nil
}

// ux34DropDraft forgets everything set on a blank side chat, whose key the
// next one takes again.
func (a *App) ux34DropDraft(key string) {
	if !ux34IsDraftKey(key) {
		return
	}
	a.uxDraftForget(key)
	delete(a.cmp.atts, key)
	delete(a.cmp.effort, key)
	delete(a.cmp.fast, key)
	delete(a.cmp.tools, key)
	delete(a.cmp.skills, key)
	delete(a.cmp.mcp, key)
	delete(a.cmp.picks, key)
	a.cmpRefSent(key)
	delete(a.n3aS().pending, key)
	st := a.ux34S()
	delete(st.models, key)
	delete(st.run, key)
	delete(st.panes, key)
	delete(st.citeExpanded, key)
}

// ux34CloseTab takes key's tab away and shows its neighbour, the one on the
// right first. A side chat is kept (ux34Closed); a blank one is gone.
func (a *App) ux34CloseTab(parentID, key string) {
	if ux34Busy[key] && ux34IsDraftKey(key) {
		return // its thread is being made
	}
	tabs := a.ux34OpenTabs(parentID)
	i := slices.Index(tabs, key)
	if i < 0 {
		return
	}
	st := a.ux34S()
	shown := a.ux34ActiveKey(parentID) == key
	tabs = slices.Delete(slices.Clone(tabs), i, i+1)
	st.tabs[parentID] = tabs
	if shown {
		delete(st.active, parentID)
		if len(tabs) > 0 {
			next := tabs[min(i, len(tabs)-1)]
			if st.active == nil {
				st.active = map[string]string{}
			}
			st.active[parentID] = next
			st.reveal = next
		}
	}
	a.ux34DropDraft(key)
	a.ux34SaveTabs(parentID)
}

// ux34TabBecame puts the thread a draft was sent to in the draft's place,
// on screen if the draft was.
func (a *App) ux34TabBecame(parentID, draftKey, sideID string) {
	tabs := slices.Clone(a.ux34OpenTabs(parentID))
	st := a.ux34S()
	shown := a.ux34ActiveKey(parentID) == draftKey
	if i := slices.Index(tabs, draftKey); i >= 0 {
		tabs[i] = sideID
	} else {
		tabs = append(tabs, sideID)
		shown = shown || len(tabs) == 1
	}
	st.tabs[parentID] = tabs
	if shown {
		if st.active == nil {
			st.active = map[string]string{}
		}
		st.active[parentID] = sideID
	}
	a.ux34SaveTabs(parentID)
}

// ux34SaveTabs writes which of parentID's side chats are open, and where.
func (a *App) ux34SaveTabs(parentID string) {
	tabs := a.ux34OpenTabs(parentID)
	for id, sd := range ux34Load() {
		if sd != nil && sd.Parent == parentID {
			sd.Shown = slices.Index(tabs, id) + 1
		}
	}
	ux34Save()
}

// ux34Closed is parentID's side chats that are not open, the latest first.
func (a *App) ux34Closed(parentID string) []string {
	tabs := a.ux34OpenTabs(parentID)
	var out []string
	for id, sd := range ux34Load() {
		if sd != nil && sd.Parent == parentID && !slices.Contains(tabs, id) {
			out = append(out, id)
		}
	}
	at := func(id string) int64 {
		if sd := ux34Of(id); sd.At > 0 {
			return sd.At
		}
		if t := a.threadByID(id); t != nil {
			if w, err := time.Parse(time.RFC3339, t.UpdatedAt); err == nil {
				return w.UnixMilli()
			}
		}
		return 0
	}
	sort.Slice(out, func(i, j int) bool {
		if x, y := at(out[i]), at(out[j]); x != y {
			return x > y
		}
		return out[i] < out[j]
	})
	return out
}

// ux34NameOf is a side chat's name out of its question: the first line with
// words, cut to a name's length. "" when it has none.
func ux34NameOf(question string) string {
	for _, l := range strings.Split(question, "\n") {
		l = strings.Join(strings.Fields(strings.TrimLeft(l, "#>*- \t")), " ")
		if l == "" {
			continue
		}
		if n, cut := clipChars(l, ux34NameMax); cut {
			return strings.TrimSpace(n) + "…"
		}
		return l
	}
	return ""
}

// ux34TabName is what a tab says: the thread's own name (renamed in the
// sidebar, say), and for a side chat from before they were named after
// their question, that question once it is loaded.
func (a *App) ux34TabName(key string) string {
	if ux34IsDraftKey(key) {
		return i18n.T("chat.sideChat.newChat", "New side chat")
	}
	sd := ux34Of(key)
	title := ""
	if ts := a.states[key]; ts != nil && ts.data != nil {
		title = strings.TrimSpace(ts.data.Title)
	}
	if t := a.threadByID(key); t != nil && strings.TrimSpace(t.Title) != "" {
		title = strings.TrimSpace(t.Title)
	}
	stock := strings.TrimSpace(i18n.T("chat.sideChat.title", "Side chat · {{title}}", "title", ""))
	if title != "" && !strings.HasPrefix(title, stock) {
		return title
	}
	if sd != nil && sd.Title == "" {
		for _, m := range a.ux34Added(key) {
			if m.Role() == "user" {
				sd.Title = ux34NameOf(messageText(&m))
				break
			}
		}
	}
	if sd != nil && sd.Title != "" {
		return sd.Title
	}
	if title != "" {
		return title
	}
	return i18n.T("chat.sideChat.label", "Side chat")
}

// ux34Strip is the row of open side chats: their tabs, "+", and the clock
// with the closed ones. Nothing to choose from (one blank side chat, none
// closed) draws nothing.
func (a *App) ux34Strip(c *ui.Context, p *theme.Palette, parentID string, tabs []string, active string) {
	closed := a.ux34AllClosed(parentID)
	if len(tabs) == 1 && ux34IsDraftKey(tabs[0]) && !ux34Busy[tabs[0]] && len(closed) == 0 {
		return
	}
	strip := ui.Row(c.Key("ux34-strip")).FillWidth().Height(29).Shrink(0).Padding(0, 4).Gap(2).AlignItems(ui.Center).
		Background(p.Muted.Alpha(0.3)).BorderWidth(0, 0, 1, 0).BorderColor(p.Border)
	reserve := float32(34)
	if len(closed) > 0 {
		reserve += 28
	}
	stripW := max(0, strip.LayoutBounds().W-reserve)
	strip.Children(func() {
		pick, kill := "", ""
		ui.ScrollHorizontal(c.Key("ux34-tabs")).Scrollbars(false).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(2).Children(func() {
				for _, k := range tabs {
					o, _ := a.ux34For(parentID, k)
					b, x := o.ux34TabButton(c.Key("sc-"+k), p, k, k == active, stripW, len(tabs))
					if x {
						kill = k
					} else if b.Clicked() {
						pick = k
					}
					if ost := o.ux34S(); ost.reveal == k {
						ost.reveal = ""
						b.ScrollIntoView()
					}
				}
			})
		})
		if artTermGhostBtn(c.Key("ux34-dock-new"), p, piSidePlus, i18n.T("chat.sideChat.newChat", "New side chat")) {
			a.ux34ShowOlder(parentID, false)
			a.ux34NewBlank(parentID)
		}
		ui.Box(c.Key("ux34-gap")).Grow(1)
		if len(closed) > 0 {
			a.ux34History(c, p, parentID, closed)
		}
		switch {
		case kill != "":
			o, op := a.ux34For(parentID, kill)
			o.ux34CloseTab(op, kill)
			c.Invalidate()
		case pick != "" && pick != active:
			a.ux34Show(parentID, pick)
		}
	})
}

// ux34TabButton is one open side chat; closed is a click on its X.
func (a *App) ux34TabButton(c *ui.Context, p *theme.Palette, key string, active bool, stripW float32, tabCount int) (b ui.Element, closed bool) {
	name := a.ux34TabName(key)
	b = ui.ButtonBase(c).Height(20.5).Shrink(0).Gap(4).AlignItems(ui.Center).
		Radius(999).Label(name)
	hover := b.Hovered()
	showX := active || hover
	capW, _ := adaptiveTabCap(stripW, tabCount, 52, 156, 2, showX)
	capW = b.AnimateWith("tw", capW, 150*time.Millisecond, twEaseOut)
	b.MaxWidth(capW)
	if showX {
		b.Padding(0, 4, 0, 8)
	} else {
		b.Padding(0, 8, 0, 8)
	}
	fg := p.MutedForeground
	switch {
	case active:
		b.Background(p.Background)
		fg = p.Foreground
	case hover:
		b.Background(rowHover(p))
		fg = p.Foreground
	}
	b.Transition(colorFade(hoverDuration))
	closed = b.MiddleClicked()
	b.Children(func() {
		switch {
		case a.generating[key] || ux34Busy[key]:
			msgSpin(c.Key("run"), 9, fg)
		case a.unread[key] && !active:
			ui.Box(c.Key("unread")).Size(4.875, 4.875).Radius(4.875).Shrink(0).Background(p.Primary)
		}
		ui.Text(c, name).FontSize(textXs).LineHeight(lhXs).TextColor(fg).SingleLine().Ellipsis("…").Shrink(1).MinWidth(0).
			Margin(artTermTextNudge, 0, 0, 0)
		if showX {
			x := ui.ButtonBase(c.Key("x")).Size(13, 13).Shrink(0).Radius(999).Justify(ui.Center).AlignItems(ui.Center).
				Label(i18n.T("chat.sideChat.closeChat", "Close side chat"))
			if x.Hovered() {
				x.Background(p.Muted)
			}
			if x.Clicked() {
				closed = true
			}
			x.Children(func() { ui.Icon(c, artTIX).Size(9.5, 9.5).TextColor(fg.Alpha(0.75)) })
		}
	})
	return b, closed
}

// ux34History is the clock at the strip's end: this conversation's closed
// side chats, to open again or delete.
func (a *App) ux34History(c *ui.Context, p *theme.Palette, parentID string, closed []string) {
	st := a.ux34S()
	label := i18n.T("chat.sideChat.history", "Earlier side chats")
	b := ui.ButtonBase(c.Key("ux34-history")).Size(22.75, 22.75).Shrink(0).Radius(radiusXl).Justify(ui.Center).AlignItems(ui.Center).
		Label(label).Tooltip(label)
	if b.Hovered() || st.historyOpen {
		b.Background(hoverFill(p))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() { ui.Icon(c, piSideHistory).Size(9.75, 9.75).TextColor(p.Foreground) })
	if b.Clicked() {
		st.historyOpen = !st.historyOpen
	}
	hdsPopover(c, p, b, &st.historyOpen, &st.historyPres, 240, true, func() {
		open, drop := "", ""
		ui.Scroll(c.Key("ux34-closed")).FillWidth().MaxHeight(280).Children(func() {
			for _, id := range closed {
				a, _ := a.ux34For(parentID, id)
				name := a.ux34TabName(id)
				row := ui.Row(c.Key("cl-" + id)).FillWidth().Height(26).Radius(radiusSm).AlignItems(ui.Center)
				hot := row.Hovered()
				if hot {
					row.Background(p.Muted)
				}
				row.Children(func() {
					o := ui.ButtonBase(c.Key("open")).Grow(1).Shrink(1).MinWidth(0).FillHeight().Padding(0, 6.5).Gap(6.5).
						AlignItems(ui.Center).Label(name)
					o.Children(func() {
						switch {
						case a.generating[id]:
							msgSpin(c.Key("run"), 10, p.MutedForeground)
						case a.unread[id]:
							ui.Box(c.Key("unread")).Size(4.875, 4.875).Radius(4.875).Shrink(0).Background(p.Primary)
						}
						ui.Text(c, name).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).FontSize(textSm).LineHeight(lhSm).
							TextColor(p.PopoverForeground).MaxLines(1).Ellipsis("…")
					})
					if o.Clicked() {
						open = id
					}
					x := ui.ButtonBase(c.Key("del")).Size(19.5, 19.5).Shrink(0).Margin(0, 3.25, 0, 0).Radius(radiusSm).
						Justify(ui.Center).AlignItems(ui.Center).Label(i18n.T("chat.sideChat.deleteChat", "Delete side chat"))
					x.Opacity(0)
					if hot {
						x.Opacity(1)
					}
					fg := p.MutedForeground
					if x.Hovered() {
						fg = p.Destructive
					}
					x.Children(func() { ui.Icon(c, artFITrash2).Size(11, 11).TextColor(fg) })
					if x.Clicked() {
						drop = id
					}
				})
			}
		})
		switch {
		case drop != "":
			o, _ := a.ux34For(parentID, drop)
			o.ux34Delete(drop)
			if len(closed) == 1 {
				st.historyOpen = false
			}
		case open != "":
			st.historyOpen = false
			a.ux34Show(parentID, open)
		}
	})
}

// ux34Show puts key's side chat in the tab, wherever it runs.
func (a *App) ux34Show(parentID, key string) {
	o, op := a.ux34For(parentID, key)
	o.ux34SetActiveSide(op, key)
	a.ux34ShowOlder(parentID, o != a)
	o.ux34Ask(key, "")
}
