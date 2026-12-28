package herdr

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// folderCaller answers for one terminal and keeps the labels given to it.
type folderCaller struct {
	terminals any
	labels    *[]string
}

func (c folderCaller) Call(method string, params any, _ time.Duration) (any, error) {
	switch method {
	case "terminal.list":
		return obj("terminals", c.terminals), nil
	case "terminal.get":
		return c.terminals.([]any)[0], nil
	}
	said, _ := json.Marshal(params)
	*c.labels = append(*c.labels, method+" "+string(said))
	return jsonx.NewObject(), nil
}

// A Codex started after a cd in PowerShell: the terminal says the folder it
// opened in, the Codex works in another, and its thread is filed there.
func TestCodexIsFoundInItsOwnFolder(t *testing.T) {
	home := t.TempDir()
	t.Setenv("CODEX_HOME", "")
	now := 1_797_000_000_000.0
	const id = "01990000-0000-7000-8000-000000000001"
	day := time.UnixMilli(int64(now)).In(time.Local)
	dir := filepath.Join(home, ".codex", "sessions", day.Format("2006/01/02"))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	at, began := time.UnixMilli(int64(now)-20_000), now-30_000
	meta, _ := json.Marshal(map[string]any{
		"timestamp": at.UTC().Format(time.RFC3339Nano), "type": "session_meta",
		"payload": map[string]any{"id": id, "cwd": `\\?\C:\work\App`, "timestamp": at.UTC().Format(time.RFC3339Nano), "originator": "codex-tui", "source": "cli"},
	})
	file := filepath.Join(dir, "rollout-"+at.In(time.Local).Format("2006-01-02T15-04-05")+"-"+id+".jsonl")
	if err := os.WriteFile(file, append(meta, '\n'), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(file, time.UnixMilli(int64(now)), time.UnixMilli(int64(now))); err != nil {
		t.Fatal(err)
	}
	raw := `[{"address":"t1","state":"live","cwd":"C:\\Users\\me","pid":10,"started_ms":` + `1796999000000` + `,
		"status":{"state":"working"},
		"foreground":{"pid":10,"name":"powershell.exe","argv":["powershell.exe"],"cwd":"C:\\Users\\me"}}]`
	list, err := jsonx.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	var later []func()
	var labels []string
	src := NewCoreSource(folderCaller{list, &labels}, CoreSourceOptions{
		Home: home, AppSocket: filepath.Join(home, "app", "herdr-app.sock"), Windows: true,
		ClaudeConfigDirs: func() []string { return []string{} },
		Processes: func() (*Processes, error) {
			return &Processes{Order: []int{10, 11}, By: map[int]ProcessInfo{
				10: {Start: began - 900_000, Command: "powershell.exe", Argv: []string{"powershell.exe"}},
				11: {PPID: 10, Start: began, Command: `codex.exe`, Argv: []string{`codex.exe`}},
			}}, nil
		},
		ProcessFolder: func(pid int) string {
			if pid == 11 {
				return `c:\work\app`
			}
			return ""
		},
		AskStart: func(bool, float64) (string, bool) { return "", true },
		Go:       func(f func()) { later = append(later, f) },
		Alive:    func(float64) bool { return true },
		Now:      func() float64 { return now },
	})
	for i := 0; i < 2; i++ { // the second look has the process list
		now += 5_000
		if _, err = src.Snapshot(); err != nil {
			t.Fatal(err)
		}
		for len(later) > 0 {
			f := later[0]
			later = later[1:]
			f()
		}
	}
	if said := strings.Join(labels, "\n"); !strings.Contains(said, "codex:id:"+id) {
		t.Fatalf("no session: %s\n%v", said, src.ExplainCodex("t1"))
	}
	got, err := src.terminal("t1")
	if err != nil {
		t.Fatal(err)
	}
	if cwd := cwdOf(got); cwd != `c:\work\app` {
		t.Fatalf("the terminal's folder = %q", cwd)
	}
}
