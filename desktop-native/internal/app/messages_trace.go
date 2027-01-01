package app

// The message menu's View Trace (the turn's Execution Snapshot) and
// Rollback Files (a user message's snapshot) dialogs, from
// ChatMessageCard.

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type msgTraceUI struct {
	open    bool
	pres    presence
	id      string
	loading bool
	data    *api.MsgTrace
	err     string
}

type msgRollbackUI struct {
	open            bool
	pres            presence
	threadID, id    string
	mode            string // files-only, files-and-messages
	busy            bool
	doneID          string // the message whose rollback just succeeded
	doneUntil       time.Time
	closeAfterUntil time.Time
}

// msgMenuTraceRollback is the menu's Rollback Files (a user message with
// a snapshot) and View Trace (an assistant message) items.
func (a *App) msgMenuTraceRollback(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, fg, hover ui.Color, close func()) {
	user := m.Message.Role == "user"
	if user && metaString(m, "snapshotId") != "" {
		rb := &a.msgState().rollback
		col, icon := fg, luUndo2
		if rb.doneID == m.ID && c.Now().Before(rb.doneUntil) {
			col, icon = ui.Hex("#709476"), luCheck
			if p.Dark {
				col = ui.Hex("#9ac3a4")
			}
		}
		if a.msgMenuItem(c, p, "rollback", icon, i18n.T("chat.messageMenu.rollback", "Rollback Files"), col, hover, true, nil).Clicked() {
			close()
			*rb = msgRollbackUI{open: true, pres: rb.pres, threadID: ts.id, id: m.ID, mode: "files-only"}
		}
	}
	if !user {
		if a.msgMenuItem(c, p, "trace", luActivity, i18n.T("chat.messageMenu.viewTrace", "View Trace"), fg, hover, true, nil).Clicked() {
			close()
			a.msgLoadTrace(m.ID)
		}
	}
}

func (a *App) msgLoadTrace(id string) {
	tr := &a.msgState().trace
	*tr = msgTraceUI{open: true, pres: tr.pres, id: id, loading: true}
	client, ctx := a.client, a.ctx
	if client == nil {
		tr.loading, tr.err = false, i18n.T("chat.trace.none", "No trace recorded for this message.")
		return
	}
	go func() {
		d, err := client.MsgGetTrace(ctx, id)
		a.update(func() {
			if tr.id != id {
				return
			}
			tr.loading = false
			switch {
			case err != nil:
				tr.err = err.Error()
			case d == nil:
				tr.err = i18n.T("chat.trace.none", "No trace recorded for this message.")
			default:
				tr.data = d
			}
		})
	}()
}

var (
	msgReasonLength = lazyre.New(`^(length|max_tokens|MAX_TOKENS)$`)
	msgReasonFilter = lazyre.New(`^(content_filter|SAFETY|RECITATION)$`)
)

// msgFmtTok is fmtTok: 1480 → "1.5k".
func msgFmtTok(n int) string {
	if n >= 1_000_000 {
		return strconv.FormatFloat(float64(n)/1_000_000, 'f', 1, 64) + "M"
	}
	if n >= 1000 {
		return strconv.FormatFloat(float64(n)/1000, 'f', 1, 64) + "k"
	}
	return strconv.Itoa(n)
}

func msgSecs(ms float64) string { return strconv.FormatFloat(ms/1000, 'f', 1, 64) + "s" }

// msgPick is a light/dark pair.
func msgPick(p *theme.Palette, light, dark string) ui.Color {
	if p.Dark {
		return ui.Hex(dark)
	}
	return ui.Hex(light)
}

// msgDialogs draws the trace and rollback dialogs: once a frame.
func (a *App) msgDialogs(c *ui.Context, p *theme.Palette) {
	a.msgTraceDialog(c, p)
	a.msgRollbackDialog(c, p)
	a.msgFullDialog(c, p) // msg_huge.go
	a.ux35Dialog(c, p)    // ux35_actions.go
	a.ssDialog(c, p)      // ss_scheduled_send.go
}

