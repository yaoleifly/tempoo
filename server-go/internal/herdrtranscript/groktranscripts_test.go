package herdrtranscript

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const ghID = "01a19751-b6a2-7172-b233-ebb9aaac02ba"

func ghWrite(t *testing.T, file, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(file, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteString(text); err != nil {
		t.Fatal(err)
	}
}

// The chat as the app shows it, from a Grok that has only the new place: its
// words, its calls with what came of them, and a result that is written late.
func TestGrokAgentHostChat(t *testing.T) {
	root := t.TempDir()
	sessions, copies := filepath.Join(root, ".grok", "sessions"), filepath.Join(root, "copies")
	cwd := filepath.Join(root, "my.proj_a")
	if err := os.MkdirAll(cwd, 0o755); err != nil {
		t.Fatal(err)
	}
	slug := strings.Trim(reGrokNotSlug.ReplaceAllString(cwd, "-"), "-")
	if len(slug) > 60 {
		slug = slug[:52] + "-0a1b2c3"
	}
	chat := filepath.Join(root, ".grok", "agent-host", "projects", slug, "agent-transcripts", ghID, ghID+".jsonl")
	ghWrite(t, chat, `{"role":"user","message":{"content":[{"type":"text","text":"<user_query>\nSum it\n</user_query>"}]}}
{"role":"assistant","message":{"content":[{"type":"text","text":"Reading."},{"type":"tool_use","id":"call_1","name":"Shell","input":{"command":"cat a.txt"}}]}}
{"role":"assistant","message":{"content":[{"type":"text","text":"Still at it."}]}}
`)
	id, ok := GrokSessionIn(cwd, 0, sessions, false)
	if !ok || id != ghID {
		t.Fatalf("GrokSessionIn = %q, %v", id, ok)
	}
	tools := map[string]*Item{}
	var seen int64
	// The whole chat, and what someone following it is told since last time.
	read := func() (all, added []*Item) {
		t.Helper()
		file, ok := GrokHistoryCopy(id, sessions, copies)
		if !ok {
			t.Fatal("no copy")
		}
		tr := &Transcript{Path: file, Format: Grok}
		all, _, err := tr.ReadFrom(0, map[string]*Item{})
		if err != nil {
			t.Fatal(err)
		}
		if added, seen, err = tr.ReadFrom(seen, tools); err != nil {
			t.Fatal(err)
		}
		return all, added
	}
	kinds := func(items []*Item) string {
		var b []string
		for _, it := range items {
			if it.Tool == nil {
				b = append(b, it.Kind+":"+it.Text)
				continue
			}
			b = append(b, fmt.Sprintf("tool:%v:%v:%v", it.Tool.Name(), it.Tool.Done(), it.Tool.Result()))
		}
		return strings.Join(b, "|")
	}
	all, _ := read()
	if got, want := kinds(all), "user:Sum it|assistant:Reading.|tool:Bash:true:|assistant:Still at it."; got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	ghWrite(t, chat, `{"role":"tool","message":{"content":[{"type":"tool_result","tool_use_id":"call_1","content":"alpha=1"}]}}
{"role":"assistant","message":{"content":[{"type":"text","text":"It is 1."}]}}
`)
	all, added := read()
	if got, want := kinds(all), "user:Sum it|assistant:Reading.|tool:Bash:true:alpha=1|assistant:Still at it.|assistant:It is 1."; got != want {
		t.Fatalf("\n got %s\nwant %s", got, want)
	}
	if got, want := kinds(added), "tool:Bash:true:alpha=1|assistant:It is 1."; got != want {
		t.Fatalf("following it:\n got %s\nwant %s", got, want)
	}
}
