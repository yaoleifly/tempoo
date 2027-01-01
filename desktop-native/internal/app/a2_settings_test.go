package app

import (
	"encoding/json"
	"reflect"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestA2Pulse(t *testing.T) {
	for _, tc := range []struct {
		at             time.Duration
		spread, alphaA float32
	}{
		{0, 0, 0.4}, {125 * time.Millisecond, 3.864, 0.0136}, {250 * time.Millisecond, 0, 0}, {time.Second, 0, 0},
	} {
		s, al := a2Pulse(tc.at)
		if abs32(s-tc.spread) > 0.01 || abs32(al-tc.alphaA) > 0.01 {
			t.Errorf("a2Pulse(%v) = %v, %v; want %v, %v", tc.at, s, al, tc.spread, tc.alphaA)
		}
	}
}

func abs32(f float32) float32 {
	if f < 0 {
		return -f
	}
	return f
}

func TestA2ProviderReady(t *testing.T) {
	for _, tc := range []struct {
		p    api.ProvConfig
		want bool
	}{
		{api.ProvConfig{Enabled: false, APIKey: "k"}, false},
		{api.ProvConfig{Enabled: true, APIKey: "k"}, true},
		{api.ProvConfig{Enabled: true, Type: "plugin", APIKey: "k"}, false},
		{api.ProvConfig{Enabled: true, Type: "plugin", IsAuthenticated: true}, true},
		{api.ProvConfig{Enabled: true, Type: "custom", BaseURL: "http://x"}, true},
		{api.ProvConfig{Enabled: true, Type: "openai"}, false},
	} {
		if got := a2ProviderReady(tc.p); got != tc.want {
			t.Errorf("a2ProviderReady(%+v) = %v", tc.p, got)
		}
	}
}

func TestA2TTSSetMergesDefaults(t *testing.T) {
	s := &settingsWindow{}
	s.begin(map[string]any{"tts": map[string]any{"voiceId": "v1"}})
	a2TTSSet(s, "autoPlay", true)
	got := s.get("tts")
	want := map[string]any{"provider": "elevenlabs", "apiKey": "", "voiceId": "v1", "autoPlay": true}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("tts = %#v", got)
	}
}

func TestA2SearchKeywordAliases(t *testing.T) {
	for _, tab := range []string{"workspace", "mcp", "whisper", "ui", "themeConfig", "websearch"} {
		if len(settingsSearchKeywords[tab]) == 0 {
			t.Errorf("no keywords under tab id %q", tab)
		}
	}
}

func TestA2TrueDefaults(t *testing.T) {
	s := &settingsWindow{}
	s.begin(map[string]any{"general": map[string]any{}})
	for _, k := range []string{"general.quickChatInjectScreenContext", "general.analyticsEnabled"} {
		if v := s.get(k); v != true {
			t.Errorf("%s = %v, want true", k, v)
		}
	}
}

// A profile that never stored auto-approve shows it off, as the server
// reads it (toolapproval.AutoApproveOn wants a stored true): shown on, the
// switch said yes while every command still asked (#301; X: @T_t__biu).
func TestA2AutoApproveOffUntilStored(t *testing.T) {
	const k = "security.autoApproveToolRequests"
	for _, c := range []struct {
		tree map[string]any
		want bool
	}{
		{map[string]any{}, false},
		{map[string]any{"security": map[string]any{}}, false},
		{map[string]any{"security": map[string]any{"autoApproveToolRequests": false}}, false},
		{map[string]any{"security": map[string]any{"autoApproveToolRequests": true}}, true},
	} {
		s := &settingsWindow{}
		s.begin(c.tree)
		if got := s.on(k); got != c.want {
			t.Errorf("%v shows %v, want %v", c.tree, got, c.want)
		}
	}
	// Restore defaults puts it back to off, never on.
	if d, ok := settingDefault(k); !ok || d != false {
		t.Errorf("default = %v (%v), want false", d, ok)
	}
}

func TestA2ReadyCopy(t *testing.T) {
	if ti, _ := a2ReadyCopy("zh-CN", "1.2.3"); !strings.Contains(ti, "1.2.3") || !strings.Contains(ti, "已下载") {
		t.Errorf("zh: %q", ti)
	}
	if ti, b := a2ReadyCopy("en", "1.2.3"); ti != "Alma v1.2.3 is ready" || b != "Restart Alma to finish updating." {
		t.Errorf("en: %q %q", ti, b)
	}
	if ti, _ := a2SilentCopy("ja", ""); ti != "Alma を更新中" {
		t.Errorf("ja silent: %q", ti)
	}
}

