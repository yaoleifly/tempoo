//go:build e2e

package app

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// cmpSlowLLM streams one word, then holds the turn open for 30s, so the
// thread stays generating while messages queue.
func cmpSlowLLM(t *testing.T) string {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1/models", func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"object":"list","data":[{"id":"fake-1","object":"model"}]}`)
	})
	mux.HandleFunc("/v1/chat/completions", func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Stream bool `json:"stream"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		if !req.Stream {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"id":"x","object":"chat.completion","created":1,"model":"fake-1","choices":[{"index":0,"message":{"role":"assistant","content":"Say hi"},"finish_reason":"stop"}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fl := w.(http.Flusher)
		chunk := func(delta, fin string) {
			d, _ := json.Marshal(delta)
			fmt.Fprintf(w, "data: {\"id\":\"x\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"fake-1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%s},\"finish_reason\":%s}]}\n\n", d, fin)
			fl.Flush()
		}
		chunk("Working on it", "null")
		select {
		case <-r.Context().Done():
			return
		case <-time.After(30 * time.Second):
		}
		chunk("", `"stop"`)
		fmt.Fprint(w, "data: [DONE]\n\n")
		fl.Flush()
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return "http://" + ln.Addr().String() + "/v1"
}

func cmpE2EPost(t *testing.T, method, url string, v any, okCodes ...int) {
	t.Helper()
	b, _ := json.Marshal(v)
	req, _ := http.NewRequest(method, url, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode >= 300 && !slices.Contains(okCodes, resp.StatusCode) {
		t.Fatalf("%s %s: %d", method, url, resp.StatusCode)
	}
}

// TestE2EComposer captures the composer states cmp-ref.mjs captures in
// Electron: home light/dark, the reasoning card (with its enter frames),
// the model menu, four typed lines, an image attachment and the queue.
func TestE2EComposer(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	llm := cmpSlowLLM(t)
	for _, id := range []string{"fake", "think"} {
		prov := map[string]any{
			"id": id, "name": strings.ToUpper(id[:1]) + id[1:], "type": "custom", "apiKey": "x", "baseURL": llm,
			"enabled": true, "models": []string{id + "-1"}, "apiFormat": "openai-chat",
		}
		// Another e2e test may have created it already: upsert.
		b, _ := json.Marshal(prov)
		resp, err := http.Post(base+"/api/providers", "application/json", bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode >= 300 {
			cmpE2EPost(t, "PUT", base+"/api/providers/"+id, prov)
		}
	}
	cmpE2EPost(t, "PUT", base+"/api/providers/think/models", map[string]any{
		"models": []string{"think-1"},
		"availableModels": []any{map[string]any{"id": "think-1", "name": "think-1", "capabilityOverrides": map[string]any{
			"reasoning": true, "functionCalling": true, "vision": true, "contextWindow": 200000, "serviceTiers": []string{"priority"},
		}}},
	})
	for _, ws := range [][2]string{{"/tmp", "alpha"}, {"/usr/share", "beta"}} {
		cmpE2EPost(t, "POST", base+"/api/workspaces", map[string]any{"path": ws[0], "name": ws[1]}, http.StatusConflict) // another test may have added it
	}
	cmpE2EPost(t, "POST", base+"/api/prompts", map[string]any{"name": "greet", "content": "Say hello warmly\nand ask how the day went"}, http.StatusConflict)
	c := api.NewClient(base)
	if err := c.UpdateSettings(context.Background(), map[string]any{
		"chat": map[string]any{"defaultModel": "think:think-1"}, "favoriteModels": []string{"think:think-1"},
	}); err != nil {
		t.Fatal(err)
	}

	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	tt := ui.NewTester(a.View, 1280, 820)
	tt.SetScale(2)
	a.Connect(base)
	defer a.Close()
	p.until(t, "connect + models", 20*time.Second, tt, func() bool {
		return a.connected && a.threadsReady && len(a.models) > 0 && a.defaultModel != "" && len(a.cmp.models) > 0
	})
	tt.Move(700, 60)
	tt.Advance(500 * time.Millisecond)

	pause := func(d time.Duration) {
		end := time.Now().Add(d)
		p.until(t, "pause", d+5*time.Second, tt, func() bool { return time.Now().After(end) })
	}
	reset := func() {
		tt.Key(0, ui.KeyEscape)
		tt.Move(700, 60)
		pause(300 * time.Millisecond)
		tt.Advance(500 * time.Millisecond)
	}
	// The textarea sits just over the toolbar's Reasoning action.
	inBox := func() (float32, float32) {
		rr, ok := tt.Find("Reasoning")
		if !ok {
			t.Fatalf("no Reasoning action: %v", tt.Texts())
		}
		return rr.X + 40, rr.Y - 30
	}
	slashOpen := func() bool {
		p.until(t, "slash picker", 5*time.Second, tt, func() bool {
			s := a.cmp.slash
			return s != nil && s.p.open && len(s.items) > 0
		})
		tt.Frame()
		return true
	}
	refOpen := func(what string) bool {
		p.until(t, what, 8*time.Second, tt, func() bool {
			s := a.cmp.refs
			return s != nil && s.p.open && !s.loading && s.dq == s.query && len(s.flat) > 0
		})
		tt.Frame()
		return true
	}
	popovers := func(scheme string) {
		p1HomeSettled(a, p, tt) // p1: suggestions fetched, chips row settled (as the ref's 3.5s settle)
		shot(t, tt, scheme+"-c1-home")
		// The reasoning hover card and its enter frames.
		if r, ok := tt.Find("Reasoning"); ok {
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
			p.until(t, "reasoning card", 5*time.Second, tt, func() bool { return a.cmp.effortP.open })
			tt.Frame()
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c2a-reason-in-50")
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c2a-reason-in-100")
			tt.Advance(600 * time.Millisecond)
			shot(t, tt, scheme+"-c2-reason")
		} else {
			t.Logf("no Reasoning action: %v", tt.Texts())
		}
		reset()
		// The goal/loop popover, and a goal parked for the next chat.
		if err := cmpMoreOpen(tt, "Keep this thread working"); err == nil {
			tt.Move(700, 60)
			tt.Frame()
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c11a-goal-in-50")
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c11a-goal-in-100")
			tt.Advance(600 * time.Millisecond)
			shot(t, tt, scheme+"-c11-goal")
			tt.Type("tests pass")
			tt.Key(0, ui.KeyEnter)
			tt.Advance(700 * time.Millisecond)
			shot(t, tt, scheme+"-c11b-goal-pending")
			if g := a.cmp.goalPending; g == nil || g.kind != "goal" || g.text != "tests pass" {
				t.Errorf("pending goal %+v", g)
			}
			a.cmp.goalPending = nil
		} else {
			t.Logf("goal action: %v", err)
		}
		reset()
		// ImageAspectAction writes imageGen.aspectRatio.
		a.cmpSetAspect("16:9")
		if v := a.cmpAspect(); v != "16:9" {
			t.Errorf("aspect %q", v)
		}
		a.cmpSetAspect("auto")
		if err := tt.Click("think-1"); err == nil {
			tt.Frame()
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c3a-model-in-50")
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c3a-model-in-100")
			tt.Advance(600 * time.Millisecond)
			shot(t, tt, scheme+"-c3-model")
		} else {
			t.Logf("model chip: %v", err)
		}
		reset()
		// The Tools & Skills popover: hover-open frames, then its states.
		a.cmp.capsTab = "tools" // the tab persists across opens, and so from the light run
		if r, ok := tt.Find("Tools & Skills"); ok || cmpMoreOpen(tt, "Tools & Skills") == nil {
			if ok { // a pick shows the trigger in the row, which opens on hover
				tt.Move(r.X+r.W/2, r.Y+r.H/2)
			}
			p.until(t, "caps card", 5*time.Second, tt, func() bool { return a.cmp.capsP.open })
			tt.Frame()
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c7a-caps-in-50")
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c7a-caps-in-100")
			tt.Advance(900 * time.Millisecond)
			pause(300 * time.Millisecond)
			tt.Advance(300 * time.Millisecond)
			shot(t, tt, scheme+"-c7-caps")
			step := func(name, label string) {
				if err := tt.Click(label); err != nil {
					t.Logf("%s: %v", name, err)
				}
				tt.Advance(700 * time.Millisecond)
				shot(t, tt, scheme+"-"+name)
			}
			step("c7b-caps-compact", "Switch layout")
			_ = tt.Click("Switch layout")
			tt.Advance(700 * time.Millisecond)
			step("c7c-caps-mcp", "MCP servers")
			step("c7d-caps-skills", "Skills")
			// The search box sits right over the tab strip.
			if r, ok := tt.Find("Skills"); ok {
				tt.ClickAt(r.X+40, r.Y-25)
				tt.Type("git")
			}
			if a.cmp.capsQ != "git" {
				t.Errorf("search query %q", a.cmp.capsQ)
			}
			tt.Advance(400 * time.Millisecond)
			shot(t, tt, scheme+"-c7e-caps-search")
			if !a.cmp.capsP.open {
				t.Errorf("caps popover closed during its states")
			}
		} else {
			t.Logf("no Tools & Skills action: %v", tt.Texts())
		}
		reset()
		// The workspace selector: hover-open frames, pick a project, then
		// the card with it selected and a search with no match.
		w := a.cmpWs()
		w.homeSet, w.homeID, w.homeTree, w.homeArtifs = false, nil, nil, false
		wsOpen := func() bool {
			r, ok := tt.Find("Select project")
			if ok { // a picked project's chip
				tt.Move(r.X+r.W/2, r.Y+r.H/2)
			} else if err := cmpMoreOpen(tt, "Select project"); err != nil {
				t.Logf("no workspace action: %v", tt.Texts())
				return false
			}
			p.until(t, "workspace card", 5*time.Second, tt, func() bool { return w.p.open && len(w.list) > 0 })
			tt.Frame()
			return true
		}
		if wsOpen() {
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c8a-ws-in-50")
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c8a-ws-in-100")
			tt.Advance(600 * time.Millisecond)
			pause(300 * time.Millisecond)
			tt.Advance(300 * time.Millisecond)
			shot(t, tt, scheme+"-c8-ws")
			if err := tt.Click("alpha"); err != nil {
				t.Errorf("pick alpha: %v", err)
			}
			tt.Move(700, 60)
			tt.Advance(700 * time.Millisecond)
			shot(t, tt, scheme+"-c8b-ws-chip")
			if sel := a.cmpWsSelection(""); sel.id == "" {
				t.Errorf("no project picked")
			}
		}
		if wsOpen() {
			tt.Advance(900 * time.Millisecond)
			shot(t, tt, scheme+"-c8c-ws-selected")
			if r, ok := tt.Find("Search projects…"); ok { // p1: the field is labeled now; click it and type, as the ref's fill
				tt.Move(r.X+r.W/2, r.Y+r.H/2)
				tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
				tt.Frame()
				tt.Type("zzz")
				tt.Frame()
			} else {
				t.Errorf("p1: no project search field: %v", tt.Texts())
			}
			tt.Advance(400 * time.Millisecond)
			p1WsSearchCheck(t, a, tt) // p1: the query filters for real
			shot(t, tt, scheme+"-c8d-ws-search")
		}
		reset()
		w.homeSet, w.homeID, w.homeTree, w.homeArtifs = false, nil, nil, false
		pause(200 * time.Millisecond)
		tt.Frame()
		tt.Advance(500 * time.Millisecond)
		// The slash picker: "/" opens it over the form with its enter
		// frames, "plan-mode" filters it, and Enter makes it a token.
		sx, sy := inBox()
		tt.ClickAt(sx, sy)
		tt.Move(700, 60)
		tt.Advance(100 * time.Millisecond)
		tt.Type("/")
		if slashOpen() {
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c9a-slash-in-50")
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c9a-slash-in-100")
			tt.Advance(900 * time.Millisecond)
			shot(t, tt, scheme+"-c9-slash")
			tt.Type("plan-mode")
			tt.Advance(500 * time.Millisecond)
			shot(t, tt, scheme+"-c9b-slash-filter")
			tt.Key(0, ui.KeyEnter)
			tt.Advance(500 * time.Millisecond)
			shot(t, tt, scheme+"-c9c-slash-skill")
			if got := a.draft[""]; got != "<plan-mode> " {
				t.Errorf("slash skill draft %q", got)
			}
			if sel := a.cmpSkills(""); sel.auto || len(sel.ids) != 1 {
				t.Errorf("slash skill selection %+v", sel)
			}
		}
		a.draft[""] = ""
		delete(a.cmp.skills, "")
		reset()
		// The @ reference picker: "@" browses every kind, "skill:" narrows
		// it to one, and Enter lays down a token.
		sx, sy = inBox()
		tt.ClickAt(sx, sy)
		tt.Move(700, 60)
		tt.Advance(100 * time.Millisecond)
		tt.Type("@")
		if refOpen("ref picker") {
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c10a-ref-in-50")
			tt.Advance(50 * time.Millisecond)
			shot(t, tt, scheme+"-c10a-ref-in-100")
			tt.Advance(900 * time.Millisecond)
			shot(t, tt, scheme+"-c10-ref")
			tt.Type("skill:")
			pause(300 * time.Millisecond)
			if refOpen("ref kind") {
				tt.Advance(500 * time.Millisecond)
				shot(t, tt, scheme+"-c10b-ref-kind")
				if k := a.cmp.refs.kind; k != "skill" {
					t.Errorf("ref kind %q", k)
				}
				tt.Key(0, ui.KeyEnter)
				tt.Advance(500 * time.Millisecond)
				shot(t, tt, scheme+"-c10c-ref-token")
				got := a.draft[""]
				if toks := a.cmp.refs.toks[""]; len(toks) != 1 || got != "@"+toks[0].label+" " {
					t.Errorf("ref token draft %q toks %+v", got, toks)
				} else if m := a.cmpRefMaterialize("", got); m != "@["+toks[0].label+"]("+toks[0].uri+") " {
					t.Errorf("ref materialize %q", m)
				}
			}
		}
		a.draft[""] = ""
		if a.cmp.refs != nil {
			delete(a.cmp.refs.toks, "")
		}
		reset()
	}
	popovers("light")

	// Four lines through Shift+Enter.
	x, y := inBox()
	tt.ClickAt(x, y)
	tt.Advance(100 * time.Millisecond)
	tt.Type("line one")
	for _, l := range []string{"line two", "line three", "line four"} {
		tt.Key(ui.Shift, ui.KeyEnter)
		tt.Type(l)
	}
	tt.Move(700, 60)
	tt.Advance(500 * time.Millisecond)
	shot(t, tt, "light-c4-typed")
	if got := a.draft[""]; got != "line one\nline two\nline three\nline four" {
		t.Errorf("draft %q", got)
	}
	a.draft[""] = ""
	tt.Advance(300 * time.Millisecond)

	// An image, dropped on the composer: compressed, thumbnailed, uploaded.
	img := image.NewRGBA(image.Rect(0, 0, 120, 80))
	for i := 0; i < len(img.Pix); i += 4 {
		img.Pix[i], img.Pix[i+1], img.Pix[i+2], img.Pix[i+3] = 59, 130, 246, 255
	}
	fp := filepath.Join(t.TempDir(), "blue.png")
	var buf bytes.Buffer
	_ = png.Encode(&buf, img)
	_ = os.WriteFile(fp, buf.Bytes(), 0o644)
	if !tt.DropFiles(x, y, fp) {
		t.Log("drop not accepted; adding directly")
		go a.cmpAddPath("", fp)
	}
	p.until(t, "attachment uploaded", 10*time.Second, tt, func() bool {
		at := a.cmp.atts[""]
		return len(at) == 1 && !at[0].uploading
	})
	tt.Move(700, 60)
	tt.Advance(800 * time.Millisecond)
	shot(t, tt, "light-c5-attach")
	a.cmp.atts[""] = nil
	tt.Advance(300 * time.Millisecond)

	// Dark: home and the two popovers.
	tt.SetDark(true)
	tt.Advance(500 * time.Millisecond)
	popovers("dark")
	tt.SetDark(false)
	tt.Advance(500 * time.Millisecond)

	// In-thread, generating, with one queued message.
	tt.ClickAt(x, y)
	tt.Type("Say hi")
	tt.Key(0, ui.KeyEnter)
	p.until(t, "thread generating", 15*time.Second, tt, func() bool { return a.current != "" && a.generating[a.current] })
	id := a.current
	pause(2 * time.Second)
	x, y = inBox()
	tt.ClickAt(x, y)
	tt.Type("queued one")
	tt.Key(0, ui.KeyEnter)
	p.until(t, "queued", 5*time.Second, tt, func() bool { return len(a.cmp.queue[id]) == 1 })
	tt.Move(700, 60)
	tt.Advance(600 * time.Millisecond)
	shot(t, tt, "light-c6-queue")
	if q, ok := tt.Find("queued one"); ok {
		tt.Move(q.X+q.W/2, q.Y+q.H/2)
		tt.Advance(400 * time.Millisecond)
		shot(t, tt, "light-c6b-queue-hover")
	}
	// The slash picker in the thread, with the /compact command.
	x, y = inBox()
	tt.ClickAt(x, y)
	tt.Move(700, 60)
	tt.Type("/")
	if slashOpen() {
		tt.Advance(800 * time.Millisecond)
		shot(t, tt, "light-c9d-slash-thread")
		if it := a.cmp.slash.items; len(it) == 0 || it[0].label != "/compact" {
			t.Errorf("thread slash items lack /compact")
		}
	}
	tt.Key(0, ui.KeyBackspace)
	tt.Key(0, ui.KeyEscape)
	tt.Advance(500 * time.Millisecond)
	tt.Type("@")
	if refOpen("thread ref picker") {
		tt.Advance(900 * time.Millisecond)
		shot(t, tt, "light-c10d-ref-thread")
	}
}

// cmpMoreOpen opens the composer's + menu and picks an item.
func cmpMoreOpen(tt *ui.Tester, item string) error {
	if err := tt.Click("Add files and more"); err != nil {
		return err
	}
	tt.Advance(300 * time.Millisecond)
	tt.Frame()
	err := tt.Click(item)
	tt.Advance(100 * time.Millisecond)
	tt.Frame()
	return err
}
