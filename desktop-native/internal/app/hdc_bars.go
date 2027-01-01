package app

// What sits above a pane's composer (origin herdr/PaneBars.tsx and the
// bar stack in ChatView.tsx): the turn under way, a restart, or the
// question the agent waits on.

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdcPromptAnswering tracks an in-flight answer so duplicate clicks on the
// same ask wait for it, while the next queued ask ("Do you want to proceed?"
// for another command) is never blocked and an older goroutine's cleanup
// never clobbers a newer click.
type hdcPromptAnswering struct {
	seq    int
	prompt *herdr.PendingPrompt
	at     time.Time
}

// hdcPromptSt is PromptBanner's state; gen stands for the mounted banner,
// so a read that lands after it went away changes nothing.
type hdcPromptSt struct {
	gen           int
	mounted       bool
	prompt        *herdr.PendingPrompt
	screen        string
	showScreen    bool
	screenPres    presence
	chosen        string             // the choice just sent, ticked until the agent moves on
	answerSeq     int                // monotonic per-banner click token
	answering     hdcPromptAnswering // in-flight answer guard, scoped to one ask
	pendingChecks map[string]bool    // optimistic checkbox overrides while toggle RPC is in flight
	cmdOpen       string             // the command shown whole ("Show all"); another one folds again
	submitting    bool
	editing       string // the "Type something" row being written in
	draft         string
	editFocus     bool
	ghost         bool      // a handed-over banner fading out: reads nothing
	shownAt       time.Time // keys answer it only after ux1TypingGuard (ux1_keys.go)
	// kb is the row ↑/↓ moved to, plus one; 0 follows the agent's own
	// cursor. kbScroll brings that row into the list's view once.
	kb       int
	kbScroll bool
}

// hdcPromptKbRow is the row the keyboard is on: the one ↑/↓ moved to, else
// the agent's cursor; -1 when neither is known.
func hdcPromptKbRow(pr *hdcPromptSt) int {
	if pr.prompt == nil {
		return -1
	}
	if pr.kb > 0 && pr.kb <= len(pr.prompt.Options) {
		return pr.kb - 1
	}
	for i, o := range pr.prompt.Options {
		if o.Selected {
			return i
		}
	}
	return -1
}

// hdcPromptMove moves the keyboard's row by step, stopping at the ends, and
// scrolls it into view (Discord: 菜汤Andy — a long /model list).
func hdcPromptMove(pr *hdcPromptSt, step int) bool {
	if pr.prompt == nil || len(pr.prompt.Options) == 0 {
		return false
	}
	i := hdcPromptKbRow(pr)
	switch {
	case i < 0 && step > 0:
		i = 0
	case i < 0:
		i = len(pr.prompt.Options) - 1
	default:
		i = min(max(i+step, 0), len(pr.prompt.Options)-1)
	}
	pr.kb, pr.kbScroll = i+1, true
	return true
}

// hdcPromptKey is ↑/↓ and Enter on the banner: they move along its
// choices and answer with the one the keyboard is on.
func (a *App) hdcPromptKey(ps *hdcPaneSt, key ui.Key) bool {
	pr := &ps.prompt
	if pr.prompt == nil || pr.ghost || pr.editing != "" {
		return false
	}
	switch key {
	case ui.KeyUp:
		return hdcPromptMove(pr, -1)
	case ui.KeyDown:
		return hdcPromptMove(pr, 1)
	case ui.KeyEnter:
		i := hdcPromptKbRow(pr)
		if i < 0 {
			return false
		}
		a.hdcPromptChoose(ps, i, pr.prompt, func() { ps.focusComposer = true })
		return true
	}
	return false
}

// hdcBarArea is the AnimatePresence stack over the composer: it opens room
// for a bar and rises into it, and one bar crossfades to the next.
func (a *App) hdcBarArea(c *ui.Context, p *theme.Palette, s *hdcState, ps *hdcPaneSt, restart *hdcRestart, bar string,
	subagents []herdr.ChatItem, showsWorking bool, activity string, turnStart time.Time, showScreen func()) {
	sel := ps.sel
	// One bar handing over to another: the old one crossfades out where it
	// stood (popLayout RISE exit) while the new one rises in.
	hdcBarHandover(ps, bar, restart)
	if bar != "" {
		ps.barShown = bar
	}
	if bar != "working" {
		ps.barSince = time.Time{}
	} else if ps.barSince.IsZero() {
		ps.barSince = time.Now()
	}
	if bar != "prompt" && ps.prompt.mounted {
		ps.stopEffect("prompt-read")
		ps.stopEffect("prompt-watch")
		ps.prompt = hdcPromptSt{gen: ps.prompt.gen + 1}
	}
	if len(subagents) == 0 {
		ps.subShown = false
	}
	shown := ps.barShown
	body := func(shown string, restart *hdcRestart) {
		ui.Column(c).FillWidth().Children(func() {
			switch {
			case shown == "restart" && restart != nil:
				a.hdcRestartBar(c.Key("restart"), p, sel, restart, showScreen)
			case shown == "disconnected":
				a.hdcDisconnectedBar(c.Key("disconnected"), p, s, ps, showScreen)
			case shown == "usage_limit":
				a.hdcUsageLimitBar(c.Key("usage-limit"), p, s, ps)
			case shown == "snoozed":
				a.hdcSnoozedBar(c.Key("snoozed"), p, s, ps)
			case shown == "prompt":
				a.hdcPromptBanner(c.Key("prompt"), p, ps, func() { ps.focusComposer = true })
			case shown == "working":
				// AnimatePresence: the card pops in, and out in the flow
				// for 0.2s, with the list it showed last.
				var lists [][]herdr.ChatItem
				if ps.subShown && len(subagents) > 0 {
					lists = append(lists, subagents)
				}
				for _, l := range hdcKeepOn(c, ui.Box(c.Key("hdc-sublist")).Absolute().Size(0, 0), lists, func([]herdr.ChatItem) string { return "card" }, 200*time.Millisecond) {
					a.hdcSubagentList(c, p, ps, l.V, l.Leaving)
				}
				// One status bar: the turn and its subagents share the capsule;
				// with no turn at work the subagents stand alone in it.
				if showsWorking {
					ui.Column(c.Key("hdc-work")).FillWidth().Children(func() {
						a.hdcWorkingBar(c, p, ps, activity, turnStart, len(subagents))
					})
				} else {
					row := ui.Row(c.Key("hdc-work-row")).FillWidth()
					pills := hdcKeepOn(c, row, hdcPillCount(len(subagents)), func(int) string { return "pill" }, hdcLeaveD)
					row.Children(func() {
						for _, pl := range pills {
							hdcSubagentPill(c, p, ps, pl.V, true, pl.Leaving)
						}
					})
				}
			}
		})
	}
	wrap := ui.Column(c.Key("hdc-bar-wrap")).Shrink(0)
	p1HdcBarWrapMargin(wrap)
	wrap.Children(func() {
		hdcReveal(c, "hdc-bar", bar != "", func() {
			// -mx-2 -mt-2 px-2 pt-2 pb-2.5: room for the bar's shadow.
			ui.Column(c.Key("hdc-bar-pad")).FillWidth().Padding(6.5, 6.5, 8.125, 6.5).Children(func() {
				ui.Column(c.Key("hdc-bar-stack")).FillWidth().Children(func() {
					hdcRise(c, "bar-"+shown, 8, hdcEnterD, true, func() { body(shown, restart) })
					a.hdcBarGhost(c, ps, body)
				})
			})
		})
	})
	a.hdcSubagentDialog(c, p, s, ps)
	a.e1AnnoDialog(c, p, s, ps) // e1_annotate.go
}