func TestA2ACPAuthMethods(t *testing.T) {
	if m := a2ACPAuthMethods("unknown-acp", false); len(m) != 0 {
		t.Errorf("built-in unknown: %v", m)
	}
	m := a2ACPAuthMethods("unknown-acp", true)
	var ids []string
	for _, x := range m {
		ids = append(ids, x.id)
	}
	want := []string{"google-account", "gemini-api-key", "chatgpt", "codex-api-key", "openai-api-key"}
	if !reflect.DeepEqual(ids, want) {
		t.Errorf("custom union = %v", ids)
	}
	if m := a2ACPAuthMethods("gemini", true); len(m) != 2 {
		t.Errorf("gemini = %v", m)
	}
}

func TestA2ModelIDName(t *testing.T) {
	var data []any
	if err := json.Unmarshal([]byte(`["gpt-4o", 7, {"id":"m1","name":"Model One"}, {"name":"only-name"}, {"slug":"s"}, {"id":"x","name":{"id":"nested"}}]`), &data); err != nil {
		t.Fatal(err)
	}
	want := [][2]string{{"gpt-4o", "gpt-4o"}, {"7", "7"}, {"m1", "Model One"}, {"only-name", "only-name"}, {"s", "s"}, {"x", "nested"}}
	for i, item := range data {
		id, name := a2ModelIDName(item)
		if id != want[i][0] || name != want[i][1] {
			t.Errorf("%d: %q %q, want %v", i, id, name, want[i])
		}
	}
	var r api.ProvModels
	if err := json.Unmarshal([]byte(`{"data":[{"id":"a"}]}`), &r); err != nil || len(r.Data) != 1 {
		t.Errorf("ProvModels with object data: %v %v", r, err)
	}
}

func TestA2PersonFrontmatterKeepsUnknownKeys(t *testing.T) {
	var fm api.PersonFrontmatter
	if err := json.Unmarshal([]byte(`{"telegram_id":"t","team_member_id":"m","nickname":"Bo","tags":["a"]}`), &fm); err != nil {
		t.Fatal(err)
	}
	fm.TelegramID, fm.DiscordID = "", "d"
	b, err := json.Marshal(fm)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal(b, &got)
	want := map[string]any{"discord_id": "d", "team_member_id": "m", "nickname": "Bo", "tags": []any{"a"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("saved frontmatter = %v", got)
	}
}

func TestA2QuickChatAcc(t *testing.T) {
	want := "Ctrl+Shift+K"
	if runtime.GOOS == "darwin" {
		want = "Cmd+Shift+K"
	}
	if got := a2QuickChatAcc("Ctrl+Shift+K"); got != want {
		t.Errorf("acc = %q, want %q", got, want)
	}
	v := "Alt+Q"
	a2QuickLive = &v
	if got := a2QuickChatAcc("Ctrl+Shift+Space"); got != "Alt+Q" || a2QuickLive != nil {
		t.Errorf("live = %q (one-shot cleared: %v)", got, a2QuickLive == nil)
	}
}

func TestA2AvatarDataURL(t *testing.T) {
	b, err := a2AvatarGet("data:image/png;base64,aGVsbG8=")
	if err != nil || string(b) != "hello" {
		t.Errorf("data url = %q %v", b, err)
	}
}

func TestA2AdoptConfig(t *testing.T) {
	cd := &dataSCfgCard{doc: &api.ConfigDoc{Config: map[string]any{"a": 1.0}}}
	a2AdoptConfig(cd, &api.ConfigDoc{Config: map[string]any{"a": 2.0, "b": true}}, nil)
	if cd.doc.Config["a"] != 2.0 || cd.doc.Config["b"] != true {
		t.Errorf("not adopted: %v", cd.doc.Config)
	}
	cd.saving = 1
	a2AdoptConfig(cd, &api.ConfigDoc{Config: map[string]any{"a": 3.0}}, nil)
	if cd.doc.Config["a"] != 2.0 {
		t.Errorf("adopted while a later save is in flight")
	}
}

func TestA2NoneValue(t *testing.T) {
	if a2NoneValue("memory.toolModel") != "" || a2NoneValue("") != nil {
		t.Error("a2NoneValue")
	}
}