// msgTraceDialog is the turn's Execution Trace: a heading with the turn in
// one line (model, steps, time, tokens), then each step as a row of a
// plain list — what it did (its tools, or the reply), what it said, and
// how long and how many tokens it took. Colour is kept for what needs a
// look: a failed or cut-short turn, an error.
func (a *App) msgTraceDialog(c *ui.Context, p *theme.Palette) {
	tr := &a.msgState().trace
	T := i18n.T
	muted := p.MutedForeground
	_, wh := c.Size()
	msgDialog(c, p, "msg-trace-dlg", &tr.pres, tr.open, func() { tr.open = false }, msgTraceDlgW, func() {
		d := tr.data
		ui.Column(c).Padding(19.5, 22.75, 13, 22.75).Gap(4.875).Children(func() {
			ui.Row(c).Gap(8.125).AlignItems(ui.Center).Children(func() {
				ui.Text(c, T("chat.trace.title", "Execution Trace")).FontSize(14.625).FontWeight(600).LineHeight(1.25).LetterSpacing(-0.2).
					TextColor(p.Foreground).Grow(1).TextAlign(ui.Start)
				if d != nil {
					if label, col, ok := msgTraceOutcome(p, d); ok {
						ui.Text(c, label).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(col).Shrink(0)
					}
				}
			})
			if d != nil {
				ui.Text(c, msgTraceSummary(d)).FontSize(textXs).LineHeight(lhXs).TextColor(muted).MaxLines(1).Ellipsis("…").TextAlign(ui.Start)
				if d.Op.ErrorMessage != "" {
					ui.Text(c, d.Op.ErrorMessage).Font(theme.FontMono).FontSize(textXs).LineHeight(1.5).TextColor(p.Destructive).Selectable().
						Padding(6.5, 9.75).Radius(radiusMd).Background(p.Destructive.Alpha(.08)).Margin(6.5, 0, 0, 0).TextAlign(ui.Start)
				}
			}
		})
		ui.Scroll(c.Key("trace-body")).MaxHeight(wh*.7).Padding(0, 22.75, 13, 22.75).Children(func() {
			if tr.loading || d == nil {
				msg := T("chat.trace.loading", "Loading trace…")
				if !tr.loading {
					msg = tr.err
				}
				ui.Text(c, msg).FontSize(textSm).LineHeight(lhSm).TextColor(muted).Padding(32.5, 0).TextAlign(ui.Center).AlignSelf(ui.Stretch)
				return
			}
			for i := range d.Steps {
				a.msgTraceStep(c, p, &d.Steps[i], i)
			}
		})
	})
}

// msgTraceStep is one row of the trace: its number, what it did and said,
// and on the right its time over its tokens. Rows part by a hairline.
func (a *App) msgTraceStep(c *ui.Context, p *theme.Palette, s *api.MsgTraceStep, i int) {
	muted := p.MutedForeground
	row := ui.Row(c.Key(s.ID+":"+strconv.Itoa(i))).Gap(9.75).AlignItems(ui.Start).Padding(11.375, 0)
	if i > 0 {
		row.BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(.6))
	}
	row.Children(func() {
		ui.Text(c, strconv.Itoa(s.Seq)).Font(theme.FontMono).FontSize(textXs).LineHeight(lhSm * textSm / textXs).
			TextColor(muted.Alpha(.6)).Width(13).Shrink(0).TextAlign(ui.End)
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Gap(3.25).Children(func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
				icon, label := msgIcBrain, i18n.T("chat.trace.reply", "Reply")
				if len(s.ToolNames) > 0 {
					icon, label = hdcToolIcon(s.ToolNames[0]), strings.Join(s.ToolNames, ", ")
				} else if s.StepType == "call_tool" {
					icon, label = luWrench, i18n.T("chat.trace.toolCall", "Tool call")
				}
				ui.Icon(c, icon).Size(12, 12).TextColor(muted).Shrink(0)
				ui.Text(c, label).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
				if label, col, ok := msgTraceReason(p, s.RawFinishReason); ok {
					ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(col).Shrink(0)
				}
			})
			if t := msgTracePreview(s.TextPreview); t != "" {
				ui.Text(c, t).FontSize(textXs).LineHeight(1.55).TextColor(muted).MaxLines(2).Ellipsis("…").TextAlign(ui.Start)
			}
		})
		ui.Column(c).AlignItems(ui.End).Gap(1.625).Shrink(0).Children(func() {
			ui.Text(c, msgTraceDur(s.DurationMs)).FontSize(textXs).LineHeight(lhSm * textSm / textXs).TextColor(p.Foreground.Alpha(.75)).FontFeatures("tnum")
			if s.InputTokens > 0 || s.OutputTokens > 0 {
				ui.Text(c, msgFmtTok(s.InputTokens)+" → "+msgFmtTok(s.OutputTokens)).FontSize(textXs).LineHeight(lhXs).TextColor(muted.Alpha(.7)).FontFeatures("tnum")
			}
		})
	})
}

