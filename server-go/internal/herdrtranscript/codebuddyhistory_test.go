package herdrtranscript

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The sessions in testdata/codebuddy were written by CodeBuddy Code 2.192.0
// against a stand-in model.

const cbID = "11111111-1111-4111-8111-111111111111"

func cbCut(s string) string {
	s = strings.ReplaceAll(s, "\n", "⏎")
	if r := []rune(s); len(r) > 110 {
		s = string(r[:90]) + "…" + string(r[len(r)-18:])
	}
	return s
}

func cbKinds(items []*Item) string {
	var b strings.Builder
	for _, it := range items {
		switch {
		case it.Tool != nil:
			fmt.Fprintf(&b, "tool %s done=%v error=%v %s\n   → %s\n", it.Tool.Name(), it.Tool.Done(), it.Tool.IsError(), cbCut(jsonx.MarshalString(it.Tool.vals["input"])), cbCut(it.Tool.Result()))
		default:
			fmt.Fprintf(&b, "%s%s %s", it.Kind, strings.TrimRight(" "+it.Command, " "), cbCut(it.Text))
			if len(it.Images) > 0 {
				fmt.Fprintf(&b, " +%d image", len(it.Images))
			}
			b.WriteString("\n")
		}
	}
	return b.String()
}

// Each session as the chat shows it.
func TestCodeBuddyHistoryItems(t *testing.T) {
	for _, name := range []string{"tools", "question", "declined", "stopped", "commands"} {
		t.Run(name, func(t *testing.T) {
			file, ok := CodeBuddyHistoryCopy(cbID, filepath.Join("testdata", "codebuddy", name+".jsonl"), "", t.TempDir())
			if !ok {
				t.Fatal("no copy")
			}
			items, _, err := (&Transcript{Path: file, Format: CodeBuddy}).ReadFrom(0, map[string]*Item{})
			if err != nil {
				t.Fatal(err)
			}
			got := cbKinds(items)
			golden := filepath.Join("testdata", "codebuddy", name+".golden.txt")
			if os.Getenv("CB_UPDATE_GOLDEN") != "" {
				if err := os.WriteFile(golden, []byte(got), 0o644); err != nil {
					t.Fatal(err)
				}
				t.Log("\n" + got)
				return
			}
			want, err := os.ReadFile(golden)
			if err != nil {
				t.Fatal(err)
			}
			if got != string(bytes.ReplaceAll(want, []byte("\r\n"), []byte("\n"))) {
				t.Fatalf("got\n%s\nwant\n%s", got, want)
			}
		})
	}
}

// A copy brought up to date bit by bit is the copy written at once, whatever
// the bits end in the middle of, and one that somebody shortened is written
// again.
func TestCodeBuddyHistoryGrows(t *testing.T) {
	for _, name := range []string{"tools", "stopped", "question"} {
		whole, err := os.ReadFile(filepath.Join("testdata", "codebuddy", name+".jsonl"))
		if err != nil {
			t.Fatal(err)
		}
		dir := t.TempDir()
		src, copies := filepath.Join(dir, "s.jsonl"), filepath.Join(dir, "copies")
		read := func() string {
			t.Helper()
			file, ok := CodeBuddyHistoryCopy(cbID, src, "", copies)
			if !ok {
				t.Fatal("no copy")
			}
			b, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			return string(b)
		}
		at := 0
		for i := 1; at < len(whole); i++ {
			next := min(len(whole), at+i*137%900)
			f, err := os.OpenFile(src, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o600)
			if err != nil {
				t.Fatal(err)
			}
			f.Write(whole[at:next])
			f.Close()
			at = next
			read()
		}
		grown := read()
		full, ok := CodeBuddyHistoryCopy(cbID, filepath.Join("testdata", "codebuddy", name+".jsonl"), "", filepath.Join(dir, "once"))
		if !ok {
			t.Fatal("no copy")
		}
		once, _ := os.ReadFile(full)
		if len(once) == 0 || grown != string(once) {
			t.Fatalf("%s: the grown copy has %d bytes, the one written at once %d", name, len(grown), len(once))
		}
		if err := os.Truncate(filepath.Join(copies, cbID+".jsonl"), 10); err != nil {
			t.Fatal(err)
		}
		if read() != grown {
			t.Fatalf("%s: a shortened copy wasn't written again", name)
		}
		// Written over with a shorter session.
		first := whole[:bytes.IndexByte(whole, '\n')+1]
		if err := os.WriteFile(src, first, 0o600); err != nil {
			t.Fatal(err)
		}
		if got := read(); !strings.HasPrefix(grown, got) || strings.Count(got, "\n") != 1 {
			t.Fatalf("%s: after the session was written over: %q", name, cbCut(got))
		}
	}
}