// hdcBarItemH is how tall anything in the bar stands: the face, the
// buttons, so every bar is one height.
const hdcBarItemH = 24

// hdcCapsule is BAR's glass capsule, hugging what it holds: one border, one
// radius, one height for every bar over the composer.
func hdcCapsule(c *ui.Context, p *theme.Palette, key string) ui.Element {
	return ui.Row(c.Key(key)).AlignItems(ui.Center).Gap(8.125).Radius(9999).
		Border(1, p.Border.Alpha(.7)).Background(p.Background.Alpha(.95)).
		Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .1)).MinHeight(hdcBarItemH + 2*4.875 + 2)
}

// hdcBar is BAR: the capsule across the composer's column that the working
// and restart bars share.
func hdcBar(c *ui.Context, p *theme.Palette, key string, padEnd float32) ui.Element {
	return hdcCapsule(c, p, key).FillWidth().Padding(4.875, padEnd, 4.875, 11.375)
}

// hdcBarDivider is the hairline between the bar's segments, as far from
// the clock after it as from the ghost button's words before it.
func hdcBarDivider(c *ui.Context, p *theme.Palette) {
	ui.Box(c.Key("hdc-bar-div")).Size(1, 14).Shrink(0).Margin(0, 6.5, 0, 0).Background(p.Border)
}

// hdcBarGhostBtn is a ghost button in the bar: no fill till the pointer is on it.
func hdcBarGhostBtn(c *ui.Context, p *theme.Palette, key, label string) ui.Element {
	b := ui.ButtonBase(c.Key(key)).Shrink(0).AlignItems(ui.Center).Gap(4.875).Radius(9999).
		MinHeight(hdcBarItemH).Padding(0, 6.5).Label(label)
	bg := rowHover(p).Alpha(0)
	if b.Hovered() {
		bg = rowHover(p)
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	if b.Pressed() {
		b.Scale(.97, .97)
	}
	return b
}

// hdcTick rebuilds on the next whole second, as useNow(1000) does.
func hdcTick(c *ui.Context, since time.Time) {
	el := time.Since(since)
	c.After(time.Second - el%time.Second + 5*time.Millisecond)
}

// hdcWorkingBar is WorkingBar: Alma typing, what she does, her subagents,
// how long, Stop — one capsule.
// hdcStopPatience caps how long the Herdr Stop button stays in "Stopping…"
// before re-arming so a dropped or ignored Esc never traps the user.
const hdcStopPatience = 6 * time.Second

func (a *App) hdcWorkingBar(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, activity string, turnStart time.Time, subagents int) {
	appeared := ps.barSince
	if appeared.IsZero() {
		appeared = time.Now()
	}
	// The turn's start, unless it's missing or implausible; then when the bar showed up.
	start := appeared
	if !turnStart.IsZero() && turnStart.Before(appeared.Add(time.Minute)) && appeared.Sub(turnStart) < 6*time.Hour {
		start = turnStart
	}
	stopping := !ps.stoppingAt.IsZero()
	if stopping {
		if rem := hdcStopPatience - time.Since(ps.stoppingAt); rem <= 0 {
			ps.stoppingAt = time.Time{}
			stopping = false
		} else {
			c.After(rem)
		}
	}
	label := activity
	if stopping {
		label = i18n.T("chat.stopping", "Stopping…")
	} else if label == "" {
		label = i18n.T("herdr.pane.working", "Working…")
	}
	bar := hdcBar(c, p, "hdc-working", 4.875)
	pills := hdcKeepOn(c, bar, hdcPillCount(subagents), func(int) string { return "pill" }, hdcLeaveD)
	bar.Children(func() {
		hdcBusy(c)
		ui.Row(c.Key("lbl")).Grow(1).MinWidth(0).Children(func() {
			hdcShimmer(c, p, "shim", label, 13).Grow(1).LineHeight(1.4) // m1: flex-1, the band spans the bar; m2: the reference's 18.2
		})
		for _, pl := range pills {
			hdcSubagentPill(c, p, ps, pl.V, false, pl.Leaving)
		}
		mgClock(c, "sw", start, hdcStopwatch, hdcStopwatchNext, 12, 1.4, p.MutedForeground) // mg_roll.go: the clock rolls, ticking as it paints
		stop := i18n.T("common.stop", "Stop")
		if stopping {
			stop = i18n.T("chat.stopping", "Stopping…")
		}
		b := hdcBarGhostBtn(c, p, "stop", stop).Disabled(stopping)
		b.Children(func() {
			if stopping {
				hdcSpin(c, 9.75, p.MutedForeground)
				ui.Text(c, stop).FontSize(12).FontWeight(500).LineHeight(1.4).TextColor(p.MutedForeground)
			} else {
				ui.Box(c).Size(6.5, 6.5).Radius(1.2).Background(p.Foreground)
				ui.Text(c, stop).FontSize(12).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground) // m2: leading 1.4 (the reference's 16.8)
			}
		})
		if b.Clicked() && !stopping {
			sel := ps.sel
			ps.stoppingAt = time.Now()
			a.uxCommitHaptic()
			c.After(hdcStopPatience)
			// A run the user stopped comes back read, not as news.
			if a.hds.reg != nil {
				a.hds.reg.Activity(sel.HostID).Stopped(sel.Pane.ID)
			}
			stopSquad := a.lgStopWithLead(sel)
			go func() {
				ctx, cancel := context.WithTimeout(a.ctxOrBg(), 10*time.Second)
				defer cancel()
				err := sel.Backend.StopTurn(ctx, sel.Pane.ID)
				stopSquad(err == nil)
				if err != nil {
					a.update(func() {
						ps.stoppingAt = time.Time{}
						headline, _ := uxSplitError(err.Error())
						a.showToast(i18n.T("herdr.stop.failed", "Couldn't stop it: {{error}}", "error", headline))
					})
				}
			}()
		}
	})
}

