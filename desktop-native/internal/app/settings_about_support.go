package app

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// SupportDialog.tsx: the zero-permission official support chat. The
// defense rules live in the server; this is a clean chat window whose
// shield badge explains them, with inline banners when a rule fires.

// supKinds is EXPORT_KINDS.
var supKinds = []string{"version", "errors", "tasks", "rearview"}

// supItem is a ChatItem.
type supItem struct {
	role     string // user, assistant, defense, notice
	text     string
	severity string // warn, terminate
}

// supState is the dialog's state, kept in the About page's.
type supState struct {
	pres       presence
	wasOpen    bool
	gen        int // bumped per open, so a late session reply from a closed one is dropped
	session    string
	items      []supItem
	input      string
	streaming  bool
	terminated string
	preview    *supPreview
	scroll     ui.ScrollState
	itemsSeen  int
	lastLen    int
	tipPres    presence
	clipOpen   bool
	clipPres   presence
	md         markdown.Options
	mdDark     bool
	x2gen      int // x2_codetheme.go: a base46 change rebuilds
	mdThemed   bool
}

// supPreview is exportPreview.
type supPreview struct {
	kind, text string
}

type supBackKey struct{}

// supportDialog is the Dialog (the app's own dialog.tsx: bg-black/30
// backdrop-blur-[3px] fading over 200ms, the panel fading and scaling from
// 95% with transition-all duration-200).
func (a *App) supportDialog(c *ui.Context, p *theme.Palette, open *bool, st *supState) {
	if *open && !st.wasOpen {
		a.supOpened(st)
	} else if !*open && st.wasOpen {
		a.supClosed(st)
	}
	st.wasOpen = *open
	if !st.pres.shown(*open) {
		return
	}
	isOpen := *open
	ww, wh := c.Size()
	ui.Overlay(c, func() {
		root := ui.Box(c.Key("support-dialog")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		if isOpen && root.OverlayShortcut(0, ui.KeyEscape) {
			// A popover above the dialog takes the Escape first.
			if st.clipOpen {
				st.clipOpen = false
			} else {
				*open = false
			}
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			if st.pres.entering {
				back.Jump(supBackKey{}, 0)
			}
			target := float32(0)
			if isOpen {
				target = 1
			}
			bv := back.AnimateWith(supBackKey{}, target, dialogDuration, cssEaseOut)
			dnFrostFade(back, bv, 3, ui.RGBA(0, 0, 0, 0.3)) // dn_modal.go
			if back.Clicked() && isOpen {
				*open = false
			}
			border, bg := ui.RGBA(229, 231, 235, 0.6), ui.Hex("#ffffff")
			if p.Dark {
				border, bg = ui.Hex("#404040").Alpha(0.5), ui.Hex("#262626")
			}
			// Absolute paints over in-flow siblings: the panel goes in an
			// absolute layer of its own, above the backdrop, which the
			// pointer passes through outside the panel.
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
				panel := ui.Column(c.Key("support-panel")).Width(min(600, ww-26)).MaxHeight(wh*0.9).Radius(radiusXl).Clip().
					Border(1, border).Background(bg).Shadow(n1DlgShadow(p.Dark))
				st.pres.progress(panel, isOpen, dialogDuration, cssEaseOut)
				st.pres.dialogPanel(panel, isOpen)
				panel.Children(func() {
					ui.Scroll(c).Children(func() {
						a.supHeader(c, p, st)
						ui.Column(c).Padding(0, sgDialogPad, sgDialogPad, sgDialogPad).Children(func() {
							if st.preview != nil {
								a.supPreviewPane(c, p, st)
							} else {
								a.supChat(c, p, st)
							}
						})
					})
				})
			})
		})
	})
}

// supOpened resets the dialog and opens a session, as the open effect.
func (a *App) supOpened(st *supState) {
	st.gen++
	gen := st.gen
	st.items, st.terminated, st.preview, st.session = nil, "", nil, ""
	st.clipOpen = false
	cl := a.client
	if cl == nil {
		return
	}
	go func() {
		id, err := cl.SupportCreateSession(context.Background())
		a.update(func() {
			if err != nil {
				id = ""
			}
			if st.gen != gen || !st.wasOpen {
				// Closed before the session came: it dies with the window.
				if id != "" {
					go func() { _ = cl.SupportDeleteSession(context.Background(), id) }()
				}
				return
			}
			st.session = id
		})
	}()
}

