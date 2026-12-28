package bots

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"net/http/httptest"
	"testing"

	"github.com/yetone/alma/server-go/internal/router"
)

func TestBotPictures(t *testing.T) {
	db, dir := migratedDB(t)
	reg := NewRegistry(func() *sql.DB { return db }, dir)
	_, _ = reg.EnsureDefaultBot(context.Background(), "th_main")
	orch := NewOrchestrator(reg)
	orch.Attach(&fakeHost{db: db})
	r := router.New("")
	Register(r, RoutesDeps{Orchestrator: orch})
	do := func(method, path string, body any) *httptest.ResponseRecorder {
		raw, _ := json.Marshal(body)
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		rec := httptest.NewRecorder()
		rt := r.Lookup(req)
		if rt == nil {
			t.Fatalf("no route %s %s", method, path)
		}
		if err := rt.Handler(rec, req, raw, false); err != nil {
			t.Fatalf("%s %s: %v", method, path, err)
		}
		return rec
	}
	// A wide picture: red on the left and right, blue in the middle square.
	pic := func(seeThrough bool) string {
		img := image.NewNRGBA(image.Rect(0, 0, 1200, 400))
		for y := range 400 {
			for x := range 1200 {
				c := color.NRGBA{255, 0, 0, 255}
				if x >= 400 && x < 800 {
					c = color.NRGBA{0, 0, 255, 255}
					if seeThrough && y < 100 {
						c.A = 0
					}
				}
				img.SetNRGBA(x, y, c)
			}
		}
		var buf bytes.Buffer
		_ = png.Encode(&buf, img)
		return base64.StdEncoding.EncodeToString(buf.Bytes())
	}
	for _, c := range []struct {
		data, kind string
	}{
		{pic(false), "image/jpeg"},
		{"data:image/png;base64," + pic(true), "image/png"},
	} {
		rec := do("POST", "/api/bots/pictures", map[string]any{"data": c.data})
		var out struct{ ID string }
		_ = json.Unmarshal(rec.Body.Bytes(), &out)
		if rec.Code != 200 || !botPictureID.MatchString(out.ID) {
			t.Fatalf("saving gave %d %s", rec.Code, rec.Body)
		}
		if again := do("POST", "/api/bots/pictures", map[string]any{"data": c.data}); again.Body.String() != rec.Body.String() {
			t.Errorf("the same picture got another id: %s", again.Body)
		}
		got := do("GET", "/api/bots/pictures/"+out.ID, nil)
		if got.Code != 200 || got.Header().Get("Content-Type") != c.kind {
			t.Fatalf("reading gave %d %s", got.Code, got.Header().Get("Content-Type"))
		}
		img, _, err := image.Decode(got.Body)
		if err != nil || img.Bounds().Dx() != botPictureSize || img.Bounds().Dy() != botPictureSize {
			t.Fatalf("picture is %v, %v", img, err)
		}
		if r, _, b, a := img.At(2, 250).RGBA(); r > 0x2000 || b < 0xd000 || a != 0xffff {
			t.Errorf("not the middle square: %x %x %x", r, b, a)
		}
		// The face stays in the token for apps from before pictures.
		if IsFaceAvatar("f:cloud:happy:"+out.ID) != true {
			t.Error("the token isn't a face to an older app")
		}
	}
	for _, bad := range []string{"", "!!", base64.StdEncoding.EncodeToString([]byte("<svg/>"))} {
		if rec := do("POST", "/api/bots/pictures", map[string]any{"data": bad}); rec.Code != 400 {
			t.Errorf("%q gave %d", bad, rec.Code)
		}
	}
	for _, id := range []string{"x", "..%2Fbots-runtime.json", "00000000000000000000000000000000"} {
		if rec := do("GET", "/api/bots/pictures/"+id, nil); rec.Code != 404 {
			t.Errorf("%q gave %d", id, rec.Code)
		}
	}
}
