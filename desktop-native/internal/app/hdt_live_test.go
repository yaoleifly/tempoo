package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// liveScreen is a screen a pane's program drew.
type liveScreen struct {
	rows   []string
	cols   int
	cursor [2]int
	hidden bool
	mouse  bool
}

func (s liveScreen) with(row int, text string) liveScreen {
	s.rows = slices.Clone(s.rows)
	s.rows[row] = text
	return s
}

// A new screen whose rows alone changed is painted without building the
// window, as a program's spinner turns ten times a second and more, and
// looks as the window built anew does; one that changed more than that is
// left to a build (postmortem 649).
func TestHdtScreenPaintedNew(t *testing.T) {
	next := make(chan string, 8)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/ws/herdr/screen" {
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"result":{}}`))
			return
		}
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		gone := make(chan struct{})
		go func() { // the view's sizes
			defer close(gone)
			for {
				if _, _, err := c.Read(r.Context()); err != nil {
					return
				}
			}
		}()
		for {
			select {
			case m := <-next:
				if c.Write(r.Context(), websocket.MessageText, []byte(m)) != nil {
					return
				}
			case <-gone:
				return
			}
		}
	}))
	defer srv.Close()

	pane := &hdtPane{HostID: herdr.LocalHostID, HostName: "This Mac", ID: "p1", AgentStatus: "idle", Backend: &herdr.Backend{HostID: herdr.LocalHostID, Base: srv.URL}}
	builds := 0
	theme.RegisterFonts()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	posted := make(chan func(), 1024)
	a := &App{themeSetting: "light", post: func(fn func()) { posted <- fn }}
	tt := ui.NewTester(func(c *ui.Context) {
		builds++
		pal := a.palette(c)
		ui.Column(c).Fill().Background(pal.Background).TextColor(pal.Foreground).Children(func() { a.hdtScreen(c, pal, pane) })
	}, 800, 420)
	tt.SetScale(2)
	settle := func(d time.Duration) {
		for end := time.Now().Add(d); time.Now().Before(end); {
			select {
			case fn := <-posted:
				fn()
			case <-time.After(5 * time.Millisecond):
				tt.Advance(16 * time.Millisecond)
			}
		}
		tt.Frame()
	}

	seq := 0
	show := func(name string, s liveScreen) *hdtScreenState {
		t.Helper()
		seq++
		read := map[string]any{"text": strings.Join(s.rows, "\n")}
		if s.mouse {
			read["mouse"] = map[string]any{"tracking": "drag", "sgr": true}
		}
		m := map[string]any{"type": "screen", "seq": seq, "cols": s.cols, "rows": 16, "read": read,
			"cursor": map[string]any{"row": s.cursor[0], "col": s.cursor[1], "visible": !s.hidden}}
		b, _ := json.Marshal(m)
		ver, st := uint64(0), a.hdt().screens[pane.HostID+"|"+pane.ID]
		if st != nil {
			ver = st.feed.State().Version
		}
		next <- string(b)
		for end := time.Now().Add(10 * time.Second); ; time.Sleep(time.Millisecond) {
			if st = a.hdt().screens[pane.HostID+"|"+pane.ID]; st != nil && st.feed.State().Version > ver {
				return st
			}
			if time.Now().After(end) {
				t.Fatalf("%s never came", name)
			}
			if st == nil {
				tt.Frame()
			}
		}
	}

	base := liveScreen{cols: 70, cursor: [2]int{14, 2}}
	for i := range 16 {
		base.rows = append(base.rows, fmt.Sprintf("\x1b[38;2;%d;90;120m%2d\x1b[0m the agent reads a file — 你好 and answers", 90+i*9, i))
	}
	base.rows[14] = "> "
	spin := func(s liveScreen, i int) liveScreen {
		return s.with(12, fmt.Sprintf("\x1b[38;2;200;120;60m%c Working...\x1b[0m (%ds)", []rune("⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏")[i%10], i))
	}
	const painted = "\x1b[48;2;20;24;40m\x1b[38;2;220;220;230m"
	dark := base
	dark.rows = slices.Clone(base.rows)
	for i := range dark.rows {
		dark.rows[i] = painted + fmt.Sprintf("%-70s", fmt.Sprintf("row %d", i)) + "\x1b[0m"
	}
	more := base
	more.rows = append(slices.Clone(base.rows), "one more")
	wide := base
	wide.cols = 90
	moved := spin(base, 9)
	moved.cursor = [2]int{14, 5}
	moused := spin(base, 3)
	moused.mouse = true

	st := show("the first screen", base)
	settle(300 * time.Millisecond)
	for _, focused := range []bool{false, true} {
		if focused {
			tt.ClickAt(200, 200)
			settle(200 * time.Millisecond)
			if !st.focused {
				t.Fatal("a click did not focus the terminal")
			}
		}
		for _, k := range []struct {
			name string
			s    liveScreen
			live bool
		}{
			{"a spinner", spin(base, 1), true},
			{"its next step", spin(base, 2), true},
			{"another row", spin(base, 2).with(3, "\x1b[1mbold\x1b[0m and \x1b[7mreversed\x1b[0m"), true},
			{"the mouse asked for", moused, false},
			{"the mouse let go", spin(base, 4), false},
			{"the cursor elsewhere", moved, !focused},
			{"the cursor back", spin(base, 5), !focused},
			{"a painted background", dark, true},
			{"none again", spin(base, 6), true},
			{"a row more", more, false},
			{"a row less", spin(base, 7), false},
			{"a wider pane", wide, false},
			{"the pane as it was", spin(base, 8), false},
		} {
			name := fmt.Sprintf("%s (focused %v)", k.name, focused)
			show(name, k.s)
			n := builds
			if got := st.paintNew(); got != k.live {
				t.Errorf("%s: painted without a build %v, want %v", name, got, k.live)
			}
			if k.live {
				tt.Advance(17 * time.Millisecond)
				if builds != n {
					t.Errorf("%s: built %d times", name, builds-n)
				}
				live := bytes.Clone(tt.Image().Pix)
				tt.Frame()
				if !bytes.Equal(live, tt.Image().Pix) {
					t.Errorf("%s: painted alone it looks other than built anew", name)
				}
			}
			settle(30 * time.Millisecond)
		}
	}

	// The history shown is not the feed's screen.
	st.history = new(string)
	*st.history = "older\n" + strings.Join(base.rows, "\n")
	st.pinned = false
	tt.Frame()
	show("a screen under the history", spin(base, 9))
	if st.paintNew() {
		t.Error("painted a new screen over the history")
	}
}