// supClosed is the effect's cleanup: closing the window destroys the
// session.
func (a *App) supClosed(st *supState) {
	st.gen++
	id := st.session
	st.session = ""
	st.clipOpen = false
	if id != "" && a.client != nil {
		cl := a.client
		go func() { _ = cl.SupportDeleteSession(context.Background(), id) }()
	}
}

// supHeader is DialogHeader (px-5 pt-5 pb-2, space-y-1.5): the title with
// the zero-permission badge and its tooltip, and the subtitle.
func (a *App) supHeader(c *ui.Context, p *theme.Palette, st *supState) {
	T := i18n.T
	ui.Column(c).Padding(sgDialogPad, sgDialogPad, sgFieldY, sgDialogPad).Gap(sgStep4).Children(func() {
		ui.Row(c).Gap(sgStep6).AlignItems(ui.Center).Children(func() {
			sDlgTitle(c, p, T("support.title", "Alma Official Support"))
			badge := ui.Row(c.Key("sup-badge")).Gap(sgStep4).AlignItems(ui.Center).Padding(sgStep2, sgStep6).Radius(mgBadgeRadius).
				Border(1, p.Border.Alpha(0.5))
			badge.Children(func() {
				ui.Icon(c, siAbShieldCheck).Size(10, 10).TextColor(p.MutedForeground)
				mgLabelText(c, p, T("support.zeroPermBadge", "Zero-permission"))
			})
			a.supTooltip(c, p, st, badge, T("support.defenseRules", ""))
		})
		ui.Text(c, T("support.subtitle", "")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	})
}

// supTooltip is the badge's Tooltip (delayDuration 0, side bottom,
// sideOffset 6, max-w-72): the radix motion sliding from the top.
func (a *App) supTooltip(c *ui.Context, p *theme.Palette, st *supState, anchor ui.Element, text string) {
	hover := anchor.Hovered()
	if !st.tipPres.shown(hover) {
		return
	}
	ui.Overlay(c, func() {
		tip := tipShadow(ui.Box(c.Key("sup-tip")).AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).Margin(sgStep6, 0, 0, 0).
			MaxWidth(234).Padding(sgStep4, sgStep10).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		st.tipPres.radix(tip, hover, 0, -slide, 0.5, 0)
		tip.Children(func() {
			ui.Text(c, text).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground)
		})
	})
}

// supChat is the conversation and the composer (or the terminated banner).
func (a *App) supChat(c *ui.Context, p *theme.Palette, st *supState) {
	T := i18n.T
	_, wh := c.Size()
	// Scroll to the bottom as items change.
	if n := supItemsSize(st.items); n != st.lastLen || len(st.items) != st.itemsSeen {
		st.lastLen, st.itemsSeen = n, len(st.items)
		st.scroll.Y = math.MaxFloat32
	}
	ui.Scroll(c.Key("sup-list")).TrackScroll(&st.scroll).MaxHeight(min(wh*0.52, 420)).Margin(0, -sgStep6).Padding(0, sgStep6).Children(func() {
		if len(st.items) == 0 {
			ui.Column(c).MinHeight(sgSupportEmptyH).AlignItems(ui.Center).Justify(ui.Center).Gap(sgStep8).Children(func() {
				ui.Icon(c, siAbShieldCheck).Size(18, 18).TextColor(p.MutedForeground.Alpha(0.4))
				ui.Text(c, T("support.greeting", "")).FontSize(textXs).LineHeight(1.625).TextAlign(ui.Center).
					MaxWidth(257.9).TextColor(p.MutedForeground)
			})
			return
		}
		ui.Column(c).Gap(sgStep10).Padding(sgStep6, 0).Children(func() {
			for i, it := range st.items {
				ic := c.Key(i)
				switch it.role {
				case "notice":
					ui.Row(ic).Gap(sgStep4).AlignItems(ui.Start).Children(func() {
						ui.Icon(c, siAbWifiOff).Size(11, 11).Shrink(0).Margin(sgStep2, 0, 0, 0).TextColor(p.MutedForeground)
						ui.Text(c, it.text).FontSize(11).LineHeight(1.625).TextColor(p.MutedForeground).Grow(1).Basis(0)
					})
				case "defense":
					supDefense(ic, p, it.severity, it.text, 4.875)
				case "user":
					ui.Box(ic).AlignSelf(ui.End).MaxWidth(0.85*st.listWidth()).Radius(13, 13, 6.125, 13).Background(p.Muted).
						Padding(sgStep6, sgStep12).Children(func() {
						ui.Text(c, it.text).FontSize(textSm).LineHeight(1.625).TextColor(p.Foreground).Selectable()
					})
				default:
					ui.Column(ic).Children(func() {
						if it.text != "" {
							a.supMarkdownTheme(p, st)
							markdown.View(c, supCJKStrong(it.text), &st.md)
						} else if st.streaming && i == len(st.items)-1 {
							dot := ui.Box(c).Size(4.875, 4.875).Radius(999).Background(p.MutedForeground.Alpha(0.6)).Margin(sgStep6, 0, 0, 0)
							// animate-pulse: opacity 1 → .5 → 1 over 2s, cubic-bezier(.4,0,.6,1).
							t := dot.PaintLoop("pulse", 2*time.Second, ui.Linear)
							dot.PaintAlpha(func(pt *ui.Painter) float32 { return 1 - 0.5*supPulse(t(pt)) })
						}
					})
				}
			}
		})
	})
	if st.terminated != "" {
		supDefense(c.Key("sup-term"), p, "terminate", T("support.terminated", "Session terminated: {{reason}}", "reason", st.terminated), 6.5).
			Margin(sgStep10, 0, 0, 0)
		return
	}
	a.supComposer(c, p, st)
}

