package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The two switches for Codex sessions kept out of ~/.codex/sessions, chats and
// scheduled tasks, are off, and each saves its own setting. With
// ALMA_E2E_SHOTS the window is drawn before and after.
func TestSettingsCodexEphemeral(t *testing.T) {
	sh := newSettingsHarness(t, "chat", 740)
	sh.tt.SetScale(2)
	sh.a.showSettings("chat", "settings-chat-codex-ephemeral-scheduled")
	sh.frames(200)
	shot := func(name string) {
		dir := os.Getenv("ALMA_E2E_SHOTS")
		if dir == "" {
			return
		}
		f, err := os.Create(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		defer f.Close()
		if err := png.Encode(f, sh.tt.Image()); err != nil {
			t.Fatal(err)
		}
	}
	const chats, scheduled = "chat.codexEphemeralChats", "chat.codexEphemeralScheduled"
	if sh.a.sw.on(chats) || sh.a.sw.on(scheduled) {
		t.Fatal("on without being set")
	}
	shot("codex-ephemeral-off.png")
	saved := func(key string) any {
		sh.mu.Lock()
		defer sh.mu.Unlock()
		chat, _ := sh.puts[len(sh.puts)-1]["chat"].(map[string]any)
		return chat[key]
	}
	n := sh.putCount()
	sh.clickSwitch(t, "Temporary Codex sessions in scheduled tasks")
	sh.waitPut(t, n+1)
	if saved("codexEphemeralScheduled") != true || saved("codexEphemeralChats") == true || !sh.a.sw.on(scheduled) || sh.a.sw.on(chats) {
		t.Fatalf("scheduled on: %v", sh.puts[len(sh.puts)-1])
	}
	sh.frames(60)
	shot("codex-ephemeral-scheduled.png")
	n = sh.putCount()
	sh.clickSwitch(t, "Temporary Codex sessions in chats")
	sh.waitPut(t, n+1)
	if saved("codexEphemeralChats") != true || !sh.a.sw.on(scheduled) {
		t.Fatalf("both on: %v", sh.puts[len(sh.puts)-1])
	}
	sh.frames(60)
	shot("codex-ephemeral-both.png")
	i18n.SetLanguage("zh")
	sh.frames(60)
	if !sh.tt.HasText("定时任务使用临时 Codex 会话") {
		t.Errorf("not in Chinese: %q", sh.tt.Texts())
	}
	shot("codex-ephemeral-both-zh.png")
}
