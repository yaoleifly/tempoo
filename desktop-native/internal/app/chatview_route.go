package app

import (
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// cvState is the chat view chrome's state: the non-thread routes, the
// title strip's tooltips and workspace meta, the context gauge, the
// scroll-to-bottom button, the conversation timeline, the home CTA and
// the date page.
type cvState struct {
	// page is the route shown while no thread is: "/date/<rangeId>" or
	// "/team". The HashRouter's #/date/:rangeId and #/team.
	page string

	backTip, fwdTip, incogTip, outTip cvTip

	// barStart is where the top strip's content starts, past the sidebar's
	// cluster, set as topBar draws it: a herdr chat's title row sits there,
	// in the strip (hdc_pane.go). 0 until a strip has been drawn.
	barStart float32

	ws        map[string]*cvWorkspace // workspace id -> fetched workspace
	metaKey   string                  // ThreadMetaSummary's identity
	metaLean  bool                    // cvMeta leaves the message count out (tbMeta)
	stripMeta tbMetaState             // the meta in the title strip (tb_strip.go)
	metaSince time.Time               // when it last changed (the settle)

	gaugeOpen, gaugeShown, gaugeBusy bool
	gaugeErr                         string
	gaugeNotice                      bool
	gaugePres                        presence
	gaugeThread                      string // the thread the flags below are for
	compacting, overflowPending      bool   // Chat.tsx isCompacting / overflowPending
	// compactingIDs is every thread with a compaction in flight, kept
	// across thread switches: leaving a thread mid-/compact and coming
	// back found it idle while the server was still compacting it.
	compactingIDs map[string]bool

	// The context's images in the gauge popover (chatview_gauge_images.go).
	imgs       *api.ContextImages
	imgsThread string
	imgsSeq    int

	// The card's context window row (chatview_gauge_window.go).
	win cvWin

	tl cvTimeline

	provChecked bool
	provModels  int
	provNone    bool
	provKnown   bool      // the provider list has been fetched
	provDirty   bool      // providers changed; refetch on the next frame
	qs          frQsState // fr_quicksetup.go

	date cvDate
}

type cvWorkspace struct {
	loaded bool
	w      *api.CVWorkspace
}

// cvRoute is the route history records: the thread id, "" for a new
// chat, or a page path.
func (a *App) cvRoute() string {
	if a.current == "" && a.cv.page != "" {
		return a.cv.page
	}
	return a.current
}

// cvEnter shows a route without recording history.
func (a *App) cvEnter(route string) {
	a.cvTeamRoute(route) // chatview_team.go: open/close the /ws/team socket
	if strings.HasPrefix(route, "/") {
		a.openThread("")
		a.cv.page = route
		if r, ok := strings.CutPrefix(route, "/date/"); ok {
			a.cvDateEnter(r)
		}
		return
	}
	a.openThread(route)
}

// cvOpenDate opens the date reference page, #/date/:rangeId.
func (a *App) cvOpenDate(rangeID string) { a.navigate("/date/" + rangeID) }

// cvOpenTeam opens the Team page, #/team.
func (a *App) cvOpenTeam() { a.cvTeamOpen("", "", "") }

// cvShortcuts are App.tsx's history keys: the mouse's back and forward
// buttons (mouseup button 3 / 4), which mygo reports as KeyBack and
// KeyForward along with the trackpad's history swipes. Cmd+[ / Cmd+]
// are bound in shortcuts() already.
//
// Over the side panel they leave the chat where it is (T3Code #30882): the
// panel's browser steps through its own page's history (webview.go), and
// Files, Changes or the terminal have none for them to move.
func (a *App) cvShortcuts(c *ui.Context) {
	if a.artS().hovered {
		c.Shortcut(0, ui.KeyBack) // spent here, so nothing under it moves
		c.Shortcut(0, ui.KeyForward)
		return
	}
	if c.Shortcut(0, ui.KeyBack) {
		a.goBack()
	}
	if c.Shortcut(0, ui.KeyForward) {
		a.goForward()
	}
}

// cvTip is a Radix Tooltip's open state under the app's
// TooltipProvider: open once the trigger has been hovered for delay.
type cvTip struct {
	since time.Time
	open  bool
	pres  presence
}

// cvTipDelay is 0: components/ui/tooltip.tsx wraps every Tooltip in its
// own TooltipProvider (delayDuration 0), which overrides App.tsx's 300
// (d4, measured: the tooltip enters the frame the pointer lands).
const cvTipDelay = 0 * time.Millisecond

func (t *cvTip) hover(c *ui.Context, hovered bool, delay time.Duration) bool {
	if !hovered {
		t.since, t.open = time.Time{}, false
		return false
	}
	now := c.Now()
	if t.since.IsZero() {
		t.since = now
	}
	if left := delay - now.Sub(t.since); left > 0 {
		c.After(left)
	} else {
		t.open = true
	}
	return t.open
}

// cvTooltip is TooltipContent (side bottom, sideOffset 6) under anchor:
// bg-popover, border, rounded-md, px-3 py-1.5, text-xs, shadow-md, and
// fade/zoom-95/slide-in-from-top-2 motion.
func (a *App) cvTooltip(c *ui.Context, p *theme.Palette, t *cvTip, anchor ui.Element, key string, maxW float32, fn func()) {
	if !t.pres.shown(t.open) {
		return
	}
	ui.Overlay(c, func() {
		tip := tipShadow(ui.Row(c.Key(key)).AttachTo(anchor, ui.AnchorBottom, ui.AnchorTop).Margin(6, 0, 0, 0).
			Padding(4.875, 9.75).Radius(radiusMd).Background(p.Popover).Border(1, p.Border).AlignItems(ui.Center), p).PassThrough()
		if maxW > 0 {
			tip.MaxWidth(maxW)
		}
		t.pres.radix(tip, t.open, 0, -slide, 0.5, 0)
		tip.Children(fn)
	})
}