// listWidth is the conversation's width: the 600 panel less px-6 twice.
func (st *supState) listWidth() float32 { return 600 - 2 - 39 }

// supItemsSize changes as any item grows, so streaming follows the end.
func supItemsSize(items []supItem) int {
	n := 0
	for _, it := range items {
		n += len(it.text) + 1
	}
	return n
}

// supPulse is the pulse keyframes' 50% dip along cubic-bezier(.4,0,.6,1).
func supPulse(t float32) float32 {
	if t < 0.5 {
		return ui.CubicBezier(0.4, 0, 0.6, 1)(t * 2)
	}
	return 1 - ui.CubicBezier(0.4, 0, 0.6, 1)((t-0.5)*2)
}

// supDefense is a defense banner: rounded-lg border px-2.5, ShieldAlert
// beside the text, red for terminate and amber for warn.
func supDefense(c *ui.Context, p *theme.Palette, severity, text string, py float32) ui.Element {
	fg := p.Destructive
	edge, bg := p.Destructive.Alpha(0.25), p.Destructive.Alpha(0.05)
	if severity != "terminate" {
		amber := ui.Hex("#c8a986")
		edge, bg = amber.Alpha(0.25), amber.Alpha(0.05)
		fg = ui.Hex("#b08b70")
		if p.Dark {
			fg = ui.Hex("#d3bf95")
		}
	}
	lh := float32(1.625)
	if py == 6.5 {
		lh = lhXs // the terminated banner is text-xs without leading-relaxed
	}
	return ui.Row(c).Gap(sgStep4).AlignItems(ui.Start).Radius(8.125).Border(1, edge).Background(bg).Padding(py, sgStep8).Children(func() {
		ui.Icon(c, siAbShieldAlert).Size(13, 13).Shrink(0).Margin(sgStep2, 0, 0, 0).TextColor(fg)
		ui.Text(c, text).FontSize(textXs).LineHeight(lh).TextColor(fg).Grow(1).Basis(0)
	})
}

type supFieldKey struct{}

