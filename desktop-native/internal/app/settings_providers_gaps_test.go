package app

import (
	"net/http"
	"strings"
	"testing"
	"time"
)

// provKindsList is a provider of each kind the page draws.
const provKindsList = `[
{"id":"openai","name":"OpenAI","type":"openai","apiKey":"sk-1","enabled":true,"models":["gpt-5.6","gpt-5.6-mini","tuned"],
 "availableModels":[{"id":"gpt-5.6","name":"GPT-5.6"},{"id":"gpt-5.6-mini","name":"GPT-5.6 mini"},{"id":"o4","name":"o4"},{"id":"gpt-image-2","name":"GPT Image 2"},{"id":"text-embedding-4-large"}]},
{"id":"anthropic","name":"Anthropic","type":"anthropic","apiKey":"","enabled":false,"models":[]},
{"id":"magpie","name":"Magpie","type":"custom","apiKey":"magpie-alma","baseURL":"` + magpieGatewayBaseURL + `","enabled":true,"models":["m-1"]},
{"id":"claude-code-acp","name":"Claude Code (ACP)","type":"acp","apiKey":"acp-provider","acpCommand":"npx","acpArgs":["-y","@agentclientprotocol/claude-agent-acp"],"enabled":true,"models":["sonnet","opus"],"availableModels":[{"id":"sonnet","name":"Sonnet"},{"id":"opus","name":"Opus"},{"id":"haiku","name":"Haiku"}]},
{"id":"mine","name":"My gateway","type":"custom","apiKey":"k","baseURL":"https://llm.example.com","apiFormat":"openai-chat","enabled":false,"models":[]},
{"id":"plug","name":"Antigravity","type":"plugin","apiKey":"","enabled":true,"pluginId":"com.example.antigravity","authType":"oauth","isAuthenticated":true,"supportsMultiAccount":true,"description":"Models of your Google account","models":["g-3"],
 "availableModels":[{"id":"g-3","name":"Gemini 3"}],
 "accounts":[{"id":"a1","email":"one@example.com","quota":{"models":[{"name":"models/gemini-3-pro","percentage":64},{"name":"models/claude-opus","percentage":12}]}},{"id":"a2","email":"two@example.com","isRateLimited":true}]}
]`

func provKindsHarness(t *testing.T, h int) *settingsHarness {
	sh := newSettingsHarnessWith(t, "providers", h, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.Method == http.MethodGet && strings.TrimSuffix(r.URL.Path, "/") == "/api/providers":
			w.Write([]byte(provKindsList))
		case r.URL.Path == "/api/claude-subscription/quota":
			w.Write([]byte(`{"fiveHour":{"utilization":42,"resetsAt":"2099-01-01T00:00:00Z"},"sevenDay":{"utilization":81,"resetsAt":null},"subscriptionType":"max"}`))
		default:
			return false
		}
		return true
	})
	sh.tt.SetScale(2)
	return sh
}

// Each kind of provider is the same page: a heading with its switch, then
// groups the same distance apart whose controls end on one line. Every
// piece of a provider used to be a box with margins of its own (user
// report 2026-12-08: a band twice the stack's gap on the Magpie card).
func TestSettingsProvidersKinds(t *testing.T) {
	prev := frQsProbe
	frQsProbe = func() []string { return nil }
	t.Cleanup(func() { frQsProbe = prev })
	for _, x := range []struct {
		id    string
		texts []string
	}{
		{"openai", []string{"Connection", "API key", "Models", "GPT-5.6 mini", "3 of 6 on"}},
		{"anthropic", []string{"Connection", "API key", "Get a key"}},
		{"magpie", []string{"Models"}},
		{"claude-code-acp", []string{"58% left", "19% left", "Models", "Haiku"}},
		{"mine", []string{"My gateway", "Base URL", "API format"}},
		{"plug", []string{"Accounts", "one@example.com", "two@example.com", "Gemini 3"}},
	} {
		t.Run(x.id, func(t *testing.T) {
			sh := provKindsHarness(t, 900)
			st := sh.a.provState()
			st.active = x.id
			shows := func() (missing string) {
				for _, s := range x.texts {
					if !sh.tt.HasText(s) {
						return s
					}
				}
				return ""
			}
			for i := 0; i < 200 && shows() != ""; i++ {
				sh.drainFor(5 * time.Millisecond)
			}
			sh.frames(60)
			voiceShot(t, sh, "prov-"+x.id)
			if s := shows(); s != "" {
				t.Errorf("%s: no %q in %q", x.id, s, sh.tt.Texts())
			}
			for _, b := range sgMeasure(sh.tt).Boxes {
				if b.Kind == "card" && b.H < sgRowPadY*2 {
					t.Errorf("%s: an empty card at %v", x.id, b)
				}
			}
			sAdvOpen["prov-adv-"+x.id] = true
			sh.frames(40)
			voiceShot(t, sh, "prov-"+x.id+"-more")
			delete(sAdvOpen, "prov-adv-"+x.id)
		})
	}
}

// The dialogs: what is needed first, the rest under Advanced.
func TestSettingsProvidersDialogs(t *testing.T) {
	for _, x := range []struct {
		name string
		open func(sh *settingsHarness, st *provState)
	}{
		{"add-model", func(sh *settingsHarness, st *provState) {
			st.adding, st.active = "claude-code-acp", "claude-code-acp"
		}},
		{"custom", func(sh *settingsHarness, st *provState) { sh.a.provOpenCustomDialog(st) }},
		{"acp", func(sh *settingsHarness, st *provState) { st.acpDlg.open = true }},
		{"model", func(sh *settingsHarness, st *provState) {
			sh.a.provOpenOptions(st, "openai", provModel{"id": "gpt-5.6", "name": "GPT-5.6"})
		}},
	} {
		t.Run(x.name, func(t *testing.T) {
			sh := provKindsHarness(t, 900)
			st := sh.a.provState()
			st.active = "openai"
			for i := 0; i < 200 && !sh.tt.HasText("GPT-5.6 mini"); i++ {
				sh.drainFor(5 * time.Millisecond)
			}
			x.open(sh, st)
			sh.frames(40)
			voiceShot(t, sh, "prov-dlg-"+x.name)
			if x.name != "custom" {
				return
			}
			if sh.tt.HasText("Custom Headers") {
				t.Error("the headers show before Advanced is opened")
			}
			st.custom.more = true
			sh.frames(40)
			voiceShot(t, sh, "prov-dlg-custom-more")
		})
	}
}
