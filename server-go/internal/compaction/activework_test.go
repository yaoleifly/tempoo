package compaction

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type awVectors struct {
	Ensure []struct {
		Name    string `json:"name"`
		Summary string `json:"summary"`
		Src     struct {
			Previous  *string          `json:"previous"`
			Persisted *string          `json:"persisted"`
			Formatted string           `json:"formatted"`
			Todos     []ActiveWorkTodo `json:"todos"`
		} `json:"src"`
		Out string `json:"out"`
	} `json:"ensure"`
	Words []struct {
		Text string `json:"text"`
		Out  string `json:"out"`
	} `json:"words"`
	Facts []struct {
		Text string     `json:"text"`
		Out  []HardFact `json:"out"`
	} `json:"facts"`
	Blocks []struct {
		Text string `json:"text"`
		Out  string `json:"out"`
	} `json:"blocks"`
	Hints []struct {
		Block     string `json:"block"`
		Objective string `json:"objective"`
		Out       string `json:"out"`
	} `json:"hints"`
	Persisted []struct {
		Persisted string           `json:"persisted"`
		Todos     []ActiveWorkTodo `json:"todos"`
		Out       string           `json:"out"`
	} `json:"persisted"`
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// TestActiveWorkVectors pins activework.go to electron/active-work.ts
// (electron/active-work.vectors.test.ts writes the file).
func TestActiveWorkVectors(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "active_work_vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var v awVectors
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatal(err)
	}
	if len(v.Ensure) == 0 || len(v.Facts) == 0 || len(v.Words) == 0 {
		t.Fatal("empty vectors")
	}
	for _, c := range v.Ensure {
		got := EnsureActiveWork(c.Summary, ActiveWorkSources{Previous: deref(c.Src.Previous), Persisted: deref(c.Src.Persisted), Formatted: c.Src.Formatted, Todos: c.Src.Todos})
		if got != c.Out {
			t.Errorf("ensure %q:\n--- got\n%s\n--- want\n%s", c.Name, got, c.Out)
		}
	}
	for i, c := range v.Words {
		if got := UserWords(c.Text); got != c.Out {
			t.Errorf("words %d:\n got %q\nwant %q", i, got, c.Out)
		}
	}
	for i, c := range v.Facts {
		got := ExtractHardFacts(c.Text)
		gj, _ := json.Marshal(got)
		wj, _ := json.Marshal(c.Out)
		if len(got) == 0 && len(c.Out) == 0 {
			continue
		}
		if string(gj) != string(wj) {
			t.Errorf("facts %d:\n got %s\nwant %s", i, gj, wj)
		}
	}
	for i, c := range v.Blocks {
		if got := ActiveWorkBlockOf(c.Text); got != c.Out {
			t.Errorf("block %d:\n got %q\nwant %q", i, got, c.Out)
		}
	}
	for i, c := range v.Hints {
		if got := ResumeHint(c.Block, c.Objective); got != c.Out {
			t.Errorf("hint %d:\n got %q\nwant %q", i, got, c.Out)
		}
	}
	for i, c := range v.Persisted {
		if got := PersistedActiveWorkPrompt(c.Persisted, c.Todos); got != c.Out {
			t.Errorf("persisted %d:\n got %q\nwant %q", i, got, c.Out)
		}
	}
}

func TestActiveWorkFiles(t *testing.T) {
	root := t.TempDir()
	st := LoadActiveWorkState(root, "thread/1")
	if st.Persisted != "" || len(st.Todos) != 0 {
		t.Fatal("fresh state not empty")
	}
	WriteTodosFile(root, "thread/1", []byte(`[{"content":"A","status":"in_progress","updatedAt":"x"},{"content":2},{"content":"B"}]`))
	st = LoadActiveWorkState(root, "thread/1")
	if len(st.Todos) != 2 || st.Todos[0] != (ActiveWorkTodo{"A", "in_progress"}) || st.Todos[1] != (ActiveWorkTodo{"B", "pending"}) {
		t.Fatalf("todos %+v", st.Todos)
	}
	out := st.Complete("## Conversation Summary\nx", "", "ASSISTANT:\nOn branch feat/q\n\n---\n\nUSER:\ngo on")
	if !strings.HasPrefix(out, ActiveWorkHeading) || !strings.Contains(out, "Continue the open todo: A") || !strings.Contains(out, "`branch feat/q`") {
		t.Fatalf("complete:\n%s", out)
	}
	saved := ReadActiveWorkFile(root, "thread/1")
	if saved != ActiveWorkFileText("thread/1", ActiveWorkBlockOf(out)) {
		t.Fatalf("saved %q", saved)
	}
	if _, err := os.Stat(filepath.Join(root, "thread_1", ActiveWorkFile)); err != nil {
		t.Fatal(err)
	}
	// A later compaction reads it first: a summary that lost everything gets it back.
	st = LoadActiveWorkState(root, "thread/1")
	again := st.Complete("nothing", "", "")
	if !strings.Contains(again, "`branch feat/q`") || !strings.Contains(again, "Continue the open todo: A") {
		t.Fatalf("again:\n%s", again)
	}
	if st.WithPersisted("") != "" || !strings.HasPrefix(st.WithPersisted("USER:\nx"), "<persisted-active-work>\n") {
		t.Fatal("WithPersisted")
	}
	if n := (ActiveWorkState{}).Notice("notice", ""); n != "notice" {
		t.Fatalf("notice %q", n)
	}
	if ThreadsRoot("/h/.config/alma/compaction-archive") != "/h/.config/alma/threads" {
		t.Fatal("ThreadsRoot")
	}
}