// supComposer is the rounded composer: the evidence popover's paperclip,
// the textarea (Enter sends, Shift+Enter breaks) and the send button.
func (a *App) supComposer(c *ui.Context, p *theme.Palette, st *supState) {
	T := i18n.T
	box := ui.Row(c.Key("sup-composer")).Margin(sgStep10, 0, 0, 0).AlignItems(ui.End).Gap(sgStep4).Padding(sgStep4).Radius(13)
	focused := box.FocusWithin()
	edge, bg := p.Border.Alpha(0.6), p.Muted.Alpha(0.25)
	if focused {
		edge, bg = p.Border, p.Muted.Alpha(0.4)
	}
	box.Border(1, edge).Background(bg).Transition(colorFade(hoverDuration))
	box.Children(func() {
		clip := ui.ButtonBase(c.Key("sup-clip")).Size(26, 26).Radius(13).Justify(ui.Center).AlignItems(ui.Center).
			Label(T("support.exportsTitle", "Share evidence (preview first)"))
		fg := p.MutedForeground.Alpha(0.7)
		switch {
		case st.clipOpen:
			clip.Background(p.Muted.Alpha(0.5))
			fg = p.Foreground
		case clip.Hovered():
			clip.Background(rowHover(p))
			fg = p.Foreground
		}
		clip.Transition(colorFade(hoverDuration))
		clip.Children(func() {
			ui.Icon(c, siAbPaperclip).Size(13, 13).TextColor(fadeColor(clip, fgKey{}, fg, hoverDuration))
		})
		if clip.Clicked() {
			st.clipOpen = !st.clipOpen
		}
		a.supClipPopover(c, p, st, clip)

		send := func(text string) { a.supSend(st, text) }
		ui.TextAreaBase(c.Key("sup-input"), &st.input).Lines(1, 5).Grow(1).Basis(0).Padding(sgStep4).
			FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).
			Placeholder(T("support.inputPlaceholder", "Describe your problem... (Enter to send)")).PlaceholderColor(p.MutedForeground).
			Background(ui.Transparent).BorderWidth(0).
			OnTextKey(func(k ui.TextKey) bool {
				if k.Key == ui.KeyEnter && k.Mods == 0 {
					text := k.Text()
					if strings.TrimSpace(text) != "" && st.session != "" && !st.streaming && st.terminated == "" {
						k.SetText("")
						send(text)
					}
					return true
				}
				return false
			})

		disabled := strings.TrimSpace(st.input) == "" || st.streaming || st.session == ""
		sb := ui.ButtonBase(c.Key("sup-send")).Size(26, 26).Radius(13).Justify(ui.Center).AlignItems(ui.Center).
			Label("Send").Disabled(disabled)
		sbg := p.Primary
		if sb.Hovered() && !disabled {
			sbg = p.Primary.Alpha(0.9)
		}
		sb.Background(sbg).Transition(colorFade(hoverDuration))
		sb.Children(func() {
			if st.streaming {
				ic := ui.Icon(c, siAbLoader2).Size(13, 13).TextColor(p.PrimaryForeground)
				ic.Spinning("spin", time.Second)
			} else {
				ui.Icon(c, siAbArrowUp).Size(13, 13).TextColor(p.PrimaryForeground)
			}
		})
		if sb.Clicked() && !disabled {
			send(st.input)
		}
	})
}

// supClipPopover is the evidence PopoverContent: side top, align start,
// sideOffset 4, w-52 p-1.
func (a *App) supClipPopover(c *ui.Context, p *theme.Palette, st *supState, anchor ui.Element) {
	T := i18n.T
	shown := st.clipPres.shown(st.clipOpen)
	if !shown {
		return
	}
	open := st.clipOpen
	ui.PopoverBase(c, anchor, &shown, func(panel ui.Element) {
		popShadow(panel.AttachTo(anchor, ui.AnchorTopStart, ui.AnchorBottomStart).Margin(0, 0, sgStep4, 0).
			Width(169).Padding(sgStep4).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		st.clipPres.radix(panel, open, 0, slide, 0, 1)
		panel.Children(func() {
			ui.Text(c, T("support.exportsTitle", "Share evidence (preview first)")).FontSize(11).LineHeight(1.4).
				TextColor(p.MutedForeground).Padding(sgStep4, sgStep6)
			for _, kind := range supKinds {
				label := T("support.export_"+kind, kind)
				it := ui.ButtonBase(c.Key("sup-kind-"+kind)).Padding(sgStep4, sgStep6).Radius(radiusMd).AlignItems(ui.Center).Label(label)
				if it.Hovered() {
					it.Background(p.Muted)
				}
				it.Transition(colorFade(hoverDuration))
				it.Children(func() {
					ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.PopoverForeground).Grow(1).TextAlign(ui.Start)
				})
				if it.Clicked() && open {
					a.supLoadExport(st, kind)
				}
			}
		})
	})
	if open && !shown {
		st.clipOpen = false
	}
}

