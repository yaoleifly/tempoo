package app

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The second batch of T3Code ports: the composer chip names a worktree's
// folder (#28459), dictation keeps recording into the thread it began in
// (#35761), and sent file cards drag out as the file (#37768).

func t3p2Frames(tt *ui.Tester, n int) {
	for i := 0; i < n; i++ {
		tt.Advance(16 * time.Millisecond)
		tt.Frame()
	}
}

// t3p2App is liveApp with a tool-capable model (the project chip shows
// only then), a second thread t2, and a project w1 whose worktree wt1
// t1 works in.
func t3p2App(t *testing.T) *App {
	t.Helper()
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "prefs.json"))
	t.Setenv("ALMA_DATA_DIR", t.TempDir())
	a, ts := liveApp()
	a.cmpInit()
	a.cmp.models = []api.CmpModel{{ProviderID: "p", ProviderName: "P", ProviderType: "openai", ID: "m", Name: "M",
		Capabilities: api.CmpCaps{FunctionCalling: true}}}
	a.defaultModel = "p:m"
	wt := "wt1"
	a.threads[0].Title = "Fix the login redirect"
	a.threads[0].WorkspaceID = &wt
	a.threads = append(a.threads, api.Thread{ID: "t2", Title: "Plan the release", UpdatedAt: a.threads[0].UpdatedAt})
	ts.data = &api.ThreadWithMessages{Thread: a.threads[0], Messages: []api.Message{
		mustMsg("u0", "user", "The login page sends people back to /home.", 0),
		mustMsg("a0", "assistant", "Fixed in the worktree: the redirect now keeps `next`.", 1),
	}}
	t2 := a.state("t2")
	t2.data = &api.ThreadWithMessages{Thread: a.threads[1], Messages: []api.Message{
		mustMsg("u1", "user", "What ships in 0.4.718?", 0),
		mustMsg("a1", "assistant", "Quote cards on iOS and the project drop target.", 1),
	}}
	w := a.cmpWs()
	w.list = []api.CmpWorkspace{{ID: "w1", Name: "alma", Path: "/Users/me/src/alma"}}
	w.byID["wt1"] = &api.CmpWorkspace{ID: "wt1", Name: "alma (fix-login-redirect)",
		Path: "/Users/me/.alma/worktrees/alma/alma-fix-login-redirect", IsWorktree: true}
	w.at = time.Now()
	return a
}

func TestT3P2WorktreeChip(t *testing.T) {
	for _, tc := range []struct {
		ws   api.CmpWorkspace
		name string
		icon *ui.SVG
	}{
		{api.CmpWorkspace{Name: "alma (feat-x)", Path: "/home/me/.alma/worktrees/alma/alma-feat-x", IsWorktree: true}, "alma-feat-x", luGitBranch},
		{api.CmpWorkspace{Name: "alma (feat-x)", Path: "/home/me/.alma/worktrees/alma/alma-feat-x/", IsWorktree: true}, "alma-feat-x", luGitBranch},
		{api.CmpWorkspace{Name: "app (y)", Path: `C:\Users\me\worktrees\feature-y`, IsWorktree: true}, "feature-y", luGitBranch},
		{api.CmpWorkspace{Name: "alma", Path: "/home/me/src/alma"}, "alma", luFolder},
		{api.CmpWorkspace{Name: "alma (z)", Path: "", IsWorktree: true}, "alma (z)", luFolder},
	} {
		name, icon, _ := cmpWsChip(&tc.ws, luFolder)
		if name != tc.name || icon != tc.icon {
			t.Errorf("%+v: chip %q, want %q (icon right: %v)", tc.ws, name, tc.name, icon == tc.icon)
		}
	}
	host := "h1"
	if _, icon, _ := cmpWsChip(&api.CmpWorkspace{Path: "/srv/wt/x", IsWorktree: true, RemoteHostID: &host}, cmpServer); icon != cmpServer {
		t.Error("a remote worktree lost its server glyph")
	}

	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	a := t3p2App(t)
	tt := ui.NewTester(a.View, 1100, 720)
	t3p2Frames(tt, 10)
	// A thread with messages has its project settled: the More menu names
	// it (cmpWsLockedRow), not a chip in the strip (F1).
	if err := tt.Click("Add files and more"); err != nil {
		t.Fatal(err)
	}
	t3p2Frames(tt, 20)
	if !tt.HasText("alma-fix-login-redirect") {
		t.Fatalf("the composer's More menu does not name the worktree folder: %q", tt.Texts())
	}
	if tt.HasText("alma (fix-login-redirect)") {
		t.Fatal("the chip still shows the project-and-branch name")
	}
}

// t3p2Whisper is a transcriber that answers text at once.
type t3p2Whisper struct{ text string }

func (f t3p2Whisper) Init(string) error                         { return nil }
func (f t3p2Whisper) Transcribe([]byte, string) (string, error) { return f.text, nil }
func (f t3p2Whisper) Close()                                    {}

type t3p2Mic struct{ closed bool }

func (m *t3p2Mic) Close() { m.closed = true }

// t3p2Record puts a recording for key in flight, as spStart leaves it.
func t3p2Record(a *App, key, text string) *t3p2Mic {
	mic := &t3p2Mic{}
	st := &a.sp
	st.phase, st.key, st.gen = spRecording, key, st.gen+1
	st.src, st.stopCtx = mic, func() bool { return true }
	st.tr = t3p2Whisper{text}
	st.pcm = make([]float32, spRate/2)
	for i := range st.pcm {
		st.pcm[i] = 0.1
	}
	return mic
}

