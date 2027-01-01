package app

import (
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A picture chosen for Alma stands on her card, and her own face where it
// can't be had (X: @LockUrLep, #387).
func TestSidebarPersonalPicture(t *testing.T) {
	photo, err := os.ReadFile(botPicPhoto(t))
	if err != nil {
		t.Fatal(err)
	}
	gone := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if gone || r.URL.Path != "/api/bots/pictures/"+testBotPic {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write(photo)
	}))
	defer srv.Close()
	draw := func(avatar string) (ui.Color, bool) {
		botPicsForget()
		t.Cleanup(botPicsForget)
		a, _ := liveApp()
		q := make(chan func(), 64)
		a.post = func(f func()) { q <- f }
		a.client = api.NewClient(srv.URL)
		a.threads = append(a.threads, api.Thread{ID: "main", Title: "Alma", UpdatedAt: time.Now().UTC().Format(time.RFC3339)})
		a.sidebarShown = true
		a.sb.pers = sbPersonal{id: "main", asked: true}
		a.bots.bots = []api.BotProfile{{ID: "alma", Slug: "alma", Name: "Alma", IsDefault: true, Enabled: true, Avatar: &avatar}}
		a.sbTouch()
		tt := ui.NewTester(a.View, 1200, 800)
		tt.Frame()
		for end := time.Now().Add(5 * time.Second); botAvatarPicture(avatar) != "" && time.Now().Before(end); tt.Frame() {
			select {
			case f := <-q:
				f()
				tt.Invalidate()
			case <-time.After(20 * time.Millisecond):
			}
			if _, coming := botPicture(testBotPic); !coming {
				break
			}
		}
		for range 4 {
			tt.Invalidate()
			tt.Frame()
		}
		name := "own-picture"
		if botAvatarPicture(avatar) == "" {
			name = "own-face"
		}
		if gone {
			name += "-gone"
		}
		permShot(t, tt, name)
		card, ok := tt.Find("Alma")
		if !ok {
			t.Fatal("no Alma card")
		}
		img := tt.Image()
		k := float32(img.Bounds().Dx()) / 1200
		r, g, b, _ := img.At(int((card.X+card.W/2)*k), int((card.Y+card.H/2)*k)).RGBA()
		at := ui.RGB(uint8(r>>8), uint8(g>>8), uint8(b>>8))
		img0, _ := botPicture(testBotPic)
		return at, img0 != nil
	}
	colorNear := func(a, b ui.Color, by int) bool {
		off := func(x, y uint8) bool { return max(int(x)-int(y), int(y)-int(x)) <= by }
		return off(a.R, b.R) && off(a.G, b.G) && off(a.B, b.B)
	}
	skin := ui.RGB(245, 215, 170) // the middle of botPicPhoto
	if at, here := draw("f:pebble:calm:" + testBotPic); !here || !colorNear(at, skin, 12) {
		t.Errorf("the card's middle is %v, not her picture's (%v)", at, here)
	}
	if at, _ := draw("f:pebble:calm"); colorNear(at, skin, 12) {
		t.Error("a picture without one chosen")
	}
	gone = true
	if at, here := draw("f:pebble:calm:" + testBotPic); here || colorNear(at, skin, 12) {
		t.Error("a picture that can't be had is drawn")
	}
	disc := mascotDisc(theme.For(false))
	if at, _ := draw("f:pebble:calm:" + testBotPic); colorNear(at, disc, 2) {
		t.Error("an empty disc where the picture can't be had")
	}
}