// supLoadExport is loadExport: the evidence text, previewed before it
// goes into the input.
func (a *App) supLoadExport(st *supState, kind string) {
	cl := a.client
	if cl == nil {
		return
	}
	gen := st.gen
	go func() {
		text, err := cl.SupportExport(context.Background(), kind)
		if err != nil {
			return
		}
		a.update(func() {
			if st.gen != gen {
				return
			}
			st.preview = &supPreview{kind: kind, text: text}
			// The preview replaces the composer, and the popover with it.
			st.clipOpen = false
			st.clipPres = presence{}
		})
	}()
}

// supPreviewPane is the evidence preview: edited, then inserted into the
// input or dropped.
func (a *App) supPreviewPane(c *ui.Context, p *theme.Palette, st *supState) {
	T := i18n.T
	pv := st.preview
	_, wh := c.Size()
	title := T("support.export_"+pv.kind, pv.kind)
	ui.Column(c).Children(func() {
		ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
		ui.Text(c, T("support.exportPreviewHint", "")).FontSize(11).LineHeight(1.625).TextColor(p.MutedForeground).Margin(0, 0, sgStep6, 0)
		const lh = 18.48
		maxH := min(wh*0.46, 380)
		maxLines := max(3, int((maxH-15)/lh))
		ui.TextAreaBase(c.Key("sup-preview"), &pv.text).Lines(3, maxLines).MinHeight(sgPreviewMinH).MaxHeight(maxH).
			Padding(sgStep6, sgStep10).Radius(8.125).Border(1, p.Input).Background(ui.Transparent).
			Font(theme.FontMono).FontSize(textSm).LineHeight(lh / textSm).TextColor(p.Foreground)
		ui.Row(c).Margin(sgStep10, 0, 0, 0).Justify(ui.End).Gap(sgStep6).Children(func() {
			if supSmallButton(c.Key("sup-cancel"), p, false, T("common.cancel", "Cancel")).Clicked() {
				st.preview = nil
			}
			if supSmallButton(c.Key("sup-insert"), p, true, T("support.exportInsert", "Insert into input")).Clicked() {
				if st.input != "" {
					st.input += "\n\n"
				}
				st.input += "【" + title + "】\n" + pv.text
				st.preview = nil
			}
		})
	})
}

// supSmallButton is a small button, ghost or primary (mgBtn).
func supSmallButton(c *ui.Context, p *theme.Palette, primary bool, label string) ui.Element {
	v := btnGhost
	if primary {
		v = btnPrimary
	}
	return mgBtn(c, p, btnOpt{V: v, Sm: true, Label: label})
}

// supSend is send: the user's message, then the streamed reply's events.
func (a *App) supSend(st *supState, raw string) {
	text := strings.TrimSpace(raw)
	if text == "" || st.session == "" || st.streaming || st.terminated != "" || a.client == nil {
		return
	}
	st.input = ""
	st.items = append(st.items, supItem{role: "user", text: text})
	st.streaming = true
	cl, id, gen := a.client, st.session, st.gen
	alive := func() bool { return st.gen == gen }
	go func() {
		started := false
		err := cl.SupportSend(context.Background(), id, text, func(ev api.SupportEvent) {
			a.update(func() {
				if !alive() {
					return
				}
				if ev.Type == "start" {
					started = true
					st.items = append(st.items, supItem{role: "assistant"})
					return
				}
				supEvent(st, ev)
			})
		})
		a.update(func() {
			if !alive() {
				return
			}
			st.streaming = false
			var blocked *api.SupportBlocked
			switch {
			case errors.As(err, &blocked):
				reasons := make([]string, 0, len(blocked.Flags))
				for _, f := range blocked.Flags {
					reasons = append(reasons, f.Reason)
				}
				if n := len(st.items); n > 0 {
					st.items = st.items[:n-1]
				}
				st.items = append(st.items, supItem{role: "defense", text: strings.Join(reasons, "；"), severity: "terminate"})
				st.input = text
			case err != nil && !started:
				msg := err.Error()
				var ae *api.Error
				if errors.As(err, &ae) {
					msg = ae.Message
				}
				st.items = append(st.items, supItem{role: "defense", text: msg, severity: "warn"})
			}
		})
	}()
}

