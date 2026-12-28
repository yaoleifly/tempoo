package herdrtranscript

import (
	"crypto/sha1"
	"encoding/hex"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The second place Grok Build keeps its sessions (grok-history.ts has the
// same).
//
// A Grok whose sessions its agent host runs (from 1.0.97, switched on by xAI
// for some people first) writes no session folder. Its chat is one file,
// `~/.grok/agent-host/projects/<the folder it ran in>/agent-transcripts/
// <session id>/<session id>.jsonl`, in the shape Cursor's CLI writes: a line
// per message, its content in Claude Code's blocks, without ids, times or
// titles. A call may have no id and its result may never be written.

// reGrokNotSlug is what a folder's name in the new place replaces by "-".
var reGrokNotSlug = lazyre.New(`[^a-zA-Z0-9]+`)

// reGrokCutSlug is a long folder's name: its start and a hash.
var reGrokCutSlug = lazyre.New(`^(.{40,})-[0-9a-f]{7}$`)

// GrokProjectOf reports whether a folder in agent-host/projects, by its
// name, is the one for cwd: every run of other signs in the path is one "-",
// and a name over 60 letters is cut and ends in a hash.
func GrokProjectOf(name, cwd string, win bool) bool {
	slug := strings.Trim(reGrokNotSlug.ReplaceAllString(cwd, "-"), "-")
	if slug == "" || name == "" {
		return false
	}
	if win {
		name, slug = strings.ToLower(name), strings.ToLower(slug)
	}
	if name == slug {
		return true
	}
	if len(slug) <= 60 || len(name) > 60 {
		return false
	}
	m := reGrokCutSlug.FindStringSubmatch(name)
	return m != nil && strings.HasPrefix(slug, m[1])
}

// grokProjectsDir is the new place, beside the old one.
func grokProjectsDir(sessions string) string {
	return filepath.Join(filepath.Dir(sessions), "agent-host", "projects")
}

// grokIDOf is the session a folder is for: a copy of another computer's
// folder has more before the id.
func grokIDOf(dir string) string {
	base := nodeBasename(dir, runtime.GOOS == "windows")
	if n := len(base) - 36; n > 0 && reGrokSessionID.MatchString(base[n:]) {
		return base[n:]
	}
	return base
}

// GrokTranscriptFile is the chat of a session folder in the new place.
func GrokTranscriptFile(dir string) string { return filepath.Join(dir, grokIDOf(dir)+".jsonl") }

// grokNewer is whichever of a session's two folders was written to last; ""
// for one it doesn't have.
func grokNewer(old, transcript string) string {
	if old == "" || transcript == "" {
		return old + transcript
	}
	a, errA := os.Stat(filepath.Join(old, "chat_history.jsonl"))
	b, errB := os.Stat(GrokTranscriptFile(transcript))
	if errB != nil || (errA == nil && !b.ModTime().After(a.ModTime())) {
		return old
	}
	return transcript
}

// grokTranscriptDir is a session's folder in the new place, "" without one.
func grokTranscriptDir(id, sessions string) string {
	root := grokProjectsDir(sessions)
	projects, err := readdirNames(root)
	if err != nil {
		return ""
	}
	for _, p := range projects {
		dir := filepath.Join(root, p, "agent-transcripts", id)
		if _, err := os.Stat(GrokTranscriptFile(dir)); err == nil {
			return dir
		}
	}
	return ""
}

// grokTranscriptsIn is the sessions in the new place that ran in one of cwds.
func grokTranscriptsIn(cwds []string, sessions string, win bool) []GrokSessionCandidate {
	root := grokProjectsDir(sessions)
	projects, err := readdirNames(root)
	if err != nil {
		return nil
	}
	var out []GrokSessionCandidate
	for _, p := range projects {
		ours := false
		for _, cwd := range cwds {
			ours = ours || GrokProjectOf(p, cwd, win)
		}
		if !ours {
			continue
		}
		ids, err := readdirNames(filepath.Join(root, p, "agent-transcripts"))
		if err != nil {
			continue
		}
		for _, id := range ids {
			if !reGrokSessionID.MatchString(id) {
				continue
			}
			fi, err := os.Stat(GrokTranscriptFile(filepath.Join(root, p, "agent-transcripts", id)))
			if err != nil {
				continue
			}
			out = append(out, GrokSessionCandidate{ID: id, Written: mtimeMs(fi)})
		}
	}
	return out
}

// reGrokRedacted is what stands in for reasoning that isn't shown.
var reGrokRedacted = lazyre.New(`(?:^|\n+)\[REDACTED\]\s*$`)

// grokTranscriptLines is GrokLines for a session folder in the new place.
func grokTranscriptLines(dir string) ([]GrokLine, bool) {
	b, err := os.ReadFile(GrokTranscriptFile(dir))
	if err != nil {
		return nil, false
	}
	buf := decode(b)
	session := grokIDOf(dir)
	out := []GrokLine{}
	seen := map[string]int{}
	var open []string // calls whose result hasn't been written
	add := func(typ, k string, content any) {
		out = append(out, GrokLine{Key: k, Line: obj("type", typ, "uuid", k, "sessionId", session,
			"message", obj("role", typ, "content", content))})
	}
	// What comes after a call says it is over, whether or not its result was
	// written; one that comes later still takes this one's place.
	settle := func() {
		for _, id := range open {
			add("user", session+":"+id+":end", []any{obj("type", "tool_result", "tool_use_id", id, "content", "")})
		}
		open = nil
	}
	var whole []string
	if end := strings.LastIndexByte(buf, '\n'); end >= 0 {
		whole = strings.Split(buf[:end], "\n")
	}
	for _, raw := range whole {
		if jsonx.TrimJS(raw) == "" {
			continue
		}
		v, err := jsonx.Parse([]byte(raw))
		if err != nil {
			continue
		}
		o := grokObj(v)
		role := grokStr(o.Val("role"))
		if role == "" {
			if o.Val("type") == "turn_ended" {
				settle()
			}
			continue
		}
		sum := sha1.Sum([]byte(raw))
		h := hex.EncodeToString(sum[:])[:16]
		n := seen[h]
		seen[h] = n + 1
		key := session + ":" + h + ":" + strconv.Itoa(n)
		message := grokObj(o.Val("message"))
		blocks, _ := message.Val("content").([]any)
		for i, raw := range blocks {
			c := grokObj(raw)
			id := grokStr(c.Val("tool_use_id"))
			if c.Val("type") != "tool_result" || id == "" {
				continue
			}
			for j, w := range open {
				if w == id {
					open = append(open[:j:j], open[j+1:]...)
					break
				}
			}
			block := obj("type", "tool_result", "tool_use_id", id, "content", grokTextOf(c.Val("content")))
			if c.Val("is_error") == true {
				block.Set("is_error", true)
			}
			add("user", key+":"+strconv.Itoa(i), []any{block})
		}
		switch role {
		case "user":
			if text, ok := GrokUserText(message); ok {
				settle()
				add("user", key, text)
			}
		case "assistant":
			if s, ok := message.Val("content").(string); ok {
				blocks = []any{obj("type", "text", "text", s)}
			}
			settle()
			for i, raw := range blocks {
				c := grokObj(raw)
				k := key + ":" + strconv.Itoa(i)
				switch c.Val("type") {
				case "text":
					if text := reGrokRedacted.ReplaceAllString(grokStr(c.Val("text")), ""); jsonx.TrimJS(text) != "" {
						add("assistant", k, []any{obj("type", "text", "text", text)})
					}
				case "thinking":
					if text := grokStr(c.Val("thinking")); jsonx.TrimJS(text) != "" {
						add("assistant", k, []any{obj("type", "thinking", "thinking", text)})
					}
				case "tool_use":
					id := grokStr(c.Val("id"))
					if id == "" {
						id = "call:" + h + ":" + strconv.Itoa(n) + ":" + strconv.Itoa(i)
					}
					name, input := GrokTool(grokStr(c.Val("name")), grokArgs(c.Val("input")))
					add("assistant", k, []any{obj("type", "tool_use", "id", id, "name", name, "input", input)})
					open = append(open, id)
				}
			}
		}
	}
	return out, true
}
