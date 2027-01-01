package app

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The narrow-window report (Windows 11, 0.4.496): at 820px with the sidebar
// and the dock open, the dock was pushed past the window's right edge, the
// composer's model label was cut off instead of truncated, and a 1024px
// image was cropped by the conversation column instead of scaled into it.

const narrowModel = "Deepseek-V4.1-Flash · WorkBuddy AI"

func narrowPart(t *testing.T, m map[string]any) api.Part {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var p api.Part
	if err := json.Unmarshal(b, &p); err != nil {
		t.Fatal(err)
	}
	return p
}

// narrowTester renders a thread holding a 1024x300 image the user sent and
// the same image from a tool, at width w with the sidebar shown and the dock
// open or closed.
func narrowTester(t *testing.T, w int, dock bool) *ui.Tester {
	t.Helper()
	_, tt := narrowApp(t, w, dock)
	return tt
}

// narrowApp is narrowTester with its app.
func narrowApp(t *testing.T, w int, dock bool) (*App, *ui.Tester) {
	t.Helper()
	a, ts := liveApp()
	a.sidebarShown = true
	s := a.artS()
	s.open, s.contentVisible, s.lastCurrent = dock, dock, "t1"
	a.cmp.models = []api.CmpModel{{ProviderID: "wb", ProviderName: "WorkBuddy AI", ProviderType: "openai", ID: "ds", Name: narrowModel,
		Capabilities: api.CmpCaps{FunctionCalling: true, Reasoning: true}}}
	ts.data.Model = "wb:ds"

	img := image.NewRGBA(image.Rect(0, 0, 1024, 300))
	for y := 0; y < 300; y++ {
		for x := 0; x < 1024; x++ {
			img.Set(x, y, color.RGBA{uint8(x / 4), 80, 200, 255})
		}
	}
	var pb bytes.Buffer
	if err := png.Encode(&pb, img); err != nil {
		t.Fatal(err)
	}
	b64 := base64.StdEncoding.EncodeToString(pb.Bytes())
	u := "data:image/png;base64," + b64
	src, err := ui.DecodeImage(pb.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	a.msgState().media.pics = map[string]*cvTeamPic{u: {src: src, data: pb.Bytes()}}
	d0, d1 := 0, 1
	ts.data.Messages = []api.Message{
		{ID: "u1", ThreadID: "t1", Message: api.UIMessage{ID: "u1", Role: "user", Parts: []api.Part{
			narrowPart(t, map[string]any{"type": "file", "mediaType": "image/png", "url": u, "filename": "shot.png"}),
			narrowPart(t, map[string]any{"type": "text", "text": "look"}),
		}}, Metadata: api.Meta{Depth: &d0}},
		{ID: "a1", ThreadID: "t1", Message: api.UIMessage{ID: "a1", Role: "assistant", Parts: []api.Part{
			narrowPart(t, map[string]any{"type": "tool-generate_image", "toolCallId": "c1", "state": "output-available",
				"input":  map[string]any{"prompt": "x"},
				"output": map[string]any{"image_base64": b64, "mime_type": "image/png"}}),
			narrowPart(t, map[string]any{"type": "text", "state": "done", "text": "done"}),
		}}, Metadata: api.Meta{Depth: &d1}},
	}
	tt := ui.NewTester(a.View, w, 900)
	for i := 0; i < 5; i++ {
		tt.Frame()
		tt.Advance(500e6)
	}
	tt.Frame()
	return a, tt
}

func narrowFind(t *testing.T, tt *ui.Tester, s string) ui.Rect {
	t.Helper()
	r, ok := tt.Find(s)
	if !ok {
		t.Fatalf("%q not rendered; texts: %q", s, tt.Texts())
	}
	return r
}

func TestNarrowWindowDockStaysInWindow(t *testing.T) {
	tt := narrowTester(t, 820, true)
	if r := narrowFind(t, tt, "Close"); r.X+r.W > 820 {
		t.Errorf("dock's Close button at %+v, past the 820px window", r)
	}
	if r := narrowFind(t, tt, "Send message"); r.W <= 0 || r.X+r.W > 820 {
		t.Errorf("Send Message at %+v, not inside the 820px window", r)
	}
	// With the sidebar stepped aside (sidebar_narrow.go) the model button
	// is whole inside the window; its label, if the toolbar shows it, ends
	// inside the button.
	btn := narrowFind(t, tt, "Model: "+narrowModel)
	if btn.W < 20 || btn.X+btn.W > 820 {
		t.Errorf("model button at %+v, not whole inside the window", btn)
	}
	if lbl, ok := tt.Find(narrowModel); ok && lbl.X+lbl.W > btn.X+btn.W {
		t.Errorf("model label %+v runs past its button %+v", lbl, btn)
	}
}

// A toolbar just wide enough to show the label but not all of it: the label
// ends in an ellipsis and the chevron after it stays inside the button.
func TestNarrowToolbarModelLabelTruncates(t *testing.T) {
	tt := narrowTester(t, 1180, true)
	btn := narrowFind(t, tt, "Model: "+narrowModel)
	lbl := narrowFind(t, tt, narrowModel)
	send := narrowFind(t, tt, "Send message")
	if btn.X+btn.W > send.X {
		t.Errorf("model button %+v runs into Send %+v", btn, send)
	}
	// label, 4.9 gap, 13px chevron, 9.8 padding.
	if need := lbl.X + lbl.W + 4.9 + 13 + 9.8; need > btn.X+btn.W+0.5 {
		t.Errorf("label %+v leaves no room for the chevron in button %+v (needs right edge %.1f)", lbl, btn, need)
	}
}

// imageBoxes finds the rendered test image's bounding boxes above and below
// y, by its colour (green 80, blue 200; the red channel runs left to right).
func imageBoxes(img *image.RGBA, split int) (above, below image.Rectangle) {
	near := func(v, want uint8) bool { return v+3 >= want && v <= want+3 }
	b := img.Bounds()
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := img.RGBAAt(x, y)
			if !near(c.G, 80) || !near(c.B, 200) {
				continue
			}
			px := image.Rect(x, y, x+1, y+1)
			if y < split {
				above = above.Union(px)
			} else {
				below = below.Union(px)
			}
		}
	}
	return above, below
}