// supEvent applies one stream event.
func supEvent(st *supState, ev api.SupportEvent) {
	switch ev.Type {
	case "mode":
		key, fb := "support.offlineNoModel", "No model is configured; offline triage is answering."
		if ev.Reason == "model_failed" {
			key, fb = "support.offlineModelFailed", "The model failed; offline triage is answering."
		}
		notice := i18n.T(key, fb)
		for _, it := range st.items {
			if it.role == "notice" && it.text == notice {
				return
			}
		}
		at := len(st.items)
		if at > 0 && st.items[at-1].role == "assistant" && st.items[at-1].text == "" {
			at--
		}
		st.items = append(st.items[:at], append([]supItem{{role: "notice", text: notice}}, st.items[at:]...)...)
	case "delta":
		if ev.Text == "" {
			return
		}
		if n := len(st.items); n > 0 && st.items[n-1].role == "assistant" {
			st.items[n-1].text += ev.Text
		}
	case "flags":
		for _, f := range ev.Flags {
			st.items = append(st.items, supItem{role: "defense", text: f.Reason, severity: f.Severity})
		}
	case "done":
		if ev.Terminated != nil && *ev.Terminated != "" {
			st.terminated = *ev.Terminated
		}
	case "error":
		msg := ev.Message
		if msg == "" {
			msg = "error"
		}
		st.items = append(st.items, supItem{role: "defense", text: msg, severity: "warn"})
	}
}

// supMarkdownTheme is .support-md text-sm leading-relaxed
// text-foreground/90: plain prose, no app chrome.
func (a *App) supMarkdownTheme(p *theme.Palette, st *supState) {
	codeFont := a.uiCodeFont()
	if st.mdThemed && st.mdDark == p.Dark && st.x2gen == a.x2ThemeGen(p) && st.md.Theme != nil && st.md.Theme.CodeFont == codeFont {
		return
	}
	st.mdThemed, st.mdDark = true, p.Dark
	st.x2gen = a.x2ThemeGen(p)
	fa2SupMarkdown(p, &st.md, codeFont) // fa2_support_md.go
}

// supCJKStrong is remarkCjkStrong done before parsing: a `**x**` CommonMark
// refuses to close because punctuation hugs a marker from inside (every
// CJK sentence: `**引用（@）**怎么用`) gets a zero-width space between the
// marker and the punctuation, which makes the run flank as it should and
// shows nothing. Fenced blocks and code spans are left alone.
func supCJKStrong(s string) string {
	if !strings.Contains(s, "**") {
		return s
	}
	lines := strings.Split(s, "\n")
	fence := ""
	for i, ln := range lines {
		if fence != "" {
			if mdFenceCloses(ln, fence) {
				fence = ""
			}
			continue
		}
		if fence = mdFenceOpen(ln); fence != "" { // md_fence.go
			continue
		}
		if !strings.Contains(ln, "**") {
			continue
		}
		parts := strings.Split(ln, "`")
		for j := 0; j < len(parts); j += 2 { // outside code spans
			parts[j] = supStrongLine(parts[j])
		}
		lines[i] = strings.Join(parts, "`")
	}
	return strings.Join(lines, "\n")
}

// supStrongLine rewrites one line's `**x**` runs: no whitespace hugging the
// markers, no `*` or newline inside, as LEFTOVER_STRONG.
func supStrongLine(s string) string {
	var b strings.Builder
	for {
		i := strings.Index(s, "**")
		if i < 0 {
			break
		}
		rest := s[i+2:]
		j := strings.Index(rest, "**")
		inner := ""
		if j > 0 {
			inner = rest[:j]
		}
		if j <= 0 || strings.ContainsAny(inner, "*\n") || supSpaceAt(inner, true) || supSpaceAt(inner, false) {
			b.WriteString(s[:i+2])
			s = rest
			continue
		}
		b.WriteString(s[:i])
		b.WriteString("**")
		first, _ := utf8.DecodeRuneInString(inner)
		last, _ := utf8.DecodeLastRuneInString(inner)
		if unicode.IsPunct(first) || unicode.IsSymbol(first) {
			b.WriteString("​")
		}
		b.WriteString(inner)
		if unicode.IsPunct(last) || unicode.IsSymbol(last) {
			b.WriteString("​")
		}
		b.WriteString("**")
		s = rest[j+2:]
	}
	b.WriteString(s)
	return b.String()
}

func supSpaceAt(s string, first bool) bool {
	var r rune
	if first {
		r, _ = utf8.DecodeRuneInString(s)
	} else {
		r, _ = utf8.DecodeLastRuneInString(s)
	}
	return unicode.IsSpace(r)
}
