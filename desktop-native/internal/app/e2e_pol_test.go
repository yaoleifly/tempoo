//go:build e2e

package app

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// polMerCases are the new Mermaid diagram types, a reply each.
var polMerCases = []struct{ name, code string }{
	{"state", "stateDiagram-v2\n    [*] --> Idle\n    Idle --> Loading: fetch\n    Loading --> Ready: ok\n    Loading --> Failed: error\n    Failed --> Idle: retry\n    Ready --> [*]"},
	{"class", "classDiagram\n    class Animal {\n        +String name\n        +int age\n        +speak() void\n    }\n    class Dog {\n        +fetch() void\n    }\n    class Cat\n    Animal <|-- Dog\n    Animal <|-- Cat\n    Dog --> Bone : chews"},
	{"er", "erDiagram\n    CUSTOMER ||--o{ ORDER : places\n    ORDER ||--|{ LINE_ITEM : contains\n    PRODUCT ||--o{ LINE_ITEM : \"ordered in\"\n    CUSTOMER {\n        string name\n        string email PK\n    }\n    ORDER {\n        int id PK\n        date created\n    }"},
	{"xy", "xychart-beta\n    title \"Monthly sales\"\n    x-axis [jan, feb, mar, apr, may, jun]\n    y-axis \"Revenue\" 0 --> 100\n    bar [52, 60, 75, 68, 82, 90]\n    line [40, 55, 62, 70, 74, 88]"},
}

// polStrudelCode is the strudel case of msgMdCases.
const polStrudelCode = "stack(\n  s(\"bd*2 [~ bd] sd ~\"),\n  s(\"hh*8\").gain(.4),\n  note(\"<c2 eb2 g2 bb1>\").s(\"sawtooth\").lpf(800)\n).cpm(30)"

func polThread(id, title string, turns [][2]string) map[string]any {
	var msgs []any
	var path []string
	parent := any(nil)
	for i, t := range turns {
		u, r := fmt.Sprintf("%s-u%d", id, i), fmt.Sprintf("%s-a%d", id, i)
		ts := func(s int) string { return fmt.Sprintf("2026-10-30T11:%02d:%02d.000Z", i, s) }
		msgs = append(msgs,
			map[string]any{"id": u, "role": "user", "parts": []any{map[string]any{"type": "text", "text": t[0]}}, "_parentId": parent, "_depth": 2 * i, "_createdAt": ts(0)},
			map[string]any{"id": r, "role": "assistant", "parts": []any{map[string]any{"type": "step-start"}, map[string]any{"type": "text", "text": t[1], "state": "done"}}, "_parentId": u, "_depth": 2*i + 1, "_metadata": map[string]any{"model": "fake:fake-1"}, "_createdAt": ts(2)})
		path = append(path, u, r)
		parent = r
	}
	return map[string]any{
		"id": id, "title": title, "model": "fake:fake-1",
		"metadata":  map[string]any{"activePath": path},
		"createdAt": "2026-10-30T11:00:00.000Z", "updatedAt": "2026-10-30T11:30:00.000Z",
		"messages": msgs,
	}
}

// polTlTurns are the timeline thread's eight turns.
var polTlTurns = [][2]string{
	{"How do I start a Go module?", "Run `go mod init example.com/app` in the project folder."},
	{"And add a dependency?", "Import it and run `go mod tidy`; it lands in go.mod and go.sum."},
	{"What is go.sum for?", "It pins the checksums of every module version the build uses."},
	{"How do I upgrade one module?", "`go get example.com/lib@latest`, then `go mod tidy`."},
	{"Can I vendor them?", "Yes, `go mod vendor` copies them into ./vendor."},
	{"How do workspaces work?", "`go work init ./a ./b` builds several modules together."},
	{"How do I publish a module?", "Push a semver tag such as v1.2.0 to the repository."},
	{"What about major versions?", "From v2 on, the module path ends in /v2."},
}

func polSeed() string {
	var threads []any
	for _, scheme := range []string{"light", "dark"} {
		for _, k := range polMerCases {
			threads = append(threads, polThread("pol-mer-"+k.name+"-"+scheme, "Mermaid "+k.name, [][2]string{{"Draw a " + k.name + " diagram.", "```mermaid\n" + k.code + "\n```"}}))
		}
		threads = append(threads, polThread("pol-strudel-"+scheme, "Strudel", [][2]string{{"Make a beat.", "Here's a groove:\n\n```strudel\n" + polStrudelCode + "\n```"}}))
		threads = append(threads, polThread("pol-tl-"+scheme, "Go modules", polTlTurns))
	}
	b, _ := json.Marshal(map[string]any{"threads": threads})
	return string(b)
}

