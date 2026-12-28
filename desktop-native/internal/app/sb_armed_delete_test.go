package app

import (
	"image/png"
	"math"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// The armed Delete at a chat row's end is a small pill with air all round:
// drawn with the settings' 26px button it reached both edges of the 28px
// row under a project. What takes the click stays as tall as the × it
// stands in for, so a click on the ×'s rim does not disarm it at once.
func TestSbArmedDeleteHasAir(t *testing.T) {
	dir := os.Getenv("SBROW_SHOTS")
	const target = "New Chat"
	for _, mode := range []string{"simple", "project"} {
		for _, look := range []string{"light", "dark", "win98", "winxp"} {
			name, dark := mode+"-"+look, look == "dark"
			a, _ := liveApp()
			a.settingsTree = map[string]any{}
			if look != "light" && !dark {
				a.settingsTree["themeConfig"] = map[string]any{"lightTheme": look, "darkTheme": look}
			}
			a.sidebarMode = mode
			a.sbInit()
			a.sb.width, a.sb.widthSaved = 300, 300
			a.sb.projFilter = map[string]uint8{}
			ws := "p1"
			a.sb.workspaces = []api.Workspace{{ID: ws, Name: "alma", Path: "/src/alma", ShowInList: true}}
			a.threads = nil
			for i, ti := range []string{"Ship pricing page", target, "短", "Release notes"} {
				a.threads = append(a.threads, api.Thread{ID: "t" + itoa(i+1), Title: ti, WorkspaceID: &ws,
					UpdatedAt: time.Now().UTC().Add(-time.Duration(i) * time.Minute).Format(time.RFC3339)})
			}
			a.current = "t1"
			a.state("t1").data = &api.ThreadWithMessages{Thread: a.threads[0]}
			tt := ui.NewTester(a.View, 1000, 700)
			tt.SetScale(2)
			tt.SetDark(dark)
			frames := func(n int) {
				for i := 0; i < n; i++ {
					tt.Advance(16 * time.Millisecond)
					tt.Frame()
				}
			}
			frames(30)
			var row ui.Rect
			for _, r := range tt.FindAll(target) {
				if r.W > row.W {
					row = r
				}
			}
			if row.W == 0 {
				t.Fatalf("%s: no row", name)
			}
			tt.Move(row.X+20, row.Y+row.H/2)
			frames(20)
			x, ok := tt.Find("Delete")
			if !ok {
				t.Fatalf("%s: no Delete under the pointer", name)
			}
			// On the ×'s top rim: the armed button must still be under it.
			tt.Move(x.X+x.W/2, x.Y+0.5)
			frames(4)
			tt.ClickAt(x.X+x.W/2, x.Y+0.5)
			frames(30)
			if a.armedDelete != "t2" {
				t.Fatalf("%s: a click on the rim of the × left %q armed", name, a.armedDelete)
			}
			b, ok := tt.Find("Click again to confirm")
			if !ok {
				t.Fatalf("%s: not armed on screen", name)
			}
			if tt.HasText("Archive") {
				t.Errorf("%s: Archive stands beside the armed Delete", name)
			}
			img := tt.Image()
			if dir != "" {
				f, err := os.Create(dir + "/armed-" + name + ".png")
				if err != nil {
					t.Fatal(err)
				}
				png.Encode(f, img)
				f.Close()
			}
			// The pill as painted, in device pixels: down the column left of
			// its label, what differs from the row's own ground.
			px := func(v float32) int { return int(math.Round(float64(v * 2))) }
			rowTop, rowEnd := px(row.Y), px(row.Y+row.H)
			ground := img.At(px(b.X-3), (rowTop+rowEnd)/2)
			first, last := -1, -1
			for y := rowTop + 3; y < rowEnd-3; y++ {
				if img.At(px(b.X+5.5), y) != ground {
					if first < 0 {
						first = y
					}
					last = y
				}
			}
			if first < 0 {
				t.Fatalf("%s: no pill painted", name)
			}
			top, bottom := float32(first-rowTop)/2, float32(rowEnd-1-last)/2
			right := row.X + row.W - (b.X + b.W)
			t.Logf("%-13s row %.1f high, pill %.1f wide; air: top %.1f, bottom %.1f, right %.1f", name, row.H, b.W, top, bottom, right)
			if top < 3.5 || bottom < 3.5 {
				t.Errorf("%s: the pill stands %.1f from the row's top and %.1f from its bottom", name, top, bottom)
			}
			// A retro button's bevel is lit on one side: only the flat ones are even.
			if d := top - bottom; (look == "light" || dark) && (d > 0.5 || d < -0.5) {
				t.Errorf("%s: the pill is off centre: %.1f over it, %.1f under", name, top, bottom)
			}
			tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
			frames(20)
			if a.threadByID("t2") != nil {
				t.Errorf("%s: the second click did not delete", name)
			}
		}
	}
}
