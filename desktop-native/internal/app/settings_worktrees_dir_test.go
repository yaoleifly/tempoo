package app

import (
	"encoding/json"
	"image/png"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"
)

// Settings → Projects → Advanced → Worktree folder: the search finds it and
// opens the fold; the field shows the default; the picker's folder is saved
// as general.worktreesDir (X: @lingran7031).
func TestSettingsWorktreesDir(t *testing.T) {
	sh := newSettingsHarness(t, "general", 1200)
	sh.frames(20)
	sh.tt.Key(0, ui.KeySlash)
	sh.frames(2)
	sh.tt.Type("worktree folder")
	sh.frames(10)
	if len(sh.a.sw.srch.hits) == 0 || sh.a.sw.srch.hits[0].title != "Worktree folder" {
		t.Fatalf("hits for worktree folder: %q", sh.tt.Texts())
	}
	sh.tt.Key(0, ui.KeyEnter)
	sh.frames(10)
	if sh.a.sw.tab != "workspace" || a2Anc.id != "settings-workspace-worktrees-dir" {
		t.Fatalf("tab %q anchor %q", sh.a.sw.tab, a2Anc.id)
	}
	if !sh.tt.HasText("Worktree folder") {
		t.Fatalf("Advanced didn't open on the row: %q", sh.tt.Texts())
	}
	wtdShot(t, sh.tt, "settings-worktrees-dir")
	if def := sh.a.wsDirDefault("alma", "worktrees"); filepath.Base(def) != "worktrees" || !filepath.IsAbs(def) {
		t.Errorf("placeholder %q", def)
	}
	picked := filepath.Join(t.TempDir(), "big", "worktrees")
	d1HdsPickHook = func() string { return picked }
	t.Cleanup(func() { d1HdsPickHook = nil })
	before := sh.putCount()
	wtdPick(t, sh, "Worktree folder")
	if got := sh.a.sw.str(wsWorktreesDirPath); got != picked {
		t.Fatalf("setting %q, want %q", got, picked)
	}
	if got := sh.a.sw.str(wsChatsDirPath); got != "" {
		t.Fatalf("the chat folder is %q too", got)
	}
	wtdShot(t, sh.tt, "settings-worktrees-dir-picked")
	sh.waitPut(t, before+1)
	sh.mu.Lock()
	last := sh.puts[len(sh.puts)-1]
	sh.mu.Unlock()
	g, _ := last["general"].(map[string]any)
	if g["worktreesDir"] != picked {
		t.Errorf("saved %v", last)
	}
}

// Settings → Projects → Advanced → Chat folder: found by the search, its
// placeholder is ~/Documents/Alma, and the picker's folder is saved as
// general.sessionWorkspaceRoot (Discord: aLezy).
func TestSettingsChatsDir(t *testing.T) {
	sh := newSettingsHarness(t, "general", 1200)
	sh.frames(20)
	sh.tt.Key(0, ui.KeySlash)
	sh.frames(2)
	sh.tt.Type("chat folder")
	sh.frames(10)
	if len(sh.a.sw.srch.hits) == 0 || sh.a.sw.srch.hits[0].title != "Chat folder" {
		t.Fatalf("hits for chat folder: %q", sh.tt.Texts())
	}
	sh.tt.Key(0, ui.KeyEnter)
	sh.frames(10)
	if sh.a.sw.tab != "workspace" || a2Anc.id != "settings-workspace-chats-dir" || !sh.tt.HasText("Chat folder") {
		t.Fatalf("tab %q anchor %q: %q", sh.a.sw.tab, a2Anc.id, sh.tt.Texts())
	}
	if def := sh.a.wsDirDefault("Documents", "Alma"); !strings.HasSuffix(filepath.ToSlash(def), "/Documents/Alma") || !filepath.IsAbs(def) {
		t.Errorf("placeholder %q", def)
	}
	picked := filepath.Join(t.TempDir(), "big", "chats")
	d1HdsPickHook = func() string { return picked }
	t.Cleanup(func() { d1HdsPickHook = nil })
	before := sh.putCount()
	wtdPick(t, sh, "Chat folder")
	wtdShot(t, sh.tt, "settings-chats-dir-picked")
	sh.waitPut(t, before+1)
	sh.mu.Lock()
	last := sh.puts[len(sh.puts)-1]
	sh.mu.Unlock()
	g, _ := last["general"].(map[string]any)
	if g["sessionWorkspaceRoot"] != picked || g["worktreesDir"] != nil {
		t.Errorf("saved %v", last)
	}
}

