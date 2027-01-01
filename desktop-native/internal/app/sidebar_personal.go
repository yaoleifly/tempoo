package app

import (
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// sbPersonal is Alma's own conversation, the personal agent's main thread
// (/api/personal's threadId), pinned as a card above the sidebar's chats,
// as iOS's personalEntry is: in the Simple, Projects and GTD lists, out
// of the rows under it.
type sbPersonal struct {
	id    string // the main thread; "" when there is none
	asked bool
	stale bool // personal_state_changed: read it again
	ti    int  // its index in a.threads while it shows, else -1

	mascot *mascotState // her figure on the card (mascot.go)

	cached bool          // the last known main thread was read from disk
	retry  time.Duration // the wait before reading it again after a failed read

	// The conversations that were main before (d6_persona.go).
	past      []api.D6PastThread
	pastIn    bool
	pastAt    time.Time
	pastStale bool
	busy      bool // a new main conversation or Make main is on its way

	none bool // the server answered with no main thread

	// small: she stays at her rest size with her conversation open, the
	// ring alone saying so: the project sidebar's Needs you / Running
	// group has rows, and the room she would grow into is theirs
	// (Discord: ndemonctur).
	small bool
}

// persCardShown is whether her card is in the sidebar: over her main
// conversation, or, when the server says there is none, as the way to
// start one, as iOS's entry is (Discord: humorce).
//
// With Settings → Chat → "Alma card at the top of the sidebar" off there is
// no card: her main conversation is a row like any other (Discord:
// flydreamu2).
func (a *App) persCardShown() bool {
	s := &a.sb.pers
	return !a.persCardOff() && (s.ti >= 0 || s.none && s.id == "")
}

// persCardOff is Settings → Chat's sidebar card switch turned off: no card
// for Alma.
func (a *App) persCardOff() bool {
	return !sidebarAlmaCardOn(a.settingAt("chat.sidebarAlmaCard"), a.settingAt("chat.companionEnabled"))
}

// sidebarAlmaCardOn is the card switch's value: explicit bool when set,
// otherwise off by default in Tempoo (opt-in via Settings → Chat).
func sidebarAlmaCardOn(card, companion any) bool {
	if v, ok := card.(bool); ok {
		return v
	}
	_ = companion
	return false
}

// persName is the personal agent's name: the card's, and the main
// conversation's wherever a chat is named (title bar, window title,
// panes, the palette), whatever title its first turn was given.
func persName() string { return i18n.T("personal.name", "Alma") }

// threadName is the name a thread goes by: Alma's for her main
// conversation, else its title.
func (a *App) threadName(t *api.Thread) string {
	if a.persThread(t.ID) {
		return persName()
	}
	return sbTitle(t)
}

// persTitle is title for any thread but Alma's main conversation, which
// goes by her name.
func (a *App) persTitle(id, title string) string {
	if a.persThread(id) {
		return persName()
	}
	return title
}

// persThread reports whether id is the personal agent's main thread.
func (a *App) persThread(id string) bool { return id != "" && id == a.sb.pers.id }

// sbPersonalFetch reads the main thread once connected, and again after
// the personal agent's state changed (a new main thread) or a read failed:
// the server answers 503 until Node has started the agent, which after a
// launch comes well after the chat list. Until the first answer the main
// thread last seen with this server stands in for it (persMainCache), so
// the conversation is Alma's card from the first frame rather than a row
// under its title that turns into the card seconds later.
func (a *App) sbPersonalFetch() {
	s := &a.sb.pers
	if a.client == nil {
		return
	}
	base := a.client.Base
	if !s.cached {
		s.cached = true
		if id := persMainCacheGet(base); id != "" && s.id == "" {
			s.id = id
			a.sbTouch()
		}
	}
	if s.asked && !s.stale || !a.connected {
		return
	}
	s.asked, s.stale = true, false
	client := a.client
	go func() {
		ov, err := client.PersonalOverview(a.ctx)
		if err != nil || ov == nil {
			var ae *api.Error
			if errors.As(err, &ae) && ae.Status == http.StatusNotFound {
				return // a server without the personal agent
			}
			a.update(func() { a.persRetryLater() })
			return
		}
		id := ""
		if ov.ThreadID != nil {
			id = *ov.ThreadID
		}
		go persMainCachePut(base, id)
		a.update(func() {
			a.sb.pers.retry = 0
			a.sb.pers.none = id == ""
			if a.sb.pers.id != id {
				a.sb.pers.id = id
				a.sbTouch()
			}
		})
	}()
}

// persRetryLater reads the main thread again after a failed read: 1s,
// doubling to 30s.
func (a *App) persRetryLater() {
	s := &a.sb.pers
	s.retry = min(max(2*s.retry, time.Second), 30*time.Second)
	time.AfterFunc(s.retry, func() {
		a.update(func() { a.sb.pers.stale = true })
	})
}

// persMainCachePath keeps the main thread last read from each server. A
// var: tests point it elsewhere.
var persMainCachePath = func() string {
	dir := sidecar.DataDir()
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(d, "alma")
	}
	return filepath.Join(dir, "native-personal-main.json")
}

