package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// livePicture is a frame message with a w×h picture, step's: what a screen,
// a simulator and a browser's page all send.
func livePicture(w, h, step int) map[string]any {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	for i := range w * h {
		x, y := i%w, i/w
		img.SetRGBA(x, y, color.RGBA{uint8(40 * step), uint8(255 * x / w), uint8(255 * y / h), 255})
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return map[string]any{"type": "frame", "data": base64.StdEncoding.EncodeToString(b.Bytes())}
}

// TestHdtPicturePaintedNew: a new picture of another computer's screen, of a
// simulator or of a browser's page is painted without building the window,
// and looks as one built anew does; the window is built anew when something
// is said about it, and when the picture is of another size.
func TestHdtPicturePaintedNew(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	theme.RegisterFonts()
	for _, k := range []struct {
		name, path string
		first      map[string]any
		say        map[string]any
	}{
		{"screen", "/ws/screen", map[string]any{"type": "status", "bound": true, "width": 320, "height": 200},
			map[string]any{"type": "status", "bound": true, "width": 320, "height": 200, "window": map[string]any{"id": 7, "title": "A window"}}},
		{"simulator", "/ws/simulator/", map[string]any{"type": "status", "state": "live", "name": "A phone"},
			map[string]any{"type": "viewport", "width": 300, "height": 200}},
		{"browser", "/ws/chrome", map[string]any{"type": "status", "bound": true, "url": "https://example.com/", "title": "A page"},
			map[string]any{"type": "page", "url": "https://example.com/", "title": "Another page", "loading": true}},
	} {
		t.Run(k.name, func(t *testing.T) {
			next := make(chan map[string]any, 16)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if !strings.HasPrefix(r.URL.Path, k.path) {
					w.Header().Set("Content-Type", "application/json")
					_, _ = w.Write([]byte(`{}`))
					return
				}
				c, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				defer c.CloseNow()
				gone := make(chan struct{})
				go func() {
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
						b, _ := json.Marshal(m)
						if c.Write(r.Context(), websocket.MessageText, b) != nil {
							return
						}
					case <-gone:
						return
					}
				}
			}))
			defer srv.Close()

			posted := make(chan func(), 1024)
			a := &App{themeSetting: "light", post: func(fn func()) { posted <- fn }}
			b := &herdr.Backend{HostID: "other", Base: srv.URL}
			pane := &hdtPane{HostID: "other", HostName: "Another Mac", ID: "p1", Remote: true, Backend: b}
			builds := 0
			tt := ui.NewTester(func(c *ui.Context) {
				builds++
				pal := a.palette(c)
				ui.Column(c).Fill().Background(pal.Background).TextColor(pal.Foreground).Children(func() {
					switch k.name {
					case "screen":
						a.hdtRemoteScreen(c, pal, pane, nil)
					case "simulator":
						a.hdtSimScreen(c, pal, a.hdtSimFor(b, "phone", false), "Another Mac", "A phone", false)
					case "browser":
						a.hdtRemoteBrowser(c, pal, pane, 1, nil)
					}
				})
			}, 800, 520)
			tt.SetScale(2)
			tt.Frame()
			var pic *hdtPicture
			var said func() any
			var size func() [2]float32
			var seq func() uint64
			switch s := a.hdt(); k.name {
			case "screen":
				st := s.remotes["other"]
				pic, said, size, seq = &st.pic, st.said, func() [2]float32 { return [2]float32{st.imgW, st.imgH} }, func() uint64 { return st.live.State().StillSeq }
			case "simulator":
				for _, st := range s.sims {
					pic, said, size, seq = &st.pic, st.said, func() [2]float32 { return [2]float32{st.imgW, st.imgH} }, func() uint64 { return st.live.State().StillSeq }
				}
			case "browser":
				st := s.browsers["other"]
				pic, said, size, seq = &st.pic, st.said, func() [2]float32 { return [2]float32{st.imgW, st.imgH} }, func() uint64 { return st.live.State().StillSeq }
			}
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
			await := func(what string, ok func() bool) {
				t.Helper()
				for end := time.Now().Add(20 * time.Second); !ok(); time.Sleep(2 * time.Millisecond) {
					if time.Now().After(end) {
						t.Fatalf("%s never came", what)
					}
				}
			}
			send := func(what string, m map[string]any) {
				t.Helper()
				n, was := seq(), said()
				next <- m
				await(what, func() bool {
					if m["type"] == "frame" {
						return seq() != n
					}
					return fmt.Sprint(said()) != fmt.Sprint(was)
				})
			}

			send("the status", k.first)
			settle(100 * time.Millisecond)
			if pic.said != nil {
				t.Error("a view without a picture says it has one")
			}
			send("the first picture", livePicture(320, 200, 0))
			settle(200 * time.Millisecond)
			tt.Advance(2 * time.Second) // what faded in is there
			if pic.said == nil {
				t.Fatal("the picture was not built")
			}
			for i := range 3 {
				before := tt.Image()
				send("another picture", livePicture(320, 200, i+1))
				n := builds
				if !pic.paintNew(said()) {
					t.Fatalf("picture %d: not painted alone", i+1)
				}
				tt.Advance(17 * time.Millisecond)
				if builds != n {
					t.Errorf("picture %d: built %d times", i+1, builds-n)
				}
				got := tt.Image()
				if bytes.Equal(got.Pix, before.Pix) {
					t.Errorf("picture %d does not show", i+1)
				}
				settle(50 * time.Millisecond)
				if want := tt.Image(); !bytes.Equal(got.Pix, want.Pix) {
					t.Errorf("picture %d: painted alone it looks unlike the window built anew, in %v", i+1, unlike(got, want))
				}
			}

			send("what is said", k.say)
			if pic.paintNew(said()) {
				t.Error("something else changed, and the window is not built anew")
			}
			settle(100 * time.Millisecond)

			// Of another size: painted once where the last was, then built.
			for len(posted) > 0 {
				(<-posted)()
			}
			send("a taller picture", livePicture(200, 320, 1))
			for len(posted) > 0 { // what the feed posts without a window
				(<-posted)()
			}
			if !pic.paintNew(said()) {
				t.Fatal("a taller picture: not painted")
			}
			tt.Advance(17 * time.Millisecond)
			if size() != [2]float32{200, 320} {
				t.Fatalf("the taller picture was not taken: %v", size())
			}
			if len(posted) == 0 {
				t.Error("a picture of another size did not have the window built anew")
			}
		})
	}
}

// unlike is where two pictures of one size differ.
func unlike(a, b *image.RGBA) (in image.Rectangle) {
	for y := range a.Rect.Dy() {
		for x := range a.Rect.Dx() {
			if a.RGBAAt(x, y) != b.RGBAAt(x, y) {
				in = in.Union(image.Rect(x, y, x+1, y+1))
			}
		}
	}
	return in
}