// msgTraceSummary is the turn in one line: "claude-opus-5 · 4 steps ·
// 3m 33s · 1.6M tokens · 401.7k context". The model is shown without its
// provider.
func msgTraceSummary(d *api.MsgTrace) string {
	T := i18n.T
	model := d.Op.Model
	if i := strings.LastIndex(model, ":"); i >= 0 {
		model = model[i+1:]
	}
	parts := []string{}
	if model != "" {
		parts = append(parts, model)
	}
	parts = append(parts,
		fmt.Sprintf("%d %s", d.Op.StepCount, T("chat.trace.steps", "steps")),
		msgTraceDur(d.Op.DurationMs),
		msgFmtTok(d.Op.TotalTokens)+" "+T("chat.trace.tokens", "tokens"))
	if d.Op.ContextTokens > 0 {
		parts = append(parts, msgFmtTok(d.Op.ContextTokens)+" "+T("chat.trace.context", "context"))
	}
	return strings.Join(parts, " · ")
}

// msgTraceOutcome is the heading's word for a turn that did not simply
// finish: failed, stopped, cut short. A completed turn shows none.
func msgTraceOutcome(p *theme.Palette, d *api.MsgTrace) (string, ui.Color, bool) {
	switch d.Op.Status {
	case "error":
		return i18n.T("chat.trace.failed", "Failed"), p.Destructive, true
	case "aborted":
		return i18n.T("chat.trace.stopped", "Stopped"), msgPick(p, "#b45309", "#fbbf24"), true
	}
	return msgTraceReason(p, d.Op.TurnEndReason)
}

// msgTraceReason is a step's or turn's finish reason when it is worth a
// look: out of tokens, filtered, an error. A normal end or a tool call
// shows nothing.
func msgTraceReason(p *theme.Palette, reason string) (string, ui.Color, bool) {
	switch {
	case msgReasonLength.MatchString(reason):
		return i18n.T("chat.trace.cutShort", "Hit the length limit"), msgPick(p, "#b45309", "#fbbf24"), true
	case msgReasonFilter.MatchString(reason):
		return i18n.T("chat.trace.filtered", "Filtered"), msgPick(p, "#c2410c", "#fb923c"), true
	case reason == "error":
		return i18n.T("chat.trace.failed", "Failed"), p.Destructive, true
	}
	return "", ui.Color{}, false
}

var (
	msgMdMarks = lazyre.New("\\*\\*|__|`+")
	msgMdLead  = lazyre.New(`(?m)^\s*(#{1,6}\s+|>\s*|[-*+]\s+)`)
	msgSpaces  = lazyre.New(`\s+`)
)

// msgTracePreview is a step's text as a line of prose: the markdown marks
// taken out, list items and headings parted by " · ", a cut end as "…"
// (none after a finished sentence).
func msgTracePreview(s string) string {
	var out strings.Builder
	cut := false
	for _, ln := range strings.Split(s, "\n") {
		ln = msgMdLead.ReplaceAllString(ln, "")
		ln = strings.TrimSpace(msgSpaces.ReplaceAllString(msgMdMarks.ReplaceAllString(ln, ""), " "))
		cut = false
		for _, e := range []string{"...", "…"} {
			if strings.HasSuffix(ln, e) {
				ln, cut = strings.TrimSpace(strings.TrimSuffix(ln, e)), true
				break
			}
		}
		if ln == "" {
			continue
		}
		if out.Len() > 0 {
			if strings.ContainsAny(msgLastRune(out.String()), ".!?:;。！？：；") {
				out.WriteString(" ")
			} else {
				out.WriteString(" · ")
			}
		}
		out.WriteString(ln)
	}
	t := out.String()
	if cut && t != "" && !strings.ContainsAny(msgLastRune(t), ".!?。！？") {
		t += "…"
	}
	return t
}