// hdcRestartBar is RestartBar: quitting, reopening, back; or what failed.
func (a *App) hdcRestartBar(c *ui.Context, p *theme.Palette, sel *hdcSel, r *hdcRestart, showScreen func()) {
	if r.Phase == hdcRestartFailed {
		ui.Column(c.Key("hdc-restart-failed")).FillWidth().Gap(8.125).Radius(16.25).Border(1, p.Destructive.Alpha(.3)).
			Background(p.Background.Alpha(.95)).Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .1)).Padding(9.75).Children(func() {
			ui.Row(c.Key("top")).FillWidth().AlignItems(ui.Start).Gap(6.5).Children(func() {
				ui.Icon(c, hdciTriangleAlert).Size(11.375, 11.375).TextColor(p.Destructive).Shrink(0).Margin(1.625, 0, 0, 0)
				ui.Text(c, r.Message).FontSize(13).LineHeight(1.4).TextColor(p.Foreground).Grow(1).MinWidth(0).TextAlign(ui.Start)
				if (ghostIcon{w: 19.5, radius: radiusMd, icon: 11.375, fg: p.Foreground, hoverFg: p.Foreground}).
					build(c.Key("x"), p, hdciX, i18n.T("common.close", "Close")).Clicked() {
					a.hdcDismissRestart(sel)
				}
			})
			ui.Row(c.Key("btns")).Gap(6.5).Children(func() {
				if hdcOutlineBtn(c.Key("retry"), p, hdciRotateCw, i18n.T("herdr.restart.retry", "Retry")).Clicked() {
					then := r.ThenPrompt
					a.hdcDismissRestart(sel)
					a.hdcRestartAgent(sel, then)
				}
				if hdcOutlineBtn(c.Key("screen"), p, hdciSquareTerminal, i18n.T("herdr.pane.showScreen", "Show terminal")).Clicked() {
					showScreen()
				}
			})
		})
		return
	}
	step := 2
	title := i18n.T("herdr.restart.back", "{{name}} is back", "name", r.AgentName)
	switch r.Phase {
	case hdcRestartQuitting:
		step, title = 0, i18n.T("herdr.restart.quitting", "Quitting {{name}}…", "name", r.AgentName)
	case hdcRestartReopening:
		step, title = 1, i18n.T("herdr.restart.reopening", "Reopening the session…")
	}
	if step < 2 {
		hdcTick(c, r.Started)
	}
	hdcBar(c, p, "hdc-restart", 11.375).Children(func() {
		if step == 2 {
			ui.Icon(c, hdciCircleCheck).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
		} else {
			hdcSpin(c, 11.375, p.MutedForeground)
		}
		ui.Text(c, title).FontSize(13).TextColor(p.Foreground).Grow(1).MinWidth(0).SingleLine().Ellipsis("…").TextAlign(ui.Start)
		ui.Row(c.Key("dots")).Gap(3.25).Children(func() {
			for i := 0; i < 3; i++ {
				d := ui.Box(c.Key(i)).Size(4.875, 4.875).Radius(9999).Background(p.Foreground)
				o := float32(.15)
				if i <= step {
					o = .75
				}
				d.Opacity(fadeValue(d, dimKey{}, o, hoverDuration))
			}
		})
		if step < 2 {
			ui.Text(c, hdcStopwatch(time.Since(r.Started))).FontSize(12).FontFeatures("tnum").TextColor(p.MutedForeground)
		}
	})
}

// ---- PromptBanner ----

func (ps *hdcPaneSt) stopEffect(name string) {
	if e := ps.effects[name]; e != nil {
		if e.cancel != nil {
			e.cancel()
		}
		delete(ps.effects, name)
	}
}

// readPrompt is the question on screen, in the words of the transcript's
// call waiting for its answer (herdr.AlignPrompt).
func (ps *hdcPaneSt) readPrompt(screen string) *herdr.PendingPrompt {
	calls := ps.calls()
	plain := herdr.PromptStripAnsi(screen)
	if p := herdr.AlignPrompt(herdr.ParsePrompt(plain), calls); p != nil {
		ps.scrollMu.Lock()
		defer ps.scrollMu.Unlock()
		p = herdr.MergeScrolled(ps.scrolled, p)
		ps.scrolled = p
		return p
	}
	// No question on screen that makes sense: the transcript's, if it
	// waits on one.
	return herdr.PromptFromCall(calls, plain)
}

func (ps *hdcPaneSt) calls() []herdr.ToolCall {
	if c := ps.pendingCalls.Load(); c != nil {
		return *c
	}
	return nil
}

// hdcPromptRead is the screen, or an error a few seconds on: a read stuck
// behind a dropping link to a remote computer held up every read after it,
// and the question never showed.
func hdcPromptRead(ctx context.Context, sel *hdcSel) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	return sel.Backend.Screen(ctx, sel.Pane.ID, true)
}

// hdcPendingCalls keeps the chat's waiting calls for the banner's reads;
// when they change (the transcript caught up after the screen was read),
// the question on screen is put in their words again. A subagent asks
// from its own transcript, which the chat doesn't hold: while one runs and
// the question on screen is in no call's words, its waiting calls are
// fetched (GET /api/herdr/subagent) and read with the chat's.
func (a *App) hdcPendingCalls(ps *hdcPaneSt, calls []herdr.ToolCall, subagents []herdr.ChatItem) {
	if len(subagents) == 0 {
		ps.subCalls = nil
	}
	ps.chatCalls = calls
	calls = append(calls[:len(calls):len(calls)], ps.subCalls...)
	var b strings.Builder
	for _, c := range calls {
		b.WriteString(c.ID + "\x00" + c.Name + "\x01")
	}
	if key := b.String(); key != ps.pendingKey || ps.pendingCalls.Load() == nil {
		ps.pendingKey = key
		ps.pendingCalls.Store(&calls)
		if pr := &ps.prompt; pr.screen != "" && !pr.ghost {
			if next := ps.readPrompt(pr.screen); !herdr.SamePrompt(pr.prompt, next) {
				pr.prompt = next
			}
		}
	}
	pr := &ps.prompt
	if len(subagents) == 0 || pr.ghost || !hdcPromptUnmatched(pr.prompt) {
		ps.stopEffect("prompt-subcalls")
		return
	}
	var ids []string
	for _, it := range subagents {
		if it.Tool != nil {
			ids = append(ids, it.Tool.ID)
		}
	}
	if len(ids) > 8 {
		ids = ids[len(ids)-8:]
	}
	sel := ps.sel
	ps.effect("prompt-subcalls", sel.Pane.ID+"|"+strings.Join(ids, ",")+"|"+itoa(pr.gen), func(ctx context.Context) {
		// The subagent's call may reach its file a moment after the
		// question is drawn: a few tries.
		for try := 0; try < 6 && ctx.Err() == nil; try++ {
			var got []herdr.ToolCall
			for _, id := range ids {
				if r := sel.Backend.Subagent(ctx, sel.Pane.ID, id); r.Phase == "ready" {
					got = append(got, herdr.PendingCalls(r.Items)...)
				}
			}
			done := make(chan bool, 1)
			a.update(func() {
				ps.subCalls = got
				// Read on the next frame through hdcPendingCalls; whether these
				// put it in a call's words is known now.
				all := append(ps.chatCalls[:len(ps.chatCalls):len(ps.chatCalls)], got...)
				done <- !hdcPromptUnmatched(herdr.AlignPrompt(herdr.ParsePrompt(herdr.PromptStripAnsi(ps.prompt.screen)), all))
			})
			select {
			case ok := <-done:
				if ok {
					return
				}
			case <-ctx.Done():
				return
			}
			hdcSleep(ctx, 1500*time.Millisecond)
		}
	})
}

// hdcPromptUnmatched: a command waiting for permission that no call in the
// transcript was found for, so the card has only the screen's words.
func hdcPromptUnmatched(p *herdr.PendingPrompt) bool {
	return p != nil && p.Context != nil && p.Context.Command != nil && !p.Context.FromCall
}

