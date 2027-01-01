package app

import (
	"encoding/json"
	"image/png"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// contrastOf is the WCAG contrast of two opaque colours.
func contrastOf(a, b ui.Color) float64 {
	lum := func(c ui.Color) float64 {
		f := func(v uint8) float64 {
			x := float64(v) / 0xff
			if x <= 0.04045 {
				return x / 12.92
			}
			return math.Pow((x+0.055)/1.055, 2.4)
		}
		return 0.2126*f(c.R) + 0.7152*f(c.G) + 0.0722*f(c.B)
	}
	x, y := lum(a), lum(b)
	if x < y {
		x, y = y, x
	}
	return (x + 0.05) / (y + 0.05)
}

// The mark of a finished chat can be told from the page, light and dark: at
// 70 % of sky-400 it was 1.7:1 on white (X: @nnnnnnmsl).
func TestNewsInkStandsOut(t *testing.T) {
	for _, dark := range []bool{false, true} {
		p := theme.For(dark)
		if got := contrastOf(sbNewsInk(p), p.Background); got < 3 {
			t.Errorf("dark=%v: the unread mark is %.2f:1 on the page, want 3:1 or more", dark, got)
		}
	}
}

func gtdNewsApp(t *testing.T) *App {
	t.Helper()
	now := time.Now().UTC().Format(time.RFC3339)
	a, _ := liveApp()
	a.settingsTree = map[string]any{}
	a.sidebarMode = "gtd"
	a.sbInit()
	th := func(id, title, status string) api.Thread {
		return api.Thread{ID: id, Title: title, UpdatedAt: now, Metadata: json.RawMessage(`{"gtdStatus":"` + status + `"}`)}
	}
	a.threads = []api.Thread{
		th("i1", "Weekly planning", "inbox"),
		th("i2", "Fix the hero animation", "inbox"),
		th("i3", "Release notes", "inbox"),
		th("d1", "Ship pricing page", "done"),
		th("t1", "Backup cron", "todo"),
	}
	a.current = "i1"
	a.state("i1").data = &api.ThreadWithMessages{Thread: a.threads[0]}
	return a
}

// A chat goes back to the Inbox when its reply ends, so the Inbox is open
// until the user shuts it; the other sections still start shut.
func TestGtdInboxOpenUntilShut(t *testing.T) {
	a := gtdNewsApp(t)
	a.sbGtdBuild()
	var rows []string
	for _, it := range a.sb.gtdItems {
		if it.kind == sbGKRow {
			rows = append(rows, a.threads[it.ti].ID)
		}
	}
	if got := strings.Join(rows, ","); got != "i1,i2,i3" {
		t.Fatalf("rows with nothing saved = %q, want the Inbox's", got)
	}
	a.sbGtdToggle("status-inbox")
	if a.sbGtdOpen("status-inbox") {
		t.Fatal("one click on the header did not shut the Inbox")
	}
	a.sbGtdToggle("status-inbox")
	if !a.sbGtdOpen("status-inbox") {
		t.Fatal("a second click did not open it again")
	}
}

// A shut section says that something behind it is unread, a failure first;
// not for the open chat, a chat still at work, nor while it is open.
func TestGtdShutSectionHasNews(t *testing.T) {
	a := gtdNewsApp(t)
	a.sb.gtdOpen["inbox"] = false
	news := func(sec string) string {
		a.sbGtdBuild()
		for i := range a.sb.gtdItems {
			if it := &a.sb.gtdItems[i]; it.kind == sbGKHeader && it.sec == sec {
				return a.sbGtdNews(it)
			}
		}
		t.Fatalf("no header %q", sec)
		return ""
	}
	if got := news("status-inbox"); got != "" {
		t.Fatalf("news with nothing unread: %q", got)
	}
	a.unread["i1"] = true // the open chat
	if got := news("status-inbox"); got != "" {
		t.Fatalf("the open chat counts as news: %q", got)
	}
	a.unread["i3"] = true
	if got := news("status-inbox"); got != "i3" {
		t.Fatalf("inbox news = %q, want i3", got)
	}
	if got := news("status-todo"); got != "" {
		t.Fatalf("todo news = %q", got)
	}
	a.generating["i3"] = true
	if got := news("status-inbox"); got != "" {
		t.Fatalf("a chat at work counts as news: %q", got)
	}
	delete(a.generating, "i3")
	a.sbGtdToggle("status-inbox")
	if got := news("status-inbox"); got != "" {
		t.Fatalf("an open section repeats its rows' mark: %q", got)
	}
}

// TestSbNewsShots draws the three lists with finished chats, light and dark
// (HDS_SHOTS saves them), and counts the mark's own ink in the sidebar.
func TestSbNewsShots(t *testing.T) {
	for _, mode := range []string{"simple", "gtd", "gtd-shut", "project"} {
		a := gtdNewsApp(t)
		a.sidebarMode, _, _ = strings.Cut(mode, "-")
		if mode == "gtd-shut" {
			a.sb.gtdOpen["inbox"] = false
		}
		a.unread["i2"], a.unread["d1"] = true, true
		for _, dark := range []bool{false, true} {
			tt := ui.NewTester(a.View, 1000, 700)
			tt.SetScale(2)
			tt.SetDark(dark)
			for i := 0; i < 40; i++ {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
			img := tt.Image()
			ink := sbNewsInk(theme.For(dark))
			n := 0
			for y := 0; y < img.Rect.Dy(); y++ {
				for x := 0; x < 600; x++ {
					if q := img.RGBAAt(x, y); q.R == ink.R && q.G == ink.G && q.B == ink.B {
						n++
					}
				}
			}
			if n < 60 { // a 6 px dot at 2x is about 113 pixels
				t.Errorf("%s dark=%v: %d pixels of the unread mark", mode, dark, n)
			}
			if dir := os.Getenv("HDS_SHOTS"); dir != "" {
				name := "news-" + mode
				if dark {
					name += "-dark"
				}
				f, _ := os.Create(dir + "/" + name + ".png")
				png.Encode(f, img)
				f.Close()
			}
		}
	}
}