// Settings → Data → Cloud Sync: a folder picked while sync is off goes with
// Enable; picked while it is on, it moves the snapshot there at once
// (Discord: aLezy).
func TestSettingsCloudSyncFolder(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	enabled, dir := false, "/default/AlmaSync"
	sh := newSettingsHarnessWith(t, "data", 1200, func(w http.ResponseWriter, r *http.Request) bool {
		if !strings.HasPrefix(r.URL.Path, "/api/cloud-sync/") {
			return false
		}
		mu.Lock()
		defer mu.Unlock()
		switch action := strings.TrimPrefix(r.URL.Path, "/api/cloud-sync/"); action {
		case "state":
			_ = json.NewEncoder(w).Encode(map[string]any{"enabled": enabled, "syncDir": dir, "lastSnapshotAt": nil})
			return true
		case "enable":
			var body struct{ SyncDir string }
			_ = json.NewDecoder(r.Body).Decode(&body)
			if enabled = true; body.SyncDir != "" {
				dir = body.SyncDir
			}
			calls = append(calls, "enable "+body.SyncDir)
		default:
			calls = append(calls, action)
		}
		w.Write([]byte(`{"success":true}`))
		return true
	})
	said := func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(calls, ", ")
	}
	sh.until(t, "the folder it has", func() bool { return sh.tt.HasText("/default/AlmaSync") })
	first, second := t.TempDir(), t.TempDir()
	picked := first
	d1HdsPickHook = func() string { return picked }
	t.Cleanup(func() { d1HdsPickHook = nil })
	sh.click(t, "Choose folder…")
	sh.until(t, "the folder picked", func() bool { return sh.tt.HasText(first) })
	if got := said(); got != "" {
		t.Fatalf("picking while sync is off asked for %s", got)
	}
	sh.clickSwitch(t, "Sync settings between computers")
	want := "enable " + first + ", push-snapshot"
	sh.until(t, "sync on", func() bool { return said() == want && sh.tt.HasText("Sync now") })
	wtdShot(t, sh.tt, "settings-cloud-folder")

	// On: the snapshot moves at once; someone else's snapshot.json is left be.
	if err := os.WriteFile(filepath.Join(second, "snapshot.json"), []byte(`{"name":"mine"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	picked = second
	sh.click(t, "Choose folder…")
	moved := filepath.Join(second, "AlmaSync")
	want += ", enable " + moved + ", push-snapshot"
	sh.until(t, "the snapshot moved", func() bool { return said() == want && sh.tt.HasText(moved) })
}

func TestDataSCloudFolder(t *testing.T) {
	for in, own := range map[string]bool{
		"": true,
		`{"version":1,"createdAt":"2026-12-25T00:00:00.000Z","settings":{}}`: true,
		`{"version":1}`: false,
		`not json`:      false,
	} {
		dir := t.TempDir()
		if in != "" {
			if err := os.WriteFile(filepath.Join(dir, "snapshot.json"), []byte(in), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		want := dir
		if !own {
			want = filepath.Join(dir, "AlmaSync")
		}
		if got := dataSCloudFolder(dir); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

// wtdPick clicks the folder button of the row titled title.
func wtdPick(t *testing.T, sh *settingsHarness, title string) {
	t.Helper()
	rows, btns := sh.tt.FindAll(title), sh.tt.FindAll("Choose folder…")
	for _, row := range rows {
		mid := row.Y + row.H/2
		for _, r := range btns {
			if r.Y < mid && mid < r.Y+r.H {
				sh.tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
				sh.frames(3)
				return
			}
		}
	}
	t.Fatalf("no folder button beside %q at %v: %v", title, rows, btns)
}

// wtdShot writes the window to $ALMA_E2E_SHOTS/name.png, if set.
func wtdShot(t *testing.T, tt *ui.Tester, name string) {
	dir := os.Getenv("ALMA_E2E_SHOTS")
	if dir == "" {
		return
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
