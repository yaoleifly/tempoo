package app

import (
	"encoding/json"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// pjScratchLimit is SCRATCH_REFERENCE_LIMIT.
const pjScratchLimit = 5

// pjScratchState is ScratchReferencesDialog's state.
type pjScratchState struct {
	open     bool
	pres     presence
	items    []api.PjScratch
	loaded   bool
	loading  bool
	stale    bool
	query    string
	selected []string
	inserted map[string]bool
	active   int
	busyID   string
	focused  bool
}

func (a *App) pjOpenScratch() {
	st := &a.pj().scratch
	st.open = true
	st.query, st.selected, st.inserted, st.active, st.focused = "", nil, map[string]bool{}, 0, false
	st.stale = true
}

func (a *App) pjScratchLoad() {
	st := &a.pj().scratch
	if !st.stale || st.loading || a.client == nil {
		return
	}
	st.stale, st.loading = false, true
	cl := a.client
	go func() {
		items, err := cl.PjListScratch(a.ctx)
		a.update(func() {
			st.loading = false
			if err == nil {
				st.items, st.loaded = items, true
			}
		})
	}()
}

// pjScratchOnEvent is ScratchExpiryToasts: a changed tray re-fetches and
// a row about to expire raises the reminder.
func (a *App) pjScratchOnEvent(ev api.Event) {
	st := &a.pj().scratch
	switch ev.Type {
	case "scratch_refs_changed":
		st.stale = true
		a.c2ScratchReresolve(ev) // c2_refs.go: chips on screen
	case "scratch_ref_expiring":
		if a.c2ScratchExpiring(ev) { // c2_refs.go: keyed, closable
			return
		}
		var d struct {
			ID    string `json:"id"`
			Label string `json:"label"`
		}
		_ = json.Unmarshal(ev.Data, &d)
		t := a.pushToast(toastPlain, i18n.T("references.scratch.expiringSoon", "\"{{label}}\" expires in 3 minutes", "label", d.Label),
			i18n.T("references.scratch.expiringHint", "Keep it as an @ if it is worth it; otherwise it is cleared."))
		// It stays a full minute with a "Keep as @" action, as sonner's.
		t.left = time.Minute
		t.action = i18n.T("references.scratch.promote", "Keep as @")
		t.onAction = func() { a.pjScratchPromoteInsert(api.PjScratch{ID: d.ID, Label: d.Label}, true) }
	}
}

// pjScratchDetail is detailOf.
func pjScratchDetail(it api.PjScratch) string {
	switch it.Kind {
	case "text":
		return it.Payload.Text
	case "file":
		return ""
	}
	if it.Payload.URL != "" {
		return it.Payload.URL
	}
	if it.Payload.Filename != "" {
		return it.Payload.Filename
	}
	return it.Payload.Path
}

func pjScratchIcon(kind string) *ui.SVG {
	switch kind {
	case "file":
		return pjiPaperclip
	case "image":
		return pjiImage
	case "web":
		return pjiGlobe
	case "media":
		return pjiFilm
	}
	return pjiFileText
}

var pjNoThreadRe = lazyre.New(`(?i)thread`)

func (a *App) pjScratchInsert(items ...api.PjScratch) {
	for _, it := range items {
		a.pjInsertToken(it.Label, it.URI)
	}
}

func (a *App) pjScratchPromote(it api.PjScratch) { a.pjScratchPromoteInsert(it, false) }

// pjScratchPromoteInsert promotes it; insert also drops the new @ into the
// composer, as the expiry toast's action does (setPendingInsert).
func (a *App) pjScratchPromoteInsert(it api.PjScratch, insert bool) {
	st := &a.pj().scratch
	if st.busyID != "" || a.client == nil {
		return
	}
	st.busyID = it.ID
	cl, th := a.client, a.current
	go func() {
		uri, label, err := cl.PjPromoteScratch(a.ctx, it.ID, th)
		a.update(func() {
			st.busyID = ""
			st.stale = true
			if err != nil {
				msg := pjErr(err)
				if pjNoThreadRe.MatchString(msg) && th == "" {
					msg = i18n.T("references.scratch.noThread", "Open a conversation first — the kept passage becomes a snippet of it")
				}
				a.showError(msg)
				return
			}
			if insert && uri != "" {
				a.pjInsertToken(label, uri)
			}
			a.showSuccess(i18n.T("references.scratch.promoted", "Kept as a permanent reference"), label)
		})
	}()
}

func (a *App) pjScratchRemove(it api.PjScratch) {
	st := &a.pj().scratch
	if st.busyID != "" || a.client == nil {
		return
	}
	st.busyID = it.ID
	cl := a.client
	go func() {
		err := cl.PjDeleteScratch(a.ctx, it.ID)
		a.update(func() {
			st.busyID = ""
			st.stale = true
			if err != nil {
				a.showError(pjErr(err))
			}
		})
	}()
}

// pjScratchDialog is ScratchReferencesDialog: pinned 9vh down, 600 wide.
func (a *App) pjScratchDialog(c *ui.Context, p *theme.Palette) {
	st := &a.pj().scratch
	T := i18n.T
	if st.open {
		a.pjScratchLoad()
		c.After(15 * time.Second)
	}
	_, wh := c.Size()
	close := func() { st.open = false }
	pjDialog(c, p, "pj-scratch", &st.pres, st.open, close, pjDlgOpts{w: 600, top: wh * 0.09, maxH: 0.82}, func() {
		now := c.Now()
		q := strings.ToLower(strings.TrimSpace(st.query))
		var visible []api.PjScratch
		for _, it := range st.items {
			if q == "" || strings.Contains(strings.ToLower(it.Label), q) || strings.Contains(strings.ToLower(pjScratchDetail(it)), q) {
				visible = append(visible, it)
			}
		}
		if st.active >= len(visible) {
			st.active = max(0, len(visible)-1)
		}
		var selItems []api.PjScratch
		for _, id := range st.selected {
			for _, it := range st.items {
				if it.ID == id {
					selItems = append(selItems, it)
				}
			}
		}
		isSel := func(id string) bool {
			for _, s := range st.selected {
				if s == id {
					return true
				}
			}
			return false
		}
		toggle := func(it api.PjScratch) {
			if isSel(it.ID) {
				next := st.selected[:0:0]
				for _, s := range st.selected {
					if s != it.ID {
						next = append(next, s)
					}
				}
				st.selected = next
				return
			}
			if len(st.selected) >= pjScratchLimit {
				a.showError(T("references.scratch.limit", "A message can carry at most 5 temporary references"))
				return
			}
			st.selected = append(st.selected, it.ID)
		}
		insertSelected := func() {
			if len(selItems) == 0 {
				return
			}
			a.pjScratchInsert(selItems...)
			st.open = false
		}

		ui.Row(c).Shrink(0).AlignItems(ui.Start).Justify(ui.SpaceBetween).Gap(13).Padding(16.25, 19.5, 6.5, 19.5).Children(func() {
			ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
				ui.Text(c, T("references.scratch.title", "References")).FontSize(13).FontWeight(600).LineHeight(1.5).TextColor(pjTitleColor(p))
				ui.Text(c, T("references.scratch.description", "")).FontSize(textXs).LineHeight(1.625).TextColor(pjDescColor(p)).Margin(3.25, 0, 0, 0)
			})
			if pjIconBtn(c.Key("close"), p, pjiX, 13, T("common.close", "Close"), false).Clicked() {
				close()
			}
		})
		if len(st.items) > 0 {
			ui.Row(c).Shrink(0).Padding(0, 19.5, 6.5, 19.5).Children(func() {
				box := ui.Row(c).Grow(1).Height(26).AlignItems(ui.Center).Gap(6.5).Padding(0, 8.125).Radius(radiusMd).
					Border(1, p.Border.Alpha(0.6)).Background(p.Muted.Alpha(0.3))
				box.Children(func() {
					ui.Icon(c, pjiSearch).Size(10.5, 10.5).TextColor(p.MutedForeground).Shrink(0)
					in := ui.TextInputBase(c.Key("q"), &st.query).Placeholder(T("references.scratch.searchPlaceholder", "Filter references…")).
						PlaceholderColor(p.MutedForeground).TextColor(p.Foreground).FontSize(textSm).LineHeight(lhSm).Grow(1).
						Background(ui.Transparent).BorderWidth(0).Padding(0)
					if !st.focused {
						in.Focus()
						st.focused = true
					}
					if in.Focused() {
						box.BorderColor(p.Border)
					}
					in.OnTextKey(func(k ui.TextKey) bool {
						switch k.Key {
						case ui.KeyDown, ui.KeyUp:
							if len(visible) == 0 {
								return false
							}
							step := 1
							if k.Key == ui.KeyUp {
								step = -1
							}
							st.active = (st.active + step + len(visible)) % len(visible)
							return true
						case ui.KeyEnter:
							if k.Mods != 0 {
								return false
							}
							if len(selItems) > 0 {
								insertSelected()
								return true
							}
							if st.active < len(visible) {
								a.pjScratchInsert(visible[st.active])
								st.open = false
								return true
							}
						}
						return false
					})
					if st.query != "" {
						x := ui.ButtonBase(c.Key("clr")).Label(T("common.clear", "Clear"))
						fg := p.MutedForeground
						if x.Hovered() {
							fg = p.Foreground
						}
						x.Children(func() { ui.Icon(c, pjiX).Size(9.75, 9.75).TextColor(fg) })
						if x.Clicked() {
							st.query = ""
						}
					}
				})
			})
		}
		ui.Scroll(c.Key("list")).Grow(1).Shrink(1).MinHeight(0).FillWidth().Children(func() {
			ui.Column(c).Padding(0, 19.5, 13, 19.5).Children(func() {
				empty := func(s string) {
					ui.Text(c, s).FontSize(textXs).LineHeight(1.625).TextColor(p.MutedForeground).TextAlign(ui.Center).Padding(19.5, 0).FillWidth()
				}
				switch {
				case len(st.items) == 0:
					if st.loaded {
						empty(T("references.scratch.empty", ""))
					}
				case len(visible) == 0:
					empty(T("references.scratch.noMatch", "Nothing matches \"{{query}}\"", "query", strings.TrimSpace(st.query)))
				default:
					ui.Column(c).Gap(1.625).Padding(3.25, 0).Children(func() {
						for i, it := range visible {
							a.pjScratchRow(c.Key(it.ID), p, it, now, i == st.active, isSel(it.ID), func() { st.active = i }, toggle)
						}
					})
				}
				if st.busyID != "" {
					ui.Row(c).Justify(ui.Center).Margin(6.5, 0, 0, 0).Children(func() { pjSpinner(c, 11.375, p.MutedForeground) })
				}
			})
		})
		if len(selItems) > 0 {
			ui.Row(c).Shrink(0).AlignItems(ui.Center).Gap(9.75).Padding(9.75, 19.5).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.6)).Children(func() {
				ui.Text(c, T("references.scratch.selectedCount", "{{count}} selected", "count", len(selItems))).FontSize(textXs).LineHeight(lhXs).
					TextColor(p.MutedForeground).FontFeatures("tnum")
				if a.pjScratchVerb(c.Key("clear"), p, nil, T("references.scratch.clearSelection", "Clear"), true, false).Clicked() {
					st.selected = nil
				}
				ui.Spacer(c)
				b := mgBtn(c.Key("ins"), p, btnOpt{V: btnPrimary, Sm: true, Icon: pjiCornerDownLeft,
					Label: T("references.scratch.insertSelected", "Add {{count}} to this message", "count", len(selItems))})
				if b.Clicked() {
					insertSelected()
				}
			})
		}
	})
}

