package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/theme"
)

const testBotPic = "0123456789abcdef0123456789abcdef"

// botPicPhoto is a wide picture, its middle square a face on blue.
func botPicPhoto(t *testing.T) string {
	img := image.NewNRGBA(image.Rect(0, 0, 900, 600))
	for y := range 600 {
		for x := range 900 {
			c := color.NRGBA{200, 60, 40, 255}
			if x >= 150 && x < 750 {
				c = color.NRGBA{40, 110, 190, 255}
			}
			if dx, dy := x-450, y-300; dx*dx+dy*dy < 200*200 {
				c = color.NRGBA{245, 215, 170, 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	file := filepath.Join(t.TempDir(), "photo.png")
	if err := os.WriteFile(file, buf.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	return file
}

func botPicsForget() {
	botPics.Lock()
	defer botPics.Unlock()
	botPics.img, botPics.loading = nil, nil
}

func TestBotPicture(t *testing.T) {
	for raw, want := range map[string]string{
		"f:cloud:happy:" + testBotPic: testBotPic,
		"f:cloud:happy":               "",
		"f:cloud:happy:../x":          "",
		"🦊":                           "",
		"":                            "",
	} {
		if got := botAvatarPicture(raw); got != want {
			t.Errorf("%q has picture %q, want %q", raw, got, want)
		}
	}
	full := "f:cloud:happy:" + testBotPic
	if spec := resolveBotAvatar(&full, "x"); spec.token() != full || !spec.isFace() {
		t.Errorf("the token came back as %q", spec.token())
	}

	// Picked in the editor, a picture goes to the server as a square, shows
	// at once and is saved with the face it stands on.
	botPicsForget()
	t.Cleanup(botPicsForget)
	photo := botPicPhoto(t)
	botPicPickHook = func() string { return photo }
	t.Cleanup(func() { botPicPickHook = nil })
	s := &slowBots{pass: make(chan struct{}), soul: "# Writer", bots: []map[string]any{
		{"id": "alma", "slug": "alma", "name": "Alma", "color": "#1f1f23", "isDefault": true, "enabled": true},
		{"id": "writer", "slug": "writer", "name": "Writer", "color": "#ec4899", "enabled": true, "avatar": "f:cloud:happy"},
	}}
	var mu sync.Mutex
	var sent []byte
	reads := 0
	sh := newSettingsHarnessWith(t, "bots", 2400, func(w http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		defer mu.Unlock()
		switch r.Method + " " + r.URL.Path {
		case "POST /api/bots/pictures":
			var in struct{ Data string }
			_ = json.NewDecoder(r.Body).Decode(&in)
			sent, _ = base64.StdEncoding.DecodeString(in.Data)
			_ = json.NewEncoder(w).Encode(map[string]any{"id": testBotPic})
			return true
		case "GET /api/bots/pictures/" + testBotPic:
			reads++
			_, _ = w.Write(sent)
			return true
		}
		return s.serve(w, r)
	})
	st := pageState[botsSettingsState](&sh.a.sw, "bots")
	st.selectedBotID = "writer"
	sh.until(t, "the editor", func() bool { return st.loadedBotID == "writer" && !st.soulLoading && !sh.a.bots.loading })
	sh.click(t, "Change")
	sh.frames(2)
	sh.click(t, "Picture")
	sh.until(t, "the picture", func() bool { return st.editAvatar == full })
	mu.Lock()
	img, _, err := image.Decode(bytes.NewReader(sent))
	mu.Unlock()
	if err != nil || img.Bounds().Dx() != botPicSize || img.Bounds().Dy() != botPicSize {
		t.Fatalf("sent %v, %v", img, err)
	}
	if r, _, b, _ := img.At(3, 160).RGBA(); r > b {
		t.Error("what was sent isn't the middle square")
	}
	if got, _ := botPicture(testBotPic); got == nil || reads != 0 {
		t.Errorf("the picture isn't here after picking it (%d reads)", reads)
	}
	if _, ok := sh.tt.Find("Cloud"); ok {
		t.Error("the shapes still show under a picture")
	}
	write := func(name string, tt *ui.Tester) {
		if dir := os.Getenv("ALMA_BOT_SHOTS"); dir != "" {
			f, err := os.Create(filepath.Join(dir, name+".png"))
			if err != nil {
				t.Fatal(err)
			}
			defer f.Close()
			_ = png.Encode(f, tt.Image())
		}
	}
	sh.frames(20)
	write("bot-picture-editor", sh.tt)
	sh.click(t, "Save profile")
	sh.until(t, "the save", func() bool { return !st.busy && st.msg != "" })
	if s.puts[0]["avatar"] != full {
		t.Errorf("saved avatar %v", s.puts[0]["avatar"])
	}
	// Back to the face, and to the picture again without picking.
	sh.click(t, "Geometric")
	sh.frames(2)
	if st.editAvatar != "f:cloud:happy" {
		t.Errorf("the face is %q", st.editAvatar)
	}
	botPicPickHook = func() string { t.Error("asked for a file"); return "" }
	sh.click(t, "Picture")
	sh.frames(2)
	if st.editAvatar != full {
		t.Errorf("the picture is %q", st.editAvatar)
	}

	// Another window has only the list: it reads the picture, once.
	botPicsForget()
	sh.a.bots.picAsked = nil
	sh.a.botsChanged()
	sh.until(t, "the read picture", func() bool { got, _ := botPicture(testBotPic); return got != nil })
	sh.frames(20)
	mu.Lock()
	if reads != 1 {
		t.Errorf("%d reads", reads)
	}
	mu.Unlock()

	// Every mood, at the sizes in use.
	for _, dark := range []bool{false, true} {
		p := theme.Light()
		if dark {
			p = theme.Dark()
		}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Row(c).FillWidth().FillHeight().Padding(16).Gap(14).Background(p.Background).Children(func() {
				for i, size := range []float32{16, 18, 24, 30, 40} {
					for m := botMoodIdle; m <= botMoodSleep; m++ {
						botAvatarLive(c.Key(string(rune('a'+i))+string(rune('a'+int(m)))), p, &full, "#ec4899", "w", size, m, "t", false)
					}
				}
			})
		}, 1100, 72)
		tt.SetScale(2)
		tt.SetDark(dark)
		for range 30 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
		write("bot-picture-moods-"+map[bool]string{false: "light", true: "dark"}[dark], tt)
	}
}
