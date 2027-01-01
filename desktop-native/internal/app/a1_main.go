package app

// a1_main.go: main-window feature-parity fixes (worker a1). Each piece
// is hooked from its shared file by one call.

import (
	"encoding/json"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"

	"github.com/egoist/mygo/ui"
)

func init() {
	// CommandPalette handleThreadOpenBeside: insertPane(store,
	// routeThreadId, threadId, 'right').
	palOpenBeside = func(a *App, threadID string) {
		a.cvSplitDrop(a.current, threadID, "right")
	}
	// handleFileSelect: ws.setActiveTab('files'); ws.selectFile(path);
	// ws.setIsOpen(true).
	palOpenProjectFile = func(a *App, path string) {
		a.artOpenFile(path)
	}
}

type a1State struct {
	refsCount map[string]int // backlink counts by message URI

	sugg        []string
	suggAt      time.Time
	suggLoading bool
	suggSeq     int
	suggLang    string  // the UI language sugg was asked in
	suggH       float32 // the row's measured height, pt-6 included

	menuW float32 // the message menu's measured width
}

var a1States = map[*App]*a1State{}

func (a *App) a1() *a1State {
	s := a1States[a]
	if s == nil {
		s = &a1State{refsCount: map[string]int{}}
		a1States[a] = s
	}
	return s
}

// a1EncodeSegment is references/core encodeSegment: encodeURIComponent,
// with ()!'* escaped too.
func a1EncodeSegment(s string) string {
	// QueryEscape leaves exactly A-Za-z0-9-_.~ alone, which is
	// encodeURIComponent minus !'()* — the set encodeSegment re-escapes.
	return strings.ReplaceAll(url.QueryEscape(s), "+", "%20")
}

// a1MessageURI is formatMessageUri(threadId, slotId || id).
func a1MessageURI(m *api.Message) string {
	slot := ""
	if m.SlotID != nil {
		slot = *m.SlotID
	}
	if slot == "" {
		slot = m.Metadata.SlotID
	}
	if slot == "" {
		slot = m.ID
	}
	return "alma://thread/" + a1EncodeSegment(m.ThreadID) + "/message/" + a1EncodeSegment(slot)
}

type a1RefsMountKey struct{}

// a1MsgRefsItem is the more menu's "References" row: who references this
// message, with the backlink count fetched while the menu is open.
func (a *App) a1MsgRefsItem(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, fg, hover ui.Color, close func()) {
	uri := a1MessageURI(m)
	s := a.a1()
	n := s.refsCount[uri]
	b := a.msgMenuItem(c, p, "refs", luLink2, i18n.T("references.messageRefs.menuItem", "References"), fg, hover, true, func() {
		if n > 0 {
			ui.Text(c, strconv.Itoa(n)).FontSize(10).LineHeight(1.5).Padding(0, 3.25).Radius(3.25).
				Background(p.Muted).TextColor(p.MutedForeground).Shrink(0)
		}
	})
	// Mounted once per menu open: the effect on [menuOpen, uri].
	ui.Local(b, a1RefsMountKey{}, func() bool {
		if cl := a.client; cl != nil {
			go func() {
				counts, err := cl.A1BacklinkCounts(a.ctx, []string{uri})
				if err != nil {
					return
				}
				a.update(func() { s.refsCount[uri] = counts[uri] })
			}()
		}
		return true
	})
	if b.Clicked() {
		a.pjOpenMessageRefs(uri, ts.id)
		close()
	}
}

// a1CountLabels is the menu's context counts, translated.
func a1CountLabels(mem, tools, skills int) []string {
	var out []string
	if mem > 0 {
		out = append(out, i18n.T("chat.memory.retrievedCount", "{{count}} memories", "count", mem))
	}
	if tools > 0 {
		out = append(out, i18n.T("chat.tools.selectedCount", "{{count}} tools", "count", tools))
	}
	if skills > 0 {
		out = append(out, i18n.T("chat.skills.selectedCount", "{{count}} skills", "count", skills))
	}
	return out
}