// hdcPromptRereadPrompt reads the screen, updates the mounted banner, and
// returns the parsed prompt along with whether the screen read succeeded.
func (a *App) hdcPromptRereadPrompt(ctx context.Context, ps *hdcPaneSt, gen int) (*herdr.PendingPrompt, bool) {
	sel := ps.sel
	text, err := hdcPromptRead(ctx, sel)
	if err != nil {
		return nil, false
	}
	next := ps.readPrompt(text)
	a.update(func() {
		pr := &ps.prompt
		if pr.gen != gen {
			return
		}
		pr.screen = text
		if !herdr.SamePrompt(pr.prompt, next) {
			if pr.prompt == nil || next == nil || !herdr.IsSameAsk(pr.prompt, next) {
				// Another question (or the next queued permission): the
				// keyboard starts at its cursor, and nothing on it has
				// been chosen yet.
				pr.kb, pr.chosen, pr.pendingChecks, pr.answering = 0, "", nil, hdcPromptAnswering{}
			}
			pr.prompt = next
		}
	})
	return next, true
}

// hdcPromptReread reads the screen and takes the question on it; false
// when it read no question of its own (nothing, or only the transcript's).
func (a *App) hdcPromptReread(ctx context.Context, ps *hdcPaneSt, gen int) bool {
	next, ok := a.hdcPromptRereadPrompt(ctx, ps, gen)
	return ok && next != nil && !next.FromCall
}

// hdcPromptConfirm is confirm: the question on screen now, if it is still
// seen; anything else shows instead, and nothing is sent.
// A question built from the transcript goes to the screen's when it reads
// as the same question; when the screen makes no sense but shows the
// question and its choices, by its numbers.
func (a *App) hdcPromptConfirm(ctx context.Context, ps *hdcPaneSt, gen int, seen *herdr.PendingPrompt) *herdr.PendingPrompt {
	sel := ps.sel
	text, err := hdcPromptRead(ctx, sel)
	if err != nil {
		// The choice ticked goes back, and says why: a link that drops
		// otherwise left it ticked, nothing sent.
		a.update(func() {
			pr := &ps.prompt
			if pr.gen == gen && (pr.answering.seq == 0 || herdr.IsSameAsk(pr.answering.prompt, seen)) {
				pr.chosen, pr.answering = "", hdcPromptAnswering{}
			}
			a.showToast(i18n.T("herdr.prompt.notReached", "The computer didn't answer. Nothing was sent."))
		})
		return nil
	}
	now := ps.readPrompt(text)
	var same bool
	switch {
	case now == nil:
	case now.FromCall:
		same = seen.FromCall && herdr.IsSameAsk(now, seen) && herdr.PromptShown(now, herdr.PromptStripAnsi(text))
	case seen.FromCall:
		same = now.Question != nil && seen.Question != nil && *now.Question == *seen.Question
	default:
		same = herdr.IsSameAsk(now, seen)
	}
	a.update(func() {
		pr := &ps.prompt
		if pr.gen != gen {
			return
		}
		pr.screen = text
		if !same {
			if pr.prompt == nil || !herdr.SamePrompt(pr.prompt, now) {
				pr.prompt = now
				pr.kb, pr.pendingChecks = 0, nil
			}
			if pr.answering.seq == 0 || herdr.IsSameAsk(pr.answering.prompt, seen) {
				pr.chosen, pr.answering = "", hdcPromptAnswering{}
			}
			a.showToast(i18n.T("herdr.prompt.changed", "The question changed on the computer. Nothing was sent."))
		} else if !herdr.SamePrompt(pr.prompt, now) {
			pr.prompt = now
		}
	})
	if !same {
		return nil
	}
	return now
}

// hdcPromptPress is press: Enter on row, or the option's number when the
// cursor can't be seen; the option's own keys when it has them (agy's
// approval panel), a pause between their groups.
func hdcPromptPress(ctx context.Context, sel *hdcSel, number string, row int, p *herdr.PendingPrompt) error {
	if keys := p.OptionKeys(number); len(keys) > 0 {
		for i, group := range keys {
			if i > 0 && !hdcSleep(ctx, 700*time.Millisecond) {
				return ctx.Err()
			}
			if err := sel.Backend.SendKeys(ctx, sel.Pane.ID, group...); err != nil {
				return err
			}
		}
		return nil
	}
	if steps, ok := p.StepsTo(row); ok {
		return sel.Backend.SendKeys(ctx, sel.Pane.ID, append(herdr.MoveKeys(steps), "enter")...)
	}
	return sel.Backend.SendText(ctx, sel.Pane.ID, number)
}

// hdcPromptTick ticks the box on row: Enter, or Space where the keys under
// the choices say so (agy, whose Enter answers the question).
func hdcPromptTick(ctx context.Context, sel *hdcSel, number string, row int, p *herdr.PendingPrompt) error {
	if steps, ok := p.StepsTo(row); ok && p.SpaceToggles {
		return sel.Backend.SendKeys(ctx, sel.Pane.ID, append(herdr.MoveKeys(steps), p.ToggleKey())...)
	}
	return hdcPromptPress(ctx, sel, number, row, p)
}

func (pr *hdcPromptSt) effectiveChecked(o herdr.PromptOption) bool {
	if v, ok := pr.pendingChecks[o.Number]; ok {
		return v
	}
	return o.Checked != nil && *o.Checked
}