func TestT3P2DictationFollowsItsThread(t *testing.T) {
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	a := t3p2App(t)
	a.settingsTree = map[string]any{"whisper": map[string]any{"enabled": true}}
	queue := make(chan func(), 16)
	a.post = func(fn func()) { queue <- fn }
	drain := func() {
		deadline := time.After(5 * time.Second)
		for a.sp.phase != spIdle {
			select {
			case fn := <-queue:
				fn()
			case <-deadline:
				t.Fatalf("transcription never landed: phase %d", a.sp.phase)
			}
		}
	}
	tt := ui.NewTester(a.View, 1100, 720)
	t3p2Frames(tt, 6) // t1's composer is built: its draft is known
	mic := t3p2Record(a, "t1", "keep the next parameter")

	// Away in t2, t1 still records: its row says so, t2's mic only stops it.
	a.openThread("t2")
	t3p2Frames(tt, 6)
	if a.current != "t2" || a.sp.phase != spRecording || mic.closed {
		t.Fatalf("switching threads ended the recording: current %q phase %d closed %v", a.current, a.sp.phase, mic.closed)
	}
	if !a.spRecordingIn("t1") || a.spRecordingIn("t2") || !a.spAway("t2") || a.spAway("t1") {
		t.Fatal("the recording is not t1's")
	}
	if err := tt.Click("Voice Input"); err != nil {
		t.Fatalf("no mic in t2's composer: %v", err)
	}
	if a.sp.phase != spProcessing || !mic.closed {
		t.Fatalf("t2's mic did not stop t1's recording: phase %d", a.sp.phase)
	}
	drain()
	if got := a.draft["t1"]; got != "keep the next parameter" {
		t.Fatalf("t1's draft %q", got)
	}
	if got := a.draft["t2"]; got != "" {
		t.Fatalf("the text landed in t2: %q", got)
	}
	if d := a.uxDrafts().all["t1"]; d.Text != "keep the next parameter" {
		t.Fatalf("t1's saved draft %q", d.Text)
	}
	if a.spRecordingIn("t1") {
		t.Fatal("t1 still marked recording")
	}

	// The shortcut in t2, while t2 generates, still stops t1's recording.
	t3p2Record(a, "t1", "and log it")
	a.generating["t2"] = true
	a.spShortcut()
	if a.sp.phase != spProcessing {
		t.Fatalf("the shortcut did not stop t1's recording: phase %d", a.sp.phase)
	}
	drain()
	if got := a.draft["t1"]; got != "keep the next parameter and log it" {
		t.Fatalf("t1's draft %q", got)
	}
}

func TestT3P2DragFileOut(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "release notes.md")
	if err := os.WriteFile(file, []byte("# 0.4.718\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	a, ts := liveApp()
	for path, want := range map[string]bool{
		file:                           true,
		dir:                            false, // a folder
		filepath.Join(dir, "gone.txt"): false,
		"release notes.md":             false, // relative
		"":                             false,
	} {
		if got := a.ux59Draggable(path); got != want {
			t.Errorf("draggable(%q) = %v, want %v", path, got, want)
		}
	}

	ts.data.Messages = []api.Message{mustMsg("u0", "user", file, 0)}
	tt := ui.NewTester(a.View, 1100, 720)
	t3p2Frames(tt, 6)
	r, ok := tt.Find("release notes.md")
	if !ok {
		t.Fatalf("no file card: %q", tt.Texts())
	}
	x, y := r.X+r.W/2, r.Y+r.H/2
	tt.Press(x, y)
	for i := 1; i <= 8; i++ {
		tt.Move(x+float32(i)*30, y+float32(i)*4)
		t3p2Frames(tt, 1)
	}
	tt.Release(x+240, y+32)
	t3p2Frames(tt, 2)
	if a.ux59.last != file {
		t.Fatalf("dragging the card offered %q, want %q", a.ux59.last, file)
	}
}

// TestT3Port2Shots writes, light and dark, the worktree-named composer
// strip and the sidebar while t1 dictates from t2, into
// $ALMA_T3PORT2_SHOTS (for design review); without it the test only
// draws them.
func TestT3Port2Shots(t *testing.T) {
	dir := os.Getenv("ALMA_T3PORT2_SHOTS")
	prev := i18n.Language()
	i18n.SetLanguage("en")
	defer i18n.SetLanguage(prev)
	save := func(tt *ui.Tester, name string) {
		if dir == "" {
			return
		}
		var buf bytes.Buffer
		if err := png.Encode(&buf, tt.Image()); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name+".png"), buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	for _, mode := range []string{"light", "dark"} {
		a := t3p2App(t)
		a.settingsTree = map[string]any{"general": map[string]any{"theme": mode}, "whisper": map[string]any{"enabled": true}}
		a.themeSetting = mode
		tt := ui.NewTester(a.View, 1100, 720)
		tt.SetScale(2)
		tt.SetDark(mode == "dark")
		t3p2Frames(tt, 30)
		save(tt, "worktree-chip-"+mode)

		t3p2Record(a, "t1", "")
		a.openThread("t2")
		t3p2Frames(tt, 20)
		r, ok := tt.Find("Voice Input")
		if !ok {
			t.Fatalf("%s: no mic: %q", mode, tt.Texts())
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		t3p2Frames(tt, 40)
		if !tt.HasText("Recording into “Fix the login redirect”. Click to stop") {
			t.Fatalf("%s: no stop-elsewhere tooltip: %q", mode, tt.Texts())
		}
		save(tt, "dictation-elsewhere-"+mode)
		a.spCancel()
	}
}