// ---- new-chat hero: activity suggestion pills (Main.tsx) ----

const a1SuggDedupe = 5 * time.Minute

// a1SuggDue reports whether the suggestions are due a fetch in lang, the
// UI language: one request per five minutes, at once when the language
// changed — pills in the old language are dropped and a request still out
// for it is ignored, since the server writes them in the language asked.
func (s *a1State) a1SuggDue(lang string, now time.Time) bool {
	if lang != s.suggLang && (!s.suggAt.IsZero() || s.suggLoading) {
		s.sugg, s.suggAt, s.suggLoading = nil, time.Time{}, false
		s.suggSeq++
	}
	return !s.suggLoading && (s.suggAt.IsZero() || now.Sub(s.suggAt) >= a1SuggDedupe)
}

// a1SuggFetch is useActivitySuggestions: one request per five minutes (per
// UI language), no retry on error.
func (a *App) a1SuggFetch() {
	s := a.a1()
	cl := a.client
	lang := czLang()
	if cl == nil || !s.a1SuggDue(lang, time.Now()) {
		return
	}
	s.suggLoading, s.suggAt, s.suggLang = true, time.Now(), lang
	s.suggSeq++
	seq := s.suggSeq
	go func() {
		list, err := cl.A1ActivitySuggestions(a.ctx, false, lang)
		a.update(func() {
			if s.suggSeq != seq {
				return
			}
			s.suggLoading = false
			if err == nil {
				var keep []string
				for _, t := range list {
					if strings.TrimSpace(t) != "" {
						keep = append(keep, t)
					}
				}
				s.sugg = keep
			}
		})
	}()
}

type a1SuggHKey struct{}
type a1SuggMountKey struct{}
type a1PopKey struct{}
type a1LiftKey struct{}

var (
	a1EaseSugg = ui.CubicBezier(0.32, 0.72, 0, 1)
	a1EasePop  = ui.CubicBezier(0.34, 1.56, 0.64, 1)
)

// a1HeroPop is the hero-pop keyframes at time u (0..1), each interval on
// the element's timing function: opacity 0→1 over the whole run;
// translateY 6→0 and scale .85→1.04 to 60%, then scale 1.04→1.
func a1HeroPop(u float32) (op, y, sc float32) {
	if u <= 0 {
		return 0, 6, .85
	}
	if u >= 1 {
		return 1, 0, 1
	}
	op = min(max(a1EasePop(u), 0), 1)
	if u < .6 {
		k := a1EasePop(u / .6)
		return op, 6 * (1 - k), .85 + (1.04-.85)*k
	}
	k := a1EasePop((u - .6) / .4)
	return op, 0, 1.04 + (1-1.04)*k
}

// a1Pop applies hero-pop with a delay to e, counted from its mount.
func a1Pop(c *ui.Context, e ui.Element, delay time.Duration) {
	t0 := ui.Local(e, a1PopKey{}, func() time.Time { return c.Now() })
	const d = 420 * time.Millisecond
	el := c.Now().Sub(*t0) - delay
	u := float32(el) / float32(d)
	switch {
	case el < 0:
		c.After(-el) // nothing moves until the delay is over
	case u < 1:
		c.AnimationFrame()
	}
	op, y, sc := a1HeroPop(u)
	e.Opacity(op).Translate(0, y).Scale(sc, sc)
}