func (a *App) hdcPromptChoose(ps *hdcPaneSt, index int, seen *herdr.PendingPrompt, onChat func()) {
	pr := &ps.prompt
	option := seen.Options[index]
	gen, sel := pr.gen, ps.sel
	switch {
	case option.Value != "":
		// A field: its value turns, the dialog stays.
		a.hdcPromptCycle(ps, index, seen, "right")
	case seen.IsFreeText(index):
		pr.draft = option.Label
		if option.NoWordsYet() {
			pr.draft = ""
		}
		pr.editing, pr.editFocus = option.Number, false
	case option.Checked != nil:
		// A box toggles optimistically and rolls back if the computer can't be reached.
		if pr.pendingChecks == nil {
			pr.pendingChecks = map[string]bool{}
		}
		hadPrev, prevVal := false, false
		if v, ok := pr.pendingChecks[option.Number]; ok {
			hadPrev, prevVal = true, v
		}
		pr.pendingChecks[option.Number] = !pr.effectiveChecked(option)
		a.uxCommitHaptic()
		restoreCheck := func(showErr bool) {
			a.update(func() {
				if ps.prompt.gen == gen && ps.prompt.pendingChecks != nil {
					if hadPrev {
						ps.prompt.pendingChecks[option.Number] = prevVal
					} else {
						delete(ps.prompt.pendingChecks, option.Number)
					}
				}
				if showErr {
					a.showToast(i18n.T("herdr.prompt.notReached", "The computer didn't answer. Nothing was sent."))
				}
			})
		}
		go func() {
			ctx, cancel := context.WithTimeout(a.ctxOrBg(), 30*time.Second)
			defer cancel()
			now := a.hdcPromptConfirm(ctx, ps, gen, seen)
			if now == nil {
				restoreCheck(false)
				return
			}
			i := herdr.PromptIndex(index, seen, now)
			if err := hdcPromptTick(ctx, sel, now.Options[i].Number, now.RowOfOption(i), now); err != nil {
				restoreCheck(true)
				return
			}
			hdcSleep(ctx, 300*time.Millisecond)
			a.hdcPromptReread(ctx, ps, gen)
			a.update(func() {
				if ps.prompt.gen == gen && ps.prompt.pendingChecks != nil {
					delete(ps.prompt.pendingChecks, option.Number)
				}
			})
		}()
	default:
		if pr.answering.seq != 0 && herdr.IsSameAsk(pr.answering.prompt, seen) && time.Since(pr.answering.at) < 8*time.Second {
			return
		}
		pr.answerSeq++
		seq := pr.answerSeq
		pr.answering = hdcPromptAnswering{seq: seq, prompt: seen, at: time.Now()}
		pr.chosen = option.Number
		a.uxCommitHaptic()
		dispatch := func() {
			go func() {
				ctx, cancel := context.WithTimeout(a.ctxOrBg(), 30*time.Second)
				defer cancel()
				// However it ends, release this attempt's guard if nothing newer
				// took over so a card still on screen always accepts another click
				// without clobbering the next queued ask.
				defer func() {
					a.update(func() {
						p := &ps.prompt
						if p.gen == gen && p.answering.seq == seq {
							p.answering = hdcPromptAnswering{}
							if p.chosen == option.Number {
								p.chosen = ""
							}
						}
					})
				}()
				now := a.hdcPromptConfirm(ctx, ps, gen, seen)
				if now == nil {
					return
				}
				i := herdr.PromptIndex(index, seen, now)
				if err := hdcPromptPress(ctx, sel, now.Options[i].Number, now.RowOfOption(i), now); err != nil {
					a.update(func() {
						a.showToast(i18n.T("herdr.prompt.notReached", "The computer didn't answer. Nothing was sent."))
					})
					return
				}
				if strings.HasPrefix(option.Label, "Chat about this") || strings.HasPrefix(option.Label, "No, and tell") {
					a.update(onChat)
					return
				}
				// One of a few questions: the agent moves on to the next with
				// its status unchanged, so nothing else reads the screen again.
				nilReads := 0
				for _, d := range []time.Duration{150, 350, 700, 1500} {
					if !hdcSleep(ctx, d*time.Millisecond) {
						return
					}
					cur, ok := a.hdcPromptRereadPrompt(ctx, ps, gen)
					if !ok {
						continue
					}
					if cur != nil && !herdr.IsSameAsk(cur, seen) {
						return
					}
					if cur == nil {
						nilReads++
						if nilReads >= 2 {
							return
						}
					} else {
						nilReads = 0
					}
				}
			}()
		}
		if a.win != nil {
			time.AfterFunc(uxHitstopDur, dispatch)
		} else {
			dispatch()
		}
	}
}

// errWriteInShut: agy's write-in field didn't open, so nothing was typed.
var errWriteInShut = errors.New("the write-in field did not open")

// hdcPromptOpenWriteIn opens agy's write-in field and waits until the screen
// shows it: with the field shut, letters are dropped and a digit among them
// would pick a choice.
func hdcPromptOpenWriteIn(ctx context.Context, sel *hdcSel, index int, p *herdr.PendingPrompt) error {
	o := p.Options[index]
	if o.WriteInOpen() {
		return nil
	}
	if err := hdcPromptPress(ctx, sel, o.Number, p.RowOfOption(index), p); err != nil {
		return err
	}
	for i := 0; i < 12; i++ {
		hdcSleep(ctx, 150*time.Millisecond)
		text, err := hdcPromptRead(ctx, sel)
		if err != nil {
			return err
		}
		if herdr.WriteInOpenOn(text) {
			return nil
		}
	}
	return errWriteInShut
}

// hdcPromptType is type: the user's own words on the "Type something" row,
// or in the field agy's "Write-in..." opens.
func (a *App) hdcPromptType(ps *hdcPaneSt, text string, index int, seen *herdr.PendingPrompt) {
	pr := &ps.prompt
	words := strings.TrimSpace(text)
	pr.editing = ""
	if words == "" {
		return
	}
	gen, sel := pr.gen, ps.sel
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		now := a.hdcPromptConfirm(ctx, ps, gen, seen)
		if now == nil {
			return
		}
		index := herdr.PromptIndex(index, seen, now)
		var err error
		if now.Options[index].IsWriteIn() {
			err = hdcPromptOpenWriteIn(ctx, sel, index, now)
		} else if steps, ok := now.StepsTo(now.RowOfOption(index)); ok {
			erase := 0
			if o := now.Options[index]; !o.NoWordsYet() {
				erase = len([]rune(o.Label))
			}
			keys := herdr.MoveKeys(steps)
			for i := 0; i < erase; i++ {
				keys = append(keys, "backspace")
			}
			err = sel.Backend.SendKeys(ctx, sel.Pane.ID, keys...)
		} else if now.FromCall {
			// No cursor seen: the row's number takes the cursor to it.
			err = sel.Backend.SendText(ctx, sel.Pane.ID, now.Options[index].Number)
		} else {
			return
		}
		if err == nil {
			err = sel.Backend.SendText(ctx, sel.Pane.ID, words)
		}
		if err == nil && now.Submit == nil {
			n := now.Options[index].Number
			a.update(func() {
				if ps.prompt.gen == gen {
					ps.prompt.chosen = n
				}
			})
			err = sel.Backend.SendKeys(ctx, sel.Pane.ID, "enter")
		}
		if err != nil {
			shut := errors.Is(err, errWriteInShut)
			a.update(func() {
				if ps.prompt.gen == gen {
					ps.prompt.chosen = ""
				}
				if shut {
					a.showToast(i18n.T("herdr.prompt.writeInShut", "The write-in field didn't open. Your words were not sent."))
				} else {
					a.showToast(i18n.T("herdr.prompt.notReached", "The computer didn't answer. Nothing was sent."))
				}
			})
			if shut {
				a.hdcPromptReread(ctx, ps, gen)
			}
			return
		}
		hdcSleep(ctx, 300*time.Millisecond)
		a.hdcPromptReread(ctx, ps, gen)
	}()
}

func (a *App) hdcPromptSubmit(ps *hdcPaneSt, seen *herdr.PendingPrompt) {
	pr := &ps.prompt
	pr.submitting = true
	a.uxCommitHaptic()
	gen, sel := pr.gen, ps.sel
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 30*time.Second)
		defer cancel()
		now := a.hdcPromptConfirm(ctx, ps, gen, seen)
		var sendErr error
		if now != nil && now.SubmitsByEnter() {
			sendErr = sel.Backend.SendKeys(ctx, sel.Pane.ID, "enter")
			if sendErr == nil {
				hdcSleep(ctx, 400*time.Millisecond)
				a.hdcPromptReread(ctx, ps, gen)
			}
		} else if now != nil && now.Submit != nil {
			if steps, ok := now.StepsTo(now.Submit.Row); ok {
				sendErr = sel.Backend.SendKeys(ctx, sel.Pane.ID, append(herdr.MoveKeys(steps), "enter")...)
				if sendErr == nil {
					hdcSleep(ctx, 400*time.Millisecond)
					a.hdcPromptReread(ctx, ps, gen)
				}
			}
		}
		a.update(func() {
			if ps.prompt.gen == gen {
				ps.prompt.submitting = false
			}
			if sendErr != nil {
				a.showToast(i18n.T("herdr.prompt.notReached", "The computer didn't answer. Nothing was sent."))
			}
		})
	}()
}

