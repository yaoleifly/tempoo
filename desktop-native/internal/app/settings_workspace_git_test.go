package app

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/egoist/mygo/ui"
)

func TestSettingsGitWorkflow(t *testing.T) {
	prev := sAdvOpen
	sAdvOpen = map[string]bool{}
	t.Cleanup(func() { sAdvOpen = prev })
	sh := newSettingsHarness(t, "general", 1400)
	sh.a.settingsTree = map[string]any{
		"git":     map[string]any{"commitMessageLanguage": "ja"},
		"general": map[string]any{"theme": "light", "worktreesDir": "/worktrees"},
	}
	sh.frames(12)
	sh.tt.Key(0, ui.KeySlash)
	sh.frames(2)
	sh.tt.Type("branch prefix")
	sh.frames(6)
	sh.tt.Key(0, ui.KeyEnter)
	sh.frames(10)
	if sh.a.sw.tab != "workspace" || !sh.tt.HasText("Worktree folder") || !sh.tt.HasText("Branch prefix") {
		t.Fatalf("search did not open Projects → Advanced: %q", sh.tt.Texts())
	}
	if sh.a.sw.on("git.pushAfterCommit") || sh.putCount() != 0 {
		t.Fatal("viewing Git defaults must not enable push or write settings")
	}
	for _, title := range []string{"Default Git remote", "Default base branch", "Branch prefix", "Push after commit", "Commit message instructions"} {
		hits := sh.a.settingsSearch(title)
		if len(hits) == 0 || hits[0].tab != "workspace" || !wsAdvancedAnchors[hits[0].anchor] {
			t.Errorf("search for %q missed Advanced: %v", title, hits)
		}
	}

	// Type one character per frame, including a temporarily invalid branch
	// and whitespace that must survive until the next word arrives.
	for _, field := range []struct{ title, text string }{
		{"Default Git remote", "upstream"},
		{"Default base branch", "release/v2"},
		{"Branch prefix", "team/"},
		{"Commit message instructions", "Use Chinese\n写 摘要"},
	} {
		sh.clickSwitch(t, field.title) // the field follows the title and has the same label
		sh.frames(2)
		for _, r := range field.text {
			if r == '\n' {
				sh.tt.Key(0, ui.KeyEnter)
			} else {
				sh.tt.Type(string(r))
			}
			sh.frames(1)
		}
	}
	sh.frames(50)
	before := sh.putCount()
	sh.clickSwitch(t, "Push after commit")
	sh.waitPut(t, before+1)
	sh.mu.Lock()
	patch := sh.puts[len(sh.puts)-1]
	sh.mu.Unlock()
	git, _ := patch["git"].(map[string]any)
	if git["defaultRemote"] != "upstream" || git["defaultBaseBranch"] != "release/v2" || git["branchPrefix"] != "team/" ||
		git["pushAfterCommit"] != true || git["commitInstructions"] != "Use Chinese\n写 摘要" || git["commitMessageLanguage"] != "ja" ||
		patch["general"] != nil || sh.a.sw.str(wsWorktreesDirPath) != "/worktrees" {
		t.Fatalf("saved settings: %v", patch)
	}
	sh.frames(6)
	sh.clickSwitch(t, "Push after commit")
	sh.waitPut(t, before+2)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.puts[len(sh.puts)-1]["git"].(map[string]any)["pushAfterCommit"] != false {
		t.Fatal("could not turn off push after commit")
	}
}

func TestSettingsGitInvalidNameCanBeCorrected(t *testing.T) {
	prev := sAdvOpen
	sAdvOpen = map[string]bool{"workspace": true}
	t.Cleanup(func() { sAdvOpen = prev })
	sh := newSettingsHarness(t, "workspace", 1400)
	sh.frames(12)
	sh.clickSwitch(t, "Default base branch")
	sh.frames(2)
	sh.tt.Type("feature/")
	sh.frames(48)
	if !sh.tt.HasText("Not saved") || sh.putCount() != 0 {
		t.Fatalf("invalid branch: %d writes, %q", sh.putCount(), sh.tt.Texts())
	}
	sh.tt.Type("fix")
	sh.waitPut(t, 1)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if sh.tt.HasText("Not saved") || sh.puts[0]["git"].(map[string]any)["defaultBaseBranch"] != "feature/fix" {
		t.Fatalf("corrected draft: %v", sh.puts)
	}
}

// The value from before the edit outlives a name that is not valid, not the
// part of it that was on the way.
func TestSettingsGitInvalidNameKeepsTheOldOne(t *testing.T) {
	prev := sAdvOpen
	sAdvOpen = map[string]bool{"workspace": true}
	t.Cleanup(func() { sAdvOpen = prev })
	sh := newSettingsHarness(t, "workspace", 1400)
	sh.a.settingsTree = map[string]any{"git": map[string]any{"branchPrefix": "team/"}}
	sh.frames(12)
	sh.clickSwitch(t, "Branch prefix")
	sh.frames(2)
	sh.tt.Key(ui.Cmd, ui.KeyA)
	for _, r := range "my team/" {
		sh.tt.Type(string(r))
		sh.frames(2)
	}
	sh.frames(50)
	if got := sh.a.sw.str("git.branchPrefix"); !sh.tt.HasText("Not saved") || got != "team/" {
		t.Errorf("kept %q, %q", got, sh.tt.Texts())
	}
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if n := len(sh.puts); n > 0 && sh.puts[n-1]["git"].(map[string]any)["branchPrefix"] != "team/" {
		t.Errorf("saved %v", sh.puts)
	}
}