// a1HomeSuggestions is Main.tsx's suggestions row under the hero composer:
// skeletons while loading, then pills that start a new chat.
// chat.showNewChatSuggestions off hides the row and skips the request.
func (a *App) a1HomeSuggestions(c *ui.Context, p *theme.Palette) {
	on := truthy(a.settingAt("chat.showNewChatSuggestions"))
	if on {
		a.a1SuggFetch()
	}
	s := a.a1()
	show := on && (len(s.sugg) > 0 || s.suggLoading)
	target := float32(0)
	if show {
		target = s.suggH
		if target == 0 {
			target = 19.5 + 22.75
		}
	}
	wrap := ui.Column(c.Key("a1-hero-sugg")).WidthPercent(100).MaxWidth(494).MinWidth(0).Clip() // as wide as the composer above (mainpane.go)
	ui.Local(wrap, a1SuggMountKey{}, func() bool { wrap.Jump(a1SuggHKey{}, target); return true })
	h := wrap.AnimateWith(a1SuggHKey{}, target, 450*time.Millisecond, a1EaseSugg)
	wrap.Height(h)
	wrap.Children(func() {
		if !show {
			return
		}
		inner := ui.Column(c).FillWidth().Shrink(0).Padding(19.5, 0, 0, 0)
		if b := inner.Bounds(); b.H > 0 {
			s.suggH = b.H
		}
		inner.Children(func() {
			ui.Row(c).FillWidth().Wrap().Justify(ui.Center).AlignItems(ui.Center).Gap(4.875).Children(func() {
				if s.suggLoading && len(s.sugg) == 0 {
					for i := 0; i < 4; i++ {
						cell := ui.Box(c.Key("a1-sk-" + strconv.Itoa(i)))
						a1Pop(c, cell, time.Duration(220+i*70)*time.Millisecond)
						cell.Children(func() {
							sk := ui.Box(c).Size(91, 22.75).Radius(999).Background(p.Muted.Alpha(.5))
							g5PaintPulse(sk) // animate-pulse; d4: along cubic-bezier(.4,0,.6,1), not linear
						})
					}
					return
				}
				for i, t := range s.sugg {
					a.a1SuggPill(c.Key("a1-pill-"+strconv.Itoa(i)+"-"+t), p, t, time.Duration(220+i*70)*time.Millisecond)
				}
			})
		})
	})
}

func (a *App) a1SuggPill(c *ui.Context, p *theme.Palette, text string, delay time.Duration) {
	busy := a.cmp.submitting
	b := ui.ButtonBase(c).Padding(3.25, 9.75).Radius(999).MaxWidthPercent(100).
		AlignItems(ui.Center).Justify(ui.Center).Label(text).Tooltip(text).Disabled(busy)
	hov := b.Hovered() && !busy
	lift := b.AnimateWith(a1LiftKey{}, map[bool]float32{true: 1, false: 0}[hov], 200*time.Millisecond, ui.EaseOut)
	bg, bd, fg := p.Muted.Alpha(.4), p.Border.Alpha(.4), p.Foreground.Alpha(.8)
	if hov {
		bg, bd, fg = p.Muted, p.Border.Alpha(.7), p.Foreground
	}
	b.Background(bg).Border(1, bd)
	if lift > 0 {
		b.Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, 0.05*lift))
	}
	a1Pop(c, b, delay)
	if lift > 0 {
		b.Translate(0, -lift)
	}
	// m3: disabled:opacity-50 is Disabled's own half alpha (mygo ownAlpha); an Opacity here dimmed it twice
	b.Children(func() {
		ui.Text(c, text).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).MaxLines(1)
	})
	if b.Clicked() && !busy {
		a.a1SubmitSuggestion(text)
	}
}

// a1SubmitSuggestion is handlePillClick: submit(text, {attachments: []}).
func (a *App) a1SubmitSuggestion(text string) {
	if a.client == nil || a.socket == nil {
		a.showToast("Not connected to the Alma server yet")
		return
	}
	if a.cmp.submitting || a.pickModel() == "" || strings.TrimSpace(text) == "" {
		return
	}
	a.cmpCreateAndSend(strings.TrimSpace(text), nil)
}

// ---- generation error banner (Chat.tsx) ----