// hdcPromptBanner is PromptBanner: the agent's pending question and its
// choices, as buttons. Every answer reads the screen again first and goes
// only to the question it was meant for.
func (a *App) hdcPromptBanner(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, onChat func()) {
	pr := &ps.prompt
	sel := ps.sel
	if !pr.mounted {
		pr.mounted = true
		pr.gen++
		pr.shownAt = ux1Now()
	}
	// Esc is Cancel (its tooltip says so), wherever the focus is, unless a
	// text field took it first.
	if pr.prompt != nil && pr.prompt.Cancel && pr.editing == "" && !pr.ghost && c.Shortcut(0, ui.KeyEscape) {
		a.hdcPromptEsc(ps, pr.prompt)
	}
	gen := pr.gen
	// The prompt may still be drawing when the status flips: read twice.
	if !pr.ghost {
		ps.effect("prompt-read", sel.Pane.ID+"|"+sel.Pane.AgentStatus+"|"+itoa(gen), func(ctx context.Context) {
			a.update(func() {
				if ps.prompt.gen == gen {
					ps.prompt.chosen, ps.prompt.answering = "", hdcPromptAnswering{}
				}
			})
			for i := 0; i < 2 && ctx.Err() == nil; i++ {
				a.hdcPromptReread(ctx, ps, gen)
				hdcSleep(ctx, 700*time.Millisecond)
			}
		})
		// Answered in the terminal, a question of a few moves on to the
		// next with no change of status: the screen is read now and then
		// while the question shows.
		// Sooner while no question has been read off the screen.
		ps.effect("prompt-watch", sel.Pane.ID+"|"+itoa(gen), func(ctx context.Context) {
			wait := 800 * time.Millisecond
			for hdcSleep(ctx, wait) {
				wait = 800 * time.Millisecond
				if a.hdcPromptReread(ctx, ps, gen) {
					wait = 2 * time.Second
				}
			}
		})
	}
	prompt := pr.prompt
	if prompt == nil && !pr.ghost {
		// The screen not read yet, or not at all: the transcript's question.
		prompt = herdr.PromptFromCall(ps.calls(), "")
	}
	bg := p.Background
	if p.Dark {
		bg = p.Foreground.Alpha(.04)
	}
	banner := ui.Column(c.Key("hdc-prompt")).FillWidth().Gap(6.5).Radius(14).Background(bg).
		Shadow(0, 0, 0, .5, p.Border).Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, .04)).Padding(9.75, 4.875, 4.875, 4.875)
	// ↑/↓ walk the choices from a focused one too (Tab); from an empty
	// composer they come through ux1HerdrPromptKey.
	if prompt != nil && pr.editing == "" && !pr.ghost {
		for _, k := range []ui.Key{ui.KeyUp, ui.KeyDown} {
			if banner.Shortcut(0, k) {
				a.hdcPromptKey(ps, k)
			}
		}
	}
	banner.Children(func() {
		ui.Row(c.Key("head")).FillWidth().AlignItems(ui.Center).Gap(6.5).Padding(0, 4.875, 0, 9.75).Children(func() {
			q := i18n.T("herdr.prompt.waiting", "Waiting for you")
			if prompt != nil && prompt.Question != nil {
				q = *prompt.Question
			}
			// The header (an AskUserQuestion's) over the question it tags.
			ui.Column(c.Key("q")).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
				if prompt != nil && prompt.Header != nil {
					ui.Text(c.Key("header"), *prompt.Header).FontSize(12).FontWeight(600).LineHeight(1.4).
						TextColor(p.MutedForeground).SingleLine().Ellipsis("…").TextAlign(ui.Start)
				}
				ui.Text(c.Key("text"), q).FontSize(13.5).LineHeight(1.4).TextColor(p.Foreground).FillWidth().TextAlign(ui.Start)
			})
			if prompt != nil && prompt.Cancel {
				if (ghostIcon{w: 19.5, radius: radiusMd, icon: 11.375, fg: p.MutedForeground.Alpha(.7), hoverFg: p.Foreground}).
					build(c.Key("cancel"), p, hdciX, i18n.T("herdr.prompt.cancel", "Cancel (Esc)")).Clicked() {
					a.hdcPromptEsc(ps, prompt)
				}
			}
			label := i18n.T("herdr.pane.showScreen", "Show terminal")
			if (ghostIcon{w: 19.5, radius: radiusMd, icon: 11.375, fg: p.MutedForeground.Alpha(.7), hoverFg: p.Foreground}).
				build(c.Key("screen"), p, hdciScanText, label).Clicked() {
				pr.showScreen = true
			}
		})
		if prompt != nil && prompt.Context != nil {
			maxH := float32(360)
			if ps.chatH > 0 {
				maxH = max(156, ps.chatH*.5)
			}
			hdcPromptContext(c.Key("ctx"), p, pr, prompt.Context, maxH)
		}
		if prompt != nil {
			ready := false
			for _, o := range prompt.Options {
				if o.Checked != nil && pr.effectiveChecked(o) {
					ready = true
				}
			}
			// A long list (/model's) scrolls in at most half the pane
			// instead of running off it (Discord: 菜汤Andy), and no taller
			// than eight and a half rows, the next one peeking out to say
			// it scrolls (Discord: tuantuantrader).
			maxH := float32(360)
			if ps.chatH > 0 {
				maxH = max(156, ps.chatH*.5)
			}
			maxH = min(maxH, 34*8.5)
			ui.Column(c.Key("opts")).FillWidth().Children(func() {
				ui.Scroll(c.Key("opts-scroll")).FillWidth().MaxHeight(maxH).Children(func() {
					if prompt.MoreAbove > 0 {
						a.hdcPromptMore(c.Key("more-above"), p, ps, prompt, -prompt.MoreAbove)
					}
					for i := range prompt.Options {
						a.hdcPromptOption(c.Key("o-"+prompt.Options[i].Number), p, ps, prompt, i, onChat)
					}
					if prompt.MoreBelow > 0 {
						a.hdcPromptMore(c.Key("more-below"), p, ps, prompt, prompt.MoreBelow)
					}
				})
				if (prompt.Submit != nil && prompt.Cursor >= 0) || prompt.SubmitsByEnter() {
					label := i18n.T("herdr.prompt.submit", "Submit")
					if prompt.Submit != nil {
						label = prompt.Submit.Label
					}
					b := hdcPrimaryBtn(c.Key("submit"), p, label, pr.submitting, !ready || pr.submitting)
					b.Margin(4.875, 4.875, 1.625, 4.875)
					if b.Clicked() && ready && !pr.submitting {
						a.hdcPromptSubmit(ps, prompt)
					}
				}
			})
			// The keys line under the choices, as the terminal has it.
			if prompt.Hints != nil && *prompt.Hints != "" {
				ui.Text(c.Key("hints"), *prompt.Hints).FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(.75)).
					FillWidth().TextAlign(ui.Start).Padding(0, 9.75, 3.25, 9.75)
			}
		}
	})
	hdcDialog(c, p, "hdc-prompt-screen", &pr.screenPres, pr.showScreen, func() { pr.showScreen = false }, 860, .8,
		i18n.T("herdr.pane.screen", "Terminal"), func() {
			ui.Column(c.Key("hdc-screen-body")).FillWidth().Padding(0, 19.5, 19.5, 19.5).Children(func() {
				a.n3bTerminalText(c, p, pr.screen)
			})
		})
}