func TestNarrowWindowImagesFitColumn(t *testing.T) {
	tt := narrowTester(t, 820, false)
	split := narrowFind(t, tt, "1 tool used")
	send := narrowFind(t, tt, "Send message")
	right := send.X + send.W // the composer's right edge: the column's content edge
	user, tool := imageBoxes(tt.Image(), int(split.Y))
	for name, r := range map[string]image.Rectangle{"user": user, "tool": tool} {
		if r.Empty() {
			t.Errorf("%s image not found on screen", name)
			continue
		}
		if float32(r.Max.X) > right+1 {
			t.Errorf("%s image %v runs past the column (right edge %.0f)", name, r, right)
		}
		// Scaled, not cropped: 1024x300 keeps its shape.
		if ratio := float64(r.Dx()) / float64(r.Dy()); ratio < 1024.0/300*0.95 || ratio > 1024.0/300*1.05 {
			t.Errorf("%s image %v has aspect %.2f, want %.2f", name, r, ratio, 1024.0/300)
		}
	}
}

func narrowSettle(tt *ui.Tester) {
	for i := 0; i < 4; i++ {
		tt.Frame()
		tt.Advance(500e6)
	}
	tt.Frame()
}

// Three columns do not fit 820px: the sidebar steps aside, so the chat
// keeps its minimum width beside the dock and the model button stays
// whole, instead of a 250px chat whose toolbar loses the model picker.
func TestNarrowWindowSidebarStepsAside(t *testing.T) {
	a, tt := narrowApp(t, 820, true)
	if a.sidebarShown {
		t.Fatal("sidebar still shown in an 820px window with the dock open")
	}
	close := narrowFind(t, tt, "Close")
	send := narrowFind(t, tt, "Send message")
	if close.X+close.W > 820 {
		t.Errorf("dock's Close button at %+v, past the window", close)
	}
	if dockX := 820 - float32(artMinWidth); send.X+send.W > dockX {
		t.Errorf("Send Message at %+v, under the dock (from x=%.0f)", send, dockX)
	}
	if send.X+send.W < artMinChatColumn {
		t.Errorf("chat column ends at x=%.0f, narrower than %d", send.X+send.W, artMinChatColumn)
	}
	if r := narrowFind(t, tt, "Model: "+narrowModel); r.W < 20 || r.X+r.W > send.X {
		t.Errorf("model button at %+v, not whole before Send %+v", r, send)
	}

	// Room again: the sidebar it hid comes back.
	tt.SetSize(1400, 900)
	narrowSettle(tt)
	if !a.sidebarShown {
		t.Error("sidebar not restored once the window is wide again")
	}
}

