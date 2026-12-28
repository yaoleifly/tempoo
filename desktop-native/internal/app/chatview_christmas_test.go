package app

import (
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Both markers are the stocking: the tag servers ask for since 0.4.3014 and
// the arrow older ones do.
func TestChristmasMarkers(t *testing.T) {
	for in, want := range map[string][]string{
		"<span christmas>\n\nHi":          {"", "\n\nHi"},
		"<span christmas></span>Hi":       {"", "Hi"},
		"<--Christmas-->\nHi":             {"", "\nHi"},
		"<!--Christmas-->Hi":              {"", "Hi"},
		"Hi <--Christmas--> there":        {"Hi ", " there"},
		"Merry Christmas <span>x</span>!": {"Merry Christmas <span>x</span>!"},
	} {
		if got := cvChristmasSplit(in); !slices.Equal(got, want) {
			t.Errorf("%q splits into %q, want %q", in, got, want)
		}
	}
	for in, want := range map[string]bool{
		"<": true, "<span chr": true, "<--Chris": true, "<span christmas>": true,
		"": false, "<b": false, "<span christmas>\nHi": false, "Hi": false,
	} {
		if got := cvXmasPartial(in); got != want {
			t.Errorf("partial %q = %v", in, got)
		}
	}
	var m api.Message
	if err := json.Unmarshal([]byte(`{"id":"m","message":{"role":"assistant","parts":[{"type":"text","text":"<span christmas>\n\nMerry Christmas!"}]}}`), &m); err != nil {
		t.Fatal(err)
	}
	if got := n3aPlainText(&m); got != "Merry Christmas!" {
		t.Errorf("copied as %q", got)
	}

	// A bot's bubble waits for a marker still being written, and is there
	// for a finished one with no words.
	for _, tc := range []struct {
		text, state string
		want        bool
	}{{"<span chr", "streaming", false}, {"<", "done", true}, {"<span christmas>", "done", true}, {"Hi", "streaming", true}} {
		var b api.Message
		b.Message.Parts = []api.Part{{Type: "text", Text: tc.text, State: tc.state}}
		b.Message.Role = "assistant"
		if got := botIMHasBubble(&b); got != tc.want {
			t.Errorf("a bubble for %q (%s) = %v", tc.text, tc.state, got)
		}
	}
}

// Falling snow paints its flakes and leaves the window as it is: each frame
// built the whole window anew, a third of a core for as long as it snowed.
func TestSnowfallBuildsNothing(t *testing.T) {
	defer func(now func() time.Time) { cvXmasNow = now }(cvXmasNow)
	cvXmasNow = func() time.Time { return time.Date(2026, 12, 25, 12, 0, 0, 0, time.Local) }
	a, ts := botIMBenchRoom(t, 20)
	a.threads = []api.Thread{ts.data.Thread}
	a.threadsReady = true
	a.current = ts.id
	x := a.cvXmas()
	x.effect, x.muted = true, true
	x.threads[ts.id] = true
	builds, paints := 0, 0
	draw := x.drawSnow
	x.drawSnow = func(pt *ui.Painter, r ui.Rect) { paints++; draw(pt, r) }
	tt := ui.NewTester(func(c *ui.Context) { builds++; a.View(c) }, 1200, 800)
	tt.SetRefreshRate(120)
	tt.SetRendering(false)
	tt.Frame()
	tt.Advance(5 * time.Second)
	if x.nflakes == 0 {
		t.Fatal("no snow")
	}
	builds, paints = 0, 0
	was := x.flakes[0]
	tt.Advance(100 * time.Millisecond)
	if x.flakes[0] == was {
		t.Error("the flakes stand still")
	}
	tt.Advance(3900 * time.Millisecond)
	// The composer's sparkles ask for one every other second.
	if builds > 8 {
		t.Errorf("%d builds of the window in 4 s of snow", builds)
	}
	if paints < 200 || paints > 260 {
		t.Errorf("%d frames of snow in 4 s, want 60 a second", paints)
	}

	// Over: the window's next build takes the snow away, and nothing asks
	// for frames of it any more.
	x.threads[ts.id] = false
	tt.Frame()
	paints = 0
	tt.Advance(time.Second)
	if x.nflakes != 0 || paints != 0 {
		t.Errorf("%d flakes and %d paints after the snow", x.nflakes, paints)
	}
}