func persMainCacheRead() map[string]string {
	m := map[string]string{}
	if p := persMainCachePath(); p != "" {
		if b, err := os.ReadFile(p); err == nil {
			_ = json.Unmarshal(b, &m)
		}
	}
	return m
}

// persMainCacheGet is the main thread last read from the server at base.
func persMainCacheGet(base string) string { return persMainCacheRead()[base] }

// persMainCachePut keeps id ("" for none) as the main thread of the
// server at base.
func persMainCachePut(base, id string) {
	p := persMainCachePath()
	if p == "" {
		return
	}
	m := persMainCacheRead()
	if m[base] == id {
		return
	}
	if id == "" {
		delete(m, base)
	} else {
		m[base] = id
	}
	b, err := json.Marshal(m)
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(p), 0o755)
	_ = os.WriteFile(p, b, 0o644)
}

// sbPersonalCard is Alma herself, alive (mascot.go): her round figure,
// centred and two title lines tall, with no name and no box around her
// (Discord: Alex); while her conversation is open she grows by half again
// (twice looked too big, Discord: WuSix) and a ring circles her, back as
// it closes (Discord: Alex); a faint ring under the pointer. While she
// works, an arc runs round her ring and she nods in thought, rather than
// the row's ordinary spinner (Discord: WuSix); else the unread dot at the
// row's end.
func (a *App) sbPersonalCard(c *ui.Context, p *theme.Palette) {
	ti := a.sb.pers.ti
	id := a.sb.pers.id
	// With no main conversation she is still here, and a click starts one.
	empty := id == "" && a.sb.pers.none
	if !empty && (ti < 0 || ti >= len(a.threads) || a.threads[ti].ID != id) {
		return
	}
	active := !empty && a.current == id
	menuOpen := a.sb.menu != nil && a.sb.menu.threadID == id
	name, tip := persName(), persName()
	if empty {
		tip = i18n.T("settings.personal.newMain", "New chat")
	}
	card := ui.ButtonBase(c.Key("sbPersonal")).Shrink(0).Radius(radiusXl).Padding(4, 8.125).AlignItems(ui.Center).Justify(ui.Center).
		Margin(0, 0, 6.5, 0).Label(name).Tooltip(tip)
	ring := sbMascotRing(p, active, menuOpen || card.Hovered())
	working := a.sbThreadWorking(id)
	// The layout itself grows, frame by frame, so the rows under her make
	// room as she grows rather than jumping. She grows under the Windows
	// themes too (Discord: Alex); under POI's chrome she keeps her size:
	// the ring alone says her conversation is open, and Pinned stays where
	// it was (Discord: pseudoyu).
	size := sbMascotSize * (1 + sbMascotGrow*card.AnimateWith(sbMascotGrowKey{}, boolf(active && w3Cur.poi == nil && !a.sb.pers.small), sbMascotGrowDur, sbMascotGrowEase))
	still := c.Preferences().ReduceMotion
	if working && !still {
		// The ring is the arc's track while she works.
		ring = p.Border
	}
	card.Children(func() {
		// ForceRadius: her ring is round under a square theme too, not a
		// frame around her picture.
		rb := ui.Box(c.Key("sbMascotRing")).Shrink(0).Padding(sbMascotRingGap).ForceRadius(size/2+sbMascotRingGap+sbMascotRingWidth).
			Border(sbMascotRingWidth, ring).Transition(colorFade(rowDuration)).PassThrough().Children(func() {
			a.sbMascot(c, p, working, card.Hovered(), size)
		})
		if working && !still {
			arc := p.Foreground.Alpha(0.85)
			rb.DrawOver(func(pt *ui.Painter, r ui.Rect) {
				sbMascotArc(pt, r, arc)
				pt.AnimationFrameRate(mascotFPS)
			})
		}
		switch {
		case working && still:
			// With less motion asked for, the spinner's steps say it.
			ui.Row(c).Absolute().Right(9.75).Top(0).Bottom(0).AlignItems(ui.Center).PassThrough().Children(func() {
				p3ClockSpinner(c).FontSize(textXs).LineHeight(lhXs)
			})
		case working:
		case a.threadUnread(id) && !active:
			ui.Row(c).Absolute().Right(9.75).Top(0).Bottom(0).AlignItems(ui.Center).PassThrough().Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(a.ux26DotColor(p, id)).Tooltip(a.ux26DotTip(id))
			})
		}
	})
	if empty {
		if card.Clicked() {
			a.persNewMain(false) // d6_persona.go
		}
		return
	}
	if card.RightClicked() {
		b := card.Bounds()
		x, y, _ := card.PointerPosition()
		a.sbOpenMenu(id, b.X+x, b.Y+y)
	}
	if card.Clicked() && !active {
		a.ux21OpenRow(id)
	}
}