var (
	a1RespBodyRe1 = lazyre.New(`responseBody:\s*'([^']+)'`)
	a1RespBodyRe2 = lazyre.New(`responseBody:\s*"([^"]+)"`)
	a1StackRe     = lazyre.New(`^(at\s|file://|node:|requestBody:|url:)`)
	a1BadEscRe    = lazyre.New(`\\([^"\\/bfnrtu])`)
)

type a1ErrDetails struct {
	Message      string `json:"message"`
	StatusCode   *int   `json:"statusCode"`
	Type         string `json:"type"`
	Code         any    `json:"code"`
	ResponseBody string `json:"responseBody"`
}

func (d *a1ErrDetails) code() string {
	switch v := d.Code.(type) {
	case string:
		return v
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	}
	return ""
}

// a1ResponseBodyError is extractResponseBodyError.
func a1ResponseBodyError(body string) (msg string, ok bool) {
	var parsed map[string]any
	if json.Unmarshal([]byte(a1BadEscRe.ReplaceAllString(body, "$1")), &parsed) != nil {
		return "", false
	}
	switch e := parsed["error"].(type) {
	case map[string]any:
		s, _ := e["message"].(string)
		return s, true
	case string:
		return e, true
	}
	if s, ok := parsed["message"].(string); ok {
		return s, true
	}
	return "", false
}

// a1UnwrapJSONMessage is unwrapJsonErrorMessage: a message that is itself
// a provider's error object, {"message","type","code"} or the same under
// "error", gives its message, type and code (Discord: Zikki).
func a1UnwrapJSONMessage(msg string) (inner, typ, code string, ok bool) {
	if !strings.HasPrefix(msg, "{") {
		return "", "", "", false
	}
	var parsed map[string]any
	if json.Unmarshal([]byte(msg), &parsed) != nil {
		return "", "", "", false
	}
	if e, isObj := parsed["error"].(map[string]any); isObj {
		parsed = e
	}
	inner, _ = parsed["message"].(string)
	inner = strings.TrimSpace(inner)
	if inner == "" {
		return "", "", "", false
	}
	typ, _ = parsed["type"].(string)
	switch v := parsed["code"].(type) {
	case string:
		code = v
	case float64:
		code = strconv.FormatFloat(v, 'f', -1, 64)
	}
	return inner, typ, code, true
}

// a1SanitizeLegacyError is sanitizeLegacyError: the provider's message out
// of a responseBody, else the error's lines up to the stack trace.
func a1SanitizeLegacyError(raw, fallback string) string {
	if raw == "" {
		return fallback
	}
	m := a1RespBodyRe1.FindStringSubmatch(raw)
	if m == nil {
		m = a1RespBodyRe2.FindStringSubmatch(raw)
	}
	if m != nil {
		if s, ok := a1ResponseBodyError(strings.ReplaceAll(m[1], `\"`, `"`)); ok && s != "" {
			return s
		}
	}
	var out []string
	seen := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		t := strings.TrimSpace(line)
		if a1StackRe.MatchString(t) {
			break
		}
		if t == "" || seen[strings.ToLower(t)] {
			continue
		}
		seen[strings.ToLower(t)] = true
		out = append(out, t)
	}
	if s := strings.TrimSpace(strings.Join(out, "\n")); s != "" {
		return s
	}
	return fallback
}

