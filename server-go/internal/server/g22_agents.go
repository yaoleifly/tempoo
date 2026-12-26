package server

// G22: taskManager's records (electron/tools/taskManager.ts) while the lazy
// Node child is idle. A Node started now would load tasks.json once
// (loadTasks) and list what it holds; Go reads the same file the same way
// for GET /api/agents, /api/agents/tasks/:id and the other readers of
// s.agentTasks. A file with a running, created or resumed task (the
// startup cleanup's zombies: Go settles them at a Node-less launch,
// g29_taskcleanup.go, so one left is Node's to settle), a record Go cannot
// reproduce byte for byte or a file Node's JSON.parse might read otherwise
// goes to Node, as before. Kill switch
// ALMA_NODE_GEN_LAZY_AGENTS=1.

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// idleTaskFile is TASKS_FILE (join(homedir(), '.config', 'alma', 'tasks',
// 'tasks.json')); tests replace it.
var idleTaskFile = func() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return "", errors.New("no home folder")
	}
	return filepath.Join(home, ".config", "alma", "tasks", "tasks.json"), nil
}

// loneSurrogateEsc: JSON.stringify escapes only lone surrogates, which a
// Go string cannot carry.
var loneSurrogateEsc = lazyre.New(`\\u[dD][89a-fA-F]`)

// idleTask is one loaded record: JSON.stringify of it, and of it without
// messages (op 'list').
type idleTask struct{ id, text, listText string }

// readIdleTaskFile is loadTasks()'s Map read from the file: each record
// in the place its id was first seen, a later duplicate's value replacing
// it. ok=false when Go cannot be sure Node reads the file alike.
func readIdleTaskFile() (path string, ids []string, recs []*jsonx.Object, ok bool) {
	path, ids, recs, why := readIdleTaskFileWhy()
	return path, ids, recs, why == ""
}

// readIdleTaskFileWhy is readIdleTaskFile with why Go left the file to
// Node, a fixed phrase ("" when it read it; G418).
func readIdleTaskFileWhy() (path string, ids []string, recs []*jsonx.Object, why string) {
	return readTaskFileWhy(false)
}

// readTaskFileWhy: loose reads lone surrogate escapes as U+FFFD, for a
// reader that compares only id, resumeFrom and parentThreadId and the
// fixed result words; a record whose id, resumeFrom or parentThreadId
// then holds U+FFFD is still Node's (G445).
func readTaskFileWhy(loose bool) (path string, ids []string, recs []*jsonx.Object, why string) {
	p, err := idleTaskFile()
	if err != nil {
		return "", nil, nil, "no home folder"
	}
	data, err := os.ReadFile(p)
	if errors.Is(err, fs.ErrNotExist) {
		return p, nil, nil, "" // !existsSync(TASKS_FILE)
	}
	if err != nil {
		return "", nil, nil, "tasks file unreadable"
	}
	ids, recs, _, why = parseTaskFile(data, loose)
	if why != "" {
		return "", nil, nil, why
	}
	return p, ids, recs, ""
}

// parseTaskFile is readTaskFileWhy past the read; src[i] is the index in
// the file's array of the element recs[i] holds (G456).
func parseTaskFile(data []byte, loose bool) (ids []string, recs []*jsonx.Object, src []int, why string) {
	lone := loneSurrogateEsc.Match(data)
	if lone && !loose {
		return nil, nil, nil, "tasks file lone surrogate"
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return nil, nil, nil, "tasks file not JSON" // Node logs and keeps none; Go cannot be sure it fails alike
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, nil, nil, "" // !Array.isArray(data)
	}
	at := map[string]int{}
	for n, e := range arr {
		t, ok := jsonx.AsObject(e)
		if !ok {
			return nil, nil, nil, "task record not an object" // t.id on a non-object: null throws, others JS reads
		}
		idv, has := t.Get("id")
		if !has || idv == nil || idv == false || idv == "" {
			continue
		}
		id, ok := idv.(string)
		if !ok {
			return nil, nil, nil, "task id not a string" // a number or object key: not a record Go keys
		}
		if i, seen := at[id]; seen {
			recs[i], src[i] = t, n // Map.set keeps the first place
			continue
		}
		if lone {
			for _, k := range []string{"id", "resumeFrom", "parentThreadId"} {
				if s, _ := t.Val(k).(string); strings.ContainsRune(s, utf8.RuneError) {
					return nil, nil, nil, "tasks file lone surrogate"
				}
			}
		}
		at[id] = len(recs)
		ids = append(ids, id)
		recs = append(recs, t)
		src = append(src, n)
	}
	return ids, recs, src, ""
}

// taskZombie is the startup cleanup's test: a record a restart cut off
// (resumed too, 530f4837a).
func taskZombie(t *jsonx.Object) bool {
	st, _ := t.Val("status").(string)
	return st == "running" || st == "created" || st == "resumed"
}

// loadIdleTasks is loadTasks() plus the startup cleanup's check; ok=false
// leaves the read to Node. Go settles the cut-off records itself at a
// Node-less launch (g29_taskcleanup.go); one left (that cleanup off or
// unable) is Node's to settle.
func loadIdleTasks() ([]idleTask, bool) {
	out, why := loadIdleTasksWhy()
	return out, why == ""
}

// loadIdleTasksWhy is loadIdleTasks with why it left the read to Node.
func loadIdleTasksWhy() ([]idleTask, string) {
	_, ids, recs, why := readIdleTaskFileWhy()
	var raws []string
	if why == "tasks file lone surrogate" {
		ids, recs, raws, why = readLoneTaskFile() // G456
	}
	if why != "" {
		return nil, why
	}
	out := make([]idleTask, 0, len(recs))
	for i, t := range recs {
		if taskZombie(t) {
			return nil, "a cut-off task"
		}
		rest := t.Clone()
		rest.Delete("messages")
		r := idleTask{id: ids[i], text: jsonx.MarshalString(t), listText: jsonx.MarshalString(rest)}
		if raws != nil {
			var ok bool
			if r.text, r.listText, ok = loneTaskTexts(raws[i], r.text, r.listText); !ok {
				return nil, "tasks file lone surrogate"
			}
		}
		out = append(out, r)
	}
	return out, ""
}

// idleAgentTasks is op 'list' while Node is idle.
func (s *Server) idleAgentTasks() (string, bool) {
	text, why := s.idleAgentTasksWhy()
	return text, why == ""
}

// idleAgentTasksWhy is idleAgentTasks with why it left the list to Node
// (G418: the wake says it).
func (s *Server) idleAgentTasksWhy() (string, string) {
	if !lazyIdleOn("AGENTS") {
		return "", "switched off"
	}
	if !s.nodeIdle() {
		return "", "node up"
	}
	recs, why := loadIdleTasksWhy()
	if why != "" {
		return "", why
	}
	var b strings.Builder
	b.WriteByte('[')
	for i, r := range recs {
		if i > 0 {
			b.WriteByte(',')
		}
		b.WriteString(r.listText)
	}
	b.WriteByte(']')
	return b.String(), ""
}

// idleAgentTask is op 'get' while Node is idle; ok=false asks Node.
func (s *Server) idleAgentTask(id string) (text string, found, ok bool) {
	if !s.idleFor("AGENTS") {
		return "", false, false
	}
	recs, ok := loadIdleTasks()
	if !ok {
		return "", false, false
	}
	for _, r := range recs {
		if r.id == id {
			return r.text, true, true
		}
	}
	return "", false, true
}