// sbMascotGrowKey is her growth as her conversation opens: 0 at rest, 1
// at her open size.
type sbMascotGrowKey struct{}

// sbMascotGrow is how much she grows while her conversation is open: by
// half again her size.
const sbMascotGrow = 0.5

// sbMascotArc is the arc running round her ring while she works: a third
// of the circle on the ring's line, a turn every sbMascotArcTurn, linear.
func sbMascotArc(pt *ui.Painter, r ui.Rect, c ui.Color) {
	rad := min(r.W, r.H)/2 - sbMascotRingWidth/2
	if rad <= 0 {
		return
	}
	turn := float64(sbMascotArcTurn)
	t := float32(math.Mod(float64(p3ClockSince(pt.Now())), turn) / turn)
	path := ui.Path{}
	path.Circle(r.X+r.W/2, r.Y+r.H/2, rad)
	from := t
	to := from + 1.0/3
	if to <= 1 {
		path.Trim(from, to)
		pt.StrokePath(&path, sbMascotRingWidth, c)
		return
	}
	path.Trim(from, 1)
	pt.StrokePath(&path, sbMascotRingWidth, c)
	rest := ui.Path{}
	rest.Circle(r.X+r.W/2, r.Y+r.H/2, rad)
	rest.Trim(0, to-1)
	pt.StrokePath(&rest, sbMascotRingWidth, c)
}

// sbMascotArcTurn is one turn of her working arc: under a second, as a
// spinner's, so the wait feels shorter.
const sbMascotArcTurn = 900 * time.Millisecond

// She grows on screen, so she moves on a strong ease-in-out, under 300 ms;
// with less motion asked for she changes size at once (AnimateWith).
const sbMascotGrowDur = 260 * time.Millisecond

var sbMascotGrowEase = ui.CubicBezier(.77, 0, .175, 1)

// The ring around her: a hairline gap from her disc, then the line.
const (
	sbMascotRingGap   = 2.5
	sbMascotRingWidth = 1.5
)

// sbMascotRing is the ring's colour: the foreground while her conversation
// is open, the border colour under the pointer or her menu, else none.
func sbMascotRing(p *theme.Palette, active, hovered bool) ui.Color {
	switch {
	case active:
		return p.Foreground.Alpha(0.85)
	case hovered:
		return p.Border
	}
	return p.Border.Alpha(0)
}

