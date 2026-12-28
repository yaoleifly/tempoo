package app

// Cross-cutting interaction & correctness primitives (Desktop + Web WASM):
//   - Coyote time: context-submenu safe triangle + grace window, and natural
//     turn-end pointer guard on the morphing Stop→Send slot (ux1_stop.go).
//   - Hitstop: 45ms tactile beat before high-commitment card transitions
//     (approval / question decisions), plus subtle macOS trackpad detent.
//   - Impact frame: 2-frame quiet monochrome hairline rim + subtle foreground
//     surface lift on jump landings (quote, turn rail, ⌘⌥↑/↓) and decision
//     lock-in — strictly monochrome, no gradients or saturated glows.
//   - Progressive disclosure: condense raw JSON / HTTP / multi-line errors
//     into a calm 1-line headline with on-demand selectable details.
//   - Liveness: silent-stream watchdog that reconciles zombie generating
//     threads after 25s of wire silence, and bounded RPC timeouts.
//   - Linearizability: monotonic sequence + client-identity fences for
//     threads, models, and settings fetches.

import (
	"context"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ---- Coyote time: context submenu safe triangle + grace ----

const (
	subCoyoteGrace   = 160 * time.Millisecond
	subCoyoteRest    = 200 * time.Millisecond // a pointer still this long on the way means the item under it
	subTrianglePadY  = float32(14)
	subTriangleSlopX = float32(4)
)

// subCoyote keeps an open context submenu alive while the pointer travels
// diagonally across sibling menu items toward the submenu panel.
type subCoyoteState struct {
	subKey      string
	exitX       float32
	exitY       float32
	haveExit    bool
	subRect     ui.Rect
	graceUntil  time.Time
	pendingDrop bool

	// lastX, lastY is where the pointer last was over a sibling, since movedAt.
	lastX, lastY float32
	movedAt      time.Time
}

// subMenuSafeTriangle reports whether (px, py) lies inside the corridor from
// (exitX, exitY) toward the near vertical edge of sub (padded vertically by
// subTrianglePadY). Works whether the submenu opened to the right or flipped
// to the left.
func subMenuSafeTriangle(exitX, exitY, px, py float32, sub ui.Rect) bool {
	if sub.W <= 0 || sub.H <= 0 {
		return false
	}
	// Already inside (or brushing) the submenu itself.
	if px >= sub.X-subTriangleSlopX && px <= sub.X+sub.W+subTriangleSlopX &&
		py >= sub.Y-subTriangleSlopX && py <= sub.Y+sub.H+subTriangleSlopX {
		return true
	}
	var edgeX float32
	if sub.X >= exitX {
		// Submenu sits to the right of exit point.
		edgeX = sub.X
		if px < exitX-subTriangleSlopX || px > edgeX+subTriangleSlopX {
			return false
		}
	} else {
		// Submenu flipped to the left of exit point.
		edgeX = sub.X + sub.W
		if px > exitX+subTriangleSlopX || px < edgeX-subTriangleSlopX {
			return false
		}
	}
	topY := sub.Y - subTrianglePadY
	botY := sub.Y + sub.H + subTrianglePadY
	return pointInTriangle(px, py, exitX, exitY, edgeX, topY, edgeX, botY)
}

func pointInTriangle(px, py, ax, ay, bx, by, cx, cy float32) bool {
	sign := func(x1, y1, x2, y2, x3, y3 float32) float32 {
		return (x1-x3)*(y2-y3) - (x2-x3)*(y1-y3)
	}
	d1 := sign(px, py, ax, ay, bx, by)
	d2 := sign(px, py, bx, by, cx, cy)
	d3 := sign(px, py, cx, cy, ax, ay)
	hasNeg := d1 < 0 || d2 < 0 || d3 < 0
	hasPos := d1 > 0 || d2 > 0 || d3 > 0
	return !(hasNeg && hasPos)
}

// noteTrigger updates the last pointer position seen over the active submenu
// trigger (or submenu panel).
func (s *subCoyoteState) noteTrigger(key string, px, py float32, ok bool) {
	if s.subKey != key {
		s.subKey = key
		s.haveExit = false
		s.pendingDrop = false
	}
	if ok {
		s.exitX, s.exitY, s.haveExit = px, py, true
	}
	s.pendingDrop = false
}

// shouldHold reports whether hovering a sibling item at (px, py) should hold
// the currently open submenu instead of closing it immediately.
func (s *subCoyoteState) shouldHold(now time.Time, px, py float32, ptrOK bool) bool {
	if s.subKey == "" {
		return false
	}
	if px != s.lastX || py != s.lastY || s.movedAt.IsZero() {
		s.lastX, s.lastY, s.movedAt = px, py, now
	}
	if ptrOK && s.haveExit && subMenuSafeTriangle(s.exitX, s.exitY, px, py, s.subRect) {
		s.graceUntil = s.movedAt.Add(subCoyoteRest)
		if s.subRect.Contains(px, py) {
			s.graceUntil = now.Add(subCoyoteGrace) // there already
		}
		s.pendingDrop = true
		return now.Before(s.graceUntil)
	}
	if !s.pendingDrop {
		s.graceUntil = now.Add(subCoyoteGrace)
		s.pendingDrop = true
		return true
	}
	return now.Before(s.graceUntil)
}

// again asks for the frame that looks once more when a hold is over.
func (s *subCoyoteState) again(c *ui.Context) {
	c.After(max(s.graceUntil.Sub(c.Now()), time.Millisecond))
}

func (s *subCoyoteState) reset() { *s = subCoyoteState{} }

// subHover is one frame of a menu whose items open submenus on hover: open is
// the key of the one that is, "" for none.
type subHover struct {
	s      *subCoyoteState
	c      *ui.Context
	open   *string
	px, py float32
	over   bool // the pointer is over the menu
	onSub  bool // and on an item with a submenu
}

// over starts the frame; call it before the menu's items are built.
func (s *subCoyoteState) over(c *ui.Context, menu ui.Element, open *string) *subHover {
	h := &subHover{s: s, c: c, open: open}
	h.px, h.py, h.over = menu.PointerPosition()
	b := menu.Bounds()
	h.px, h.py = h.px+b.X, h.py+b.Y
	return h
}

// holds reports whether the open submenu stays, asking for the frame that
// looks again.
func (h *subHover) holds() bool {
	if !h.s.shouldHold(h.c.Now(), h.px, h.py, h.over) {
		return false
	}
	h.s.again(h.c)
	return true
}

// trigger is the item b, which opens the submenu key when it is clicked or
// hovered; crossed on the way to another one it waits.
func (h *subHover) trigger(key string, b ui.Element, open bool) {
	if !open {
		return
	}
	if b.Clicked() {
		*h.open = key
		h.s.noteTrigger(key, h.px, h.py, h.over)
	}
	if !b.Hovered() {
		return
	}
	h.onSub = true
	if *h.open == "" || *h.open == key || !h.holds() {
		*h.open = key
		h.s.noteTrigger(key, h.px, h.py, h.over)
	}
}

// rest closes the open submenu once the pointer has settled on an item
// without one; call it after the items.
func (h *subHover) rest(open bool) {
	if open && h.over && !h.onSub && *h.open != "" && !h.holds() {
		*h.open = ""
		h.s.reset()
	}
}

// panel is the open submenu as built, the zero Element for none.
func (h *subHover) panel(sub ui.Element) {
	if sub == (ui.Element{}) {
		return
	}
	if b := sub.Bounds(); b.W > 0 {
		h.s.subRect = b
	}
	if sub.Hovered() {
		h.s.pendingDrop = false
	}
}

// ---- Hitstop + Impact Frame ----

const (
	// uxHitstopDur is the crisp 3-frame (45ms) tactile commit pause before
	// dismissing an approval or question card into its settled receipt.
	uxHitstopDur = 45 * time.Millisecond

	// uxImpactPeakDur is the 2-3 frame crisp monochrome hairline lock-in,
	// followed by a clean decay over uxImpactTotalDur.
	uxImpactPeakDur  = 45 * time.Millisecond
	uxImpactTotalDur = 320 * time.Millisecond
)

// uxImpactCurve returns the quiet monochrome hairline rim alpha and subtle
// surface lift alpha for an impact frame at elapsed duration t.
// Strictly monochrome foreground alpha: zero gradients, zero neon glow.
func uxImpactCurve(t time.Duration) (rimAlpha, fillAlpha float32, active bool) {
	if t < 0 || t >= uxImpactTotalDur {
		return 0, 0, false
	}
	if t < uxImpactPeakDur {
		return 0.28, 0.06, true
	}
	u := float32(t-uxImpactPeakDur) / float32(uxImpactTotalDur-uxImpactPeakDur)
	if u > 1 {
		u = 1
	}
	k := 1 - mpCSSEaseOut(u)
	return 0.28 * k, 0.06 * k, k > 0.005
}

// uxApplyImpactRim paints a quiet monochrome hairline impact frame on el when
// elapsed is within uxImpactTotalDur, requesting another frame until settled.
func uxApplyImpactRim(c *ui.Context, p *theme.Palette, el ui.Element, elapsed time.Duration, radius float32) bool {
	rim, fill, active := uxImpactCurve(elapsed)
	if !active {
		return false
	}
	el.Radius(radius).Background(p.Foreground.Alpha(fill)).Border(1, p.Foreground.Alpha(rim))
	c.AnimationFrame()
	return true
}

// uxCommitHaptic plays a single quiet macOS trackpad detent when haptics are
// enabled on decisive actions (approval commit, copy confirm, jump land).
func (a *App) uxCommitHaptic() {
	if a.win == nil {
		return
	}
	if enabled, _, _ := a.c4HapticPrefs(); enabled {
		c4HapticTick("alignment")
	}
}

// ---- Progressive Disclosure: Error Headline + Raw Details ----

const uxErrorHeadlineCap = 120

// uxSplitError turns a raw provider / HTTP / transport error into a calm
// 1-line headline and optional raw diagnostic details. When raw is already
// concise and single-line, detail is "" so no redundant toggle is drawn.
func uxSplitError(raw string) (headline, detail string) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", ""
	}
	// 1. Try to extract structured provider error message from embedded JSON.
	if idx := strings.IndexByte(s, '{'); idx >= 0 {
		if parsed := uxExtractJSONError(s[idx:]); parsed != "" {
			prefix := strings.TrimSpace(strings.TrimRight(s[:idx], ":- "))
			h := uxFriendlyErrorHeadline(parsed, prefix)
			if h != s {
				return uxTruncateHeadline(h), s
			}
		}
	}
	// 2. Map well-known transport / HTTP codes to a calm summary.
	if friendly := uxKnownErrorHeadline(s); friendly != "" && friendly != s {
		return friendly, s
	}
	// 3. Multi-line or long single-line error: first clean line as headline,
	// full text tucked under Details.
	if nl := strings.IndexAny(s, "\r\n"); nl >= 0 {
		first := strings.TrimSpace(s[:nl])
		if first == "" {
			first = uxFirstNonEmptyLine(s)
		}
		return uxTruncateHeadline(first), s
	}
	if utf8.RuneCountInString(s) > uxErrorHeadlineCap {
		return uxTruncateHeadline(s), s
	}
	return s, ""
}

