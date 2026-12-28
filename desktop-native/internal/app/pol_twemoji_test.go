package app

// Message emoji draw as Twemoji again (they had been the system's since
// the native rewrite): the scan finds the sequences twemoji.parse does and
// names their files as it does, and a message lays them out as objects
// that copy, select and read as the emoji they stand for.

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestPolTwFind(t *testing.T) {
	for _, c := range []struct {
		in, emoji, key string // emoji "" when none is found
	}{
		{"😀", "😀", "1f600"},
		{"hi 👋 there", "👋", "1f44b"},
		{"❤️", "❤️", "2764"},
		{"👍🏽", "👍🏽", "1f44d-1f3fd"},
		{"👩‍💻", "👩‍💻", "1f469-200d-1f4bb"},
		{"👩🏽‍💻!", "👩🏽‍💻", "1f469-1f3fd-200d-1f4bb"},
		{"👨‍👩‍👧‍👦", "👨‍👩‍👧‍👦", "1f468-200d-1f469-200d-1f467-200d-1f466"},
		{"🏳️‍🌈", "🏳️‍🌈", "1f3f3-200d-1f308"},
		{"🏳‍🌈", "🏳‍🌈", "1f3f3-200d-1f308"}, // its U+FE0F left out
		{"🏴‍☠️", "🏴‍☠️", "1f3f4-200d-2620"},
		{"👁️‍🗨️", "👁️‍🗨️", "1f441-200d-1f5e8"},
		{"🇺🇸 and 🇯🇵", "🇺🇸", "1f1fa-1f1f8"},
		{"🏴\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F", "🏴\U000E0067\U000E0062\U000E0065\U000E006E\U000E0067\U000E007F", "1f3f4-e0067-e0062-e0065-e006e-e0067-e007f"},
		{"press 1️⃣", "1️⃣", "31-20e3"},
		{"#️⃣", "#️⃣", "23-20e3"},
		{"*⃣", "*⃣", "2a-20e3"},
		{"©️", "©️", "a9"},
		{"😀🏽", "😀", "1f600"},                              // no tone for it: the emoji alone
		{"😀‍😀", "😀", "1f600"},                             // a sequence Twemoji lacks: its longest prefix
		{"🧑‍🧑‍🧒", "🧑‍🧑‍🧒", "1f9d1-200d-1f9d1-200d-1f9d2"}, // Emoji 15.1, in jdecked's set
		{"© 2026 ®", "", ""},                              // text unless asked for as emoji
		{"☺︎ text ❤︎", "", ""},                            // U+FE0E: text presentation
		{"a 12 #3 *", "", ""},
		{"plain ASCII", "", ""},
		{"你好，世界。こんにちは", "", ""},
		{"", "", ""},
	} {
		start, end, svg, ok := polTwFind(c.in)
		if c.emoji == "" {
			if ok {
				t.Errorf("%q: found %q, want none", c.in, c.in[start:end])
			}
			continue
		}
		if !ok || svg == nil {
			t.Errorf("%q: no emoji, want %q", c.in, c.emoji)
			continue
		}
		if got := c.in[start:end]; got != c.emoji {
			t.Errorf("%q: found %q, want %q", c.in, got, c.emoji)
		}
		if got := polTwKey(c.in[start:end]); got != c.key {
			t.Errorf("%q: key %s, want %s", c.in, got, c.key)
		}
	}
}

// Every file's first code point gets past the scan's cheap reject.
func TestPolTwStartsCovered(t *testing.T) {
	polTwOnce.Do(func() { polTwLoad(polTwArchive()) })
	if len(polTwIndex) < 4000 {
		t.Fatalf("index holds %d files", len(polTwIndex))
	}
	for key := range polTwIndex {
		first, _, _ := strings.Cut(key, "-")
		var r rune
		for _, h := range first {
			r = r*16 + rune(strings.IndexRune("0123456789abcdef", h))
		}
		if r < 0x80 || r >= 0xe000 && r <= 0xf8ff {
			continue // a keycap's ASCII, or private use
		}
		if !polTwStart(r) {
			t.Errorf("%s: its first code point %x does not start a sequence", key, r)
		}
	}
}

func BenchmarkPolTwFindPlain(b *testing.B) {
	s := strings.Repeat("The quick brown fox jumps over the lazy dog. 敏捷的棕色狐狸跳过了懒狗。", 20)
	for b.Loop() {
		polTwFind(s)
	}
}

