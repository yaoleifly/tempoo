package app

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Every channel's page through its states: off, on and connected, waiting
// for a code to be scanned, with chats that work in projects of their own,
// and a mailbox with new mail.
func TestChannelStates(t *testing.T) {
	const qr = "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAAAAAA6fptVAAAACklEQVR42mNgAAAAAgABc3UBGAAAAABJRU5ErkJggg=="
	ago := func(d time.Duration) int64 { return time.Now().Add(-d).UnixMilli() }
	var mails []any
	for i, s := range []string{"Invoice for December", "Re: The release film", "Your weekly report"} {
		mails = append(mails, map[string]any{"id": s, "subject": s, "from": []string{"Billing <billing@example.com>", "Ann <ann@example.com>", "Reports <reports@example.com>"}[i],
			"snippet": "A few words of what the mail says, so it can be told apart from the others", "status": "pending", "hasDraft": i == 1, "attachmentCount": 1 - min(i, 1)})
	}
	answers := map[string]any{
		"/api/workspaces":        []any{map[string]any{"id": "w1", "name": "alma"}, map[string]any{"id": "w2", "name": "website"}},
		"/api/channels/telegram": map[string]any{"channels": []any{map[string]any{"externalChatId": "42", "label": "Family"}, map[string]any{"externalChatId": "-100123", "label": "Release room"}}},
		"/api/feishu/status": map[string]any{"running": true, "loggedIn": true, "startedAt": ago(26 * time.Hour), "lastEventTime": ago(3 * time.Minute), "logFile": "/tmp/bot.log",
			"blocked": []any{map[string]any{"kind": "user", "id": "ou_9f2c", "preview": "Is the build out?", "at": ago(time.Minute)}, map[string]any{"kind": "group", "id": "oc_77ab", "preview": "@Alma hello", "at": ago(time.Minute)}}},
		"/api/weixin/status":   map[string]any{"running": true, "loggedIn": true, "startedAt": ago(5 * time.Hour), "lastEventTime": ago(9 * time.Minute), "logFile": "/tmp/bot.log", "bridgeLogFile": "/tmp/bridge.log"},
		"/api/dingtalk/status": map[string]any{"running": true, "connected": true, "lastEventTime": ago(2 * time.Minute), "blocked": []any{map[string]any{"kind": "user", "id": "staff-9", "preview": "hi"}}},
		"/api/raft/status":     map[string]any{"running": true, "connected": true, "agentName": "alma"},
		"/api/email/accounts": []any{
			map[string]any{"id": "e1", "name": "Office", "email": "office@example.com", "enabled": true, "notify": true, "status": "connected", "pendingCount": 3, "imapHost": "imap.example.com", "imapPort": 993},
			map[string]any{"id": "e2", "name": "", "email": "old@example.com", "enabled": true, "status": "error", "statusError": "Invalid credentials (Failure)"}},
		"/api/email/inbox": mails,
	}
	sh := newSettingsHarnessWith(t, "channels", 1500, func(w http.ResponseWriter, r *http.Request) bool {
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/feishu/connect/state":
			m := map[string]any{"phase": "connected", "brand": "feishu", "configured": true, "cliVersion": "1.4.0", "appInfo": map[string]any{"appId": "cli_a1b2c3"}}
			if r.URL.Query().Get("brand") == "lark" {
				m = map[string]any{"phase": "pending_scan", "brand": "lark", "qrDataUrl": qr}
			}
			_ = json.NewEncoder(w).Encode(m)
			return true
		}
		if v, ok := answers[r.URL.Path]; ok {
			_ = json.NewEncoder(w).Encode(v)
			return true
		}
		return false
	})
	st := pageState[chState](&sh.a.sw, "channels")
	shots := func(name string) {
		for _, l := range []string{"en", "zh"} {
			i18n.SetLanguage(l)
			for _, dark := range []bool{false, true} {
				sh.tt.SetDark(dark)
				sh.frames(20)
				speechShot(sh, "channels-"+name+"-"+l+map[bool]string{false: "-light", true: "-dark"}[dark])
			}
		}
		i18n.SetLanguage("en")
		sh.tt.SetDark(false)
		sh.frames(4)
	}
	wait := func(where string, texts ...string) {
		t.Helper()
		for _, s := range texts {
			for i := 0; i < 300 && !sh.tt.HasText(s); i++ {
				sh.frames(1)
			}
			if !sh.tt.HasText(s) {
				t.Errorf("%s: no %q in %q", where, s, sh.tt.Texts())
			}
		}
	}
	hasNot := func(where string, texts ...string) {
		t.Helper()
		for _, s := range texts {
			if sh.tt.HasText(s) {
				t.Errorf("%s: %q shows", where, s)
			}
		}
	}
	open := func(tab string) {
		st.tab = tab
		sh.frames(20)
	}

	open("telegram")
	wait("telegram off", "Telegram bot", "Chat with Alma from Telegram")
	hasNot("telegram off", "Bot token", "Who it answers", "Add chat")
	shots("telegram-off")

	seed := func(section string, v map[string]any) {
		sh.a.sw.seed(section, v)
		sh.frames(20)
	}
	seed("telegram", map[string]any{"enabled": true, "botToken": "123:abc", "defaultModel": "p1:gpt-9", "allowedUserIds": []any{"1004412", "8891223"},
		"channelWorkspaceMap": map[string]any{"42": "w1"}, "channelPromptMap": map[string]any{"42": "Keep answers short."}})
	wait("telegram on", "Bot token", "Allowed users", "1004412", "Projects", "Family", "alma")
	hasNot("telegram on", "Clear inactive chats", "Select project…")
	sh.click(t, "Add chat")
	sh.frames(10)
	wait("adding", "Select project…")
	shots("telegram-on")

	open("discord")
	seed("discord", map[string]any{"enabled": true, "botToken": "abc", "mentionOnly": true})
	wait("discord", "Only when mentioned", "Allowed servers", "Allowed channels", "Every chat uses the default project")
	shots("discord")

	open("feishu")
	seed("feishu", map[string]any{"enabled": true, "allowlistOnly": true, "allowedUserIds": []any{"ou_1"}})
	wait("feishu", "Connected", "Only answer the allowlist", "“Is the build out?” · ou_9f2c", "“@Alma hello” · oc_77ab")
	hasNot("feishu", "cli_a1b2c3", "Last event")
	shots("feishu")

	open("lark")
	seed("lark", map[string]any{"enabled": true})
	wait("lark", "Open the Lark app on your phone")
	shots("lark-scan")

	open("dingtalk")
	seed("dingtalk", map[string]any{"enabled": true, "clientId": "ding1", "clientSecret": "s", "allowlistOnly": true})
	wait("dingtalk", "Connected", "User allowlist", "“hi” · staff-9")
	shots("dingtalk")

	open("weixin")
	seed("weixin", map[string]any{"enabled": true})
	wait("weixin", "Logged in", "Log out")
	shots("weixin")

	open("raft")
	seed("raft", map[string]any{"enabled": true, "credential": "x"})
	wait("raft", "Agent credential")
	shots("raft")

	open("email")
	wait("email", "Email accounts", "Office", "old@example.com", "Invalid credentials", "Invoice for December", "Draft")
	shots("email")
	sh.click(t, "Add account")
	sh.frames(10)
	wait("new account", "New account", "Email address", "Password")
	hasNot("new account", "IMAP server")
	shots("email-new")
	for _, s := range sh.tt.Texts() {
		if strings.Contains(s, "{{") {
			t.Errorf("a placeholder shows: %q", s)
		}
	}
}
