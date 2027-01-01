package app

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// Settings → Channels → 钉钉 (yetone/alma-releases#960): the robot's
// Client ID and secret, the test's answer, the Stream connection's state,
// and a turned-away sender taken into the allowlist with one click.
func TestI960DingtalkPage(t *testing.T) {
	chIsolateLocal(t)
	var mu sync.Mutex
	connected := true
	var tested map[string]any
	restarts := 0
	sh := newSettingsHarnessWith(t, "channels", 1600, func(w http.ResponseWriter, r *http.Request) bool {
		mu.Lock()
		defer mu.Unlock()
		switch r.URL.Path {
		case "/api/dingtalk/status":
			last := time.Now().Add(-2 * time.Minute).UnixMilli()
			st := map[string]any{"running": true, "connected": connected, "startedAt": last, "lastEventTime": last, "lastError": nil,
				"blocked": []any{
					map[string]any{"kind": "user", "id": "staff-9", "preview": "hi", "at": last},
					map[string]any{"kind": "group", "id": "cidG==", "preview": "yo", "at": last},
				}}
			if !connected {
				st["lastError"] = "DingTalk: the gateway refused the ticket"
			}
			_ = json.NewEncoder(w).Encode(st)
		case "/api/settings/test-dingtalk":
			b, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(b, &tested)
			_, _ = w.Write([]byte(`{"ok":false,"error":"invalid clientSecret"}`))
		case "/api/dingtalk/restart":
			restarts++
			_, _ = w.Write([]byte(`{"ok":true}`))
		default:
			return false
		}
		return true
	})
	st := pageState[chState](&sh.a.sw, "channels")
	st.tab = "dingtalk"
	sh.frames(10)
	if !sh.tt.HasText("DingTalk bot") || sh.tt.HasText("Client ID (AppKey)") {
		t.Fatalf("off: %q", sh.tt.Texts())
	}
	chUpdate(&sh.a.sw, "dingtalk", "enabled", true)
	chUpdate(&sh.a.sw, "dingtalk", "clientId", "dingTEST")
	chUpdate(&sh.a.sw, "dingtalk", "clientSecret", "s3cret")
	chUpdate(&sh.a.sw, "dingtalk", "allowlistOnly", true)
	waitText := func(text string) {
		t.Helper()
		for i := 0; i < 300 && !sh.tt.HasText(text); i++ {
			sh.frames(1)
		}
		if !sh.tt.HasText(text) {
			t.Fatalf("no %q on screen: %q", text, sh.tt.Texts())
		}
	}
	for _, want := range []string{"Client ID (AppKey)", "Client Secret (AppSecret)", "User allowlist", "Group allowlist", "Connected"} {
		waitText(want)
	}
	userChip, groupChip := "“hi” · staff-9", "“yo” · cidG=="
	waitText(userChip)
	waitText(groupChip)
	if !sh.tt.HasText("Last message 2m ago") {
		t.Errorf("no last message time: %q", sh.tt.Texts())
	}
	chShot(sh.tt, "dingtalk-connected.png")

	sh.click(t, "Test")
	waitText("invalid clientSecret")
	mu.Lock()
	if fmt.Sprint(tested["clientId"], "/", tested["clientSecret"]) != "dingTEST/s3cret" {
		t.Errorf("test sent %v", tested)
	}
	mu.Unlock()

	sh.click(t, userChip)
	sh.frames(5)
	if got := chStrList(sh.a.sw.get("dingtalk.allowedUserIds")); strings.Join(got, ",") != "staff-9" {
		t.Errorf("allowedUserIds = %v", got)
	}
	if got := chStrList(sh.a.sw.get("dingtalk.allowedChatIds")); len(got) != 0 {
		t.Errorf("a user chip went into the group list: %v", got)
	}
	sh.frames(5)
	if sh.tt.HasText(userChip) {
		t.Error("an allowlisted sender is still offered")
	}

	mu.Lock()
	connected = false
	mu.Unlock()
	for i := 0; i < 300 && st.dt.poll.busy; i++ {
		sh.frames(1)
	}
	st.dt.poll.at = time.Time{} // the next poll, not five seconds on
	waitText("Reconnect")
	waitText("DingTalk: the gateway refused the ticket")
	chShot(sh.tt, "dingtalk-down.png")
	sh.click(t, "Reconnect")
	for i := 0; i < 300; i++ {
		mu.Lock()
		n := restarts
		mu.Unlock()
		if n > 0 {
			break
		}
		sh.frames(1)
	}
	mu.Lock()
	defer mu.Unlock()
	if restarts != 1 {
		t.Errorf("restarts = %d", restarts)
	}
}

// Cron delivery offers DingTalk with the other bots.
func TestI960CronPlatform(t *testing.T) {
	found := false
	for _, p := range cronPlatforms {
		found = found || p == "dingtalk"
	}
	if !found || cronPlatformName("dingtalk") != "DingTalk" {
		t.Fatalf("cronPlatforms %v, name %q", cronPlatforms, cronPlatformName("dingtalk"))
	}
	if !a2ChannelAnchors["dingtalk"] {
		t.Error("no Settings anchor for dingtalk")
	}
}