func msgLastRune(s string) string {
	r := []rune(s)
	if len(r) == 0 {
		return ""
	}
	return string(r[len(r)-1])
}

// msgTraceDur is a span as people say it: "33.9s", "3m 33s".
func msgTraceDur(ms float64) string {
	if ms < 60000 {
		return msgSecs(ms)
	}
	sec := int(ms/1000 + .5)
	return fmt.Sprintf("%dm %ds", sec/60, sec%60)
}

// msgRollbackDialog is the AlertDialog: two radio choices, Cancel and
// Rollback; a success closes it after 800ms.
func (a *App) msgRollbackDialog(c *ui.Context, p *theme.Palette) {
	rb := &a.msgState().rollback
	T := i18n.T
	if rb.open && !rb.closeAfterUntil.IsZero() {
		if left := rb.closeAfterUntil.Sub(c.Now()); left > 0 {
			c.After(left)
		} else {
			rb.open, rb.closeAfterUntil = false, time.Time{}
		}
	}
	cancel := func() {
		if !rb.busy {
			rb.open = false
		}
	}
	msgAlertDialog(c, p, "msg-rollback-dlg", &rb.pres, rb.open, cancel,
		T("chat.rollback.title", "Rollback to this message"), T("chat.rollback.description", ""), func() {
			ui.Column(c).Padding(13, 0).Gap(9.75).Children(func() {
				opt := func(mode, title, desc string) {
					row := ui.ButtonBase(c.Key("rb-" + mode)).Gap(6.5).AlignItems(ui.Center).Label(title).Cursor(ui.CursorPointer)
					if row.Clicked() && !rb.busy {
						rb.mode = mode
					}
					row.Children(func() {
						teamRadio(c, p, rb.mode == mode)
						ui.Column(c).Children(func() {
							ui.Text(c, title).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground)
							ui.Text(c, desc).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
						})
					})
				}
				opt("files-only", T("chat.rollback.filesOnly", "Rollback files only"), T("chat.rollback.filesOnlyDescription", ""))
				opt("files-and-messages", T("chat.rollback.filesAndMessages", "Rollback files and messages"), T("chat.rollback.filesAndMessagesDescription", ""))
			})
		}, func() {
			cb := g5DialogButton(c, p, false, T("common.cancel", "Cancel"))
			if rb.busy {
				cb.Opacity(.5)
			}
			if cb.Clicked() {
				cancel()
			}
			label := T("chat.rollback.confirm", "Rollback")
			if rb.busy {
				label = T("chat.rollback.rollingBack", "Rolling back…")
			}
			ok := g5DialogButton(c, p, true, label)
			if rb.busy {
				ok.Opacity(.5)
			}
			if ok.Clicked() && !rb.busy && a.client != nil {
				rb.busy = true
				id, mode := rb.id, rb.mode
				client, ctx := a.client, a.ctx
				go func() {
					// files-and-messages: the later messages leave through
					// the socket's broadcast, as in Chat.tsx.
					err := client.MsgRollback(ctx, id, mode)
					a.update(func() {
						rb.busy = false
						if err != nil {
							a.showError(err.Error())
							return
						}
						now := time.Now()
						rb.doneID, rb.doneUntil = id, now.Add(800*time.Millisecond)
						rb.closeAfterUntil = now.Add(800 * time.Millisecond)
					})
				}()
			}
		})
}

