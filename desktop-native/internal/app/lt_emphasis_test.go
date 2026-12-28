package app

import (
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

const (
	ltEmphEN  = "The sidebar re-sorted the whole list whenever a thread stopped streaming."
	ltEmphZH  = "每当对话停止输出，侧边栏就会把整个列表重新排序。"
	ltEmphEI  = "Only a real turn change re-sorts the list now, and a test covers it."
	ltEmphZI  = "现在只有真正换了回合才会重新排序，并且有测试覆盖。"
	ltEmphOwn = "这一条本来就是中文，不需要翻译，也不应该变淡。"
)

// ltPeakInk is how strong the text in r is: the largest distance from the
// background, per channel, 0…765.
func ltPeakInk(img *image.RGBA, r ui.Rect, scale float32) int {
	at := func(x, y int) (int, int, int) {
		c := img.RGBAAt(x, y)
		return int(c.R), int(c.G), int(c.B)
	}
	x0, y0 := int(r.X*scale), int(r.Y*scale)
	br, bg, bb := at(x0-2, y0+1)
	abs := func(v int) int { return max(v, -v) }
	most := 0
	for y := y0; y < int((r.Y+r.H)*scale); y++ {
		for x := x0; x < int((r.X+r.W)*scale); x++ {
			cr, cg, cb := at(x, y)
			most = max(most, abs(cr-br)+abs(cg-bg)+abs(cb-bb))
		}
	}
	return most
}

// Bilingual can make the translation the text to read, and the original the
// faded one (X: @Tinwung11). By default it is the other way round. A list
// with an item in the target language already keeps its original at full:
// that item has no translation.
func TestLiveTranslateEmphasis(t *testing.T) {
	known := map[string]string{ltEmphEN: ltEmphZH, "- " + ltEmphEI: "- " + ltEmphZI}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/translate/live" {
			w.WriteHeader(404)
			return
		}
		var in struct {
			Segments []string `json:"segments"`
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		out := api.LiveTranslation{}
		for _, s := range in.Segments {
			if tr, ok := known[s]; ok {
				out.Translations, out.Skipped = append(out.Translations, &tr), append(out.Skipped, false)
			} else {
				out.Translations, out.Skipped = append(out.Translations, nil), append(out.Skipped, true)
			}
		}
		_ = json.NewEncoder(w).Encode(out)
	}))
	defer srv.Close()

	a, _ := liveApp()
	ch := make(chan func(), 64)
	a.post = func(fn func()) { ch <- fn }
	a.client = api.NewClient(srv.URL)
	lt := map[string]any{"mode": ltBilingual, "source": ltAuto, "target": "zh-Hans"}
	a.settingsTree = map[string]any{"liveTranslation": lt}
	a.handleEvent(ev("message_added", mustMsg("u1", "user", "why does it jump", 0)))
	a.handleEvent(ev("message_added", mustMsg("a1", "assistant", ltEmphEN+"\n\n- "+ltEmphEI+"\n- "+ltEmphOwn+"\n", 1)))
	tt := ui.NewTester(a.View, 1100, 620)
	tt.SetScale(2)
	run := func(d time.Duration) {
		for end := time.Duration(0); end < d; end += 16 * time.Millisecond {
			for more := true; more; {
				select {
				case fn := <-ch:
					fn()
				default:
					more = false
				}
			}
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}
	deadline := time.Now().Add(10 * time.Second)
	for !tt.HasText(ltEmphZH) || !tt.HasText(ltEmphZI) {
		if time.Now().After(deadline) {
			t.Fatalf("not translated: %v", tt.Texts())
		}
		time.Sleep(5 * time.Millisecond)
		run(48 * time.Millisecond)
	}
	ink := func(img *image.RGBA, text string) int {
		r, ok := tt.Find(text)
		if !ok {
			r, ok = tt.Find("\uFFFC" + text) // a list item: its bullet comes first
		}
		if !ok {
			t.Fatalf("%q is not on screen: %q", text, tt.Texts())
		}
		return ltPeakInk(img, r, 2)
	}
	for _, dark := range []bool{false, true} {
		tt.SetDark(dark)
		for _, emphasis := range []string{"", ltTranslation, ltOriginal} {
			lt["emphasis"] = emphasis
			a.settingsTree = map[string]any{"liveTranslation": lt}
			run(600 * time.Millisecond)
			img := tt.Image()
			en, zh, own := ink(img, ltEmphEN), ink(img, ltEmphZH), ink(img, ltEmphOwn)
			t.Logf("dark %v, emphasis %q: original %d, translation %d, the item left alone %d", dark, emphasis, en, zh, own)
			if emphasis == ltTranslation {
				if en*10 > zh*7 {
					t.Errorf("dark %v: the original (%d) is not faded beside the translation (%d)", dark, en, zh)
				}
			} else if zh*10 > en*9 {
				t.Errorf("dark %v, emphasis %q: the translation (%d) is not the quieter one (%d)", dark, emphasis, zh, en)
			}
			if full := max(en, zh); own*10 < full*9 {
				t.Errorf("dark %v, emphasis %q: an item with no translation is faded (%d of %d)", dark, emphasis, own, full)
			}
			if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
				name := "lt-emphasis-" + map[string]string{"": "default", ltTranslation: "translation", ltOriginal: "original"}[emphasis] + map[bool]string{false: "-light", true: "-dark"}[dark] + ".png"
				f, err := os.Create(filepath.Join(dir, name))
				if err != nil {
					t.Fatal(err)
				}
				_ = png.Encode(f, img)
				f.Close()
			}
		}
	}
}

// Settings → Chat: the row is there in bilingual mode only, and saves.
func TestLiveTranslateEmphasisSetting(t *testing.T) {
	sh := newSettingsHarness(t, "chat", 2200)
	sh.a.sw.set("liveTranslation.mode", ltTranslation)
	sh.frames(40)
	if sh.tt.HasText("Emphasize") {
		t.Fatal("the row shows although only the translation does")
	}
	sh.a.sw.set("liveTranslation.mode", ltBilingual)
	sh.frames(40)
	r, ok := sh.tt.Find("Emphasize")
	if !ok {
		t.Fatalf("no Emphasize row in bilingual mode: %v", sh.tt.Texts())
	}
	if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
		f, err := os.Create(filepath.Join(dir, "lt-emphasis-settings.png"))
		if err != nil {
			t.Fatal(err)
		}
		_ = png.Encode(f, sh.tt.Image())
		f.Close()
	}
	n := sh.putCount()
	for _, o := range sh.tt.FindAll(ltModeLabel(ltTranslation)) {
		if mid := o.Y + o.H/2; mid > r.Y-12 && mid < r.Y+r.H+12 {
			sh.tt.ClickAt(o.X+o.W/2, mid)
		}
	}
	sh.waitPut(t, n+1)
	sh.mu.Lock()
	last := sh.puts[len(sh.puts)-1]
	sh.mu.Unlock()
	got, _ := last["liveTranslation"].(map[string]any)
	if got["emphasis"] != ltTranslation {
		t.Errorf("saved %v, want liveTranslation.emphasis = translation", last)
	}
}
