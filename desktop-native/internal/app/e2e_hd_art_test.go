//go:build e2e

package app

// The artifacts dock in a herdr chat (hd_art.go), against the sandboxed
// server: p2 runs in a repo's src folder, p1 in a git worktree of that
// repo. Each chat's dock shows its own folder's files, its own tool calls'
// changes and its own terminals, started in the chat's folder; a closed
// chat's terminals are killed.

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// hdArtBrowser, set by the real-engine build (e2e_hd_art_real_test.go),
// shows u in the dock's Browser tab on a real web view and shoots it.
var hdArtBrowser func(t *testing.T, e *hdcE2E, u, name string)

const hdArtPage = `<!doctype html><html><head><title>Herdr dock page</title><style>
body{margin:0;font:15px -apple-system,system-ui,sans-serif;color:#1f2328;background:#f6f8fa}
main{padding:28px 24px}h1{font-size:22px;margin:0 0 8px}p{margin:0 0 14px;line-height:1.5}
.card{background:#fff;border:1px solid #d0d7de;border-radius:10px;padding:14px 16px;max-width:360px}
code{font:13px ui-monospace,Menlo,monospace;background:#eaeef2;padding:1px 5px;border-radius:5px}
html.dark body{background:#0d1117;color:#e6edf3}html.dark .card{background:#161b22;border-color:#30363d}html.dark code{background:#21262d}
</style></head><body><main><h1>Hello from the herdr dock</h1><p>This page is served on <code>127.0.0.1</code> and opened in the chat's Browser tab.</p>
<div class="card"><b>bye()</b> landed in <code>src/main.ts</code>.</div></main></body></html>`

func hdArtSh(t *testing.T, dir, cmd string) {
	t.Helper()
	c := exec.Command("sh", "-c", cmd)
	c.Dir = dir
	c.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Demo", "GIT_AUTHOR_EMAIL=demo@example.com",
		"GIT_COMMITTER_NAME=Demo", "GIT_COMMITTER_EMAIL=demo@example.com")
	if out, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", cmd, err, out)
	}
}

func hdArtTool(id, name string, input map[string]any) map[string]any {
	return map[string]any{"id": id, "kind": "tool", "time": "2026-11-28T09:00:30Z", "tool": map[string]any{
		"id": id, "name": name, "summary": filepath.Base(input["file_path"].(string)), "done": true, "result": "ok", "input": input}}
}

// hdArtChat sets a chat's transcript and folder.
func hdArtChat(fx *hdcFixture, pane, cwd, branch string, items []any) {
	var chat map[string]any
	json.Unmarshal(fx.Chats[pane], &chat)
	chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
	st, _ := chat["settings"].(map[string]any)
	st["cwd"], st["gitBranch"] = cwd, branch
	fx.Chats[pane], _ = json.Marshal(chat)
	for i := range fx.Snapshot.Panes {
		if fx.Snapshot.Panes[i].PaneID == pane {
			fx.Snapshot.Panes[i].Cwd = cwd
			fx.Snapshot.Panes[i].Status = "idle"
		}
	}
}

// hdArtSnapshot is the sidebar's snapshot with each pane's folder set, and
// the panes in drop left out.
func hdArtSnapshot(raw string, cwd map[string]string, drop ...string) string {
	var snap map[string]any
	json.Unmarshal([]byte(raw), &snap)
	panes, _ := snap["panes"].([]any)
	var keep []any
	for _, p := range panes {
		m, _ := p.(map[string]any)
		id, _ := m["pane_id"].(string)
		gone := false
		for _, d := range drop {
			gone = gone || d == id
		}
		if gone {
			continue
		}
		if c, ok := cwd[id]; ok {
			m["cwd"] = c
			m["agent_status"] = "idle"
		}
		keep = append(keep, m)
	}
	snap["panes"] = keep
	b, _ := json.Marshal(snap)
	return string(b)
}