func (a *App) hdcPromptOption(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, prompt *herdr.PendingPrompt, index int, onChat func()) {
	pr := &ps.prompt
	o := prompt.Options[index]
	if o.Value != "" {
		a.hdcPromptField(c, p, ps, prompt, index)
		return
	}
	editing := pr.editing == o.Number
	row := ui.ButtonBase(c).FillWidth().MinHeight(34).AlignItems(ui.Center).Gap(9.75).Radius(6.5).Padding(4.875, 9.75).Label(o.Label)
	fg, bg := p.Foreground.Alpha(.8), ui.Transparent
	at := hdcPromptKbRow(pr) == index
	if at && pr.kbScroll {
		row.ScrollIntoView()
		pr.kbScroll = false
	}
	switch {
	case at:
		fg, bg = p.Foreground, p.Foreground.Alpha(.045)
	case row.Hovered() || row.Focused():
		bg = p.Foreground.Alpha(.03)
	}
	row.Background(bg).Transition(colorFade(hoverDuration))
	row.Children(func() {
		if !prompt.Bare {
			ui.Text(c, o.Number).FontSize(12).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(.6)).Width(hdcPromptNumW(prompt)).Shrink(0)
		}
		if o.Checked != nil {
			if pr.effectiveChecked(o) {
				ui.Icon(c, hdciSquareCheck).Size(11.375, 11.375).TextColor(p.Primary).Shrink(0)
			} else {
				ui.Icon(c, hdciSquare).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
			}
		}
		if editing {
			ph := o.Label
			if o.NoWordsYet() {
				ph = i18n.T("herdr.prompt.typeSomething", "Type something")
			}
			in := ui.TextInputBase(c.Key("edit"), &pr.draft).AutoFocus().Grow(1).MinWidth(0).FontSize(13.5).
				TextColor(p.Foreground).Placeholder(ph).PlaceholderColor(p.MutedForeground.Alpha(.7))
			focused := in.Focused()
			switch {
			case in.Submitted():
				a.hdcPromptType(ps, pr.draft, index, prompt)
			case in.Shortcut(0, ui.KeyEscape):
				pr.editing = ""
			case pr.editFocus && !focused: // onBlur
				pr.editing = ""
			}
			pr.editFocus = focused
		} else {
			// What the choice means, under it, from the transcript.
			ui.Column(c.Key("label")).Grow(1).MinWidth(0).Gap(1.625).Children(func() {
				ui.Text(c.Key("l"), o.Label).FontSize(13.5).TextColor(fg).FillWidth().TextAlign(ui.Start)
				if o.Detail != "" {
					ui.Text(c.Key("d"), o.Detail).FontSize(12).LineHeight(1.4).MaxLines(4).Ellipsis("…").
						TextColor(p.MutedForeground).FillWidth().TextAlign(ui.Start)
				}
			})
		}

		if pr.chosen == o.Number {
			ui.Icon(c, hdcs2Check).Size(11.375, 11.375).TextColor(p.Foreground).Shrink(0)
		}
	})
	if row.Clicked() && !editing {
		a.hdcPromptChoose(ps, index, prompt, onChat)
	}
}

// hdcPromptNumW is the width of the choices' numbers, as wide as the
// longest: a list of more than nine (Claude Code's /model) has two digits.
func hdcPromptNumW(prompt *herdr.PendingPrompt) float32 {
	if n := len(prompt.Options); n > 0 && len(prompt.Options[n-1].Number) > 1 {
		return 11.375 + 6.5*float32(len(prompt.Options[n-1].Number)-1)
	}
	return 11.375
}

// hdcPromptMore is the row for the choices the terminal scrolled out of
// sight ("… +5 models" under Claude Code's /model): it moves the agent's
// cursor to the farthest of them, the terminal scrolls, and the next read
// brings them into the list (herdr.MergeScrolled). by: rows past the end
// of the list, negative above its top.
func (a *App) hdcPromptMore(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, prompt *herdr.PendingPrompt, by int) {
	row := ui.ButtonBase(c).FillWidth().MinHeight(34).AlignItems(ui.Center).Gap(9.75).Radius(6.5).Padding(4.875, 9.75)
	label := i18n.T("herdr.prompt.more", "{{count}} more", "count", itoa(max(by, -by)))
	row.Label(label)
	bg := ui.Transparent
	if row.Hovered() || row.Focused() {
		bg = p.Foreground.Alpha(.03)
	}
	row.Background(bg).Transition(colorFade(hoverDuration))
	row.Children(func() {
		ui.Text(c, "⋯").FontSize(12).TextColor(p.MutedForeground.Alpha(.6)).Width(hdcPromptNumW(prompt)).Shrink(0)
		ui.Text(c.Key("l"), label).FontSize(13.5).TextColor(p.MutedForeground).Grow(1).MinWidth(0).TextAlign(ui.Start)
	})
	if !row.Clicked() || prompt.Cursor < 0 {
		return
	}
	target := len(prompt.Options) - 1 + by
	if by < 0 {
		target = by
	}
	gen, sel := ps.prompt.gen, ps.sel
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		now := a.hdcPromptConfirm(ctx, ps, gen, prompt)
		if now == nil {
			return
		}
		steps, ok := now.StepsTo(target + prompt.MoreAbove - now.MoreAbove)
		if !ok || steps == 0 {
			return
		}
		_ = sel.Backend.SendKeys(ctx, sel.Pane.ID, herdr.MoveKeys(steps)...)
		hdcSleep(ctx, 300*time.Millisecond)
		a.hdcPromptReread(ctx, ps, gen)
	}()
}

// hdcCmdFold is how many rows of a command the card shows before "Show all".
const hdcCmdFold = 12

// hdcCmdRows guesses how many rows cmd takes in the card: its lines, a long
// one wrapping at about 88 columns (the card at the pane's usual width).
func hdcCmdRows(cmd string) int {
	n := 0
	for _, l := range strings.Split(cmd, "\n") {
		n += max(1, (herdr.CellsOf(l)+87)/88)
	}
	return n
}