// A name that was saved, or is on its way to the server, stays when the text
// goes on to one that is not valid.
func TestSettingsGitInvalidNameKeepsTheAutosavedOne(t *testing.T) {
	prev := sAdvOpen
	sAdvOpen = map[string]bool{"workspace": true}
	t.Cleanup(func() { sAdvOpen = prev })
	for _, inFlight := range []bool{false, true} {
		arrived, answer := make(chan struct{}, 8), make(chan struct{})
		release := sync.OnceFunc(func() { close(answer) })
		sh := newSettingsHarnessWith(t, "workspace", 1400, func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method == http.MethodPut {
				arrived <- struct{}{}
				<-answer
			}
			return false
		})
		t.Cleanup(release) // the server waits for its handlers to close
		sh.a.settingsTree = map[string]any{"git": map[string]any{"branchPrefix": "team/"}}
		sh.frames(12)
		sh.clickSwitch(t, "Branch prefix")
		sh.frames(2)
		sh.tt.Key(ui.Cmd, ui.KeyA)
		sh.tt.Type("ops/")
		for i := 0; i < 300 && len(arrived) == 0; i++ {
			sh.frames(1)
		}
		if len(arrived) != 1 {
			t.Fatalf("%d saves of a valid name, want 1", len(arrived))
		}
		if !inFlight {
			release()
			sh.waitPut(t, 1)
			sh.frames(50)
		}
		sh.tt.Type("..")
		sh.frames(2)
		release()
		sh.waitPut(t, 1)
		sh.frames(50)
		if got := sh.a.sw.str("git.branchPrefix"); !sh.tt.HasText("Not saved") || got != "ops/" || sh.putCount() != 1 {
			t.Errorf("in flight %v: %q after %d writes, %q", inFlight, got, sh.putCount(), sh.tt.Texts())
		}
	}
}

// Text that is not valid writes nothing, so what another client saved while
// the field had the focus stays.
func TestSettingsGitInvalidNameKeepsAnotherClientsValue(t *testing.T) {
	prev := sAdvOpen
	sAdvOpen = map[string]bool{"workspace": true}
	t.Cleanup(func() { sAdvOpen = prev })
	for _, tc := range []struct {
		name  string
		saved map[string]any
		typed string // valid, and not saved yet when the other client's value arrives
	}{
		{"nothing typed", map[string]any{"git": map[string]any{"branchPrefix": "team/"}}, ""},
		{"never set", map[string]any{}, "f"},
	} {
		sh := newSettingsHarnessWith(t, "workspace", 1400, func(w http.ResponseWriter, r *http.Request) bool {
			if r.Method != http.MethodGet || r.URL.Path != "/api/settings" {
				return false
			}
			w.Write([]byte(`{"git":{"branchPrefix":"ops/"}}`))
			return true
		})
		sh.a.settingsTree = tc.saved
		sh.frames(12)
		sh.clickSwitch(t, "Branch prefix")
		sh.frames(2)
		if tc.typed != "" {
			sh.tt.Type(tc.typed)
			sh.frames(1)
		}
		sh.a.loadSettings(sh.a.client) // what the settings WebSocket asks for
		sh.frames(2)
		sh.tt.Type("..")
		sh.frames(50)
		if got := sh.a.sw.str("git.branchPrefix"); !sh.tt.HasText("Not saved") || got != "ops/" {
			t.Errorf("%s: %q, %q", tc.name, got, sh.tt.Texts())
		}
		sh.mu.Lock()
		for _, put := range sh.puts {
			if git, ok := put["git"]; ok {
				t.Errorf("%s: wrote %v", tc.name, git)
			}
		}
		sh.mu.Unlock()
	}
}

func TestSettingsGitLimits(t *testing.T) {
	for _, value := range []string{"-option", "a..b", "@", "a@{b", "a/", "a//b", ".hidden", "x/.y", "x.lock/y", "a.", "a b", "a:b", "a\x7f", strings.Repeat("界", 34)} {
		if wsGitWarning("git.defaultRemote", value) == "" {
			t.Errorf("accepted invalid remote %q", value)
		}
	}
	for _, tc := range []struct{ path, limit string }{
		{"git.defaultBaseBranch", strings.Repeat("界", 33) + "a"},
		{"git.branchPrefix", strings.Repeat("p", 98) + "/"},
		{"git.commitInstructions", strings.Repeat("界", 4000)},
	} {
		if wsGitWarning(tc.path, "") != "" || wsGitWarning(tc.path, tc.limit) != "" || wsGitWarning(tc.path, tc.limit+"a") == "" {
			t.Errorf("%s must allow clearing and accept up to the limit", tc.path)
		}
	}
}
