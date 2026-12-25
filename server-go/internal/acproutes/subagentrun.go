package acproutes

// G187: GET /api/acp/subagents/:toolUseId, readSubagentRun of
// acp-subagent-transcript.ts. A Claude Code subagent's run, read from the
// transcript Claude Code writes beside its meta file: what it said and
// thought, and each tool it called with the result. A background subagent
// goes on after the turn that started it ends, so its Task card is filled
// from here (Discord: Kotori0629). Each call reads only what was appended
// since the last one.

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

const (
	runOutputChars = 4000
	// A transcript nobody has written to for this long belongs to a run
	// that is over, whatever its meta file says.
	runStaleMs = 10 * 60_000
	missMs     = 2_000
	maxRuns    = 200
	maxMisses  = 500
)

var toolUseIDRe = lazyre.New(`^[\w-]+$`)

func claudeConfigDirs(home string, getenv func(string) string) []string {
	var out []string
	for _, d := range []string{getenv("CLAUDE_CONFIG_DIR"), filepath.Join(home, ".claude")} {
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

func dirNames(dir string) ([]string, bool) {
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

func mtimeMs(p string) (float64, bool) {
	st, err := os.Stat(p)
	if err != nil {
		return 0, false
	}
	return float64(st.ModTime().UnixNano()) / 1e6, true
}

// findSubagentMeta is findSubagentMeta: the meta file of the subagent the
// Task call toolUseID started, in any session; only subagent folders and
// meta files touched since sinceMs (less a minute) are read.
func findSubagentMeta(toolUseID string, sinceMs float64, home string, getenv func(string) string) string {
	if !toolUseIDRe.MatchString(toolUseID) {
		return ""
	}
	floor := 0.0
	if sinceMs > 0 {
		floor = sinceMs - 60_000
	}
	fresh := func(p string) bool {
		m, ok := mtimeMs(p)
		return ok && m >= floor
	}
	needle := []byte(`"` + toolUseID + `"`)
	for _, config := range claudeConfigDirs(home, getenv) {
		projects := filepath.Join(config, "projects")
		names, ok := dirNames(projects)
		if !ok {
			continue
		}
		for _, project := range names {
			sessions, ok := dirNames(filepath.Join(projects, project))
			if !ok {
				continue
			}
			for _, session := range sessions {
				dir := filepath.Join(projects, project, session, "subagents")
				if !fresh(dir) {
					continue
				}
				files, ok := dirNames(dir)
				if !ok {
					continue
				}
				for _, f := range files {
					if !strings.HasSuffix(f, ".meta.json") {
						continue
					}
					meta := filepath.Join(dir, f)
					if floor != 0 && !fresh(meta) {
						continue
					}
					if b, err := os.ReadFile(meta); err == nil && bytes.Contains(b, needle) {
						return meta
					}
				}
			}
		}
	}
	return ""
}

// clip is clip: at most 4000 UTF-16 units, then "\n…".
func clip(text string) string {
	u := utf16.Encode([]rune(text))
	if len(u) <= runOutputChars {
		return text
	}
	cut := u[:runOutputChars]
	if utf16.IsSurrogate(rune(cut[len(cut)-1])) {
		cut = cut[:len(cut)-1] // never half a pair
	}
	return string(utf16.Decode(cut)) + "\n…"
}

func resultText(content any) string {
	if s, ok := content.(string); ok {
		return s
	}
	arr, ok := content.([]any)
	if !ok {
		return ""
	}
	var out []string
	for _, v := range arr {
		c, _ := jsonx.AsObject(v)
		if c == nil {
			continue
		}
		t := c.Val("type")
		if s, ok := c.Val("text").(string); ok && t == "text" {
			if s != "" {
				out = append(out, s)
			}
		} else if t == "image" {
			out = append(out, "[image]")
		}
	}
	return strings.Join(out, "\n")
}

// foldSubagentRun is foldSubagentRun: transcript lines folded into parts;
// tools maps a call id to its part.
func foldSubagentRun(lines []string, parts *[]*jsonx.Object, tools map[string]int) {
	for _, line := range lines {
		// Request shapes and blobs are large and never a turn: skip them unparsed.
		if jsonx.TrimJS(line) == "" || (strings.HasPrefix(line, `{"type":"`) && !strings.HasPrefix(line, `{"type":"assistant"`) && !strings.HasPrefix(line, `{"type":"user"`)) {
			continue
		}
		v, err := jsonx.Parse([]byte(line))
		if err != nil {
			continue
		}
		rec, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		msg, _ := jsonx.AsObject(rec.Val("message"))
		if msg == nil {
			continue
		}
		content, ok := msg.Val("content").([]any)
		if !ok {
			continue
		}
		typ := rec.Val("type")
		for _, bv := range content {
			block, ok := jsonx.AsObject(bv)
			if !ok {
				continue
			}
			bt := block.Val("type")
			switch {
			case typ == "assistant":
				if s, ok := block.Val("text").(string); ok && bt == "text" && jsonx.TrimJS(s) != "" {
					*parts = append(*parts, textPart("text", s))
				} else if s, ok := block.Val("thinking").(string); ok && bt == "thinking" && jsonx.TrimJS(s) != "" {
					*parts = append(*parts, textPart("reasoning", s))
				} else if bt == "tool_use" {
					id, idOK := block.Val("id").(string)
					name, nameOK := block.Val("name").(string)
					if !idOK || !nameOK {
						continue
					}
					if _, seen := tools[id]; seen {
						continue
					}
					input := block.Val("input")
					if input == nil {
						input = jsonx.NewObject()
					}
					tools[id] = len(*parts)
					p := jsonx.NewObject()
					p.Set("type", "dynamic-tool")
					p.Set("toolName", name)
					p.Set("toolCallId", id)
					p.Set("state", "input-available")
					p.Set("input", input)
					*parts = append(*parts, p)
				}
			case typ == "user" && bt == "tool_result":
				id, ok := block.Val("tool_use_id").(string)
				if !ok {
					continue
				}
				i, ok := tools[id]
				if !ok {
					continue
				}
				part := (*parts)[i]
				if part.Val("type") != "dynamic-tool" {
					continue
				}
				text := clip(resultText(block.Val("content")))
				if block.Val("is_error") == true {
					part.Set("state", "output-error")
					if text == "" {
						text = "Error"
					}
					part.Set("errorText", text)
				} else {
					part.Set("state", "output-available")
					part.Set("output", text)
				}
			}
		}
	}
}

func textPart(typ, text string) *jsonx.Object {
	p := jsonx.NewObject()
	p.Set("type", typ)
	p.Set("text", text)
	return p
}

type runState struct {
	meta     string
	offset   int64
	parts    []*jsonx.Object
	tools    map[string]int
	finished bool
}

// orderedKeys is a JS Map's key order: a key keeps its place when set again.
type orderedKeys []string

func (k *orderedKeys) remove(key string) {
	for i, x := range *k {
		if x == key {
			*k = append((*k)[:i], (*k)[i+1:]...)
			return
		}
	}
}

// SubagentRuns is the module's runs and misses.
type SubagentRuns struct {
	mu        sync.Mutex
	runs      map[string]*runState
	runOrder  orderedKeys
	misses    map[string]float64
	missOrder orderedKeys
}

// Run is a SubagentRun.
type Run struct {
	Found, Finished bool
	Parts           []*jsonx.Object
}

// Object is the run as JSON.
func (r Run) Object() *jsonx.Object {
	parts := make([]any, len(r.Parts))
	for i, p := range r.Parts {
		parts[i] = p
	}
	o := jsonx.NewObject()
	o.Set("found", r.Found)
	o.Set("finished", r.Finished)
	o.Set("parts", parts)
	return o
}

// Read is readSubagentRun.
func (s *SubagentRuns) Read(toolUseID string, sinceMs float64, home string, getenv func(string) string, now float64) Run {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.runs == nil {
		s.runs, s.misses = map[string]*runState{}, map[string]float64{}
	}
	state := s.runs[toolUseID]
	if state == nil {
		if now-s.misses[toolUseID] < missMs {
			return Run{}
		}
		meta := findSubagentMeta(toolUseID, sinceMs, home, getenv)
		if meta == "" {
			if _, had := s.misses[toolUseID]; !had {
				s.missOrder = append(s.missOrder, toolUseID)
			}
			s.misses[toolUseID] = now
			if len(s.missOrder) > maxMisses {
				delete(s.misses, s.missOrder[0])
				s.missOrder = s.missOrder[1:]
			}
			return Run{}
		}
		if _, had := s.misses[toolUseID]; had {
			delete(s.misses, toolUseID)
			s.missOrder.remove(toolUseID)
		}
		state = &runState{meta: meta, tools: map[string]int{}}
		s.runs[toolUseID] = state
		s.runOrder = append(s.runOrder, toolUseID)
		if len(s.runOrder) > maxRuns {
			delete(s.runs, s.runOrder[0])
			s.runOrder = s.runOrder[1:]
		}
	}
	if !state.finished {
		file := strings.TrimSuffix(state.meta, ".meta.json") + ".jsonl"
		// Finished is read before the transcript, so the lines written
		// before the meta file said so are all in this read.
		done := false
		if b, err := os.ReadFile(state.meta); err == nil {
			if v, err := jsonx.Parse(b); err == nil {
				if o, ok := jsonx.AsObject(v); ok {
					done = o.Val("finished") == true
				}
			}
		}
		mtime := 0.0
		if st, err := os.Stat(file); err == nil {
			mtime = float64(st.ModTime().UnixNano()) / 1e6
			if st.Size() > state.offset {
				if f, err := os.Open(file); err == nil {
					buf := make([]byte, st.Size()-state.offset)
					n, _ := f.ReadAt(buf, state.offset)
					f.Close()
					buf = buf[:n]
					if end := bytes.LastIndexByte(buf, '\n'); end >= 0 {
						state.offset += int64(end + 1)
						text := strings.ToValidUTF8(string(buf[:end]), "�")
						foldSubagentRun(strings.Split(text, "\n"), &state.parts, state.tools)
					}
				}
			}
		}
		state.finished = done || (mtime > 0 && now-mtime > runStaleMs)
	}
	// A copy: a later read sets the shared parts while this one is written.
	parts := make([]*jsonx.Object, len(state.parts))
	for i, p := range state.parts {
		parts[i] = p.Clone()
	}
	return Run{Found: true, Finished: state.finished, Parts: parts}
}

// GET /api/acp/subagents/:toolUseId?since=ms → {found, finished, parts}.
func (s *Service) subagentRun(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	since := 0.0
	if vs := r.URL.Query()["since"]; len(vs) == 1 {
		if n := jsonx.StringToNumber(vs[0]); n == n && n-n == 0 { // Number.isFinite
			since = n
		}
	}
	getenv := s.Host.Getenv
	if getenv == nil {
		getenv = func(string) string { return "" }
	}
	now := s.now()
	run := s.Runs.Read(router.Param(r, "toolUseId"), since, s.Host.Home, getenv, now)
	httpx.JSON(w, r, 200, run.Object())
	return nil
}