// msgAlertDialog is g3AlertDialog with a body between the header and the
// footer.
func msgAlertDialog(c *ui.Context, p *theme.Palette, key string, pres *presence, open bool, onCancel func(), title, desc string, body, footer func()) {
	if !pres.shown(open) {
		return
	}
	ww, wh := c.Size()
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if open {
			root.Modal()
		} else {
			root.PassThrough()
		}
		pres.progress(root, open, dialogDuration, cssEaseOut)
		target := float32(0)
		if open {
			target = 1
		}
		if pres.entering {
			root.Jump(g3OverlayKey{}, 0)
		}
		ov := root.AnimateWith(g3OverlayKey{}, target, dialogDuration, cssEaseOut)
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			onCancel()
		}
		root.Children(func() {
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(ui.RGBA(0, 0, 0, 0.5*ov))
			w := min(float32(g3AlertW), ww)
			panel := ui.Column(c.Key("panel"))
			h := panel.LayoutBounds().H
			panel.Absolute().Left((ww-w)/2).Top((wh-h)/2).SnapLifted(h/2).Width(w).Padding(19.5).Gap(13).Radius(8.125).
				Border(1, p.Border).Background(p.Background).
				Shadow(n1DlgShadow(p.Dark)).
				TransformOrigin(0.5, 0.5)
			pres.dialogPanel(panel, open)
			panel.Children(func() {
				ui.Column(c).Gap(6.5).Children(func() {
					ui.Text(c, title).FontSize(swTitleSize).FontWeight(600).LineHeight(swTitleLH / swTitleSize).TextColor(p.Foreground)
					ui.Text(c, desc).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
				})
				body()
				ui.Row(c).Justify(ui.End).Gap(6.5).Children(footer)
			})
		})
	})
}

// msgTraceDlgW is DialogContent's max-w-2xl: 42rem at the 13px root.
const msgTraceDlgW = 546

// msgDialog is ui/dialog.tsx's DialogContent at width w: cvDialog's
// frosted backdrop and 200ms opacity + scale(.95) entrance, max-h-[90vh].
// That Dialog has no close button; Escape and the backdrop close it.
func msgDialog(c *ui.Context, p *theme.Palette, key string, pres *presence, open bool, onClose func(), w float32, fn func()) {
	if !pres.shown(open) {
		return
	}
	ww, wh := c.Size()
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0)
		if open {
			root.Modal()
		} else {
			root.PassThrough()
		}
		v := pres.progress(root, open, dialogDuration, cssEaseOut)
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			onClose()
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3)) // dn_modal.go: the panel fades, not the root
			if open && back.Clicked() {
				onClose()
			}
			w := min(w, ww-26) // mx-4
			bg, fg, edge := ui.Hex("#ffffff"), ui.Hex("#1e2939"), ui.Hex("#e5e7eb").Alpha(0.6)
			shadow := ui.RGBA(0, 0, 0, 0.25)
			if p.Dark {
				bg, fg, edge = ui.Hex("#262626"), ui.Hex("#f3f4f6"), ui.Hex("#404040").Alpha(0.5)
				shadow = ui.RGBA(0, 0, 0, 0.3)
			}
			panel := ui.Column(c.Key("panel"))
			h := panel.LayoutBounds().H
			panel.Absolute().Left((ww-w)/2).Top((wh-h)/2).Width(w).MaxHeight(wh*0.9).Radius(radiusXl).Border(1, edge).Background(bg).
				TextColor(fg).Shadow(n1DlgShadow(p.Dark, shadow)).TransformOrigin(0.5, 0.5).Clip()
			if h == 0 {
				c.After(time.Millisecond) // centred from the next frame's layout
			}
			pres.dialogPanel(panel, open)
			panel.Children(func() {
				ui.Scroll(c.Key("scroll")).Shrink(1).MinHeight(0).Children(fn)
			})
		})
	})
}

// teamRadio is RadioGroupItem: size-4 rounded-full border-input
// shadow-xs, a size-2 fill-primary dot when checked.
func teamRadio(c *ui.Context, p *theme.Palette, on bool) ui.Element {
	r := ui.Box(c).Size(13, 13).Radius(6.5).Border(1, p.Input).
		Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
	if p.Dark {
		r.Background(p.Input.Alpha(0.3))
	}
	return r.Children(func() {
		if on {
			// lucide Circle r=10 with its 2px stroke, at size-2.
			ui.Box(c).Size(5.96, 5.96).Radius(2.98).Background(p.Primary)
		}
	})
}
