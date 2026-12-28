package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// What this computer already has is one click away in Settings too, not only
// on the first run's card, which is gone once any provider is set up.
func TestProvidersUseWhatIsHere(t *testing.T) {
	prev := frQsProbe
	frQsProbe = func() []string { return []string{"claude-code-acp", "codex-acp"} }
	t.Cleanup(func() { frQsProbe = prev })
	var mu sync.Mutex
	list := []map[string]any{{"id": "claude-code-acp", "name": "Claude Code (ACP)", "type": "acp", "enabled": true, "models": []string{"sonnet"}}}
	var made, puts int
	var asked []string
	serve := func(w http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		defer mu.Unlock()
		if strings.HasPrefix(r.URL.Path, "/api/providers") {
			asked = append(asked, r.Method+" "+r.URL.Path)
		}
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/providers":
			json.NewEncoder(w).Encode(list)
		case r.Method == "POST" && r.URL.Path == "/api/providers":
			var b map[string]any
			json.NewDecoder(r.Body).Decode(&b)
			b["enabled"] = true
			list = append(list, b)
			made++
			json.NewEncoder(w).Encode(b)
		case r.Method != "PUT" && strings.Contains(r.URL.Path, "/models"):
			w.Write([]byte(`{"data":[],"models":[{"id":"gpt-5.6","name":"GPT-5.6"}]}`))
		case r.Method == "PUT" && strings.HasPrefix(r.URL.Path, "/api/providers/"):
			puts++
			w.Write([]byte(`{}`))
		default:
			return false
		}
		return true
	}
	for _, dark := range []bool{false, true} {
		mu.Lock()
		list, made, puts, asked = list[:1], 0, 0, nil
		mu.Unlock()
		sh := newSettingsHarnessWith(t, "providers", 760, serve)
		name := "providers-here-light"
		if dark {
			name = "providers-here-dark"
			sh.a.settingsTree = map[string]any{"general": map[string]any{"theme": "dark"}}
			sh.tt.SetDark(true)
		}
		sh.tt.SetScale(2)
		// Not HasText: "User Interface" has "Use" in it.
		offers := func() int { return len(sh.tt.FindAll("Use")) }
		until := func(what string, ok func() bool) {
			t.Helper()
			for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
				sh.frames(2)
				if ok() {
					return
				}
			}
			mu.Lock()
			defer mu.Unlock()
			t.Fatalf("never: %s; made %d, puts %d, busy %q, error %q; asked %q", what, made, puts, sh.a.cv.qs.busy, sh.a.cv.qs.err, asked)
		}
		until("Codex offers Use", func() bool { return offers() > 0 })
		// Each button is there twice, as its label and as its text.
		for _, u := range sh.tt.FindAll("Use") {
			if cx, _ := sh.tt.Find("Codex CLI (ACP)"); u.Y < cx.Y-10 || u.Y > cx.Y+10 {
				t.Fatalf("a row at %v offers Use beside Codex at %v; only Codex is here and not set up", u, cx)
			}
		}
		cx, _ := sh.tt.Find("Codex CLI (ACP)")
		oa, _ := sh.tt.Find("OpenAI")
		if cx.Y > oa.Y {
			t.Errorf("Codex at %v is under OpenAI at %v", cx, oa)
		}
		sh.frames(20)
		artThumbShot(t, sh.tt, name)
		sh.tt.Click("Use")
		until("Codex is set up", func() bool {
			mu.Lock()
			defer mu.Unlock()
			return made == 1 && puts > 0 && offers() == 0 && sh.a.cv.qs.busy == ""
		})
		st := sh.a.provState()
		if st.active != "codex-acp" {
			t.Errorf("active %q", st.active)
		}
		sh.frames(20)
		artThumbShot(t, sh.tt, name+"-done")
	}
}
