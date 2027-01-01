package app

import (
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The bot editor's Channels: the chats that belong to the bot (their
// messages continue its DM thread), bound from the chats Alma knows and
// unbound in place (X: Ari_Yin_).
func TestBotsChannelBindings(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	bound := `[{"platform":"feishu","chatId":"oc_1","name":"产品群"}]`
	sh := newSettingsHarnessWith(t, "bots", 2400, func(w http.ResponseWriter, r *http.Request) bool {
		switch {
		case r.URL.Path == "/api/bots":
			mu.Lock()
			ch := bound
			mu.Unlock()
			w.Write([]byte(`{"bots":[{"id":"mira","slug":"mira","name":"Mira","enabled":true,"dmThreadId":"dm_mira","channels":` + ch + `},{"id":"kai","slug":"kai","name":"Kai","enabled":true,"channels":[{"platform":"weixin","chatId":"wx_1","name":"Yin"}]}],"proposals":[]}`))
			return true
		case r.URL.Path == "/api/groups/targets":
			w.Write([]byte(`{"targets":[{"targetKind":"team_channel","platform":"team","targetId":"t1","targetName":"General"},
				{"targetKind":"external_group","platform":"feishu","targetId":"oc_1","targetName":"产品群"},
				{"targetKind":"external_group","platform":"telegram","targetId":"42","targetName":"Me"},
				{"targetKind":"external_group","platform":"weixin","targetId":"wx_1","targetName":"Yin"}],
				"memberships":[],"bindings":[{"platform":"feishu","chatId":"oc_1","name":"产品群","botId":"mira"},{"platform":"weixin","chatId":"wx_1","name":"Yin","botId":"kai"}]}`))
			return true
		case strings.HasSuffix(r.URL.Path, "/channels"):
			body, _ := io.ReadAll(r.Body)
			mu.Lock()
			calls = append(calls, r.Method+" "+r.URL.Path+"?"+r.URL.RawQuery+" "+string(body))
			if r.Method == http.MethodDelete {
				bound = `[]`
			}
			mu.Unlock()
			w.Write([]byte(`{"id":"mira","slug":"mira","name":"Mira","enabled":true}`))
			return true
		}
		return false
	})
	sh.a.botsRefresh()
	sh.frames(40)

	menu := func(button string) []string {
		t.Helper()
		sh.click(t, button)
		sh.frames(2)
		return sh.tt.Menu()
	}
	for _, s := range []string{"Channels", "产品群", "Feishu", "Unbind", "Group chats"} {
		if !sh.tt.HasText(s) {
			t.Errorf("missing %q\ntexts: %q", s, sh.tt.Texts())
		}
	}
	// A bound chat is not offered again, nor is a Team channel: like the
	// Team channel they show only in Group chats' list, while an unbound
	// chat shows in both.
	if got, want := menu("Add a chat"), []string{"[Telegram] Me", "[WeChat] Yin · Kai", "-", "By chat ID…"}; !slices.Equal(got, want) {
		t.Errorf("chats to add: %q, want %q", got, want)
	}
	sh.tt.CloseMenu()
	if got, want := menu("Join a group"), []string{"[Team] General", "[Feishu] 产品群", "[Telegram] Me", "[WeChat] Yin", "-", "By chat ID…"}; !slices.Equal(got, want) {
		t.Errorf("groups to join: %q, want %q", got, want)
	}
	sh.tt.CloseMenu()
	artThumbShot(t, sh.tt, "bots-channels-en")

	i18n.SetLanguage("zh-CN")
	sh.frames(4)
	for _, s := range []string{"渠道", "产品群", "飞书", "解除绑定"} {
		if !sh.tt.HasText(s) {
			t.Errorf("zh missing %q\ntexts: %q", s, sh.tt.Texts())
		}
	}
	if got, want := menu("添加会话"), []string{"[Telegram] Me", "[微信] Yin · Kai", "-", "按会话 ID…"}; !slices.Equal(got, want) {
		t.Errorf("zh chats to add: %q, want %q", got, want)
	}
	sh.tt.CloseMenu()
	artThumbShot(t, sh.tt, "bots-channels-zh")
	i18n.SetLanguage("en")
	sh.frames(4)

	menu("Add a chat")
	if err := sh.tt.ChooseMenuItem("[WeChat] Yin · Kai"); err != nil {
		t.Fatal(err)
	}
	sh.frames(20)
	sh.click(t, "Unbind")
	sh.frames(20)
	menu("Add a chat")
	if err := sh.tt.ChooseMenuItem("By chat ID…"); err != nil {
		t.Fatal(err)
	}
	sh.frames(4)
	if !sh.tt.HasText("Chat ID") {
		t.Fatalf("manual entry did not open: %q", sh.tt.Texts())
	}

	mu.Lock()
	defer mu.Unlock()
	if len(calls) != 2 {
		t.Fatalf("calls %q", calls)
	}
	var body map[string]any
	parts := strings.SplitN(calls[0], " ", 3)
	if parts[0] != "POST" || parts[1] != "/api/bots/mira/channels?" || json.Unmarshal([]byte(parts[2]), &body) != nil ||
		body["platform"] != "weixin" || body["chatId"] != "wx_1" || body["name"] != "Yin" {
		t.Errorf("bind call %q", calls[0])
	}
	if !strings.HasPrefix(calls[1], "DELETE /api/bots/mira/channels?chatId=oc_1&platform=feishu") {
		t.Errorf("unbind call %q", calls[1])
	}
}