// polMoveTo hovers the element showing or labelled s.
func polMoveTo(tt *ui.Tester, s string) {
	if r, ok := tt.Find(s); ok {
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		tt.Advance(100 * time.Millisecond)
	}
}

func polOpen(t *testing.T, a *App, p *pump, tt *ui.Tester, id string, n int) {
	t.Helper()
	a.msgUI = msgUIState{}
	a.openThread(id)
	p.until(t, id, 10*time.Second, tt, func() bool {
		ts := a.states[id]
		return ts != nil && ts.data != nil && len(ts.data.Messages) == n
	})
	tt.Move(640, 20)
	tt.Advance(700 * time.Millisecond)
}

func polScheme(a *App, tt *ui.Tester, scheme string) {
	a.themeSetting = scheme
	tt.SetDark(scheme == "dark")
}

func polSetTree(a *App, section, key string, v any) {
	if a.settingsTree == nil {
		a.settingsTree = map[string]any{}
	}
	m, _ := a.settingsTree[section].(map[string]any)
	if m == nil {
		m = map[string]any{}
		a.settingsTree[section] = m
	}
	m[key] = v
}

// TestE2EPolMermaid shoots the state, class, ER and xychart diagrams, the
// toolbar with Expand and Annotate, and the Expand panel.
func TestE2EPolMermaid(t *testing.T) {
	for _, k := range polMerCases {
		if _, ok := merParse(k.code, merPalette(paletteLight)); !ok {
			t.Errorf("%s did not parse", k.name)
		}
	}
	a, p, tt, _ := msgE2EStart(t, polSeed())
	defer a.Close()
	for _, scheme := range []string{"light", "dark"} {
		polScheme(a, tt, scheme)
		for _, k := range polMerCases {
			polOpen(t, a, p, tt, "pol-mer-"+k.name+"-"+scheme, 2)
			shot(t, tt, scheme+"-mer-"+k.name)
		}
		polOpen(t, a, p, tt, "pol-mer-state-"+scheme, 2)
		tt.Move(900, 300) // over the diagram
		tt.Advance(400 * time.Millisecond)
		if _, ok := tt.Find("Expand diagram"); !ok {
			t.Fatalf("%s: no Expand in the mermaid toolbar", scheme)
		}
		if _, ok := tt.Find(i18n.T("chat.mermaidAnnotate.buttonTitle", "Annotate & Edit")); !ok {
			t.Errorf("%s: no Annotate in the mermaid toolbar", scheme)
		}
		shot(t, tt, scheme+"-mer-hover")
		if err := tt.Click("Expand diagram"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(500 * time.Millisecond)
		// Expand opens it full screen in one step (apExpandMermaid).
		if s := a.apS(); !s.open || !s.full {
			t.Errorf("%s: Expand did not open the diagram full screen", scheme)
		}
		shot(t, tt, scheme+"-mer-expand")
		if !a.apLeaveFull() || a.apS().open {
			t.Errorf("%s: leaving the diagram did not go back to the chat", scheme)
		}
		tt.Advance(500 * time.Millisecond)
	}
}

// TestE2EPolStrudel shoots the inline Strudel card idle, playing (with
// the active-location boxes), loading and failed.
func TestE2EPolStrudel(t *testing.T) {
	a, p, tt, _ := msgE2EStart(t, polSeed())
	defer a.Close()
	code := polStrudelCode
	key := polMerHash(code)
	loc := func(sub string) [2]int {
		i := strings.Index(code, sub)
		return [2]int{i, i + len(sub)}
	}
	bd, hh, c2 := loc("bd*2"), loc("hh*8"), loc("c2")
	for _, scheme := range []string{"light", "dark"} {
		polScheme(a, tt, scheme)
		id := "pol-strudel-" + scheme
		polOpen(t, a, p, tt, id, 2)
		if !tt.HasText("Music Snippet") {
			t.Fatalf("%s: no strudel card", scheme)
		}
		shot(t, tt, scheme+"-strudel-idle")

		s := &a.pol().strudel
		s.key, s.code, s.playing, s.loading = key, code, true, false
		s.mini = [][2]int{bd, hh, c2}
		s.activeKey = fmt.Sprintf("%d:%d,%d:%d,%d:%d", bd[0], bd[1], hh[0], hh[1], c2[0], c2[1])
		tt.Advance(400 * time.Millisecond)
		if _, ok := tt.Find("Stop"); !ok {
			t.Errorf("%s: playing shows no Stop", scheme)
		}
		shot(t, tt, scheme+"-strudel-playing")

		s.playing, s.loading, s.activeKey = false, true, ""
		tt.Advance(300 * time.Millisecond)
		shot(t, tt, scheme+"-strudel-loading")

		s.loading = false
		s.errs = map[string]string{key: "Audio engine unavailable"}
		tt.Advance(300 * time.Millisecond)
		shot(t, tt, scheme+"-strudel-error")
		s.errs, s.key, s.mini = nil, "", nil
	}
}

// polTlHover scans the timeline track until the hover card opens.
func polTlHover(t *testing.T, a *App, tt *ui.Tester, frac float32) {
	t.Helper()
	ys := []float32{}
	for y := float32(280); y < 800; y += 6 {
		ys = append(ys, y)
	}
	start := int(frac * float32(len(ys)))
	for i := range ys {
		y := ys[(start+i)%len(ys)]
		tt.Move(1255, y)
		tt.Advance(200 * time.Millisecond)
		if a.cv.tl.hovered {
			tt.Advance(300 * time.Millisecond)
			return
		}
	}
	t.Fatalf("the timeline card did not open")
}

// TestE2EPolTimeline shoots the timeline's select button, the selected
// markers with the pill bar, and the snippet and bundle dialogs.
func TestE2EPolTimeline(t *testing.T) {
	a, p, tt, _ := msgE2EStart(t, polSeed())
	defer a.Close()
	for _, scheme := range []string{"light", "dark"} {
		polScheme(a, tt, scheme)
		id := "pol-tl-" + scheme
		polOpen(t, a, p, tt, id, 16)
		polTlHover(t, a, tt, 0.3)
		if _, ok := tt.Find("Select this turn"); !ok {
			t.Fatalf("%s: no select button on the timeline card", scheme)
		}
		shot(t, tt, scheme+"-tl-card")
		if err := tt.Click("Select this turn"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
		shot(t, tt, scheme+"-tl-card-selected")
		a.pol().tlSel[id+"-u5"] = true
		tt.Move(640, 400)
		tt.Advance(600 * time.Millisecond)
		if len(a.pol().tlSel) != 2 {
			t.Fatalf("%s: want 2 selected, have %v", scheme, a.pol().tlSel)
		}
		if _, ok := tt.Find("Create snippet (2)"); !ok {
			t.Fatalf("%s: no selection bar", scheme)
		}
		shot(t, tt, scheme+"-tl-bar")
		if err := tt.Click("Create snippet (2)"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(600 * time.Millisecond)
		shot(t, tt, scheme+"-tl-snippet")
		tt.Key(0, ui.KeyEscape)
		tt.Advance(600 * time.Millisecond)
		// The pointer comes back from the closed dialog before it clicks,
		// as a real one does; a bare click right after a modal closes only
		// re-establishes hover.
		polMoveTo(tt, "Bundle")
		if err := tt.Click("Bundle"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(600 * time.Millisecond)
		if !a.pj().bundle.open {
			t.Errorf("%s: Bundle did not open the bundle dialog (snip open=%v)", scheme, a.pj().snip.open)
		}
		shot(t, tt, scheme+"-tl-bundle")
		tt.Key(0, ui.KeyEscape)
		tt.Advance(600 * time.Millisecond)
		polMoveTo(tt, "Clear selection")
		if err := tt.Click("Clear selection"); err != nil {
			t.Fatal(err)
		}
		tt.Advance(300 * time.Millisecond)
		if len(a.pol().tlSel) != 0 {
			t.Errorf("%s: clear left %v", scheme, a.pol().tlSel)
		}
	}
}

// TestE2EPolDensity shoots the composer's pills and the snippet dialog's
// buttons at each ui.density; icon-only buttons keep their size.
func TestE2EPolDensity(t *testing.T) {
	polDensity.Store("spacious")
	bt := ui.NewTester(func(c *ui.Context) {
		ui.Row(c).Gap(10).Children(func() {
			polDenBtn(ui.ButtonBase(c).Size(19.5, 19.5).Label("icon"), 19.5, true)
			polDenBtn(ui.ButtonBase(c).Height(26).Padding(0, 9.75).Label("text").Children(func() { ui.Text(c, "Save") }), 26, false)
		})
	}, 200, 100)
	bt.Frame()
	bt.Frame()
	if r, ok := bt.Find("icon"); !ok || r.W != 19.5 || r.H != 19.5 {
		t.Errorf("icon-only button resized: %v %v", r, ok)
	}
	if r, ok := bt.Find("text"); !ok || r.H < 2.4*13-0.5 {
		t.Errorf("text button did not take the spacious sm height: %v %v", r, ok)
	}
	polDensity.Store("compact")

	a, p, tt, _ := msgE2EStart(t, polSeed())
	defer a.Close()
	for _, scheme := range []string{"light", "dark"} {
		polScheme(a, tt, scheme)
		id := "pol-tl-" + scheme
		for _, d := range []string{"compact", "comfortable", "spacious"} {
			polSetTree(a, "ui", "density", d)
			polOpen(t, a, p, tt, id, 16)
			if got, _ := polDensity.Load().(string); got != d {
				t.Errorf("density %q not synced (have %q)", d, got)
			}
			p1Shot(t, a, p, tt, scheme+"-den-"+d+"-thread") // p1: gauge settled, no test-plugin chips
			clear(a.pol().tlSel)
			a.pol().tlSel[id+"-u1"] = true
			tt.Move(640, 400)
			p.until(t, "the selection bar", 5*time.Second, tt, func() bool {
				_, ok := tt.Find("Create snippet (1)")
				return ok
			})
			if err := tt.Click("Create snippet (1)"); err != nil {
				t.Fatal(err)
			}
			tt.Advance(600 * time.Millisecond)
			shot(t, tt, scheme+"-den-"+d+"-snippet")
			tt.Key(0, ui.KeyEscape)
			tt.Advance(600 * time.Millisecond)
			clear(a.pol().tlSel)
		}
	}
	polSetTree(a, "ui", "density", "compact")
}

// TestE2EPolTwemoji checks the bundled Twemoji and shoots the proxy
// result's flag and prompt-app rows in both schemes.
func TestE2EPolTwemoji(t *testing.T) {
	for _, e := range []string{"🇺🇸", "🇯🇵", "📝", "❤️", "👩‍💻", "🏳️‍🌈", "✍️"} {
		if polTwSVG(e) == nil {
			t.Errorf("no Twemoji for %q (%s)", e, polTwCode(e))
		}
	}
	if polTwSVG("abc") != nil {
		t.Errorf("text resolved to a Twemoji")
	}
	dir := os.Getenv("ALMA_E2E_SHOTS")
	lat := int64(182)
	icons := []string{"📝", "🌐", "🧠", "🎨", "👩‍💻", "🔥"}
	for _, dark := range []bool{false, true} {
		p := paletteLight
		name := "light"
		if dark {
			p, name = paletteDark, "dark"
		}
		img := ui.Render(func(c *ui.Context) {
			ui.Column(c).Size(320, 260).Padding(13).Gap(6.5).Background(p.Background).Children(func() {
				for _, f := range []string{"🇺🇸", "🇯🇵", "🇩🇪"} {
					netSResult(c, p, &api.NetSProxyResult{OK: true, LatencyMs: &lat, IP: "203.0.113.7", CountryFlag: f})
				}
				ui.Column(c).Width(220).Padding(3.25).Radius(12).Background(p.Popover).Border(1, p.Border).Children(func() {
					for i, ic := range icons {
						ic := ic
						pmAppItem(c, p, api.PalPromptApp{Name: fmt.Sprintf("Prompt app %d", i+1), Icon: &ic})
					}
				})
			})
		}, 320, 260, 2)
		if img == nil {
			t.Fatal("render failed")
		}
		if dir != "" {
			var buf bytes.Buffer
			_ = png.Encode(&buf, img)
			_ = os.WriteFile(dir+"/"+name+"-twemoji.png", buf.Bytes(), 0o644)
		}
	}
}

// TestE2EPolSynth checks the streaming sound effects follow the setting:
// off, or the "off" preset, play nothing and count nothing.
func TestE2EPolSynth(t *testing.T) {
	a, _, _, _ := msgE2EStart(t, polSeed())
	defer a.Close()
	a.current = "pol-tl-light"
	ds := []api.Delta{{Type: "text_append", PartType: "text", Text: "hello world"}}
	polSetTree(a, "chat", "soundEffects", map[string]any{"enabled": false, "synthPreset": "classic"})
	a.polSynthOnDeltas(a.current, "m1", ds)
	if st := a.pol().synth; st.chars != 0 || !st.last.IsZero() {
		t.Errorf("disabled sound effects counted: %+v", st)
	}
	polSetTree(a, "chat", "soundEffects", map[string]any{"enabled": true, "synthPreset": "off"})
	a.polSynthOnDeltas(a.current, "m1", ds)
	if st := a.pol().synth; st.chars != 0 {
		t.Errorf("preset off counted: %+v", st)
	}
	polSetTree(a, "chat", "soundEffects", map[string]any{"enabled": true, "synthPreset": "classic", "volume": 0.0})
	a.polSynthOnDeltas("other-thread", "m1", ds)
	if st := a.pol().synth; st.chars != 0 {
		t.Errorf("another thread's deltas counted: %+v", st)
	}
	a.polSynthOnDeltas(a.current, "m1", ds)
	if st := a.pol().synth; st.chars != 11 || st.last.IsZero() {
		t.Errorf("enabled sound effects did not play: %+v", st)
	}
}