// hdcPromptContext is ContextView: what the agent asks about. The command
// is all there, folded past hdcCmdFold rows; a panel taller than the
// screen starts with ⋯ (its top is off it); rows that read as no panel are
// shown as the screen has them.
func hdcPromptContext(c *ui.Context, p *theme.Palette, pr *hdcPromptSt, ctx *herdr.PromptContext, maxH float32) {
	ui.Column(c).FillWidth().Gap(4.875).Padding(0, 9.75).Children(func() {
		title := ctx.Title
		if title == "" && ctx.Command != nil {
			title = i18n.T("herdr.prompt.command", "Command")
		}
		if title != "" {
			if ctx.Queue != "" {
				ui.Row(c.Key("title-row")).FillWidth().AlignItems(ui.Center).Gap(6.5).Children(func() {
					ui.Text(c.Key("title"), title).FontSize(12).LineHeight(1.4).TextColor(p.MutedForeground).TextAlign(ui.Start).Grow(1).MinWidth(0)
					ui.Text(c.Key("queue"), ctx.Queue).FontSize(12).LineHeight(1.4).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(.75)).Shrink(0)
				})
			} else {
				ui.Text(c.Key("title"), title).FontSize(12).LineHeight(1.4).TextColor(p.MutedForeground).TextAlign(ui.Start)
			}
		}
		for i, line := range ctx.Detail {
			ui.Text(c.Key(i), line).FontSize(12.5).LineHeight(1.4).TextColor(p.Foreground.Alpha(.8)).TextAlign(ui.Start)
		}
		if ctx.Command != nil {
			cmd := *ctx.Command
			shown := strings.ReplaceAll(cmd, "\t", "    ")
			if ctx.Clipped && !ctx.FromCall {
				shown = "⋯\n" + shown
			}
			fold := hdcCmdRows(shown) > hdcCmdFold
			open := fold && pr.cmdOpen == cmd
			wrap := ui.Box(c.Key("cmd")).FillWidth()
			hover := wrap.Hovered()
			wrap.Children(func() {
				text := func(k string) ui.Element {
					t := ui.Text(c.Key(k), shown).Font(theme.FontMono).FontSize(12.5).LineHeight(1.5).
						TextColor(p.Foreground.Alpha(.8)).TextAlign(ui.Start).FillWidth()
					if fold && !open {
						t.MaxLines(hdcCmdFold).Ellipsis("…")
					}
					return t
				}
				if open {
					ui.Scroll(c.Key("cmd-scroll")).FillWidth().MaxHeight(maxH).Padding(0, 22.75, 0, 0).Children(func() {
						text("t").Selectable()
					})
				} else {
					ui.Box(c.Key("cmd-box")).FillWidth().Padding(0, 22.75, 0, 0).Children(func() {
						text("t").Selectable()
					})
				}
				cp := ghostIcon{w: 19.5, radius: radiusMd, icon: 9.75, fg: p.Foreground, hoverFg: p.Foreground}.
					build(c.Key("copy"), p, hdciCopy, i18n.T("common.copy", "Copy"))
				cp.Absolute().Top(-1.625).Right(0).Opacity(fadeValue(cp, dimKey{}, boolf(hover), hoverDuration))
				if cp.Clicked() {
					c.WriteClipboard(cmd)
				}
			})
			if fold {
				label := i18n.T("herdr.prompt.showLess", "Show less")
				icon := cviiChevronUp
				if !open {
					label = strings.ReplaceAll(i18n.T("herdr.prompt.showAll", "Show all {{count}} lines"), "{{count}}", itoa(strings.Count(shown, "\n")+1))
					icon = hdciChevronDown
				}
				b := ui.ButtonBase(c.Key("fold")).AlignSelf(ui.Start).AlignItems(ui.Center).Gap(3.25).Radius(radiusMd).Padding(1.625, 0).Label(label)
				fg := p.MutedForeground
				if b.Hovered() || b.Focused() {
					fg = p.Foreground
				}
				b.Children(func() {
					ui.Text(c, label).FontSize(12).LineHeight(1.4).TextColor(fg).Transition(colorFade(hoverDuration))
					ui.Icon(c, icon).Size(9.75, 9.75).TextColor(fg).Shrink(0)
				})
				if b.Clicked() {
					if open {
						pr.cmdOpen = ""
					} else {
						pr.cmdOpen = cmd
					}
				}
			}
		}
		if ctx.Raw != nil {
			ui.Scroll(c.Key("raw")).FillWidth().MaxHeight(min(maxH, 12*12*1.5)).Children(func() {
				ui.Text(c, strings.ReplaceAll(*ctx.Raw, "\t", "    ")).Font(theme.FontMono).FontSize(12).LineHeight(1.5).
					TextColor(p.MutedForeground).TextAlign(ui.Start).FillWidth().Selectable()
			})
		}
		for i, note := range ctx.Notes {
			ui.Row(c.Key("n" + itoa(i))).Gap(4.875).AlignItems(ui.Start).Children(func() {
				ui.Icon(c, hdciTriangleAlert).Size(9.75, 9.75).TextColor(p.MutedForeground).Shrink(0).Margin(1.625, 0, 0, 0)
				ui.Text(c, note).FontSize(12).LineHeight(1.4).TextColor(p.MutedForeground).TextAlign(ui.Start).Grow(1).MinWidth(0)
			})
		}
	})
}

// hdcPrimaryBtn is the primary text button (mgBtn), a spinner leading
// while busy.
func hdcPrimaryBtn(c *ui.Context, p *theme.Palette, label string, spin, disabled bool) ui.Element {
	var icon *ui.SVG
	if spin {
		icon = cvaiLoaderCircle
	}
	return mgBtn(c, p, btnOpt{V: btnPrimary, Icon: icon, Spin: spin, Label: label, Disabled: disabled})
}

// hdcDialog is the shadcn Dialog (cvDialog's panel) at max-w-[w] and
// max-h-[maxH*100vh], with its title and X; the body scrolls.
func hdcDialog(c *ui.Context, p *theme.Palette, key string, pres *presence, open bool, onClose func(), width, maxH float32, title string, fn func()) {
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
			dnFrostFade(back, v, 3, ui.RGBA(0, 0, 0, 0.3))
			if open && back.Clicked() {
				onClose()
			}
			w := min(width, ww-26)
			bg, fg, edge := ui.Hex("#ffffff"), ui.Hex("#1e2939"), ui.Hex("#e5e7eb").Alpha(0.6)
			shadow := ui.RGBA(0, 0, 0, 0.14) // p1: shadow-[0_8px_24px_-8px_rgba(0,0,0,0.14)]
			if p.Dark {
				bg, fg, edge = ui.Hex("#262626"), ui.Hex("#f3f4f6"), ui.Hex("#404040").Alpha(0.5)
				shadow = ui.RGBA(0, 0, 0, 0.4)
			}
			panel := ui.Column(c.Key("panel"))
			h := panel.LayoutBounds().H
			panel.Absolute().Left((ww-w)/2).Top((wh-h)/2).Width(w).MaxHeight(wh*maxH).Radius(radiusXl).Border(1, edge).Background(bg).
				TextColor(fg).Shadow(0, 8, 24, -8, shadow).TransformOrigin(0.5, 0.5).Clip() // p1: the soft shadow
			pres.dialogPanel(panel, open)
			panel.Children(func() {
				p1HdcDialogHead(c, p, key, title, onClose)
				ui.Scroll(c.Key("scroll")).Shrink(1).MinHeight(0).Children(fn)
			})
		})
	})
}
