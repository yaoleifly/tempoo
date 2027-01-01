package herdrtranscript

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// headLineMax is HEAD_LINE_MAX: the most of a pi or Codex file's first
// line AgentSettings reads for the folder.
const headLineMax = 256 * 1024

// head is the file's opening lines (all complete lines within headLineMax for
// pi/omp, where title/session/model_change/thinking_level_change sit at the
// start; first line only for Codex), empty when none ends within headLineMax.
// It points into scratch, which grows to fit.
func (t *Transcript) head(scratch *[]byte) ([]byte, error) {
	f, err := os.Open(t.Path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	sz, err := size(f)
	if err != nil {
		return nil, err
	}
	buf, err := readInto(f, sized(scratch, min(headLineMax, sz)), 0)
	if err != nil {
		return nil, err
	}
	var i int
	if t.format() == Pi {
		i = bytes.LastIndexByte(buf, '\n')
	} else {
		i = bytes.IndexByte(buf, '\n')
	}
	if i < 0 {
		return nil, nil
	}
	return buf[:i], nil
}

// parseLine is parseLine: a line's object, nil when it is not one.
func parseLine(line string) any {
	e, ok := parseJSONString(line)
	if !ok || !isObj(e) {
		return nil
	}
	return e
}

// parseLineBytes is parseLine of a line as it was read.
func parseLineBytes(line []byte) any {
	e, ok := parseJSON(line)
	if !ok || !isObj(e) {
		return nil
	}
	return e
}

// has reports whether line has word in it, which is plain ASCII: asked of
// the bytes as they were read, before anything is copied or parsed.
func has(line []byte, word string) bool { return bytes.Contains(line, []byte(word)) }

// str is str: a non-empty string, else nil.
func str(v any) *string {
	if s, ok := v.(string); ok && s != "" {
		return &s
	}
	return nil
}

// jsObject is `v && typeof v === 'object'` for a JSON value.
func jsObject(v any) bool {
	if isObj(v) {
		return true
	}
	_, ok := v.([]any)
	return ok
}

func eqStr(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// readPiSettings is readPiSettings: what pi's footer shows, from a pi
// session file.
func readPiSettings(buf, head []byte) *Settings {
	out := &Settings{}
	effortKnown, contextKnown := false, false
	level := func(v any) {
		s := str(v)
		if effortKnown || s == nil {
			return
		}
		if *s == "off" {
			out.Effort = nil
		} else {
			out.Effort = ptr(jsLower(*s))
		}
		effortKnown = true
	}
	end := len(buf)
	for end > 0 && !(out.Model != nil && effortKnown && contextKnown && out.Cwd != nil) {
		start := bytes.LastIndexByte(buf[:end], '\n') + 1
		line := buf[start:end]
		if start > 0 {
			end = start - 1
		} else {
			end = 0
		}
		// The folder is on the file's first line, so the look goes back that
		// far: only lines that can say something are parsed.
		wanted := (!(out.Model != nil && effortKnown && contextKnown) && has(line, `"assistant"`)) ||
			(out.Model == nil && has(line, `"model_change"`)) ||
			(!effortKnown && has(line, `"thinking_level_change"`)) ||
			(!contextKnown && has(line, `"compaction"`)) ||
			(out.Cwd == nil && has(line, `"session"`))
		if !wanted {
			continue
		}
		e := parseLineBytes(line)
		if e == nil {
			continue
		}
		switch get(e, "type") {
		case "session":
			if out.Cwd == nil {
				out.Cwd = str(get(e, "cwd"))
			}
		case "model_change":
			if out.Model == nil {
				if out.Model = str(get(e, "modelId")); out.Model == nil {
					out.Model = str(get(e, "model"))
				}
			}
		case "thinking_level_change":
			level(get(e, "thinkingLevel"))
		case "compaction":
			contextKnown = true
		case "message":
			m := get(e, "message")
			if !jsObject(m) || !is(m, "role", "assistant") {
				continue
			}
			if out.Model == nil {
				out.Model = str(get(m, "model"))
			}
			level(get(m, "thinkingLevel"))
			if u := get(m, "usage"); !contextKnown && !is(m, "stopReason", "error") && !is(m, "stopReason", "aborted") && jsObject(u) {
				if explicit := tokenCount(get(u, "contextTokens")); explicit > 0 {
					out.ContextTokens = &explicit
					contextKnown = true
				} else {
					inp := tokenCount(get(u, "input"))
					cr := tokenCount(get(u, "cacheRead"))
					cw := tokenCount(get(u, "cacheWrite"))
					outTok := tokenCount(get(u, "output"))
					tokens := inp + cr + cw
					// Skip synthetic 1-token cacheRead placeholders emitted on split tool-call records.
					if tokens > 0 && !(inp == 0 && outTok == 0 && cw == 0 && cr <= 1) {
						out.ContextTokens = &tokens
						contextKnown = true
					}
				}
			}
		}
	}
	if out.Cwd != nil && effortKnown && out.Model != nil {
		return out
	}
	var headEffort *string
	hasHeadEffort := false
	var headModel *string
	for line := range bytes.SplitSeq(head, []byte("\n")) {
		if !has(line, `"session"`) && !has(line, `"model_change"`) && !has(line, `"thinking_level_change"`) {
			continue
		}
		e := parseLineBytes(line)
		if e == nil {
			continue
		}
		switch get(e, "type") {
		case "session":
			if out.Cwd == nil {
				out.Cwd = str(get(e, "cwd"))
			}
		case "model_change":
			m := str(get(e, "modelId"))
			if m == nil {
				m = str(get(e, "model"))
			}
			if m != nil {
				headModel = m
			}
		case "thinking_level_change":
			if s := str(get(e, "thinkingLevel")); s != nil {
				hasHeadEffort = true
				if *s == "off" {
					headEffort = nil
				} else {
					headEffort = ptr(jsLower(*s))
				}
			}
		}
	}
	if !effortKnown && hasHeadEffort {
		out.Effort = headEffort
	}
	if out.Model == nil && headModel != nil {
		out.Model = headModel
	}
	return out
}

// readCodexSettings is readCodexSettings: what Codex's status line shows,
// from a Codex rollout.
func readCodexSettings(buf, head []byte) *Settings {
	out := &Settings{}
	turnKnown, contextKnown := false, false
	end := len(buf)
	for end > 0 && !(turnKnown && contextKnown) {
		start := bytes.LastIndexByte(buf[:end], '\n') + 1
		line := buf[start:end]
		if start > 0 {
			end = start - 1
		} else {
			end = 0
		}
		wanted := (!turnKnown && (has(line, `"turn_context"`) || has(line, `"thread_settings_applied"`))) ||
			(!contextKnown && (has(line, `"token_count"`) || has(line, `"compacted"`)))
		if !wanted {
			continue
		}
		e := parseLineBytes(line)
		p := get(e, "payload")
		if !jsObject(p) {
			continue
		}
		typ := get(e, "type")
		switch {
		case typ == "turn_context" && !turnKnown:
			out.Model = str(get(p, "model"))
			out.Effort = nil
			if ef := str(get(p, "effort")); ef != nil {
				out.Effort = ptr(jsLower(*ef))
			}
			out.Cwd = str(get(p, "cwd"))
			turnKnown = true
		case typ == "event_msg" && is(p, "type", "thread_settings_applied") && !turnKnown && str(get(get(p, "thread_settings"), "model")) != nil:
			// `/model` writes this at once; the next turn's context follows.
			ts := get(p, "thread_settings")
			out.Model = str(get(ts, "model"))
			out.Effort = nil
			if ef := str(get(ts, "reasoning_effort")); ef != nil {
				out.Effort = ptr(jsLower(*ef))
			}
			out.Cwd = str(get(ts, "cwd"))
			turnKnown = true
		case typ == "compacted":
			contextKnown = true
		case typ == "event_msg" && is(p, "type", "token_count") && !contextKnown:
			tokens := tokenCount(get(get(get(p, "info"), "last_token_usage"), "input_tokens"))
			if tokens > 0 {
				out.ContextTokens = &tokens
				contextKnown = true
			}
		}
	}
	if meta := parseLineBytes(head); is(meta, "type", "session_meta") && jsObject(get(meta, "payload")) {
		mp := get(meta, "payload")
		if out.Cwd == nil {
			out.Cwd = str(get(mp, "cwd"))
		}
		if eqStr(out.Cwd, str(get(mp, "cwd"))) {
			out.GitBranch = str(get(get(mp, "git"), "branch"))
		}
	}
	return out
}

var (
	reGitDir  = lazyre.New(`(?m)^gitdir:\s*(.+?)\s*$`)
	reHeadRef = lazyre.New(`^ref:\s*refs/heads/(.+?)\s*$`)
)

// gitBranchOf is gitBranchOf: the branch checked out in dir's repository,
// from its HEAD; "" when detached or not a repository.
func gitBranchOf(dir string) string {
	d := dir
	for i := 0; i < 64; i++ {
		dotGit := filepath.Join(d, ".git")
		gitDir := ""
		if st, err := os.Stat(dotGit); err == nil {
			if st.IsDir() {
				gitDir = dotGit
			} else if b, err := os.ReadFile(dotGit); err == nil {
				// A worktree or submodule: ".git" is a file naming the real one.
				if m := reGitDir.FindStringSubmatch(string(b)); m != nil {
					gitDir = m[1]
					if !filepath.IsAbs(gitDir) {
						gitDir = filepath.Join(d, gitDir)
					}
				}
			}
		}
		if gitDir != "" {
			b, err := os.ReadFile(filepath.Join(gitDir, "HEAD"))
			if err != nil {
				return ""
			}
			if m := reHeadRef.FindStringSubmatch(string(b)); m != nil {
				return m[1]
			}
			return ""
		}
		up := filepath.Dir(d)
		if up == d {
			return ""
		}
		d = up
	}
	return ""
}

// agyLevels is AGY_LEVELS: the levels agy's model names end with, as
// `/effort` takes them.
var agyLevels = []string{"low", "medium", "high", "xhigh", "max"}

func isAgyLevel(s string) bool {
	for _, l := range agyLevels {
		if l == s {
			return true
		}
	}
	return false
}

var (
	reAgyName      = lazyre.New(`^(` + jsDot + `*` + jsNS + `)` + jsS + `*\(([A-Za-z]+)\)$`)
	reAgyModelID   = lazyre.New(`^(` + jsDot + `+)-([a-z]+)$`)
	reAgySlug      = lazyre.New(`[^a-z0-9]+`)
	reAgySelection = lazyre.New("The user changed setting `Model Selection` from [\\s\\S]*? to ([^\\n]+?)\\.(?: |\\n|$)")
)

// AgyModelOf is agyModelOf: a model's name in agy ("Gemini 4 Neon (High)")
// as the model and the level it holds; a name without one is the model whole.
func AgyModelOf(label string) (model string, effort *string) {
	name := trim(label)
	if m := reAgyName.FindStringSubmatch(name); m != nil && isAgyLevel(jsLower(m[2])) {
		return m[1], ptr(jsLower(m[2]))
	}
	return name, nil
}

// AgyModelIDOf is agyModelIdOf: a model ID in agy's transcript
// ("gemini-4-neon-high"), split the same way.
func AgyModelIDOf(id string) (model string, effort *string) {
	t := trim(id)
	if m := reAgyModelID.FindStringSubmatch(t); m != nil && isAgyLevel(m[2]) {
		return m[1], ptr(m[2])
	}
	return t, nil
}

// agySlug is a name as its model ID would spell it: "Claude Opus 5.5
// (Low)" as "claude-opus-5-5-low".
func agySlug(label string) string {
	return strings.Trim(reAgySlug.ReplaceAllString(jsLower(label), "-"), "-")
}

// AgyPermissionMode is agyPermissionMode: agy's mode as Claude Code's
// permission modes name them.
func AgyPermissionMode(mode string) string {
	m := jsLower(trim(mode))
	switch m {
	case "", "default":
		return "default"
	case "accept-edits", "acceptedits":
		return "acceptEdits"
	}
	return m
}

// readAgySettings is readAgySettings: what an agy conversation's latest
// turn ran on, from its transcript: the newest reply's model ID and its
// request's tokens; the name a model change last gave it stands for the
// same model where it spells that ID.
func readAgySettings(buf []byte) *Settings {
	out := &Settings{}
	var id, label *string
	contextKnown := false
	end := len(buf)
	for end > 0 && !(label != nil && contextKnown) {
		start := bytes.LastIndexByte(buf[:end], '\n') + 1
		line := buf[start:end]
		if start > 0 {
			end = start - 1
		} else {
			end = 0
		}
		reply := !contextKnown && has(line, "PLANNER_RESPONSE")
		change := label == nil && has(line, "Model Selection")
		if !reply && !change {
			continue
		}
		e := parseLineBytes(line)
		if e == nil {
			continue
		}
		if reply && is(e, "type", "PLANNER_RESPONSE") {
			if id == nil {
				id = str(get(e, "model"))
			}
			tokens := tokenCount(get(e, "input_tokens")) + tokenCount(get(e, "cache_read_tokens"))
			if tokens > 0 {
				out.ContextTokens = &tokens
				contextKnown = true
			}
		} else if content, ok := get(e, "content").(string); change && is(e, "type", "USER_INPUT") && ok {
			if m := reAgySelection.FindStringSubmatch(content); m != nil && m[1] != "None" {
				label = ptr(trim(m[1]))
			}
		}
	}
	// A reply after the change ran on the model it names, unless its ID is another's.
	switch {
	case label != nil && (id == nil || agySlug(*label) == *id || strings.HasSuffix(*id, "-"+agySlug(*label))):
		m, ef := AgyModelOf(*label)
		out.Model, out.Effort = &m, ef
	case id != nil:
		m, ef := AgyModelIDOf(*id)
		out.Model, out.Effort = &m, ef
	}
	return out
}

// withAgyLive is withAgyLive: the transcript's settings with what agy's log
// says it runs on now laid over them.
func withAgyLive(out *Settings, live *AgyLogSettings) *Settings {
	if live == nil {
		return out
	}
	if live.Label != nil && *live.Label != "" {
		m, ef := AgyModelOf(*live.Label)
		out.Model, out.Effort = &m, ef
	}
	if live.Mode != nil {
		out.PermissionMode = ptr(AgyPermissionMode(*live.Mode))
	}
	return out
}