func uxExtractJSONError(chunk string) string {
	var top map[string]any
	if json.Unmarshal([]byte(chunk), &top) != nil {
		return ""
	}
	if errObj, ok := top["error"].(map[string]any); ok {
		if msg, ok := errObj["message"].(string); ok && strings.TrimSpace(msg) != "" {
			return strings.TrimSpace(msg)
		}
		if typ, ok := errObj["type"].(string); ok && strings.TrimSpace(typ) != "" {
			return strings.TrimSpace(typ)
		}
	}
	if msg, ok := top["message"].(string); ok && strings.TrimSpace(msg) != "" {
		return strings.TrimSpace(msg)
	}
	if errStr, ok := top["error"].(string); ok && strings.TrimSpace(errStr) != "" {
		return strings.TrimSpace(errStr)
	}
	return ""
}

func uxFriendlyErrorHeadline(msg, prefix string) string {
	if known := uxKnownErrorHeadline(prefix + " " + msg); known != "" {
		return known
	}
	return msg
}

func uxKnownErrorHeadline(s string) string {
	lo := strings.ToLower(s)
	switch {
	case strings.Contains(lo, "rate_limit") || strings.Contains(lo, "rate limit") || strings.Contains(lo, "429"):
		return "Rate limit reached — try again in a moment."
	case strings.Contains(lo, "overloaded") || strings.Contains(lo, "529"):
		return "The model provider is temporarily overloaded."
	case strings.Contains(lo, "invalid_api_key") || strings.Contains(lo, "invalid x-api-key") || strings.Contains(lo, "unauthorized") || strings.Contains(lo, "status 401") || strings.Contains(lo, "http 401"):
		return "Authentication failed — check your API key."
	case strings.Contains(lo, "context_length_exceeded") || strings.Contains(lo, "maximum context length") || strings.Contains(lo, "prompt is too long"):
		return "Conversation exceeded the model's context limit."
	case strings.Contains(lo, "context deadline exceeded") || strings.Contains(lo, "timed out") || strings.Contains(lo, "timeout"):
		return "The request timed out before the server answered."
	case strings.Contains(lo, "connection refused") || strings.Contains(lo, "econnrefused"):
		return "Could not reach the server (connection refused)."
	case strings.Contains(lo, "502 bad gateway") || strings.Contains(lo, "503 service unavailable") || strings.Contains(lo, "504 gateway"):
		return "The upstream provider is temporarily unavailable."
	}
	return ""
}