// a1GenErrorText is formatGenerationErrorForDisplay over a
// generation_error event's data; prev is the text events.go derived.
func a1GenErrorText(data []byte, prev string) string {
	if y2MentionsThinkingBinding(data, prev) { // y2_origin.go: b4d6ced9
		return y2ThinkingBindingMessage
	}
	fallback := i18n.T("errors.generationError", "Generation error")
	var d struct {
		a1ErrDetails
		Error      any           `json:"error"`
		Model      string        `json:"model"`
		ProviderID string        `json:"providerId"`
		Details    *a1ErrDetails `json:"details"`
	}
	if json.Unmarshal(data, &d) != nil {
		return a1SanitizeLegacyError(prev, fallback)
	}
	errStr, _ := d.Error.(string)
	if errStr == "" {
		errStr = prev
		if prev == "Generation failed" {
			errStr = ""
		}
	}
	det := &d.a1ErrDetails
	if d.Details != nil {
		det = d.Details
	}
	msg := strings.TrimSpace(det.Message)
	if inner, typ, code, ok := a1UnwrapJSONMessage(msg); ok {
		// A provider's error object handed over as the message: its words
		// as the message, its type and code on the meta line.
		msg = inner
		if det.Type == "" {
			det.Type = typ
		}
		if det.code() == "" && code != "" {
			det.Code = code
		}
	}
	if msg == "" {
		msg = a1SanitizeLegacyError(errStr, fallback)
	}
	model := strings.TrimSpace(d.Model)
	if i := strings.Index(d.Model, ":"); i >= 0 {
		model = d.Model[i+1:]
	}
	var meta []string
	if pr := strings.TrimSpace(d.ProviderID); pr != "" {
		meta = append(meta, "Provider "+pr)
	}
	if model != "" {
		meta = append(meta, "Model "+model)
	}
	if det.StatusCode != nil {
		meta = append(meta, "HTTP "+strconv.Itoa(*det.StatusCode))
	}
	if det.Type != "" {
		meta = append(meta, det.Type)
	}
	if cd := det.code(); cd != "" {
		meta = append(meta, cd)
	}
	lines := []string{msg}
	if md := strings.Join(meta, " · "); md != "" && !strings.Contains(msg, md) {
		lines = append(lines, md)
	}
	if d.Details != nil && det.StatusCode == nil && det.Type == "" && det.code() == "" {
		lines = append(lines, "The upstream stream did not provide an HTTP status, error type, or error code.")
	}
	if det.ResponseBody != "" {
		rt := strings.TrimSpace(det.ResponseBody)
		if s, ok := a1ResponseBodyError(det.ResponseBody); ok && s != "" {
			rt = s
		}
		if rt != "" && rt != msg && !strings.Contains(msg, rt) {
			lines = append(lines, rt)
		}
	}
	return strings.Join(lines, "\n")
}