const twReply = "# Release 🎉\n\nShip it 🚀 now 👍🏽, the 🇯🇵 build too.\n\n" +
	"- tests ✅ pass\n- 👩‍💻 reviewed, 1️⃣ note\n\n🎉🚀✨\n\n`inline 😀 code` stays text."

// twApp is a thread with a user message and a reply holding emoji.
func twApp(t *testing.T) (*App, *threadState) {
	t.Helper()
	a, ts := liveApp()
	d0, d1 := 0, 1
	ts.data.Messages = []api.Message{
		{ID: "u1", ThreadID: "t1", Message: api.UIMessage{ID: "u1", Role: "user", Parts: []api.Part{
			narrowPart(t, map[string]any{"type": "text", "text": "Hi 👋 does 🏳️‍🌈 work?"}),
		}}, Metadata: api.Meta{Depth: &d0}},
		{ID: "a1", ThreadID: "t1", Message: api.UIMessage{ID: "a1", Role: "assistant", Parts: []api.Part{
			narrowPart(t, map[string]any{"type": "text", "state": "done", "text": twReply}),
		}}, Metadata: api.Meta{Depth: &d1}},
	}
	return a, ts
}

func TestMessageEmojiTwemoji(t *testing.T) {
	a, _ := twApp(t)
	var sel ui.TextSelection
	tt := ui.NewTester(func(c *ui.Context) {
		a.View(c)
		sel, _ = c.TextSelection()
	}, 1100, 900)
	for range 4 {
		tt.Frame()
		tt.Advance(400 * time.Millisecond)
	}
	// The paragraphs read (and announce) as their text, emoji and all.
	for _, s := range []string{"Ship it 🚀 now 👍🏽, the 🇯🇵 build too.", "Release 🎉", "🎉🚀✨", "Hi 👋 does 🏳️‍🌈 work?"} {
		if !tt.HasText(s) {
			t.Errorf("no text %q: %q", s, tt.Texts())
		}
	}
	// Select the reply's paragraph and copy it.
	r, ok := tt.Find("Ship it 🚀 now 👍🏽, the 🇯🇵 build too.")
	if !ok {
		t.Fatal("reply paragraph not shown")
	}
	tt.Press(r.X+1, r.Y+r.H/2)
	tt.Move(r.X+r.W/2, r.Y+r.H/2)
	tt.Move(r.X+r.W-1, r.Y+r.H/2)
	tt.Release(r.X+r.W-1, r.Y+r.H/2)
	tt.Frame()
	tt.Frame()
	if len(sel.Parts) == 0 {
		t.Fatal("dragging over the paragraph selected nothing")
	}
	// The emoji are laid out as objects…
	objects := 0
	var parts []string
	for _, p := range sel.Parts {
		objects += strings.Count(p.Text, "\uFFFC")
		parts = append(parts, msgSelPartText(p))
	}
	if objects < 3 {
		t.Errorf("paragraph lays out %d objects, want the 3 emoji: %+v", objects, sel.Parts)
	}
	// …which the selection toolbar's text and the clipboard give back.
	if got := strings.Join(parts, ""); !strings.Contains(got, "🚀 now 👍🏽, the 🇯🇵 build") || strings.ContainsRune(got, '\uFFFC') {
		t.Errorf("selected text %q", got)
	}
	tt.Key(ui.Super, ui.KeyC)
	tt.Frame()
	if got := tt.Clipboard(); !strings.Contains(got, "🚀 now 👍🏽, the 🇯🇵 build") || strings.ContainsRune(got, '\uFFFC') {
		t.Errorf("copied %q", got)
	}
}

// TestTwemojiShots writes the thread in light and dark to $TWEMOJI_SHOTS.
func TestTwemojiShots(t *testing.T) {
	dir := os.Getenv("TWEMOJI_SHOTS")
	if dir == "" {
		t.Skip("TWEMOJI_SHOTS not set")
	}
	for _, dark := range []bool{false, true} {
		a, _ := twApp(t)
		tt := ui.NewTester(a.View, 1100, 760)
		tt.SetScale(2)
		tt.SetDark(dark)
		for range 5 {
			tt.Frame()
			tt.Advance(500 * time.Millisecond)
		}
		name := "light"
		if dark {
			name = "dark"
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "twemoji-"+name+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		a.Close()
	}
}
