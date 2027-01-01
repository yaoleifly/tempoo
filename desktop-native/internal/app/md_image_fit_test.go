package app

import (
	"bytes"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// A screenshot the reply shows in its Markdown (![](…)) is scaled into the
// conversation column: a 2400×1200 one ran out past the column to the
// window's edge (Discord: xiaoyumuxi).
func TestMarkdownImageFitsColumn(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"own paragraph", "**2. 分支跟踪与推送目标总览**\n\n![shot](%s)\n\nafter"},
		{"within text", "see ![shot](%s) here\n\nafter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a, ts := liveApp()
			a.sidebarShown = true
			img := image.NewRGBA(image.Rect(0, 0, 2400, 1200))
			for y := 0; y < 1200; y++ {
				for x := 0; x < 2400; x++ {
					img.Set(x, y, color.RGBA{10, 80, 200, 255})
				}
			}
			var pb bytes.Buffer
			if err := png.Encode(&pb, img); err != nil {
				t.Fatal(err)
			}
			u := "/Users/x/shots/branch-tracking.png"
			src, err := ui.DecodeImage(pb.Bytes())
			if err != nil {
				t.Fatal(err)
			}
			a.msgState().media.pics = map[string]*cvTeamPic{u: {src: src, data: pb.Bytes()}}
			d0, d1 := 0, 1
			text := fmt.Sprintf(tc.text, u)
			ts.data.Messages = []api.Message{
				{ID: "u1", ThreadID: "t1", Message: api.UIMessage{ID: "u1", Role: "user", Parts: []api.Part{
					narrowPart(t, map[string]any{"type": "text", "text": "look"}),
				}}, Metadata: api.Meta{Depth: &d0}},
				{ID: "a1", ThreadID: "t1", Message: api.UIMessage{ID: "a1", Role: "assistant", Parts: []api.Part{
					narrowPart(t, map[string]any{"type": "text", "state": "done", "text": text}),
				}}, Metadata: api.Meta{Depth: &d1}},
			}
			for _, w := range []int{1500, 900} {
				tt := ui.NewTester(a.View, w, 1000)
				narrowSettle(tt)
				narrowSettle(tt)
				send := narrowFind(t, tt, "Send message")
				right := send.X + send.W
				pic := image.Rectangle{}
				im := tt.Image()
				b := im.Bounds()
				for y := b.Min.Y; y < b.Max.Y; y++ {
					for x := b.Min.X; x < b.Max.X; x++ {
						c := im.RGBAAt(x, y)
						if c.R < 30 && c.G > 70 && c.G < 90 && c.B > 190 && c.B < 210 {
							pic = pic.Union(image.Rect(x, y, x+1, y+1))
						}
					}
				}
				if pic.Empty() {
					t.Fatalf("w=%d: picture not on screen; texts %q", w, tt.Texts())
				}
				t.Logf("w=%d: picture %v, column right edge %.0f", w, pic, right)
				if float32(pic.Max.X) > right+1 {
					t.Errorf("w=%d: picture %v runs past the column (right edge %.0f)", w, pic, right)
				}
			}
		})
	}
}
