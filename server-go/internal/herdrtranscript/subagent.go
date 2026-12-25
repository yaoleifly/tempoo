package herdrtranscript

import (
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Subagent is ClaudeSubagent: the subagent Claude Code ran for one
// Agent/Task tool call, from the meta file it writes beside the transcript.
type Subagent struct {
	File string
	// AgentType and Description are `meta.x || undefined`, as written.
	AgentType, Description any
	Finished               bool
}

var reToolUse = lazyre.New(`^[A-Za-z0-9_-]{1,100}$`)

func subagentsDir(sessionFile string) string {
	return filepath.Join(strings.TrimSuffix(sessionFile, ".jsonl"), "subagents")
}

// readMeta is JSON.parse(fs.readFileSync(file, 'utf8')); ok=false when
// either throws.
func readMeta(file string) (any, bool) {
	b, err := os.ReadFile(file)
	if err != nil {
		return nil, false
	}
	return parseJSON(b)
}

// FindClaudeSubagent is findClaudeSubagent: the transcript of the subagent
// started by tool call toolUseID in the session sessionFile; nil for none.
func FindClaudeSubagent(sessionFile, toolUseID string) (sub *Subagent, err error) {
	defer guard(&err)
	if !reToolUse.MatchString(toolUseID) {
		return nil, nil
	}
	dir := subagentsDir(sessionFile)
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, nil
	}
	for _, ent := range entries {
		name := ent.Name()
		if !strings.HasSuffix(name, ".meta.json") {
			continue
		}
		meta, ok := readMeta(filepath.Join(dir, name))
		if !ok || !is(meta, "toolUseId", toolUseID) {
			continue
		}
		file := filepath.Join(dir, strings.TrimSuffix(name, ".meta.json")+".jsonl")
		if _, err := os.Stat(file); err != nil {
			return nil, nil
		}
		return &Subagent{File: file, AgentType: orFalsy(get(meta, "agentType")), Description: orFalsy(get(meta, "description")), Finished: get(meta, "finished") == true}, nil
	}
	return nil, nil
}

// SubagentStale is how long a background subagent's file may sit unchanged
// before it counts as gone (a killed session never marks it finished).
const SubagentStale = 30 * time.Minute

// SubagentLaunchGrace is how long a newly launched background subagent waits
// for Claude Code to create its .meta.json and .jsonl before missing files
// count as finished (Discord: tangcuyu).
const SubagentLaunchGrace = 30 * time.Second

func subagentWithinLaunchGrace(itemTime string, now time.Time) bool {
	if itemTime == "" {
		return false
	}
	launched, err := time.Parse(time.RFC3339Nano, itemTime)
	if err != nil {
		return false
	}
	delta := now.Sub(launched)
	return delta >= -5*time.Minute && delta < SubagentLaunchGrace
}

// SettleBackgroundSubagents is settleBackgroundSubagents: marks done the
// background subagents among items that have finished, by the meta files
// beside sessionFile, and returns the items it changed.
func SettleBackgroundSubagents(sessionFile string, items []*Item, now time.Time) (settled []*Item, err error) {
	defer guard(&err)
	var pending []*Item
	for _, it := range items {
		if it.Tool != nil && it.Tool.Background() && !it.Tool.Done() {
			pending = append(pending, it)
		}
	}
	if len(pending) == 0 {
		return nil, nil
	}
	type meta struct {
		finished bool
		file     string
	}
	dir := subagentsDir(sessionFile)
	metas := map[string]meta{}
	if entries, err := os.ReadDir(dir); err == nil {
		for _, ent := range entries {
			name := ent.Name()
			if !strings.HasSuffix(name, ".meta.json") {
				continue
			}
			m, ok := readMeta(filepath.Join(dir, name))
			if !ok {
				continue
			}
			// A truthy id that is not a string is a Map key no tool id equals.
			if id, ok := get(m, "toolUseId").(string); ok && id != "" {
				metas[id] = meta{finished: get(m, "finished") == true, file: filepath.Join(dir, strings.TrimSuffix(name, ".meta.json")+".jsonl")}
			}
		}
	}
	for _, it := range pending {
		m, has := metas[it.Tool.ID()]
		var done bool
		switch {
		case !has:
			done = !subagentWithinLaunchGrace(it.Time, now)
		case m.finished:
			done = true
		default:
			st, err := os.Stat(m.file)
			if err != nil {
				done = !subagentWithinLaunchGrace(it.Time, now)
			} else {
				done = now.Sub(st.ModTime()) > SubagentStale
			}
		}
		if done {
			it.Tool.set("done", true)
			settled = append(settled, it)
		}
	}
	return settled, nil
}

// JS is the route's `agent` object: {type, description, finished}, the
// undefined ones left out.
func (s *Subagent) JS() *jsonx.Object {
	o := jsonx.NewObject()
	if _, u := s.AgentType.(undefT); !u {
		o.Set("type", s.AgentType)
	}
	if _, u := s.Description.(undefT); !u {
		o.Set("description", s.Description)
	}
	o.Set("finished", s.Finished)
	return o
}