// a1GenErrorBanner is Chat.tsx's generation error card above the composer
// (mb-4): the title, the sanitized error and a close button.
func (a *App) a1GenErrorBanner(c *ui.Context, p *theme.Palette, ts *threadState) {
	if ts.lastError == "" {
		return
	}
	mh := a.monkErrFor(ts)
	ui.Row(c.Key("a1-gen-error")).Margin(0, 0, 13, 0).Padding(6.5, 9.75).Gap(6.5).Radius(8.125).
		AlignItems(ui.Start).Background(p.Destructive.Alpha(0.1)).Border(1, p.Destructive.Alpha(0.4)).Children(func() {
		ui.Icon(c, a1iTriangleAlert).Size(13, 13).Shrink(0).Margin(1.6, 0, 0, 0).TextColor(p.Destructive)
		ui.Column(c).Grow(1).Shrink(1).Children(func() {
			title := a.ux33Title(ts)
			if mh != nil && mh.Title != "" {
				title = mh.Title
			}
			ui.Text(c, title).FontSize(textSm).LineHeight(lhSm).
				FontWeight(500).TextColor(p.Destructive)
			if mh != nil && mh.Hint != "" {
				ui.Text(c, mh.Hint).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground.Alpha(.85))
			}
			if line := a.ux33Line(ts); line != "" { // ux33_usage_limit.go
				if ss := api.ThreadScheduledSend(a.threadByID(ts.id)); ss != nil && ss.Time().After(c.Now()) {
					c.After(snoozeNextTick(ss.Time(), c.Now()))
				}
				ui.Text(c, line).FontSize(textXs).LineHeight(lhXs).FontWeight(500).FontFeatures("tnum").TextColor(p.Destructive)
			}
			headline, detail := uxSplitError(ts.lastError)
			ui.Text(c, headline).Selectable().FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive.Alpha(.9))
			if detail != "" {
				ui.Row(c.Key("err-disc")).Gap(10).Margin(4, 0, 0, 0).AlignItems(ui.Center).Children(func() {
					lbl := i18n.T("chat.errorDetails.show", "Details ▸")
					if ts.errDetailOpen {
						lbl = i18n.T("chat.errorDetails.hide", "Hide details ▾")
					}
					tog := ui.ButtonBase(c.Key("toggle")).Label(lbl)
					tog.Children(func() {
						t := ui.Text(c, lbl).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Destructive.Alpha(.75))
						if tog.Hovered() {
							t.Underline()
						}
					})
					if tog.Clicked() {
						ts.errDetailOpen = !ts.errDetailOpen
					}
					if ts.errDetailOpen {
						cpLbl := i18n.T("common.copy", "Copy")
						cp := ui.ButtonBase(c.Key("copy")).Label(cpLbl)
						cp.Children(func() {
							t := ui.Text(c, cpLbl).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground)
							if cp.Hovered() {
								t.Underline()
							}
						})
						if cp.Clicked() {
							c.WriteClipboard(detail)
							a.uxCommitHaptic()
							a.showToast(i18n.T("common.copied", "Copied"))
						}
					}
				})
				if ts.errDetailOpen {
					ui.Box(c.Key("err-raw")).Margin(4, 0, 0, 0).Padding(6, 8).Radius(radiusSm).
						Background(p.Foreground.Alpha(.04)).Border(1, p.Border.Alpha(.6)).Children(func() {
						ui.Text(c, detail).Selectable().Font(theme.FontMono).FontSize(11).LineHeight(1.45).TextColor(p.MutedForeground)
					})
				}
			}
		})
		// A turn that failed partway (a timeout, a dropped stream) leaves its
		// work in place; Continue picks it up without typing "continue".
		// The one F5 does shows the key (retry_key.go).
		if a1CanContinue(ts, a.generating[ts.id]) {
			if a.a1ErrKeyed(c, p, "continue", i18n.T("chat.continueTurn", "Continue"), a.retryTurnKeys(ts.id, retryTurnContinue)) {
				a.sendTo(ts.id, i18n.T("chat.continueTurnMessage", "Continue"))
			}
		}
		a.ux33Resume(c, p, ts) // ux33_usage_limit.go: resume when the limit lifts
		// Retry runs the failed turn again; a refused key also offers the
		// provider's settings, where the key is fixed.
		if !a.generating[ts.id] && ts.data != nil && len(ts.data.Messages) > 0 {
			if a.a1ErrKeyed(c, p, "retry", i18n.T("chat.retryTurn", "Retry"), a.retryTurnKeys(ts.id, retryTurnAgain)) {
				ts.lastError, ts.lastErrKey = "", ""
				a.retryFailedTurn(ts)
			}
		}
		a.monkErrActions(c, p, ts, mh)
		if prov := ts.lastErrKey; prov != "" && (mh == nil || !mh.OpenMonkSettings) {
			if a.a1ErrAction(c, p, "check-key", i18n.T("chat.checkApiKey", "Check API key")) {
				st := a.provState()
				st.active, st.activeInit = prov, true
				a.showSettings("providers", "")
			}
		}
		x := ui.ButtonBase(c.Key("close")).Size(19.5, 19.5).Radius(999).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).
			Label(i18n.T("common.close", "Close"))
		if x.Hovered() {
			x.Background(p.Destructive.Alpha(.1))
		}
		x.Children(func() { ui.Icon(c, luX).Size(11.375, 11.375).TextColor(p.Destructive) })
		if x.Clicked() {
			ts.lastError, ts.lastErrKey, ts.errDetailOpen = "", "", false
		}
	})
}