func uxFirstNonEmptyLine(s string) string {
	for _, line := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(line); t != "" {
			return t
		}
	}
	return s
}

func uxTruncateHeadline(s string) string {
	s = strings.TrimSpace(s)
	if nl := strings.IndexAny(s, "\r\n"); nl >= 0 {
		s = strings.TrimSpace(s[:nl])
	}
	r := []rune(s)
	if len(r) <= uxErrorHeadlineCap {
		return s
	}
	return strings.TrimSpace(string(r[:uxErrorHeadlineCap-1])) + "…"
}

// ---- Liveness: Silent-Stream Watchdog ----

var (
	uxStreamStallAfter = 25 * time.Second
	uxStreamProbeGap   = 25 * time.Second
)

// uxNoteStreamActivity records live wire activity on a generating thread so
// the liveness watchdog knows the turn is making progress.
func (a *App) uxNoteStreamActivity(threadID string) {
	if threadID == "" {
		return
	}
	if ts := a.states[threadID]; ts != nil {
		ts.lastStreamAt = time.Now()
	}
}

// uxCheckStreamLiveness reconciles an open generating thread that has received
// zero wire events for uxStreamStallAfter, healing zombie generating states.
func (a *App) uxCheckStreamLiveness(ts *threadState, now time.Time) {
	if ts == nil || !a.generating[ts.id] || !a.connected || ts.fetching > 0 {
		return
	}
	if ts.lastStreamAt.IsZero() {
		ts.lastStreamAt = now
		return
	}
	if now.Sub(ts.lastStreamAt) < uxStreamStallAfter {
		return
	}
	if !ts.lastLivenessProbe.IsZero() && now.Sub(ts.lastLivenessProbe) < uxStreamProbeGap {
		return
	}
	ts.lastLivenessProbe = now
	a.fetchThread(ts.id)
}

// ---- Vacuously-true helper ----

// uxNonEmptyAll returns true iff xs is non-empty and pred holds for every
// element — avoiding vacuous truth on empty slices.
func uxNonEmptyAll[T any](xs []T, pred func(T) bool) bool {
	if len(xs) == 0 {
		return false
	}
	for _, x := range xs {
		if !pred(x) {
			return false
		}
	}
	return true
}

func (a *App) ctxDone() <-chan struct{} {
	if a.ctx == nil {
		return nil
	}
	return a.ctx.Done()
}

func (a *App) ctxOrBg() context.Context {
	if a.ctx == nil {
		return context.Background()
	}
	return a.ctx
}
