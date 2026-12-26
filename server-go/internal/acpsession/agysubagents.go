package acpsession

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// agy's subagents in a chat (Discord: Kotori0629).
//
// `agy acp` says one thing about a subagent: a call of `invoke_subagent`
// (Role, TypeName, Prompt) that reads completed ten milliseconds later. What
// the subagent does, and when it is done, never reaches the connection, so
// the reply held a finished "Run invoke_subagent" and the Subagents panel
// stayed empty.
//
// The call goes on as a Task, the shape Claude Code's subagents have and
// every client nests. agy writes each subagent's conversation to disk as it
// works; its calls are read from there and nested under the Task, and the
// Task ends with what the subagent told the main agent, or with the turn.
//
// An older agy forwarded the subagents' calls itself, with
// `<conversation-uuid>:<n>` for ids (Discord: GuanM): those are nested as
// they come and nothing is read from disk.

// agyPollEvery is how often the running subagents' transcripts are read.
const agyPollEvery = 700 * time.Millisecond

var agyUUIDPrefix = lazyre.New(`^([0-9a-fA-F]{8}(?:-[0-9a-fA-F]{4}){3}-[0-9a-fA-F]{12}):.`)

// agyTask is one subagent of the running turn.
type agyTask struct {
	id, role, kind, prompt string
	at                     time.Time
	conversation, file     string          // "" until found on disk
	size                   int64           // of the transcript at the last read
	sent                   map[string]bool // its calls sent; true once ended
	report                 string          // what it told the main agent last
	closed                 bool
}

// agySubagents follows one session's subagents. deliver sends an update the
// way the agent's own come in; nest records a call's Task.
type agySubagents struct {
	deliver func(*jsjson.Object)
	nest    func(call, task string)
	roots   func() []string // agy's data folders
	now     func() time.Time

	mu        sync.Mutex
	session   string
	tasks     []*agyTask
	calls     map[string][]*agyTask // by the call that launched them
	claimed   map[string]bool       // conversations a Task has
	forwarded bool                  // an agy that forwards the calls itself
	main      string                // its main conversation's id prefix
	stop      chan struct{}         // the running poll
}

func newAgySubagents(deliver func(*jsjson.Object), nest func(call, task string)) *agySubagents {
	return &agySubagents{deliver: deliver, nest: nest, now: time.Now,
		roots: func() []string { return herdrtranscript.AgyDataDirs("", nil) },
		calls: map[string][]*agyTask{}, claimed: map[string]bool{}}
}

// agyString is an argument's text: agy sends some values JSON-encoded.
func agyString(v any) string {
	s, _ := v.(string)
	if strings.HasPrefix(s, `"`) {
		var out string
		if json.Unmarshal([]byte(s), &out) == nil {
			return out
		}
	}
	return s
}

// agyLaunches is the subagents a call starts, nil when it is another call.
func agyLaunches(update map[string]any) []*agyTask {
	title := strings.TrimPrefix(str(update["title"]), "Run ")
	if str(update["name"]) != "invoke_subagent" && title != "invoke_subagent" {
		return nil
	}
	raw, _ := update["rawInput"].(map[string]any)
	if raw == nil {
		raw, _ = update["args"].(map[string]any)
	}
	list, _ := raw["Subagents"].([]any)
	if s, ok := raw["Subagents"].(string); ok {
		_ = json.Unmarshal([]byte(s), &list)
	}
	if list == nil {
		list = []any{raw}
	}
	var out []*agyTask
	for _, v := range list {
		one, _ := v.(map[string]any)
		t := &agyTask{role: strings.TrimSpace(agyString(one["Role"])), kind: strings.TrimSpace(agyString(one["TypeName"])),
			prompt: strings.TrimSpace(agyString(one["Prompt"])), sent: map[string]bool{}}
		if t.role != "" || t.prompt != "" {
			out = append(out, t)
		}
	}
	return out
}

// ours is an update this file made, on its way through the observer.
func (a *agySubagents) ours(n map[string]any) bool {
	return dig(n, "_meta", "alma", "agySubagent") == true
}

func (a *agySubagents) send(update *jsjson.Object) {
	a.deliver(jsjson.Obj("sessionId", a.session, "update", update, "_meta", jsjson.Obj("alma", jsjson.Obj("agySubagent", true))))
}

