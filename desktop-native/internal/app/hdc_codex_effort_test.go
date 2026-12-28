package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A gateway's model is listed as "gateway/path/model", and Codex's
// transcript names it "model" alone. Switching the level goes by the listed
// name, prefix and all, and offers the levels that model has; two gateways
// with the same model are told apart by the one Codex is set up with
// (Discord: 尉迟恭).
func TestHdcCodexEffortKeepsTheGatewayPrefix(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	own := []string{"low", "medium", "high", "xhigh", "max", "ultra"}
	const listed = "gate-one/codex/gpt-6.3-astra"
	one := herdr.AgentModelOption{ID: listed, Label: "GPT-6.3 Astra", HasEfforts: true, Efforts: own}
	two := herdr.AgentModelOption{ID: "gate-two/gpt-6.3-astra", Label: "GPT-6.3 Astra (two)", HasEfforts: true, Efforts: []string{"low"}}
	for _, tc := range []struct {
		name   string
		models []herdr.AgentModelOption
	}{
		{"one gateway has it", []herdr.AgentModelOption{one}},
		{"two have it", []herdr.AgentModelOption{two, one}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var mu sync.Mutex
			var prompts []string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body struct {
					Method string         `json:"method"`
					Params map[string]any `json:"params"`
				}
				_ = json.NewDecoder(r.Body).Decode(&body)
				if body.Method == "agent.prompt" {
					txt, _ := body.Params["text"].(string)
					mu.Lock()
					prompts = append(prompts, txt)
					mu.Unlock()
					_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"typed": true}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"result": map[string]any{"read": map[string]any{"text": ""}}})
			}))
			defer srv.Close()

			a := New()
			defer a.Close()
			updates := make(chan func(), 64)
			a.post = func(fn func()) { updates <- fn }
			pane := herdr.ChatPane{ID: "p1", Agent: "codex", Cwd: "/w", AgentStatus: "idle"}
			ps := &hdcPaneSt{key: "local:p1", sel: &hdcSel{HostID: "local", Backend: herdr.NewChatBackend("local", srv.URL), Pane: pane}}
			d := a.hdcSt().draft(ps.key)
			d.picker.askFor, d.picker.askAt = "local\x00codex\x00/w", time.Now()
			d.picker.opts = herdr.AgentLaunch{
				CurrentModel: listed, CurrentEffort: "high",
				Efforts: []string{"low", "medium", "high", "xhigh"}, Models: tc.models,
			}
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).Width(560).Children(func() {
					a.hdcModelPickers(c, theme.Light(), ps, d, pane, &herdr.AgentSettings{Model: "gpt-6.3-astra", Effort: "high"}, func() {}, nil, func(string) {})
				})
			}, 600, 700)
			tt.Frame()
			if err := tt.Click("High"); err != nil {
				t.Fatalf("open the levels: %v (texts=%v)", err, tt.Texts())
			}
			tt.Frame()
			for _, lv := range own {
				if name := hdsEffortName(lv); !slices.Contains(tt.Texts(), name) {
					t.Errorf("level %q isn't offered: %s", name, strings.Join(tt.Texts(), " | "))
				}
			}
			if t.Failed() {
				return
			}
			if err := tt.Click(hdsEffortName("ultra")); err != nil {
				t.Fatalf("pick a level: %v", err)
			}
			deadline := time.Now().Add(3 * time.Second)
			sent := func() []string { mu.Lock(); defer mu.Unlock(); return slices.Clone(prompts) }
			for time.Now().Before(deadline) && len(sent()) == 0 {
				select {
				case fn := <-updates:
					fn()
				case <-time.After(10 * time.Millisecond):
				}
			}
			if got, want := sent(), "/model "+listed+" --reasoning=ultra"; len(got) != 1 || got[0] != want {
				t.Fatalf("sent %q, want %q", got, want)
			}
		})
	}
}