// a1ErrAction is one of the error card's buttons: mgBtn's danger text.
func (a *App) a1ErrAction(c *ui.Context, p *theme.Palette, key, label string) bool {
	return a.a1ErrKeyed(c, p, key, label, "")
}

// a1ErrKeyed is a1ErrAction with its shortcut inside the button: beside it,
// the key ran into the ground the button gets under the pointer.
func (a *App) a1ErrKeyed(c *ui.Context, p *theme.Palette, key, label, keys string) bool {
	return mgBtn(c.Key(key), p, btnOpt{V: btnDanger, Sm: true, Label: label, Keys: keys}).Shrink(0).Clicked()
}

// a1AuthErrorProvider is the provider a generation_error says refused its
// key (HTTP 401/403, or an auth error code), or "".
func a1AuthErrorProvider(data []byte) string {
	var d struct {
		a1ErrDetails
		ProviderID string        `json:"providerId"`
		Model      string        `json:"model"`
		Details    *a1ErrDetails `json:"details"`
	}
	if json.Unmarshal(data, &d) != nil {
		return ""
	}
	det := &d.a1ErrDetails
	if d.Details != nil {
		det = d.Details
	}
	auth := det.StatusCode != nil && (*det.StatusCode == 401 || *det.StatusCode == 403)
	if !auth {
		k := strings.ToLower(det.code() + " " + det.Type)
		auth = strings.Contains(k, "api_key") || strings.Contains(k, "authentication") || strings.Contains(k, "unauthorized")
	}
	if !auth {
		return ""
	}
	prov := strings.TrimSpace(d.ProviderID)
	if prov == "" {
		if i := strings.Index(d.Model, ":"); i > 0 {
			prov = d.Model[:i]
		}
	}
	return prov
}

// a1BatchDeleteTitle and a1BatchDeleteDesc are the batch delete dialog's
// text: GTDSidebar's own keys in GTD mode, Sidebar's otherwise.
func a1BatchDeleteTitle(gtd bool) string {
	if gtd {
		return i18n.T("sidebar.gtd.batchDeleteTitle", "Delete Selected Threads")
	}
	return i18n.T("sidebar.batchDeleteConfirm.title", "Delete Selected Threads")
}

func a1BatchDeleteDesc(gtd bool, n int) string {
	if gtd {
		return i18n.T("sidebar.gtd.batchDeleteDesc", "{{count}} selected threads move to Recently Deleted, where you can restore them within 30 days.", "count", n)
	}
	return i18n.T("sidebar.batchDeleteConfirm.description", "{{count}} selected threads move to Recently Deleted, where you can restore them within 30 days.", "count", n)
}

// a1MsgErrorBox is MessageRenderBoundary's fallback: the title with the
// error, a Retry that re-renders the row, and the message's raw text so
// nothing is lost.
func (a *App) a1MsgErrorBox(c *ui.Context, p *theme.Palette, m *api.Message, e string, retry func()) {
	var parts []string
	for _, pt := range m.Message.Parts {
		if pt.Type == "text" && pt.Text != "" {
			parts = append(parts, pt.Text)
		}
	}
	text := strings.Join(parts, "\n\n")
	ui.Column(c.Key("a1-render-failed")).Padding(9.75).Radius(8.125).Border(1, p.Destructive.Alpha(.2)).
		Background(p.Destructive.Alpha(.05)).Children(func() {
		ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, a1iCircleAlert).Size(13, 13).Shrink(0).TextColor(p.Destructive)
			ui.Text(c, i18n.T("chat.renderFailed.title", "This message could not be displayed.")+" "+e).
				FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxLines(1).Grow(1).Shrink(1).TextAlign(ui.Start)
			label := i18n.T("chat.renderFailed.retry", "Retry")
			b := ui.ButtonBase(c.Key("retry")).Gap(3.25).AlignItems(ui.Center).Label(label).Shrink(0)
			hov := b.Hovered()
			b.Children(func() {
				ui.Icon(c, a1iRotateCcw).Size(11.375, 11.375).TextColor(p.Primary)
				t := ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Primary)
				if hov {
					t.Underline()
				}
			})
			if b.Clicked() {
				retry()
			}
		})
		if text != "" {
			ui.Text(c, text).Selectable().Margin(6.5, 0, 0, 0).FontSize(textSm).LineHeight(lhSm).
				TextColor(p.Foreground).TextAlign(ui.Start)
		}
	})
}

