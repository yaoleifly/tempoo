package acpsession

// acp-subagent-transcript.ts: what a Claude Code subagent said and thought,
// for ACP Task cards. acp-extension-claude forwards a subagent's tool calls
// but drops its text and thinking; Claude Code writes every subagent's turn
// to <config>/projects/<project>/<session>/subagents/agent-<id>.jsonl, with
// agent-<id>.meta.json beside it naming the Task tool call (toolUseId).

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// SubagentBlock is one text or thinking block ("text" | "reasoning").
type SubagentBlock struct {
	Key  string `json:"key"`
	Type string `json:"type"`
	Text string `json:"text"`
}

var subagentSessionRE = lazyre.New(`^[\w-]+$`)

func subagentConfigDirs(home string) []string {
	var out []string
	for _, d := range []string{os.Getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude")} {
		if d == "" {
			continue
		}
		dup := false
		for _, o := range out {
			dup = dup || o == d
		}
		if !dup {
			out = append(out, d)
		}
	}
	return out
}

func readDirNames(dir string) ([]string, bool) {
	es, err := os.ReadDir(dir)
	if err != nil {
		return nil, false
	}
	names := make([]string, len(es))
	for i, e := range es {
		names[i] = e.Name()
	}
	return names, true
}

// FindSubagentTranscript is findSubagentTranscript: the transcript of the
// subagent the Task tool call toolUseID started in sessionID, or "" when it
// isn't written yet.
func FindSubagentTranscript(sessionID, toolUseID, home string) string {
	if !subagentSessionRE.MatchString(sessionID) {
		return ""
	}
	for _, config := range subagentConfigDirs(home) {
		projects := filepath.Join(config, "projects")
		names, ok := readDirNames(projects)
		if !ok {
			continue
		}
		for _, project := range names {
			dir := filepath.Join(projects, project, sessionID, "subagents")
			files, ok := readDirNames(dir)
			if !ok {
				continue
			}
			for _, f := range files {
				if !strings.HasSuffix(f, ".meta.json") {
					continue
				}
				b, err := os.ReadFile(filepath.Join(dir, f))
				if err != nil {
					continue
				}
				var meta map[string]any
				if json.Unmarshal(b, &meta) != nil {
					continue // being written
				}
				if id, ok := meta["toolUseId"].(string); ok && id == toolUseID {
					transcript := filepath.Join(dir, strings.TrimSuffix(f, ".meta.json")+".jsonl")
					if _, err := os.Stat(transcript); err == nil {
						return transcript
					}
				}
			}
		}
	}
	return ""
}

// SubagentBlocks is subagentBlocks: the text and thinking blocks in
// transcript lines, in order.
func SubagentBlocks(lines []string) []SubagentBlock {
	out := []SubagentBlock{}
	for _, line := range lines {
		if jsTrim(line) == "" {
			continue
		}
		var rec map[string]any
		if json.Unmarshal([]byte(line), &rec) != nil {
			continue
		}
		msg, _ := rec["message"].(map[string]any)
		content, ok := msg["content"].([]any)
		if rec["type"] != "assistant" || !ok {
			continue
		}
		uuid, _ := rec["uuid"].(string)
		for i, raw := range content {
			block, _ := raw.(map[string]any)
			key := uuid + ":" + strconv.Itoa(i)
			if block["type"] == "text" {
				if s, ok := block["text"].(string); ok && jsTrim(s) != "" {
					out = append(out, SubagentBlock{key, "text", s})
				}
			} else if block["type"] == "thinking" {
				if s, ok := block["thinking"].(string); ok && jsTrim(s) != "" {
					out = append(out, SubagentBlock{key, "reasoning", s})
				}
			}
		}
	}
	return out
}

// SubagentTranscriptReader follows one transcript while it grows: each Read
// returns the blocks written since the last one. Only whole lines count.
type SubagentTranscriptReader struct {
	sessionID, toolUseID, home string
	file                       string
	offset                     int64
	seen                       map[string]bool
	lastLookup                 int64
}

// NewSubagentTranscriptReader; home "" means the user's home.
func NewSubagentTranscriptReader(sessionID, toolUseID, home string) *SubagentTranscriptReader {
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return &SubagentTranscriptReader{sessionID: sessionID, toolUseID: toolUseID, home: home, seen: map[string]bool{}}
}

// Read; nowMs 0 means now. The meta file may not exist when the first child
// call arrives, so the lookup is retried at most every 500ms.
func (r *SubagentTranscriptReader) Read(nowMs int64) []SubagentBlock {
	if nowMs == 0 {
		nowMs = time.Now().UnixMilli()
	}
	if r.file == "" {
		if nowMs-r.lastLookup < 500 {
			return []SubagentBlock{}
		}
		r.lastLookup = nowMs
		if r.file = FindSubagentTranscript(r.sessionID, r.toolUseID, r.home); r.file == "" {
			return []SubagentBlock{}
		}
	}
	f, err := os.Open(r.file)
	if err != nil {
		return []SubagentBlock{}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.Size() <= r.offset {
		return []SubagentBlock{}
	}
	buf := make([]byte, st.Size()-r.offset)
	n, _ := f.ReadAt(buf, r.offset)
	buf = buf[:n]
	end := bytes.LastIndexByte(buf, '\n')
	if end < 0 {
		return []SubagentBlock{}
	}
	r.offset += int64(end + 1)
	out := []SubagentBlock{}
	for _, b := range SubagentBlocks(strings.Split(string(buf[:end]), "\n")) {
		if !r.seen[b.Key] {
			r.seen[b.Key] = true
			out = append(out, b)
		}
	}
	return out
}
