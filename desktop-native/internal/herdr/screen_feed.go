package herdr

// The pane's screen, pushed over /ws/herdr/screen. An Alma that doesn't
// know the socket leaves it silent, so a watchdog gives up after 6s and the
// feed polls instead, trying the socket again every 30s. A port of origin
// ScreenView.tsx's useScreenFeed.

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
)

// ScreenState is what the feed has: the trimmed ANSI text, the pane's size
// in cells (0 until known) and the widest line in cells.
type ScreenState struct {
	Text       string
	Cols, Rows int
	Widest     int
	// Cursor is where the terminal's cursor is, when the pane's herdr says (n3b).
	Cursor *TerminalCursor
	// Mouse is the mouse reports the pane's program asked for, nil for
	// none (or a herdr that doesn't say).
	Mouse *TerminalMouse
	// Alt is true while a full-screen app has the alternate screen, when
	// the pane's herdr says (herdr-core; the old herdr reports the
	// scrollback instead): there is no history above it.
	Alt bool
	// Version counts changes, for caches.
	Version uint64
	// Arrived is true once a screen came, blank or not: a cleared terminal
	// is not still being read.
	Arrived bool
}

// ScreenFeed follows one pane's screen until Close.
type ScreenFeed struct {
	b      *Backend
	paneID string
	// Working says whether the pane's agent is working (polls go faster).
	working  func() bool
	onChange func()

	mu     sync.Mutex
	st     ScreenState
	cancel context.CancelFunc
	wake   chan struct{} // n3b: Wake
	size   screenSize    // the view's grid, for the host (screen_size.go)
	lines  AnsiScreen    // measures the widest line; under mu
}

// Timing knobs; tests shorten them.
var (
	ScreenWatchdog  = 6 * time.Second
	ScreenPushRetry = 30 * time.Second
	ScreenPollBusy  = 700 * time.Millisecond
	ScreenPollIdle  = 1400 * time.Millisecond
	// ScreenFirstRetry is how soon a read is tried again while nothing has
	// arrived yet, beside a push socket that may stay silent until its
	// watchdog gives up.
	ScreenFirstRetry = 800 * time.Millisecond
	// ScreenReadTimeout bounds one read: a request stuck on a road being
	// left must not hold the screen for the client's whole minute.
	ScreenReadTimeout = 8 * time.Second
)

// NewScreenFeed starts following paneID. onChange is called (from any
// goroutine) when the state changed.
func NewScreenFeed(b *Backend, paneID string, working func() bool, onChange func()) *ScreenFeed {
	ctx, cancel := context.WithCancel(context.Background())
	f := &ScreenFeed{b: b, paneID: paneID, working: working, onChange: onChange, cancel: cancel, wake: make(chan struct{}, 1)}
	f.size.ch = make(chan struct{}, 1)
	go f.run(ctx)
	return f
}

// State is the current screen.
func (f *ScreenFeed) State() ScreenState {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st
}

// Close stops the feed.
func (f *ScreenFeed) Close() { f.cancel() }

// apply takes what arrived; cols, rows < 0 and raw nil leave those alone.
func (f *ScreenFeed) apply(raw *string, cols, rows int, cursor ...any) {
	f.mu.Lock()
	changed := false
	if raw != nil && n3bApplyCursor(&f.st, cursor) {
		changed = true
	}
	if raw != nil && applyMouse(&f.st, cursor) {
		changed = true
	}
	if raw != nil {
		alt := len(cursor) > 2 && cursor[2] == true
		if alt != f.st.Alt {
			f.st.Alt, changed = alt, true
		}
	}
	if cols >= 0 && cols != f.st.Cols {
		f.st.Cols, changed = cols, true
	}
	if rows >= 0 && rows != f.st.Rows {
		f.st.Rows, changed = rows, true
	}
	if raw != nil {
		if !f.st.Arrived {
			f.st.Arrived, changed = true, true
		}
		text := TrimTrailingBlankLines(*raw)
		if text != f.st.Text {
			w := f.st.Widest // n3b: the widest seen since the pane opened
			lines := strings.Split(text, "\n")
			if rows, ok := f.lines.Rows(lines); ok {
				for _, r := range rows {
					w = max(w, r.Width)
				}
			} else {
				for _, l := range strings.Split(StripAnsi(text), "\n") {
					w = max(w, TextWidth(l))
				}
			}
			f.st.Text, f.st.Widest, changed = text, w, true
		}
	}
	if changed {
		f.st.Version++
	}
	f.mu.Unlock()
	if changed && f.onChange != nil {
		f.onChange()
	}
}

func (f *ScreenFeed) poll(ctx context.Context, size bool) {
	f.pollIf(ctx, size, false)
}

// pollIf is poll; with first, what it read is taken only while nothing
// else has arrived, so a late read never covers a newer push.
func (f *ScreenFeed) pollIf(ctx context.Context, size, first bool) bool {
	ctx, cancel := context.WithTimeout(ctx, ScreenReadTimeout)
	defer cancel()
	if size {
		if c, r, ok := f.b.PaneSize(ctx, f.paneID); ok {
			f.apply(nil, c, r)
		}
	}
	s, cur, mouse, alt, ok, err := f.b.readScreen(ctx, f.paneID)
	if err != nil || !ok {
		return false
	}
	if first && f.hasScreen() {
		return true
	}
	f.apply(&s, -1, -1, cur, mouse, alt)
	return true
}

func (f *ScreenFeed) hasScreen() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.st.Arrived
}