func TestE2EHdArtifacts(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		if r.URL.Path == "/frame" { // the page at a panel's size (e2e_hd_art_real_test.go)
			_, _ = fmt.Fprintf(w, `<!doctype html><body style="margin:0"><iframe id="f" src="/" style="border:0;display:block;width:%spx;height:%spx"></iframe>`, r.URL.Query().Get("w"), r.URL.Query().Get("h"))
			return
		}
		_, _ = w.Write([]byte(hdArtPage))
	}))
	t.Cleanup(page.Close)
	for _, dark := range []bool{false, true} {
		scheme := artScheme(dark)
		t.Run(scheme, func(t *testing.T) {
			name := func(s string) string { return "hd-art-" + s + "-" + scheme }
			// Repo A, with the changes artSeedRepo leaves; B, a worktree of
			// it on its own branch with changes of its own.
			repoA, err := filepath.EvalSymlinks(artSeedRepo(t))
			if err != nil {
				t.Fatal(err)
			}
			wtRoot, err := os.MkdirTemp("", "alma-e2e-wt-")
			if err != nil {
				t.Fatal(err)
			}
			wtRoot, _ = filepath.EvalSymlinks(wtRoot)
			t.Cleanup(func() { os.RemoveAll(wtRoot) })
			wtB := filepath.Join(wtRoot, "feature-"+scheme)
			hdArtSh(t, repoA, "git worktree add -q -b feature-"+scheme+" "+wtB)
			if err := os.WriteFile(filepath.Join(wtB, "feature-only.txt"), []byte("only in the worktree\n"), 0o644); err != nil {
				t.Fatal(err)
			}
			utilB := "export const greet = (n: string) => `Hi, ${n}!`;\nexport const bye = (n: string) => `Bye, ${n}.`;\n"
			if err := os.WriteFile(filepath.Join(wtB, "src/util.ts"), []byte(utilB), 0o644); err != nil {
				t.Fatal(err)
			}
			cwdA := filepath.Join(repoA, "src") // a subfolder: the workspace is still the repo
			cwd := map[string]string{"p2": cwdA, "p1": wtB}

			hdcE2EFixture = func(fx *hdcFixture) {
				hdArtChat(fx, "p2", cwdA, "main", []any{
					map[string]any{"id": "u1", "kind": "user", "text": "Say bye in main as well.", "time": "2026-11-28T09:00:00Z"},
					hdArtTool("t1", "Edit", map[string]any{"file_path": filepath.Join(cwdA, "main.ts"),
						"old_string": "import { greet } from './util';", "new_string": "import { greet, bye } from './util';"}),
					hdArtTool("t2", "Edit", map[string]any{"file_path": "main.ts",
						"old_string": "    console.log(msg);", "new_string": "    console.log(msg, bye(name));"}),
					hdArtTool("t3", "Write", map[string]any{"file_path": filepath.Join(repoA, "new-file.txt"), "content": "untracked\n"}),
					map[string]any{"id": "a1", "kind": "assistant", "text": "`main` now says bye too, and `new-file.txt` is in.", "time": "2026-11-28T09:01:00Z"},
				})
				hdArtChat(fx, "p1", wtB, "feature-"+scheme, []any{
					map[string]any{"id": "u1", "kind": "user", "text": "Make the greeting friendlier on the feature branch.", "time": "2026-11-28T09:02:00Z"},
					hdArtTool("t1", "Edit", map[string]any{"file_path": filepath.Join(wtB, "src/util.ts"),
						"old_string": "`Hello, ${n}!`", "new_string": "`Hi, ${n}!`"}),
					hdArtTool("t2", "Write", map[string]any{"file_path": filepath.Join(wtB, "feature-only.txt"), "content": "only in the worktree\n"}),
					map[string]any{"id": "a1", "kind": "assistant", "text": "Greeting is `Hi` now; `feature-only.txt` notes the branch.", "time": "2026-11-28T09:03:00Z"},
				})
			}
			var rawSnap string
			hdcE2ESnapshot = func(s string) string { rawSnap = s; return hdArtSnapshot(s, cwd) }
			push := make(chan string, 4)
			hdcE2ESnapPush, hdcE2EDock = push, true
			t.Cleanup(func() { hdcE2EFixture, hdcE2ESnapshot, hdcE2ESnapPush, hdcE2EDock = nil, nil, nil, false })

			e := hdcE2ESetup(t, dark)
			a, tt := e.a, e.tt
			e.cur = "p2"
			tt.Frame()
			e.until(t, "p2's transcript", func() bool { return tt.HasText("Say bye in main as well.") })
			// The route follows once the herdr host is connected; the rail
			// is drawn on the frame after that. Header keeps the main-pane
			// Chat | Terminal switcher (View) without old panel buttons.
			e.until(t, "the dock's rail", func() bool { return tt.HasText("Outputs") && tt.HasText("Changes") })
			s := a.artS()
			if !s.hd {
				t.Fatal("the herdr page's dock is not the herdr state")
			}
			if s.open {
				t.Fatal("the dock starts open")
			}
			for _, gone := range []string{"Open workspace panel", "Outputs and subtasks"} {
				if tt.HasText(gone) {
					t.Errorf("the header still has %q", gone)
				}
			}
			tt.Move(640, 5)
			e.idle(800 * time.Millisecond)
			shot(t, tt, name("closed"))
			if err := tt.Click("Files"); err != nil {
				t.Fatalf("%v; texts: %s", err, strings.Join(tt.Texts(), " | "))
			}
			e.until(t, "p2's workspace", func() bool { return s.open && !s.binding && s.wsID != "" && s.threadID == "hd:local:p2" })
			if s.wsPath != repoA {
				t.Fatalf("p2's workspace is %q, want the repo %q", s.wsPath, repoA)
			}
			wsA := s.wsID

			// Files: the repo's tree, with the untracked file the agent wrote.
			a.artSetTab(artTabFiles)
			e.until(t, "p2's files", func() bool { return tt.HasText("new-file.txt") && tt.HasText("package.json") })
			if tt.HasText("feature-only.txt") {
				t.Fatal("p2's files show the worktree's file")
			}
			tt.Move(640, 5)
			e.idle(800 * time.Millisecond)
			shot(t, tt, name("files"))

			// Changes: what p2's own tool calls wrote.
			a.artSetTab(artTabDiff)
			e.until(t, "p2's changes", func() bool { return tt.HasText("main.ts") && tt.HasText("new-file.txt") })
			if tt.HasText("util.ts") || tt.HasText("feature-only.txt") {
				t.Fatalf("p2's changes show p1's files: %s", strings.Join(tt.Texts(), " | "))
			}
			if len(s.fileWrites) != 3 {
				t.Fatalf("p2 has %d changes, want 3", len(s.fileWrites))
			}
			e.idle(800 * time.Millisecond)
			shot(t, tt, name("changes"))

			// Terminal: a shell in p2's folder.
			termIn := func(want string) *artTermSession {
				t.Helper()
				a.artSetTab(artTabTerminal)
				e.until(t, "sessions loaded", func() bool { return !s.term.loading && s.term.threadID == s.threadID })
				if len(s.term.sessions) != 0 {
					t.Fatalf("%s's dock already has %d terminals", s.threadID, len(s.term.sessions))
				}
				a.artTermCreate(s)
				var ss *artTermSession
				e.p.until(t, "terminal connected", 20*time.Second, tt, func() bool {
					ss = s.term.activeSession()
					return ss != nil && ss.status == artTermConnected && strings.TrimSpace(artTermScreen(ss)) != ""
				})
				a.artTermSend(ss, "PROMPT='$ '; RPROMPT=''; clear; pwd; echo \"hello from $(basename \"$PWD\")\"\r")
				e.p.until(t, "pwd in "+want, 20*time.Second, tt, func() bool { return strings.Contains(artTermScreen(ss), want+"\n") })
				e.idle(1200 * time.Millisecond)
				return ss
			}
			// Outputs: what the chat wrote, as the chat's panel listed it.
			a.artSetTab(artTabOutputs)
			// One "Outputs" heading now (out_panel.go), no "Outputs N" tab.
			e.until(t, "p2's outputs", func() bool { return s.tab == artTabOutputs && tt.HasText("new-file.txt") })
			tt.Move(640, 5)
			e.idle(800 * time.Millisecond)
			shot(t, tt, name("outputs"))

			// The agent's own terminal is the Terminal tab's first session.
			a.artSetTab(artTabTerminal)
			e.until(t, "the agent's session", func() bool { return s.term.active == artTermAgentID && tt.HasText("Claude") })
			e.until(t, "the agent's screen", func() bool {
				st := a.hdt().screens["local|p2"]
				return st != nil && st.focused
			})
			tt.Move(640, 5)
			e.idle(800 * time.Millisecond)
			shot(t, tt, name("agent"))
			// Fill: the dock takes the content area; Restore gives it back.
			if err := tt.Click(a.artFillLabel(false)); err != nil {
				t.Fatalf("%v; texts: %s", err, strings.Join(tt.Texts(), " | "))
			}
			e.until(t, "filled", func() bool { return a.bpFocusActive() && !tt.HasText("Say bye in main as well.") })
			tt.Move(640, 5)
			e.idle(800 * time.Millisecond)
			shot(t, tt, name("agent-filled"))
			if err := tt.Click(a.artFillLabel(true)); err != nil {
				t.Fatalf("%v; texts: %s", err, strings.Join(tt.Texts(), " | "))
			}
			e.until(t, "restored", func() bool { return !a.bpFocusActive() && tt.HasText("Say bye in main as well.") })

			ssA := termIn(cwdA)
			tt.Move(640, 5)
			e.idle(500 * time.Millisecond)
			shot(t, tt, name("terminal"))

			// Browser: the workspace's browser opens a page.
			a.artSetTab(artTabPreview)
			tt.Frame()
			w := a.bpWorkspace(s.wsID)
			if hdArtBrowser != nil {
				hdArtBrowser(t, e, page.URL+"/", name("browser"))
			} else {
				tab := a.bpOpenURL(w, page.URL+"/", "user")
				tab.title = "Herdr dock page"
				tt.Frame()
				e.idle(1200 * time.Millisecond)
				if !tt.HasText("Herdr dock page") {
					t.Fatalf("the browser tab is not shown: %s", strings.Join(tt.Texts(), " | "))
				}
				shot(t, tt, name("browser"))
			}

			// p1, in the worktree: its own workspace, files, changes, terminal.
			// Nobody opened its dock, so it is closed beside it (PM-745).
			e.cur = "p1"
			tt.Frame()
			e.until(t, "p1 on screen", func() bool {
				return tt.HasText("Make the greeting friendlier") && s.lastCurrent == "hd:local:p1"
			})
			if s.open {
				t.Fatal("p1 came up with p2's dock")
			}
			tt.Move(640, 5)
			e.idle(800 * time.Millisecond)
			shot(t, tt, name("switch-p1-closed"))
			if err := tt.Click("Files"); err != nil {
				t.Fatalf("%v; texts: %s", err, strings.Join(tt.Texts(), " | "))
			}
			e.until(t, "p1's workspace", func() bool {
				return tt.HasText("Make the greeting friendlier") && !s.binding && s.threadID == "hd:local:p1" && s.wsPath == wtB
			})
			if s.wsID == wsA {
				t.Fatal("the worktree's chat got the repo's workspace")
			}
			a.artSetTab(artTabFiles)
			e.until(t, "p1's files", func() bool { return tt.HasText("feature-only.txt") })
			if tt.HasText("new-file.txt") {
				t.Fatal("p1's files show the repo's untracked file")
			}
			tt.Move(640, 5)
			e.idle(800 * time.Millisecond)
			shot(t, tt, name("switch-p1-files"))
			a.artSetTab(artTabDiff)
			e.until(t, "p1's changes", func() bool { return tt.HasText("util.ts") && tt.HasText("feature-only.txt") })
			if tt.HasText("main.ts") || tt.HasText("new-file.txt") {
				t.Fatalf("p1's changes show p2's files: %s", strings.Join(tt.Texts(), " | "))
			}
			e.idle(800 * time.Millisecond)
			shot(t, tt, name("switch-p1-changes"))
			ssB := termIn(wtB)
			if ssB.id == ssA.id {
				t.Fatal("p1 got p2's terminal")
			}
			tt.Move(640, 5)
			e.idle(500 * time.Millisecond)
			shot(t, tt, name("switch-p1-terminal"))
			if ssA.conn != nil {
				t.Fatal("p2's terminal socket is still open after switching away")
			}

			// Back to p2: its own terminal again, still in its folder.
			e.cur = "p2"
			tt.Frame()
			e.until(t, "p2 again", func() bool {
				return s.open && tt.HasText("Say bye in main as well.") && !s.binding && s.threadID == "hd:local:p2" && s.wsID == wsA
			})
			e.until(t, "p2's terminal back", func() bool {
				ss := s.term.activeSession()
				return !s.term.loading && ss != nil && ss.status == artTermConnected && strings.Contains(artTermScreen(ss), cwdA)
			})
			if len(s.term.sessions) != 1 || s.term.sessions[0].id != ssA.id {
				t.Fatalf("p2's terminals after switching back: %d, want its own one", len(s.term.sessions))
			}
			tt.Move(640, 5)
			e.idle(800 * time.Millisecond)
			shot(t, tt, name("switch-p2-terminal"))

			// A narrow window: the dock gives the chat its room.
			tt.SetSize(900, 820)
			tt.Frame()
			e.idle(1200 * time.Millisecond)
			shot(t, tt, name("narrow"))
			tt.SetSize(1280, 820)
			e.idle(600 * time.Millisecond)

			// p1 closes: its shell is killed; p2's stays.
			cl := api.NewClient(base)
			ctx := context.Background()
			push <- hdArtSnapshot(rawSnap, cwd, "p1")
			e.p.until(t, "p1's terminal killed", 20*time.Second, tt, func() bool {
				rows, err := cl.ArtTerminalSessions(ctx, "", "hd:local:p1")
				return err == nil && len(rows) == 0
			})
			rows, err := cl.ArtTerminalSessions(ctx, "", "hd:local:p2")
			if err != nil || len(rows) != 1 {
				t.Fatalf("p2's terminals after p1 closed: %d (%v), want 1", len(rows), err)
			}
			_ = cl.ArtTerminalKill(ctx, rows[0].ID)
		})
	}
}