// Pictures are read from CodeBuddy's own folder only.
func TestCodeBuddyHistoryImages(t *testing.T) {
	dir := t.TempDir()
	blobs := filepath.Join(dir, "blobs")
	inside, outside := filepath.Join(blobs, "f6", "a.png"), filepath.Join(dir, "secret.png")
	os.MkdirAll(filepath.Dir(inside), 0o755)
	png := []byte("\x89PNG\r\n\x1a\nnot much of a picture")
	os.WriteFile(inside, png, 0o600)
	os.WriteFile(outside, png, 0o600)
	line := func(p string) string {
		return `{"id":"m1","timestamp":1798000000000,"type":"message","role":"user","sessionId":"` + cbID + `","cwd":"/Users/me/dev","content":[` +
			`{"type":"input_text","text":"<system-reminder data-role=\"tool-hint\">\nCalled the Read tool with the following input: {}\n</system-reminder>"},` +
			`{"type":"image_blob_ref","blob_id":"x","mime":"image/png","size":30,"blob_path":` + jsonx.MarshalString(p) + `},` +
			`{"type":"input_text","text":"what is @red.png"}],"providerData":{}}` + "\n"
	}
	for i, c := range []struct{ path, want string }{
		{inside, "user what is @red.png +1 image\n"},
		{outside, "user [image]⏎what is @red.png\n"},
		{filepath.Join(blobs, "..", "secret.png"), "user [image]⏎what is @red.png\n"},
	} {
		src := filepath.Join(dir, fmt.Sprint(i, ".jsonl"))
		os.WriteFile(src, []byte(line(c.path)), 0o600)
		file, ok := CodeBuddyHistoryCopy(cbID, src, blobs, filepath.Join(dir, "copies"))
		if !ok {
			t.Fatal("no copy")
		}
		items, _, err := (&Transcript{Path: file, Format: CodeBuddy, Images: NewImageStore(filepath.Join(dir, "images"))}).ReadFrom(0, map[string]*Item{})
		if err != nil {
			t.Fatal(err)
		}
		if got := cbKinds(items); got != c.want {
			t.Errorf("%d: got %q, want %q", i, got, c.want)
		}
	}
}

func TestFindCodeBuddyTranscript(t *testing.T) {
	home := t.TempDir()
	config := CodeBuddyHome("", home)
	if config != filepath.Join(home, ".codebuddy") || CodeBuddyHome("rel", home) != config || CodeBuddyHome(home, "/x") != home {
		t.Fatal("home", config)
	}
	put := func(folder, id string) string {
		p := filepath.Join(config, "projects", folder, id+".jsonl")
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, []byte("{}\n"), 0o600)
		return p
	}
	a, b := put("Users-me-dev", "aaaa"), put("somewhere-else", "review:2")
	if got := FindCodeBuddyTranscript("aaaa", "/Users/me/dev", config); got != a {
		t.Error("by its folder:", got)
	}
	if got := FindCodeBuddyTranscript("review:2", "/Users/me/dev", config); got != b {
		t.Error("in another folder:", got)
	}
	os.Remove(b)
	if got := FindCodeBuddyTranscript("review:2", "/Users/me/dev", config); got != "" {
		t.Error("a deleted one:", got)
	}
	for _, id := range []string{"", "../../x", "a/b", ".hidden", `a\b`} {
		if got := FindCodeBuddyTranscript(id, "/Users/me/dev", config); got != "" {
			t.Errorf("%q: %s", id, got)
		}
	}
}

// The effort a running chat was switched to, as CodeBuddy 2.192.0 writes it:
// ultracode's own switch prints a reminder for the model, which isn't shown.
func TestCodeBuddyEffortSwitch(t *testing.T) {
	said := func(id, text string) string {
		b := jsonx.Marshal(obj("id", id, "timestamp", 1798585568244.0, "type", "message", "role", "user",
			"content", []any{obj("type", "input_text", "text", text)}, "providerData", obj("skipRun", true), "sessionId", cbID, "cwd", "/w"))
		return string(b) + "\n"
	}
	enter := "<local-command-stdout><system-reminder data-role=\"ultra_effort_enter\">\n**ultracode mode enabled.** Every substantive request in this session will be planned\nas a Dynamic Workflow first. Use `/effort high` to drop back.\n</system-reminder>\n</local-command-stdout>"
	exit := "<local-command-stdout><system-reminder data-role=\"ultra_effort_exit\">\n**ultracode mode disabled** (was `ultracode`, now `medium`).\nSubsequent requests will not auto-plan workflows.\n</system-reminder>\n</local-command-stdout>"
	src, text := filepath.Join(t.TempDir(), "s.jsonl"), ""
	for i, c := range []struct{ said, effort, shown string }{
		{"<local-command-stdout>Model reasoning effort set to `high`.</local-command-stdout>", "high", "Model reasoning effort set to `high`."},
		{enter, "ultracode", "Model reasoning effort set to `ultracode`."},
		{exit, "medium", "Model reasoning effort set to `medium`."},
		{"<local-command-stdout>Invalid effort level: minimal.</local-command-stdout>", "medium", "Invalid effort level: minimal."},
	} {
		text += said("m"+string(rune('a'+i)), c.said)
		if err := os.WriteFile(src, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
		file, ok := CodeBuddyHistoryCopy(cbID, src, "", t.TempDir())
		if !ok {
			t.Fatal("no copy")
		}
		copied, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		if s := readAgentSettings(copied); s.Effort == nil || *s.Effort != c.effort {
			t.Errorf("%d: effort %v, want %s", i, s.Effort, c.effort)
		}
		items, _, err := (&Transcript{Path: file, Format: CodeBuddy}).ReadFrom(0, map[string]*Item{})
		if err != nil {
			t.Fatal(err)
		}
		if got := cbKinds(items); !strings.HasSuffix(strings.TrimSpace(got), c.shown) || strings.Contains(got, "ultracode mode") {
			t.Errorf("%d: shown %q", i, got)
		}
	}
}
