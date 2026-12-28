package app

// Sources, citations and references (the src area): the state every src_*
// file shares. It hangs off the App through srcStates, as artStates does,
// so the shared App struct stays untouched.

import (
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type srcState struct {
	// ctx and pal are the frame's, for the inline objects Markdown asks for
	// while it builds and paints (measuring a label, the chip colors).
	ctx *ui.Context
	pal *theme.Palette

	// cites are each message's WebSearch results by citation number.
	cites map[string]*srcMsgCites
	// texts are the rewritten texts (citations as links, labelled alma://
	// links) by message and part, kept while their input holds.
	texts map[srcTextKey]*srcText
	// gen moves when a resolve lands, so that the rewrites take its title.
	gen int

	// hov is each chip's hover progress (0..1), by link destination, which
	// the chips' paint reads.
	hov map[string]float32
	// anchors are the chips built this frame, by destination; srcOverlays
	// anchors the popovers to them and clears them.
	anchors map[string]ui.Element
	// rects are the last frame's anchors' bounds (for the e2e tests: an
	// element does not outlive its pass).
	rects map[string]ui.Rect
	// labels are what each ref chip shows, by destination.
	labels map[string]string
	// cards are the AlmaLink cards built, by destination (their click).
	cards map[string]*srcCard

	cite srcCitePop
	ref  srcRefCard

	// resolve, backlinks and related are the reference caches (useSWR's).
	resolved  map[string]*srcResolve
	backlinks map[string]*srcBacklinks
	related   map[string]*srcRelated

	// sources is each Used N sources collapsible, by its key.
	sources map[string]*srcCollapsible
	// tools are the WebSearch tool results parsed, by tool call.
	tools map[string]*srcToolResult

	res srcResState

	jump *srcJump
}

type srcTextKey struct {
	msg string
	key int
}

type srcText struct {
	in, out string
	sig     uint64
	gen     int
}

type srcMsgCites struct {
	sig     uint64
	results []srcResult
	byIndex map[int]*srcResult

	// pages are the ones MCP search tools found (src_mcpsearch.go): listed
	// with the sources, not cited by number.
	pages []srcResult
}

// srcResult is a WebSearchResultItem.
type srcResult struct {
	CitationIndex *int   `json:"citationIndex"`
	Title         string `json:"title"`
	URL           string `json:"url"`
	Snippet       string `json:"snippet"`
	Summary       string `json:"summary"`
}

// srcCitePop is the open citation popover.
type srcCitePop struct {
	dest   string
	open   bool
	pres   presence
	anchor ui.Element
	item   srcResult
}

// srcRefCard is the reference chip's HoverCard (openDelay 350,
// closeDelay 150).
type srcRefCard struct {
	dest, uri, label string
	threadID         string
	anchor           ui.Element
	hotSince         time.Time // the pointer came onto a chip
	hotDest          string
	leftAt           time.Time // the pointer left the chip and the card
	open             bool
	pres             presence
	cardHovered      bool
	// hotSeen is whether a chip was hovered this frame; pendURI and
	// pendLabel are that chip's reference, for the card it opens.
	hotSeen            bool
	pendURI, pendLabel string
}

type srcResolve struct {
	r       *api.ArtResolvedRef
	loading bool
}

type srcBacklinks struct {
	list    []api.PjBacklink
	loaded  bool
	loading bool
}

type srcRelated struct {
	list    []api.PjRelated
	loaded  bool
	loading bool
}

type srcCollapsible struct {
	open bool
	pres presence
}

type srcToolResult struct {
	n     int
	ok    bool
	query string
	items []srcResult

	// words is what a result without an address says.
	words string
}

type srcJump struct {
	thread, msg string
	deadline    time.Time
	found       time.Time // when the message was there (cz_jump.go's 80ms delay)
}

var (
	srcStatesMu sync.Mutex
	srcStates   = map[*App]*srcState{}
)

// srcS returns the area's state, creating it on first use.
func (a *App) srcS() *srcState {
	srcStatesMu.Lock()
	defer srcStatesMu.Unlock()
	s := srcStates[a]
	if s == nil {
		s = &srcState{
			cites:     map[string]*srcMsgCites{},
			texts:     map[srcTextKey]*srcText{},
			hov:       map[string]float32{},
			anchors:   map[string]ui.Element{},
			rects:     map[string]ui.Rect{},
			labels:    map[string]string{},
			cards:     map[string]*srcCard{},
			resolved:  map[string]*srcResolve{},
			backlinks: map[string]*srcBacklinks{},
			related:   map[string]*srcRelated{},
			sources:   map[string]*srcCollapsible{},
			tools:     map[string]*srcToolResult{},
		}
		s.res.init()
		srcStates[a] = s
	}
	return s
}