// fold takes one notification of the agent's and reports whether it was
// dealt with here (its own form is then dropped).
func (a *agySubagents) fold(n map[string]any) bool {
	update, _ := n["update"].(map[string]any)
	kind, id := str(update["sessionUpdate"]), str(update["toolCallId"])
	if (kind != "tool_call" && kind != "tool_call_update") || id == "" || a.ours(n) {
		return false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if sid := str(n["sessionId"]); sid != "" {
		a.session = sid
	}
	failed := str(update["status"]) == "failed"
	if tasks := a.calls[id]; tasks != nil {
		// The launch's own end says nothing about the subagent's.
		if failed {
			for _, t := range tasks {
				a.close(t, "failed", update["rawOutput"], update["content"])
			}
		}
		return true
	}
	prefix := ""
	if m := agyUUIDPrefix.FindStringSubmatch(id); m != nil {
		prefix = m[1]
	}
	launched := agyLaunches(update)
	if launched == nil || failed {
		if prefix == "" || prefix == a.session || prefix == a.main {
			return false
		}
		if a.main == "" { // the first call is the main agent's
			a.main = prefix
			return false
		}
		if t := a.taskOf(prefix); t != nil {
			a.nest(id, t.id)
		}
		return false
	}
	if prefix != "" {
		a.forwarded = true
		if a.main == "" {
			a.main = prefix
		}
	}
	a.calls[id] = launched
	for i, t := range launched {
		t.id, t.at = id, a.now()
		if i > 0 {
			t.id = fmt.Sprintf("%s/%d", id, i+1)
		}
		a.tasks = append(a.tasks, t)
		title := t.role
		if title == "" {
			title = oneLine(t.prompt, 80)
		}
		in := jsjson.Obj("description", title)
		if t.kind != "" {
			in.Set("subagent_type", t.kind)
		}
		in.Set("prompt", t.prompt)
		a.send(jsjson.Obj("sessionUpdate", "tool_call", "toolCallId", t.id, "title", "Task", "kind", "think", "status", "in_progress", "rawInput", in))
	}
	if !a.forwarded && a.stop == nil {
		a.stop = make(chan struct{})
		go a.poll(a.stop)
	}
	return true
}

// taskOf is the Task of a conversation whose calls agy forwards: the oldest
// one without a conversation for one not seen yet.
func (a *agySubagents) taskOf(conversation string) *agyTask {
	for _, t := range a.tasks {
		if t.conversation == conversation {
			return t
		}
	}
	for _, t := range a.tasks {
		if t.conversation == "" {
			t.conversation = conversation
			return t
		}
	}
	return nil
}

// close ends a Task.
func (a *agySubagents) close(t *agyTask, status string, output, content any) {
	if t.closed {
		return
	}
	t.closed = true
	u := jsjson.Obj("sessionUpdate", "tool_call_update", "toolCallId", t.id, "title", "Task", "status", status)
	if output != nil {
		u.Set("rawOutput", jsValue(output))
	}
	if content != nil {
		u.Set("content", jsValue(content))
	}
	a.send(u)
}

// jsValue is a decoded JSON value as jsjson holds it.
func jsValue(v any) any {
	b, err := json.Marshal(v)
	if err != nil {
		return nil
	}
	d, _ := jsjson.Decode(b)
	return d
}

// EndTurn reads what the subagents did last and ends their Tasks: agy holds
// its turn open until they are done. After a Stop or an error the turn
// settles its open calls itself.
func (a *agySubagents) EndTurn(ok bool) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.stop != nil {
		close(a.stop)
		a.stop = nil
	}
	if ok {
		if !a.forwarded {
			a.scan()
		}
		for _, t := range a.tasks {
			a.close(t, "completed", nilIfEmpty(t.report), nil)
		}
	}
	a.tasks, a.calls = nil, map[string][]*agyTask{}
}

func (a *agySubagents) poll(stop chan struct{}) {
	tick := time.NewTicker(agyPollEvery)
	defer tick.Stop()
	for {
		select {
		case <-stop:
			return
		case <-tick.C:
		}
		a.mu.Lock()
		if a.stop != stop {
			a.mu.Unlock()
			return
		}
		if !a.scan() {
			a.stop = nil
			a.mu.Unlock()
			return
		}
		a.mu.Unlock()
	}
}

// scan reads every running subagent's transcript once and reports whether
// any is still running.
func (a *agySubagents) scan() (running bool) {
	var roots []string
	for _, t := range a.tasks {
		if t.closed {
			continue
		}
		if t.file == "" {
			if roots == nil {
				roots = a.roots()
			}
			a.locate(t, roots)
		}
		if t.file != "" {
			a.read(t)
		}
		running = running || !t.closed
	}
	return running
}