// pjScratchVerb is ACTION_CLASS: h-6 px-1.5 text-xs hover:bg-muted.
func (a *App) pjScratchVerb(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, muted, disabled bool) ui.Element {
	b := ui.ButtonBase(c).Height(19.5).Padding(0, 4.875).Radius(radiusMd).AlignItems(ui.Center).Gap(3.25).Label(label).Disabled(disabled).Shrink(0)
	if b.Hovered() && !disabled {
		b.Background(p.Muted)
	}
	b.Transition(colorFade(hoverDuration))
	fg := p.Foreground
	if muted {
		fg = p.MutedForeground
	}
	return b.Children(func() {
		if icon != nil {
			ui.Icon(c, icon).Size(9.75, 9.75).TextColor(fg)
		}
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
	})
}

// pjScratchRow is ScratchRow: the kind icon (a tick when selected), the
// label with its minutes left, the detail, and the verbs on the active row.
func (a *App) pjScratchRow(c *ui.Context, p *theme.Palette, it api.PjScratch, now time.Time, active, selected bool, activate func(), toggle func(api.PjScratch)) {
	T := i18n.T
	st := &a.pj().scratch
	row := ui.ButtonBase(c).AlignItems(ui.Start).Gap(8.125).Padding(8.125, 9.75).Margin(0, -9.75).Radius(8.125).Label(it.Label)
	switch {
	case selected:
		row.Background(p.Muted.Alpha(0.7))
	case active:
		row.Background(p.Muted.Alpha(0.5))
	}
	row.Transition(colorFade(hoverDuration))
	if row.Hovered() && !active {
		activate()
	}
	busy := st.busyID == it.ID
	verbClicked := false
	row.Children(func() {
		box := ui.Box(c).Size(16.25, 16.25).Margin(1.625, 0, 0, 0).Radius(radiusMd).Shrink(0).Justify(ui.Center).AlignItems(ui.Center)
		if selected {
			box.Background(p.Primary)
		}
		box.Children(func() {
			if selected {
				ui.Icon(c, pjiCheck).Size(9.75, 9.75).TextColor(p.PrimaryForeground)
			} else {
				ui.Icon(c, pjScratchIcon(it.Kind)).Size(11.375, 11.375).TextColor(p.MutedForeground)
			}
		})
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(6.5).Children(func() {
				ui.Text(c, it.Label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
				if st.inserted[it.ID] {
					ui.Row(c).AlignItems(ui.Center).Gap(3.25).Shrink(0).Children(func() {
						ui.Icon(c, pjiCheck).Size(8.9, 8.9).TextColor(p.MutedForeground)
						ui.Text(c, T("references.scratch.inserted", "Added")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
					})
				}
				left := -1
				if it.ExpiresAt != nil {
					if t := pjParseTime(*it.ExpiresAt); !t.IsZero() {
						left = max(0, int(math.Ceil(t.Sub(now).Minutes())))
					}
				}
				label, fg := T("references.scratch.kept", "kept"), p.MutedForeground
				if left >= 0 {
					label = T("references.scratch.minutesLeft", "{{count}} min left", "count", left)
					if left <= 3 {
						fg = ui.Hex("#b37c77")
					}
				}
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg).Shrink(0).FontFeatures("tnum")
			})
			if d := pjScratchDetail(it); d != "" {
				ui.Text(c, d).FontSize(textXs).LineHeight(1.667).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…").Margin(1.625, 0, 0, 0)
			}
			bar := ui.Row(c).AlignItems(ui.Center).Gap(3.25).Margin(3.25, 0, 0, 0)
			op := float32(0)
			if active {
				op = 1
			}
			op = fadeValue(bar, struct{ pjOp int }{}, op, hoverDuration)
			bar.Opacity(op).Children(func() {
				if a.pjScratchVerb(c.Key("ins"), p, pjiCornerDownLeft, T("references.scratch.insert", "Add to this message"), false, busy).Clicked() && op >= 1 {
					verbClicked = true
					a.pjScratchInsert(it)
					st.inserted[it.ID] = true
					next := st.selected[:0:0]
					for _, s := range st.selected {
						if s != it.ID {
							next = append(next, s)
						}
					}
					st.selected = next
				}
				if it.PromotedURI == nil {
					if a.pjScratchVerb(c.Key("keep"), p, pjiAtSign, T("references.scratch.promote", "Keep as @"), false, busy).Clicked() && op >= 1 {
						verbClicked = true
						a.pjScratchPromote(it)
					}
				}
				if a.pjScratchVerb(c.Key("rm"), p, pjiTrash2, T("references.scratch.remove", "Remove"), true, busy).Clicked() && op >= 1 {
					verbClicked = true
					a.pjScratchRemove(it)
				}
			})
		})
	})
	if row.Clicked() && !verbClicked {
		toggle(it)
	}
}