// The step-aside acts on the window becoming narrow, not every frame: a
// sidebar the user opens again in a narrow window stays, and one the user
// closed stays closed when the window widens.
func TestNarrowWindowSidebarFollowsUser(t *testing.T) {
	a, tt := narrowApp(t, 820, true)
	a.sidebarShown = true // the user's toggle
	narrowSettle(tt)
	if !a.sidebarShown {
		t.Fatal("sidebar the user opened in a narrow window was hidden again")
	}
	if r := narrowFind(t, tt, "Close"); r.X+r.W > 820 {
		t.Errorf("dock's Close button at %+v, past the window", r)
	}

	a.sidebarShown = false // the user closes it
	narrowSettle(tt)
	tt.SetSize(1400, 900)
	narrowSettle(tt)
	if a.sidebarShown {
		t.Error("sidebar the user closed came back when the window widened")
	}
}

// Without the dock two columns fit, and the sidebar stays.
func TestNarrowWindowNoDockKeepsSidebar(t *testing.T) {
	a, _ := narrowApp(t, 820, false)
	if !a.sidebarShown {
		t.Error("sidebar hidden in an 820px window without the dock")
	}
}

// A window a third of the screen wide (macOS Split View, Discord: xsw): the
// sidebar steps aside without the dock too, the chat keeps its minimum
// width, and it comes back once the window widens.
func TestNarrowWindowSplitViewThird(t *testing.T) {
	a, tt := narrowApp(t, 520, false)
	if a.sidebarShown {
		t.Fatal("sidebar still shown in a 520px window")
	}
	send := narrowFind(t, tt, "Send message")
	if send.X+send.W > 520 || send.X+send.W < artMinChatColumn {
		t.Errorf("Send Message at %+v in a 520px window", send)
	}
	if r := narrowFind(t, tt, "Model: "+narrowModel); r.W < 20 || r.X+r.W > send.X {
		t.Errorf("model button at %+v, not whole before Send %+v", r, send)
	}
	shotNarrow(t, tt, "narrow-520")
	tt.SetSize(1000, 900)
	narrowSettle(tt)
	if !a.sidebarShown {
		t.Error("sidebar not restored once the window is wide again")
	}
}

// With the dock open in a third of the screen, the dock stays inside it.
func TestNarrowWindowSplitViewThirdDock(t *testing.T) {
	_, tt := narrowApp(t, 520, true)
	if r := narrowFind(t, tt, "Close"); r.X+r.W > 520 {
		t.Errorf("dock's Close button at %+v, past the window", r)
	}
	shotNarrow(t, tt, "narrow-520-dock")
}

func shotNarrow(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("ALMA_NARROW_SHOTS")
	if dir == "" {
		return
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, tt.Image()); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(dir+"/"+name+".png", buf.Bytes(), 0o644)
}