// locate finds the conversation agy opened for t: the session's folder
// names each subagent's role and type, and the subagent's own first message
// is the prompt.
func (a *agySubagents) locate(t *agyTask, roots []string) {
	for _, root := range roots {
		names, _ := filepath.Glob(filepath.Join(root, "brain", a.session, ".system_generated", "subagents", "*.json"))
		for _, name := range names {
			b, err := os.ReadFile(name)
			if err != nil {
				continue
			}
			var d struct {
				ConversationID string `json:"conversationId"`
				Descriptor     struct {
					TypeName string `json:"typeName"`
					Role     string `json:"role"`
				} `json:"subagentDescriptor"`
			}
			if json.Unmarshal(b, &d) != nil || d.ConversationID == "" || a.claimed[d.ConversationID] ||
				(t.role != "" && strings.TrimSpace(d.Descriptor.Role) != t.role) ||
				(t.kind != "" && strings.TrimSpace(d.Descriptor.TypeName) != t.kind) {
				continue
			}
			file := herdrtranscript.FindAgyTranscript(d.ConversationID, roots)
			if file == "" || !agyOpensWith(file, t.prompt, t.at) {
				continue
			}
			a.claimed[d.ConversationID] = true
			t.conversation, t.file = d.ConversationID, file
			return
		}
	}
}

// agyOpensWith reports whether a subagent's transcript begins with prompt
// and is no older than its launch (an earlier turn may have asked the same).
func agyOpensWith(file, prompt string, at time.Time) bool {
	b, err := os.ReadFile(file)
	if err != nil {
		return false
	}
	line, _, whole := bytes.Cut(b, []byte{'\n'})
	var first struct {
		Content   string    `json:"content"`
		CreatedAt time.Time `json:"created_at"`
	}
	if !whole || json.Unmarshal(line, &first) != nil {
		return false
	}
	if !first.CreatedAt.IsZero() && first.CreatedAt.Before(at.Add(-5*time.Second)) {
		return false
	}
	head := []rune(prompt)
	return strings.Contains(first.Content, string(head[:min(len(head), 80)]))
}

// read sends what t's transcript has that was not sent yet, and ends t once
// it has reported to the main agent and stopped.
func (a *agySubagents) read(t *agyTask) {
	st, err := os.Stat(t.file)
	if err != nil || st.Size() == t.size {
		return
	}
	b, err := os.ReadFile(t.file)
	if err != nil {
		return
	}
	end := bytes.LastIndexByte(b, '\n') + 1 // whole lines
	if end == 0 {
		return
	}
	t.size = int64(len(b))
	b = b[:end]
	items, err := herdrtranscript.ParseAgy(b, nil)
	if err != nil {
		return
	}
	for _, it := range items {
		if it.Kind != "tool" || it.Tool == nil {
			continue
		}
		name, in := it.Tool.Name(), it.Tool.Input()
		if name == "SendMessage" {
			if in != nil && strings.EqualFold(str(in.Val("to")), a.session) {
				t.report = str(in.Val("message"))
			}
			continue
		}
		id := t.id + "/" + strings.TrimPrefix(it.ID, "agy:")
		ended, had := t.sent[id]
		if !had {
			a.nest(id, t.id)
			a.send(jsjson.Obj("sessionUpdate", "tool_call", "toolCallId", id, "title", name, "status", "in_progress", "rawInput", jsInput(in)))
			t.sent[id] = false
		}
		if it.Tool.Done() && !ended {
			t.sent[id] = true
			status := "completed"
			if it.Tool.IsError() {
				status = "failed"
			}
			u := jsjson.Obj("sessionUpdate", "tool_call_update", "toolCallId", id, "title", name, "status", status)
			if out := str(it.Tool.JS().Val("result")); out != "" {
				u.Set("rawOutput", out)
			}
			a.send(u)
		}
	}
	if t.report != "" && agyStopped(b) {
		a.close(t, "completed", t.report, nil)
	}
}

func jsInput(in *jsonx.Object) any {
	if in == nil {
		return jsjson.NewObject()
	}
	return jsValue(in)
}

// agyStopped reports whether a transcript's last step is a reply that calls
// nothing.
func agyStopped(b []byte) bool {
	b = bytes.TrimRight(b, "\r\n")
	var last struct {
		Type  string            `json:"type"`
		Calls []json.RawMessage `json:"tool_calls"`
	}
	return json.Unmarshal(b[bytes.LastIndexByte(b, '\n')+1:], &last) == nil && last.Type == "PLANNER_RESPONSE" && len(last.Calls) == 0
}

// oneLine is text's first line, at most limit characters.
func oneLine(text string, limit int) string {
	line, _, _ := strings.Cut(strings.TrimSpace(text), "\n")
	r := []rune(strings.TrimSpace(line))
	if len(r) > limit {
		return strings.TrimSpace(string(r[:limit-1])) + "…"
	}
	return string(r)
}