// a1SbTip is Layout's title-bar buttons' aria label and tooltip, by the
// English label sbIconButton keys them with.
func (a *App) a1SbTip(label string) (aria, tip string) {
	switch label {
	case "Toggle sidebar":
		l := i18n.T("sidebar.collapse", "Collapse Sidebar")
		if !a.sidebarShown {
			l = i18n.T("sidebar.expand", "Expand Sidebar")
		}
		return l, l
	case "Search":
		return i18n.T("common.search", "Search"), i18n.T("common.searchThreads", "Search threads")
	case "New Chat":
		l := i18n.T("chat.newChat", "New Chat")
		return l, l
	}
	return label, label
}

// a1RegenLabel is the regenerate button's tooltip: canGenerate or not.
func a1RegenLabel(disabled bool) string {
	if disabled {
		return i18n.T("chat.messageMenu.regenerateDisabled", "Regenerate (disabled)")
	}
	return i18n.T("chat.messageMenu.regenerate", "Regenerate")
}

// a1MenuClampX keeps the message menu inside the window: Radix's
// avoidCollisions shifts a start-aligned menu left at the right edge.
func (a *App) a1MenuClampX(left, ww float32) float32 {
	w := a.a1().menuW
	if w <= 0 {
		w = msgMenuMinW
	}
	return max(msgMenuGap, min(left, ww-w-msgMenuGap))
}

type a1KbdTipKey struct{}

// a1KbdTip is Layout.tsx's New Chat TooltipContent (side bottom): the
// label, then the keybinding in a `text-muted-foreground bg-muted/50
// px-1.5 py-0.5 rounded text-ui-2xs font-mono` chip, gap-2; the shadcn
// tip fades and zooms in from 95%, sliding down from slide-in-from-top-2.
func a1KbdTip(c *ui.Context, p *theme.Palette, anchor ui.Element, label, keys string) {
	keys = kbLabel(keys) // ux20_keylabel.go
	anchor.Description(label + " " + keys)
	mrTipBase(c, anchor, "a1kbd:"+label, 0.5, 0, 0, -slide, func(tip ui.Element) { // mr_tips.go: enter and exit
		tipShadow(tip.AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).Margin(6, 0, 0, 0).
			Padding(4.875, 9.75).Radius(radiusMd).Background(p.Popover).Border(1, p.Border), p)
		tip.Children(func() {
			ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
				ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.PopoverForeground).NoWrap()
				ui.Column(c).Padding(1.625, 4.875).Radius(radiusXs).Background(p.Muted.Alpha(.5)).Children(func() {
					ui.Text(c, keys).Font(theme.FontMono).FontSize(13 * 2 / 3.0).LineHeight(1.3).TextColor(p.MutedForeground).NoWrap()
				})
			})
		})
	})
}

// a1CanContinue: the failed turn left an answer to pick up — the last
// message is the assistant's and nothing is generating. A turn refused
// before any answer (a bad key, a missing model) has nothing to continue.
func a1CanContinue(ts *threadState, generating bool) bool {
	if generating || ts == nil || ts.data == nil || len(ts.data.Messages) == 0 {
		return false
	}
	last := &ts.data.Messages[len(ts.data.Messages)-1]
	return last.Role() == "assistant"
}