// sbMascotSize is her disc on the card: two lines of a row's title.
const sbMascotSize = 2 * textSm * lhSm * 1.05

// sbMascot draws her: smooth 30fps while working, smiling, or finishing a
// blink; occasional blinks for mascotIdleSleep after focus, the pointer or
// activity; then true 0 FPS (no Painter.After timer) when unfocused or idle
// so Metal can pause and trim drawables (Discord: Shovelry). The pointer on
// her wakes her blinks, no more: the sway it began moved her less than a
// pixel at 30 frames a second for as long as it rested there. Whether she
// is smiling is read at each frame: read when the view was built, the
// smile after a turn never ended for frames that only paint, and she drew
// 30 a second until something rebuilt the view (Discord: ACAne0320).
// Held still under ReduceMotion. A picture chosen for her stands in her place.
func (a *App) sbMascot(c *ui.Context, p *theme.Palette, working, hovered bool, size float32) {
	if a.sbMascotPicture(c, p, size) {
		return
	}
	if !mascotLoad() {
		hdsBitmaps()
		if icon := hdsAlmaIcon(); icon != nil {
			ui.Image(c, icon).Size(size, size).ForceRadius(size / 2).Shrink(0)
		}
		return
	}
	m := a.sb.pers.mascot
	now := c.Now()
	if m == nil {
		m = newMascotState(now)
		a.sb.pers.mascot = m
	}
	m.setWorking(working, now)
	still := c.Preferences().ReduceMotion
	focused := c.WindowFocused()
	if working || hovered || (focused && !m.wasFocused) {
		m.wakeAt = now
	}
	m.wasFocused = focused
	disc := mascotDisc(p)
	ui.Box(c.Key("sbMascot")).Size(size, size).Shrink(0).PassThrough().Draw(func(pt *ui.Painter, r ui.Rect) {
		pnow := pt.Now()
		// in thought, or smiling at a turn's end: she moves on her own
		active := working || m.activeMood(pnow)
		if active {
			m.wakeAt = pnow
		}
		m.setSway(active)
		awake := active || hovered || (focused && pnow.Sub(m.wakeAt) < mascotIdleSleep)
		m.setDormant(!awake, pnow)
		if !still {
			m.advance(pnow)
		}
		m.paint(pt, r, disc)
		switch {
		case still:
		case active || !m.settled():
			pt.AnimationFrameRate(mascotFPS)
		case awake:
			pt.After(m.untilNext(pnow))
		}
	})
}

// sbMascotPicture draws the picture chosen for her in Settings > Bots & rooms,
// false without one or while it can't be had (#387). The ring around it says
// she is at work.
func (a *App) sbMascotPicture(c *ui.Context, p *theme.Palette, size float32) bool {
	bot := a.botDefault()
	if bot == nil || bot.Avatar == nil {
		return false
	}
	id := botAvatarPicture(*bot.Avatar)
	if id == "" {
		return false
	}
	a.botPicNeed(bot.Avatar)
	img, coming := botPicture(id)
	switch {
	case img != nil:
		// ForceRadius: round under a square theme too, as her ring is.
		ui.Image(c.Key("sbMascotPic"), img).Size(size, size).Shrink(0).ForceRadius(size / 2).Background(mascotDisc(p)).Fit(ui.Cover)
	case coming: // not her own face for the blink it takes to come
		ui.Box(c.Key("sbMascotPic")).Size(size, size).Shrink(0).ForceRadius(size / 2).Background(mascotDisc(p))
	default:
		return false
	}
	return true
}

// mascotFPS is her frame rate: her motion is slow and small, so a calm
// rate looks as smooth as the display's.
const mascotFPS = 30

// mascotIdleSleep is how long an idle focused window keeps blinking/glancing
// before settling to true 0 FPS until focus returns, hover, or work starts.
const mascotIdleSleep = 15 * time.Second

// mascotDisc is the soft disc behind her, as the phones' (Theme.Personal
// .mascotDisc): grey, so her white line art never runs into the page.
func mascotDisc(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#2d2d33")
	}
	return ui.Hex("#e9e9ee")
}