// untilFirst reads the screen again and again until something arrives.
// The first read can fail on a tunnel still dialling or switching roads,
// and the push socket opened next can stay silent for its whole 6s
// watchdog; the view says only "Reading the screen…" all that while
// (Discord: tangcuyu: 5–10s on another computer's pane).
func (f *ScreenFeed) untilFirst(ctx context.Context) {
	for ctx.Err() == nil && !f.hasScreen() {
		sleepCtx(ctx, ScreenFirstRetry)
		if ctx.Err() != nil || f.hasScreen() {
			return
		}
		f.pollIf(ctx, f.State().Cols == 0, true)
	}
}

type followEnd int

const (
	followGone followEnd = iota
	followDropped
	followUnsupported
)

func (f *ScreenFeed) follow(ctx context.Context) followEnd {
	ws, err := f.b.Dial(ctx, "/ws/herdr/screen?patch=1&pane="+Escape(f.paneID))
	if err != nil {
		if ctx.Err() != nil {
			return followGone
		}
		return followUnsupported
	}
	defer ws.CloseNow()
	sctx, stopSizes := context.WithCancel(ctx)
	defer stopSizes()
	go f.sendSizes(sctx, ws)
	heard := false
	var mu sync.Mutex
	wd := time.AfterFunc(ScreenWatchdog, func() {
		mu.Lock()
		h := heard
		mu.Unlock()
		if !h {
			ws.CloseNow()
		}
	})
	defer wd.Stop()
	seq := 0.0
	screen := "" // as it came last, which a patch changes
	for {
		typ, data, err := ws.Read(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return followGone
			}
			mu.Lock()
			h := heard
			mu.Unlock()
			if h {
				return followDropped
			}
			return followUnsupported
		}
		if typ != websocket.MessageText {
			continue
		}
		var j map[string]any
		if json.Unmarshal(data, &j) != nil {
			continue
		}
		switch j["type"] {
		case "screen":
			mu.Lock()
			heard = true
			mu.Unlock()
			n, ok := j["seq"].(float64)
			if !ok {
				n = seq + 1
			}
			if n <= seq {
				continue
			}
			text := ""
			if patch, ok := j["patch"].([]any); ok {
				// Only the rows that changed. One that doesn't follow on
				// what is here means asking for the whole screen again.
				base, _ := j["base"].(float64)
				if text, ok = ScreenPatched(screen, patch); !ok || base != seq {
					return followDropped
				}
			} else if rd, ok := j["read"].(map[string]any); ok {
				text, _ = rd["text"].(string)
			}
			seq, screen = n, text
			cols, rows := -1, -1
			if v, ok := j["cols"].(float64); ok {
				cols = int(v)
			}
			if v, ok := j["rows"].(float64); ok {
				rows = int(v)
			}
			f.apply(&text, cols, rows, n3bPushCursor(j), pushMouse(j), pushAlt(j))
		case "closed":
			return followGone
		}
	}
}

func (f *ScreenFeed) run(ctx context.Context) {
	// Something on screen right away, whichever way the rest arrives.
	if !f.pollIf(ctx, true, false) {
		go f.untilFirst(ctx)
	}
	var pushRetry time.Time
	polls := 0
	for ctx.Err() == nil {
		if !time.Now().Before(pushRetry) {
			how := f.follow(ctx)
			if how == followGone || ctx.Err() != nil {
				return
			}
			if how == followDropped {
				sleepCtx(ctx, 500*time.Millisecond)
				continue
			}
			pushRetry = time.Now().Add(ScreenPushRetry)
		}
		polls++
		f.poll(ctx, polls%10 == 0)
		d := ScreenPollIdle
		if f.working != nil && f.working() {
			d = ScreenPollBusy
		}
		n3bNap(ctx, d, f.wake)
	}
}

// HistoryLines is the lines of history read when the user scrolls up past
// the screen; each time they reach the top of what was read, the next read
// asks for more (HistoryNext), up to HistoryMax.
const HistoryLines = 500

// HistoryMax is the most lines of history read.
const HistoryMax = 20000

// HistoryNext is the lines the next read asks for after one of n, 0 when
// n is the most there is.
func HistoryNext(n int) int {
	if n <= 0 {
		return HistoryLines
	}
	if n >= HistoryMax {
		return 0
	}
	return min(n*4, HistoryMax)
}

// ReadHistory reads the pane's recent lines (lines of them): in color
// first, as plain text when that has no more than shown lines (an app's
// own history, pi's, comes only as text). ok is false when there is no
// more than the screen; full is true when the read came back with all the
// lines asked for, so there may be more above them.
func (b *Backend) ReadHistory(ctx context.Context, paneID string, shown, lines int) (text string, ok, full bool) {
	count := func(s string) int { return len(strings.Split(s, "\n")) }
	// got counts the blank rows at the screen's bottom too: left out, a
	// full read looked like the end of the history.
	got := 0
	read := func(format string) (string, error) {
		s, ok, err := b.ReadPane(ctx, paneID, "recent", format, lines)
		if err != nil {
			return "", err
		}
		if !ok {
			return "", nil
		}
		got = max(got, count(s))
		return TrimTrailingBlankLines(s), nil
	}
	text, err := read("ansi")
	if err != nil {
		return "", false, false
	}
	if count(text) <= shown {
		if text, err = read("text"); err != nil {
			return "", false, false
		}
	}
	return text, count(text) > shown, got >= lines
}
