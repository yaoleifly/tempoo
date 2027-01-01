package app

// ActivitySegment: a run of reasoning and plain tool calls folded into one
// header (phase avatars, "N tools used") over a rail that opens as the
// timeline (every phase in order) or as one selected phase.

import (
	"encoding/json"
	"fmt"
	"hash/maphash"
	"math"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
	"unsafe"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	msgGroupText = iota
	msgGroupActivity
	msgGroupTool
	msgGroupFile
)

type msgPhase struct {
	kind  string // thinking, exploring, making, running, generic
	items []int  // part indices

	keys *msgPhaseKeys // what its elements are keyed by, made when first drawn
}

// msgPhaseKeys is the keys of a phase and of its rows. They only depend on
// where the phase sits, and a long run asks for hundreds of them each frame.
type msgPhaseKeys struct {
	seg  string // the segment and place they were made for
	idx  int
	wrap any    // the element's key
	cull string // the phase's in msg_toolcull.go
	rows []msgRowKeys
}

type msgRowKeys struct {
	key         any    // open, as an element's key
	open, close string // in msg_toolcull.go, by whether the row is open
}

func (ph *msgPhase) keysFor(seg string, idx int) *msgPhaseKeys {
	if k := ph.keys; k != nil && k.seg == seg && k.idx == idx {
		return k
	}
	k := &msgPhaseKeys{seg: seg, idx: idx}
	if n := strconv.Itoa(idx); ph.kind == "thinking" {
		k.wrap, k.cull = "think"+n, seg+"-think-"+n
	} else {
		k.wrap, k.cull = "ph"+n, seg+"-ph-"+n
	}
	ph.keys = k
	return k
}

// row is the keys of the phase's nth item.
func (k *msgPhaseKeys) row(ph *msgPhase, n int) *msgRowKeys {
	if len(k.rows) != len(ph.items) {
		k.rows = make([]msgRowKeys, len(ph.items))
	}
	r := &k.rows[n]
	if r.key == nil {
		r.open = k.seg + "-row-" + strconv.Itoa(ph.items[n])
		r.close = r.open + "/closed"
		r.key = r.open
	}
	return r
}

type msgGroup struct {
	kind   int
	start  int
	phases []msgPhase

	key    string   // an activity's, made when first drawn
	tgsIDs []string // the calls tgsKey was made from (tool_group_summary.go)
	tgsKey string
}

type msgDerived struct {
	sig       string
	groups    []msgGroup
	resources []msgResource
	changed   hdcChanges // the lines Write and Edit changed, by the path in resources
	workedFor string
	fold      *turnFold // turnfold.go, made when first asked
	left      *w5Left   // w5_resources.go: resources as they show, the same way
}

// msgSegState is the segment's selection, kept across row recycling as
// segmentSelectionState / segmentTimelineState are.
type msgSegState struct {
	selected   int // -1: none
	timeline   bool
	hoverPhase int // the rail row hovered last frame, -1: none
}

var (
	msgExploringTools = " Read Glob Grep LS ToolSearch WebSearch WebFetch SearchThread ReadThread TaskList TaskGet "
	msgMakingTools    = " Edit Write MultiEdit NotebookEdit "
	msgRunningTools   = " Bash BashOutput KillShell run_script "
)

func msgToolName(pt *api.Part) string {
	if pt.Type == "dynamic-tool" {
		if pt.ToolName == "" {
			return "tool"
		}
		return pt.ToolName
	}
	return strings.TrimPrefix(pt.Type, "tool-")
}

func msgPhaseKind(pt *api.Part) string {
	if pt.Type == "reasoning" {
		return "thinking"
	}
	n := msgToolName(pt)
	if len(n) > msgSigType {
		return "generic" // no name in the lists is this long
	}
	n = " " + n + " "
	switch {
	case strings.Contains(msgExploringTools, n):
		return "exploring"
	case strings.Contains(msgMakingTools, n):
		return "making"
	case strings.Contains(msgRunningTools, n):
		return "running"
	}
	return "generic"
}

// msgStandalone is isStandaloneToolPart: Task, completion, generative UI
// and question cards never fold into a segment.
func msgStandalone(pt *api.Part) bool {
	return fa1Standalone(msgToolName(pt)) // fa1_standalone.go: origin's exact names
}

// msgSigType is how much of a part's type the signature holds. The grouping
// asks only for names it knows, all of them shorter; an ACP agent's title
// for a shell call is the whole command (#814).
const msgSigType = 64

// msgSignature appends what a reply's grouping hangs on to b: its parts'
// kinds and states.
func msgSignature(b []byte, m *api.Message, streaming bool) []byte {
	b = strconv.AppendInt(b, int64(len(m.Message.Parts)), 10)
	b = append(b, '|')
	b = strconv.AppendBool(b, streaming)
	b = append(b, '|')
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		b = append(b, pt.Type[:min(len(pt.Type), msgSigType)]...)
		b = append(b, ':')
		b = append(b, pt.State...)
		b = append(b, ',')
	}
	return b
}

// msgDerive groups the parts as groupPartsForRendering does, and works out
// the end resources and the Worked for label, cached while the parts' kinds
// and states hold.
func (a *App) msgDerive(m *api.Message, streaming bool) *msgDerived {
	s := a.msgState()
	// n1: b00389e4 a late stopped mark re-derives
	cut := cpCut(m) // cp_inline.go: a mid-turn compaction splits the rail there
	// Asked more than once a frame for every reply in sight: written into
	// one kept buffer, and a string only when it is new.
	b := append(msgSignature(s.sig[:0], m, streaming), n1MsgSigExtra(m)...)
	b = strconv.AppendInt(append(b, "|cp"...), int64(cut), 10)
	s.sig = b
	if d, ok := s.derived[m.ID]; ok && d.sig == string(b) {
		return d
	}
	d := &msgDerived{sig: string(b)}
	parts := m.Message.Parts
	open := -1 // the open activity group
	flush := func() { open = -1 }
	hasTool := false
	// buildAcpChildMap: an ACP agent's tool calls under a Task of this
	// message draw inside its card, never in the rail.
	tasks := map[string]bool{}
	for i := range parts {
		if parts[i].IsTool() && msgToolName(&parts[i]) == "Task" && parts[i].ToolCallID != "" {
			tasks[parts[i].ToolCallID] = true
		}
	}
	// n1: b00389e4 trailing reasoning stands as the answer
	promote := n1PromoteIndex(m, streaming)
	for i := range parts {
		pt := &parts[i]
		if i == cut {
			flush()
		}
		var parent string
		// n1: c1c2621d the subagent's text and thinking nest too
		if len(tasks) > 0 && (pt.IsTool() || n1SubagentWords(pt)) && msgRawField(pt, "parentToolCallId", &parent) && tasks[parent] {
			continue
		}
		// n1: b00389e4
		if i == promote {
			flush()
			d.groups = append(d.groups, msgGroup{kind: msgGroupText, start: i})
			continue
		}
		if w5ReasonGroup(d, parts, i, flush) { // w5_reasoning.go: reasoning-with-images
			continue
		}
		switch {
		case pt.Type == "step-start":
			continue
		case pt.Type == "reasoning" || pt.IsTool():
			if pt.IsTool() {
				hasTool = true
				if msgStandalone(pt) {
					flush()
					d.groups = append(d.groups, msgGroup{kind: msgGroupTool, start: i})
					continue
				}
			}
			if open < 0 {
				d.groups = append(d.groups, msgGroup{kind: msgGroupActivity, start: i})
				open = len(d.groups) - 1
			}
			g := &d.groups[open]
			k := msgPhaseKind(pt)
			if n := len(g.phases); n > 0 && g.phases[n-1].kind == k {
				g.phases[n-1].items = append(g.phases[n-1].items, i)
			} else {
				g.phases = append(g.phases, msgPhase{kind: k, items: []int{i}})
			}
			// n1: 8d041733 an image result ends its segment
			if a.n1ImageResultTool(pt) {
				flush()
			}
		case pt.Type == "text":
			if strings.TrimSpace(pt.Text) == "" && i != len(parts)-1 {
				continue
			}
			flush()
			d.groups = append(d.groups, msgGroup{kind: msgGroupText, start: i})
		case pt.Type == "file":
			flush()
			d.groups = append(d.groups, msgGroup{kind: msgGroupFile, start: i})
		default:
			flush()
		}
	}
	// Worked for: the turn's wall clock, for turns that used tools.
	if hasTool && !streaming {
		var usage struct {
			TTFT      float64 `json:"timeToFirstTokenMs"`
			Streaming float64 `json:"streamingDurationMs"`
		}
		msgMeta(m, "usage", &usage)
		ms := usage.TTFT + usage.Streaming
		var wall float64 // ry_retrychain.go: a reply a retry resumed, all its attempts
		if msgMeta(m, ryWallKey, &wall) && wall > ms {
			ms = wall
		}
		if ms >= 1000 {
			d.workedFor = fmtElapsed(int64(math.Round(ms / 1000)))
		}
	}
	// End resources: the explicit ones, then the files written or edited.
	seen := map[string]bool{}
	var explicit []struct {
		Type, Path, Target, Title, Description string
	}
	msgMeta(m, "endResources", &explicit)
	for _, r := range explicit {
		key := r.Path
		if key == "" {
			key = r.Target
		}
		if key != "" && seen[key] { // w5: keyless and website resources stay (mergeEndResources)
			continue
		}
		seen[key] = true
		d.resources = append(d.resources, msgResource{path: r.Path, title: r.Title, desc: r.Description, typ: r.Type, target: r.Target})
	}
	for i := range parts {
		pt := &parts[i]
		if (pt.Type != "tool-Write" && pt.Type != "tool-Edit") || (pt.State != "output-available" && pt.State != "done") {
			continue
		}
		var in, out struct {
			FilePath string `json:"file_path"`
			Path     string `json:"path"` // the hashline Edit's
		}
		_ = json.Unmarshal(pt.Input, &in)
		_ = json.Unmarshal(pt.Output, &out)
		path := out.FilePath
		if path == "" {
			path = in.FilePath
		}
		if path == "" {
			path = in.Path
		}
		if path == "" { // w5: relative paths join the workspace at render (w5ResAbs)
			continue
		}
		edit := pt.Type == "tool-Edit"
		if !streaming { // shown once the reply is done (w5_changes.go)
			d.w5Change(pt, path)
		}
		if seen[path] {
			for j := range d.resources {
				if r := &d.resources[j]; edit && r.derived && r.path == path {
					r.edited = true
				}
			}
			continue
		}
		seen[path] = true
		d.resources = append(d.resources, msgResource{path: path, derived: true, edited: edit})
	}
	s.derived[m.ID] = d
	return d
}

// ---- labels ----

type msgRowLabel struct {
	verb, object string
	plus, minus  int
	diff         bool
	err, running bool
	waiting      bool // approval-requested: the call waits for the user's OK
}

var msgInputEmpty = map[string]any{}

type msgInputKey struct {
	p          unsafe.Pointer
	n          int
	head, tail [16]byte
}

var msgInputCache struct {
	mu sync.Mutex
	m  map[msgInputKey]map[string]any
}

func msgInput(pt *api.Part) map[string]any {
	raw := pt.Input
	if len(raw) == 0 {
		return msgInputEmpty
	}
	k := msgInputKey{p: unsafe.Pointer(unsafe.SliceData(raw)), n: len(raw)}
	copy(k.head[:], raw)
	if len(raw) >= 16 {
		copy(k.tail[:], raw[len(raw)-16:])
	} else {
		copy(k.tail[:], raw)
	}
	msgInputCache.mu.Lock()
	if hit, ok := msgInputCache.m[k]; ok {
		msgInputCache.mu.Unlock()
		return hit
	}
	msgInputCache.mu.Unlock()

	var in map[string]any
	_ = json.Unmarshal(raw, &in)
	if args, ok := in["args"].(map[string]any); ok {
		in = args
	}
	if in == nil {
		in = msgInputEmpty
	}
	msgInputCache.mu.Lock()
	if msgInputCache.m == nil || len(msgInputCache.m) >= 512 {
		msgInputCache.m = make(map[msgInputKey]map[string]any, 64)
	}
	msgInputCache.m[k] = in
	msgInputCache.mu.Unlock()
	return in
}

func msgCountLines(v any) int {
	s, _ := v.(string)
	if s == "" {
		return 0
	}
	return strings.Count(s, "\n") + 1
}

func msgShortenPath(p string) string {
	var parts []string
	for _, s := range strings.Split(p, "/") {
		if s != "" {
			parts = append(parts, s)
		}
	}
	if len(parts) <= 3 {
		return strings.TrimPrefix(p, "/")
	}
	return strings.Join(parts[len(parts)-3:], "/")
}

func msgStr(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return t
	}
	b, _ := json.Marshal(v)
	return string(b)
}

// msgRowFor is rowForToolPart: one terse verb + object (+ diffstat).
func msgRowFor(pt *api.Part) msgRowLabel { return msgRowHeld(pt, false) }

// msgPartWaits is a call whose own state says it waits for the user's OK.
func msgPartWaits(pt *api.Part) bool {
	return pt.State == "approval-requested" || pt.State == "permission-requested"
}

// msgRowHeld is msgRowFor with held set when a pending approval names the
// call: the server keeps such a part at input-available, so its state
// alone reads as running.
func msgRowHeld(pt *api.Part, held bool) msgRowLabel {
	name := msgToolName(pt)
	in := msgInput(pt)
	r := msgRowLabel{
		err:     pt.State == "output-error" || pt.State == "output-denied",
		running: pt.State == "input-streaming" || pt.State == "input-available",
		waiting: held || msgPartWaits(pt),
	}
	if r.waiting {
		r.running = false
	}
	file := ""
	if s, ok := in["file_path"].(string); ok {
		file = msgShortenPath(s)
	} else if s, ok := in["path"].(string); ok && name == "Edit" {
		file = msgShortenPath(s) // the hashline Edit's {path, edits}
	}
	orDots := func(s string) string {
		if s == "" {
			return "…"
		}
		return s
	}
	vkey := ""
	v := func(key, fb string) string { vkey = key; return i18n.T("activity.verb."+key, fb) }
	switch name {
	case "Read":
		r.verb, r.object = v("read", "Read"), orDots(file)
	case "Glob":
		r.verb, r.object = v("globbed", "Globbed"), msgStr(in["pattern"])
	case "Grep":
		r.verb, r.object = v("searched", "Searched"), msgStr(in["pattern"])
	case "WebSearch":
		r.verb, r.object = v("searchedWeb", "Searched web"), msgStr(in["query"])
	case "WebFetch":
		r.verb, r.object = v("fetched", "Fetched"), msgStr(in["url"])
	case "Edit":
		r.verb, r.object = v("edited", "Edited"), orDots(file)
		r.minus, r.plus, r.diff = msgCountLines(in["old_string"]), msgCountLines(in["new_string"]), true
	case "MultiEdit":
		r.verb, r.object = v("edited", "Edited"), orDots(file)
	case "Write":
		r.verb, r.object = v("wrote", "Wrote"), orDots(file)
		r.plus, r.diff = msgCountLines(in["content"]), true
	case "NotebookEdit":
		r.verb = v("edited", "Edited")
		r.object = file
		if r.object == "" {
			r.object = orDots(msgStr(in["notebook_path"]))
		}
	case "Bash":
		r.verb = v("ran", "Ran")
		if d, _ := in["description"].(string); d != "" {
			r.object = d
		} else {
			r.object = msgStr(in["command"])
			r.object, _ = clipChars(r.object, 80)
		}
	case "BashOutput":
		r.verb, r.object = v("checked", "Checked"), i18n.T("activity.object.shellOutput", "shell output")
		if sh, ok := msgShellCmdOf(pt); ok { // msg_shellcmd.go: which shell
			if sh.description != "" {
				r.object = sh.description
			} else if sh.command != "" {
				r.object, _ = clipChars(sh.command, 80)
			}
		}
	case "TaskOutput":
		id := msgStr(in["task_id"])
		if len(id) > 9 {
			id = id[:9]
		}
		r.verb, r.object = v("checked", "Checked"), strings.TrimSpace(i18n.T("activity.object.task", "task {{id}}", "id", id))
	case "KillShell":
		r.verb, r.object = v("killed", "Killed"), i18n.T("activity.object.shell", "shell")
	case "run_script":
		r.verb = v("ran", "Ran")
		if d, _ := in["description"].(string); d != "" {
			r.object = d
		} else {
			r.object = i18n.T("activity.object.codeScript", "code script")
		}
	case "Skill":
		r.verb = v("usedSkill", "Used skill")
		r.object = msgStr(in["skill"])
		if r.object == "" {
			r.object = msgStr(in["name"])
		}
	case "TodoWrite":
		r.verb, r.object = v("updated", "Updated"), i18n.T("activity.object.todos", "todos")
	default:
		r.verb = msgPrettyName(name)
		// The first short string in the input's order.
		for _, k := range msgInputKeys(pt) {
			if s, ok := in[k].(string); ok && s != "" && len(s) < 200 {
				r.object = s
				break
			}
		}
	}
	if ing, ok := msgVerbIng[vkey]; ok && r.running {
		r.verb = i18n.T("activity.verbIng."+vkey, ing) // a call still at work says so: Running, not Ran
	}
	if ask, ok := msgVerbAsk[vkey]; ok && r.waiting {
		r.verb = i18n.T("activity.verbAsk."+vkey, ask) // held for the OK: Run, not Ran
	}
	return r
}

// msgVerbIng is each verb while its call is still at work.
var msgVerbIng = map[string]string{
	"read": "Reading", "globbed": "Finding", "searched": "Searching", "searchedWeb": "Searching web",
	"fetched": "Fetching", "edited": "Editing", "wrote": "Writing", "ran": "Running",
	"checked": "Checking", "killed": "Stopping", "usedSkill": "Using skill", "updated": "Updating",
}

// msgVerbAsk is each verb while its call waits for the user's approval.
var msgVerbAsk = map[string]string{
	"read": "Read", "globbed": "Find", "searched": "Search", "searchedWeb": "Search web",
	"fetched": "Fetch", "edited": "Edit", "wrote": "Write", "ran": "Run",
	"checked": "Check", "killed": "Stop", "usedSkill": "Use skill", "updated": "Update",
}

// msgPrettyName spells an identifier (mcp_list-files) as words. A name
// that already has spaces is an ACP agent's title for the call, often the
// whole command line: it is only put on one line, never split at its
// dashes, which turned `scp -o` into `scp  o` and km204-tls.html into
// km204 tls.html (Discord: watsonldac). A row shows one line of it, and asks
// at every frame, so no more than msgTitleMax bytes are read (#814).
func msgPrettyName(n string) string {
	if strings.ContainsAny(n, " \t\r\n") {
		if len(n) > msgTitleMax {
			k := msgTitleMax
			for k > 0 && !utf8.RuneStart(n[k]) {
				k--
			}
			n = n[:k]
		}
		return msgOneLine(n)
	}
	return strings.Join(strings.FieldsFunc(n, func(r rune) bool { return r == '_' || r == '-' }), " ")
}

const msgTitleMax = 300

// msgOneLine is strings.Join(strings.Fields(s), " ") in one piece, and s
// itself when it is on one line already.
func msgOneLine(s string) string {
	s = strings.TrimSpace(s)
	at, gap := -1, false // the first space that has to go
	for i, r := range s {
		sp := unicode.IsSpace(r)
		if sp && (gap || r != ' ') {
			at = i
			break
		}
		gap = sp
	}
	if at < 0 {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	b.WriteString(strings.TrimRight(s[:at], " "))
	gap = true
	for _, r := range s[at:] {
		if unicode.IsSpace(r) {
			gap = true
			continue
		}
		if gap {
			b.WriteByte(' ')
			gap = false
		}
		b.WriteRune(r)
	}
	return b.String()
}

// msgLongVerb: a verb this long is a title, not a word, and must give way
// to the column like the object does.
func msgLongVerb(v string) bool { return utf8.RuneCountInString(v) > 24 }

// msgInputKeysCache is by the input's hash and length: the JSON itself as
// the key kept a second copy of every script an agent ran.
var msgInputKeysCache = struct {
	sync.RWMutex
	m map[msgInputHash][]string
}{m: map[msgInputHash][]string{}}

type msgInputHash struct {
	h uint64
	n int
}

var msgInputSeed = maphash.MakeSeed()

// msgInputKeys is the input object's keys in their JSON order, as
// Object.entries gives them (cached; Discord: Shovelry).
func msgInputKeys(pt *api.Part) []string {
	raw := pt.Input
	if len(raw) == 0 {
		return nil
	}
	at := msgInputHash{maphash.Bytes(msgInputSeed, raw), len(raw)}
	msgInputKeysCache.RLock()
	if cached, ok := msgInputKeysCache.m[at]; ok {
		msgInputKeysCache.RUnlock()
		return cached
	}
	msgInputKeysCache.RUnlock()

	body := raw
	var wrap map[string]json.RawMessage
	if json.Unmarshal(body, &wrap) == nil {
		if a, ok := wrap["args"]; ok && len(a) > 0 && a[0] == '{' {
			body = a
		}
	}
	dec := json.NewDecoder(strings.NewReader(string(body)))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return nil
	}
	var keys []string
	for dec.More() {
		t, err := dec.Token()
		if err != nil {
			break
		}
		k, _ := t.(string)
		keys = append(keys, k)
		var skip json.RawMessage
		if dec.Decode(&skip) != nil {
			break
		}
	}
	msgInputKeysCache.Lock()
	if len(msgInputKeysCache.m) >= 4096 {
		clear(msgInputKeysCache.m)
	}
	msgInputKeysCache.m[at] = keys
	msgInputKeysCache.Unlock()
	return keys
}

func msgPhaseSettled(m *api.Message, ph *msgPhase) bool {
	for _, i := range ph.items {
		pt := &m.Message.Parts[i]
		if pt.Type == "reasoning" {
			if pt.State == "streaming" {
				return false
			}
			continue
		}
		switch pt.State {
		case "output-available", "output-error", "output-denied":
		default:
			return false
		}
	}
	return true
}

// msgThinkSeconds is phaseThinkingSeconds: the reasoningDurationMs the
// server stamps on each part, 0 when none has it.
func msgThinkSeconds(m *api.Message, ph *msgPhase) int {
	ms, found := 0.0, false
	for _, i := range ph.items {
		var d float64
		if msgRawField(&m.Message.Parts[i], "reasoningDurationMs", &d) && d >= 0 {
			ms += d
			found = true
		}
	}
	if !found {
		return 0
	}
	return max(1, int(math.Round(ms/1000)))
}

// msgPhaseLabel is phaseLabel: present progressive while live, past tense
// in history.
func msgPhaseLabel(m *api.Message, ph *msgPhase, live bool, secs int) (string, string) {
	return msgPhaseLabelHeld(m, ph, live, secs, nil)
}

// msgPhaseLabelHeld is msgPhaseLabel with held reporting calls a pending
// approval waits on (see msgRowHeld).
func msgPhaseLabelHeld(m *api.Message, ph *msgPhase, live bool, secs int, held func(*api.Part) bool) (string, string) {
	n := len(ph.items)
	t := func(k, fb string) string { return i18n.T("activity.phase."+k, fb) }
	// A call held for the user's OK outranks the phase: the header says
	// what it waits on, as Electron's toolGroupSummary did.
	if live {
		for _, i := range ph.items {
			pt := &m.Message.Parts[i]
			if h := held != nil && held(pt); h || msgPartWaits(pt) {
				return t("waiting", "Waiting for approval"), msgRowHeld(pt, h).object
			}
		}
	}
	pick := func(liveK, liveFb, pastK, pastFb string) string {
		if live {
			return t(liveK, liveFb)
		}
		return t(pastK, pastFb)
	}
	switch ph.kind {
	case "thinking":
		if live {
			return t("thinking", "Thinking"), ""
		}
		rest := ""
		if secs > 0 {
			rest = i18n.T("activity.phase.thoughtFor", "for {{seconds}}s", "seconds", secs)
		}
		return t("thought", "Thought"), rest
	case "exploring":
		reads := 0
		for _, i := range ph.items {
			if msgToolName(&m.Message.Parts[i]) == "Read" {
				reads++
			}
		}
		rest := msgPlural("activity.phase.places", "{{count}} place", "{{count}} places", n)
		if reads == n {
			rest = msgPlural("activity.phase.files", "{{count}} file", "{{count}} files", n)
		}
		return pick("exploring", "Exploring", "explored", "Explored"), rest
	case "making":
		creates, edits := 0, 0
		for _, i := range ph.items {
			if msgToolName(&m.Message.Parts[i]) == "Write" {
				creates++
			} else {
				edits++
			}
		}
		var pieces []string
		if creates > 0 {
			pieces = append(pieces, msgPlural("activity.phase.creates", "{{count}} create", "{{count}} creates", creates))
		}
		if edits > 0 {
			pieces = append(pieces, msgPlural("activity.phase.edits", "{{count}} edit", "{{count}} edits", edits))
		}
		return pick("making", "Making", "made", "Made"), strings.Join(pieces, ", ")
	case "running":
		return pick("running", "Running", "ran", "Ran"), msgPlural("activity.phase.commands", "{{count}} command", "{{count}} commands", n)
	}
	name, one := "", len(ph.items) > 0
	for k, i := range ph.items {
		if nm := msgToolName(&m.Message.Parts[i]); k == 0 {
			name = nm
		} else if nm != name {
			one = false
			break
		}
	}
	if one {
		nm := msgPrettyName(name)
		if n > 1 {
			nm = fmt.Sprintf("%s ×%d", nm, n)
		}
		return pick("using", "Using", "used", "Used"), nm
	}
	return pick("working", "Working", "worked", "Worked"), msgPlural("activity.phase.steps", "{{count}} step", "{{count}} steps", n)
}

func msgPhaseIcon(kind string) *ui.SVG {
	switch kind {
	case "thinking":
		return msgIcBrain
	case "exploring":
		return msgIcSearch
	case "making":
		return msgIcPencil
	case "running":
		return msgIcSquareTerminal
	}
	return msgIcWrench
}

// msgMaxPhases is MAX_VISIBLE_PHASES: older phases fold into "+N".
const msgMaxPhases = 8

// ---- the segment ----

func (a *App) msgActivity(c *ui.Context, p *theme.Palette, m *api.Message, g *msgGroup, live, turnStreaming bool) {
	a.msgNoteShells(m) // msg_shellcmd.go: which shell each BashOutput reads
	s := a.msgState()
	if g.key == "" {
		g.key = m.ID + "-activity-" + strconv.Itoa(g.start)
	}
	key := g.key
	st := s.segs[key]
	if st == nil {
		st = &msgSegState{selected: -1, hoverPhase: -1}
		s.segs[key] = st
	}
	phases := g.phases
	if len(phases) == 0 {
		return
	}
	last := len(phases) - 1
	allThinking := true
	for i := range phases {
		allThinking = allThinking && phases[i].kind == "thinking"
	}
	// Thinking alone folds to "Thought for Ns" as soon as the answer starts
	// under it (T3Code); a run with tools stays laid out until the turn ends.
	held := a.w5ActHeld(key, st, live, turnStreaming) // w5_activity.go: holdOpen
	if allThinking && !live {
		held = false
	}
	// Fold thinking (Settings) keeps the running turn's thinking folded to
	// one line until it is opened, while a non-thinking step (tool call)
	// running now still shows on its own so progress stays in sight with
	// prior thinking and steps folded (Discord: Freedom #869, 光明). A tool
	// waiting for approval still opens it (below).
	focusLive := false
	if seg := a.w5ActSeg(key); !turnStreaming {
		seg.opened = false
	} else if !seg.opened && a.msgFoldsWhileLive(m) {
		held = false
		focusLive = live && !seg.dismissed && phases[last].kind != "thinking"
	}
	liveActive := live && !msgPhaseSettled(m, &phases[last])
	openIdx := st.selected
	if live && held || focusLive && openIdx < 0 {
		openIdx = last
	}
	// A phase holding a tool that waits for approval stays open.
	pinned := false
	if a.msgAnyApproval() {
		for i := range phases {
			for _, it := range phases[i].items {
				if a.msgApprovalFor(m.Message.Parts[it].ToolCallID) != nil {
					openIdx, held, pinned = i, true, true
				}
			}
		}
	}
	if openIdx >= len(phases) {
		openIdx = -1
	}
	units := 0
	thinkingPhases := 0
	for i := range phases {
		if phases[i].kind == "thinking" {
			units++
			thinkingPhases++
		} else {
			units += len(phases[i].items)
		}
	}
	// The message-level reasoning duration stands in for a lone thinking
	// phase that predates the per-part stamp.
	var msgSecs float64
	msgMeta(m, "reasoningDuration", &msgSecs)
	secsFor := func(ph *msgPhase) int {
		if s := msgThinkSeconds(m, ph); s > 0 {
			return s
		}
		if thinkingPhases == 1 && msgSecs > 0 {
			return max(1, int(math.Round(msgSecs)))
		}
		return 0
	}
	timelineOpen := held || st.timeline
	railOpen := timelineOpen || openIdx >= 0
	sg := a.w5ActSeg(key) // turnfold.go reads it while the turn streams
	sg.shown, sg.pinned = railOpen, pinned
	toggleRail := func() {
		a.w5ActToggle(c, key, held, live) // w5_activity.go: anchorBeforeToggle, leaveHold
		st.timeline = !held && !railOpen
		if held {
			st.timeline = false
		}
		st.selected = -1
	}
	hoverBg := p.Background.Mix(p.Muted, .4)
	st.hoverPhase = -1

	a.w5ActRoot(c, key, ui.Column(c.Key(key)).MinWidth(243.75)).Children(func() { // w5_activity.go: scroll anchor
		// Header: one muted icon + one line (+ the disclosure mark in
		// history). The phases themselves are in the rail it opens.
		hdr := ui.Row(c).Height(chatLine).Gap(6.5).AlignItems(ui.Center)
		hdrHover := false
		if !live {
			hdr.Margin(0, -6.5).Padding(0, 6.5).Radius(radiusMd)
			hdrHover = hdr.Hovered()
			bg := p.Background.Alpha(0)
			if hdrHover {
				bg = hoverBg
			}
			hdr.Background(bg).Transition(colorFade(hoverDuration))
		}
		hdr.Children(func() {
			ic := msgIcWrench
			switch {
			case live:
				idx := openIdx
				if idx < 0 {
					idx = last
				}
				ic = msgPhaseIcon(phases[idx].kind)
			case allThinking:
				ic = msgIcBrain
			}
			ui.Icon(c, ic).Size(12.5, 12.5).Shrink(0).TextColor(p.MutedForeground.Alpha(.8))
			if live {
				// The live header folds the run and opens it again; the
				// label names the step running now.
				liveToggle := func() {
					a.w5ActAnchorStart(c, key) // w5_activity.go
					if held {
						a.w5ActLeave(key, held, live)
					} else if focusLive {
						a.w5ActSeg(key).dismissed = true
					} else {
						a.w5ActResume(key)
					}
					st.timeline, st.selected = false, -1
				}
				lb := ui.ButtonBase(c).Gap(4.875).AlignItems(ui.Center).Shrink(1)
				if railOpen {
					lb.Label(i18n.T("activity.collapse", "Collapse activity"))
				} else {
					lb.Label(i18n.T("activity.expand", "Expand activity"))
				}
				if lb.Clicked() {
					liveToggle()
				}
				lb.Children(func() {
					idx := openIdx
					if idx < 0 {
						idx = last
					}
					verb, rest := msgPhaseLabelHeld(m, &phases[idx], true, 0, a.msgHeld)
					a.msgLabel(c, p, verb, rest, p.Foreground, liveActive)
					if liveActive {
						// The turn's clock, always on while it works: how
						// long this has been going reads at a glance.
						since := ui.Local(lb, msgLiveSinceKey{}, func() time.Time { return msgLiveSince(m, time.Now()) })
						if d := time.Since(*since); d >= time.Second {
							mgClock(c, "clock", *since, msgElapsed, msgElapsedNext, textSm, lhSm, p.MutedForeground.Alpha(.8))
						}
					}
					ic := ui.Icon(c, msgIcChevronDown).Size(11.375, 11.375).Shrink(0).TextColor(p.MutedForeground.Alpha(.6))
					ic.Opacity(fadeValue(ic, "op", boolf(lb.Hovered() || !railOpen), hoverDuration))
					mcChevron(c, ic, railOpen)
				})
				if f := ui.ButtonBase(c).Grow(1).Shrink(1).MinWidth(0).FillHeight().Unselectable(); f.Clicked() {
					liveToggle()
				}
				return
			}
			lb := ui.ButtonBase(c).Gap(4.875).AlignItems(ui.Center).Shrink(1)
			if railOpen {
				lb.Label(i18n.T("activity.collapse", "Collapse activity"))
			} else {
				lb.Label(i18n.T("activity.expand", "Expand activity"))
			}
			if lb.Clicked() {
				toggleRail()
			}
			// A finished run reads as one muted line, as the thinking
			// before it does; it takes the text's colour under the pointer.
			labelFg := p.MutedForeground
			if hdrHover || railOpen {
				labelFg = p.Foreground
			}
			lb.Children(func() {
				if allThinking {
					rest := ""
					if s := secsFor(&phases[0]); s > 0 {
						rest = i18n.T("activity.phase.thoughtFor", "for {{seconds}}s", "seconds", s)
					}
					a.msgLabel(c, p, i18n.T("activity.phase.thought", "Thought"), rest, labelFg, false)
				} else {
					title := a.tgsAlmaFor(m, g, !live && !turnStreaming)
					if title == "" {
						title = msgPlural("activity.toolsUsed", "{{count}} tool used", "{{count}} tools used", units)
					}
					ui.Text(c, title).
						FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(labelFg).MaxLines(1).Ellipsis("…").Shrink(1)
				}
				ic := ui.Icon(c, msgIcChevronDown).Size(11.375, 11.375).Shrink(0).TextColor(p.MutedForeground.Alpha(.6))
				ic.Opacity(fadeValue(ic, "op", boolf(railOpen || hdrHover), hoverDuration))
				mcChevron(c, ic, railOpen)
			})
			if !allThinking && len(phases) > 1 && railOpen && !held {
				tb := ui.ButtonBase(c).Size(19.5, 19.5).Shrink(0).Radius(radiusXs).Justify(ui.Center).AlignItems(ui.Center).
					Label(i18n.T("activity.timelineView", "Timeline view")).Tooltip(i18n.T("activity.timelineView", "Timeline view"))
				fg, bg := p.MutedForeground.Alpha(.7), p.Muted.Alpha(0)
				if st.timeline {
					fg, bg = p.Foreground, p.Muted
				} else if tb.Hovered() {
					fg = p.Foreground
				}
				tb.Background(bg).Transition(colorFade(hoverDuration))
				if tb.Clicked() {
					a.w5ActAnchorStart(c, key) // w5_activity.go
					st.timeline = !st.timeline
					st.selected = -1
					if !st.timeline {
						st.selected = last
					}
				}
				tb.Children(func() {
					ui.Icon(c, msgIcListTree).Size(11.375, 11.375).TextColor(fadeColor(tb, "fg", fg, hoverDuration))
				})
			}
			// The rest of the row still toggles.
			if f := ui.ButtonBase(c).Grow(1).Shrink(1).MinWidth(0).FillHeight().Unselectable(); f.Clicked() {
				toggleRail()
			}
			if !railOpen {
				if imgs := a.mzSegImgList(m, g); len(imgs) > 0 {
					a.mzMiniImageStrip(c, p, a.state(m.ThreadID), imgs)
				}
			}
		})

		// The rail.
		a.msgCollapse(c, key+"/rail", railOpen, func() {
			rail := ui.Column(c).Margin(0, 0, 0, 9.75).BorderWidth(0, 0, 0, 1).BorderColor(p.Border.Alpha(.7)).PaddingStart(13)
			if timelineOpen {
				rail.Padding(chatStep, 0, chatStepEnd, 13).Gap(chatStep).Children(func() {
					for i := range phases {
						ph := &phases[i]
						if ph.kind == "thinking" && !allThinking && !(live && i == last) {
							// With its label, or a long run words and shapes one
							// for every thought it ever had on every frame.
							w := ui.Column(c.Key(i)).Gap(chatTight)
							if a.msgRowCulled(c, w, ph.keysFor(key, i).cull+"/said", msgPhaseDone(m, ph)) {
								continue
							}
							verb, rest := msgPhaseLabelHeld(m, ph, false, secsFor(ph), a.msgHeld)
							w.Children(func() {
								a.msgLabel(c, p, verb, rest, p.Foreground.Alpha(.85), false)
								a.msgPhaseBody(c, p, m, key, st, ph, i, false)
							})
							continue
						}
						a.msgPhaseTimeline(c, p, m, key, st, ph, i, live && i == last)
					}
				})
				return
			}
			if openIdx < 0 {
				return
			}
			ph := &phases[openIdx]
			rail.Padding(chatStep, 0, chatStepEnd, 13).Gap(chatStep).Children(func() {
				if !live && !allThinking && ph.kind == "thinking" {
					verb, rest := msgPhaseLabelHeld(m, ph, false, secsFor(ph), a.msgHeld)
					a.msgLabel(c, p, verb, rest, p.Foreground.Alpha(.85), false)
				}
				a.msgPhaseBody(c, p, m, key, st, ph, openIdx, live && openIdx == last)
			})
		})
		a.w5ActOrb(c, p, m, key, live, liveActive) // w5_activity.go: the gap row
	})
	_ = turnStreaming
}

// msgLabel is a phase label: the verb at font-medium, the rest muted.
func (a *App) msgLabel(c *ui.Context, p *theme.Palette, verb, rest string, fg ui.Color, shimmer bool) {
	spans := []ui.Span{{Text: verb, Size: textSm, Weight: 500, Color: fg}}
	if rest != "" {
		spans = append(spans, ui.Span{Text: " " + rest, Size: textSm, Color: p.MutedForeground})
	}
	if shimmer {
		spans = mpShimmer(c, p, spans) // mp_shimmer.go: the 2s sweep
	}
	rt := ui.RichText(c, spans...).FontSize(textSm).LineHeight(lhSm).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
	if shimmer {
		m1ShimmerOn(c, p, rt) // m1_shimmer.go
	}
}

// msgPhaseTimeline is a tool phase in the timeline: its rows, in a
// column of the rail's gap, kept unbuilt as one while the phase is
// settled and far from the window (msg_toolcull.go), so a turn of 155
// calls scrolled past costs a few elements, not one per call.
func (a *App) msgPhaseTimeline(c *ui.Context, p *theme.Palette, m *api.Message, segKey string, st *msgSegState, ph *msgPhase, phaseIdx int, live bool) {
	tools, settled := 0, true
	for _, i := range ph.items {
		pt := &m.Message.Parts[i]
		if !pt.IsTool() {
			continue
		}
		tools++
		settled = settled && (pt.State == "output-available" || pt.State == "output-error") && a.msgApprovalFor(pt.ToolCallID) == nil
	}
	if ph.kind == "thinking" || tools == 0 {
		a.msgPhaseBody(c, p, m, segKey, st, ph, phaseIdx, live)
		return
	}
	k := ph.keysFor(segKey, phaseIdx)
	w := ui.Column(c.Key(k.wrap)).Gap(chatStep)
	if a.msgRowCulled(c, w, k.cull, settled) {
		return
	}
	w.Children(func() { a.msgPhaseBody(c, p, m, segKey, st, ph, phaseIdx, live) })
}

// msgPhaseDone is a thinking phase no more words come to.
func msgPhaseDone(m *api.Message, ph *msgPhase) bool {
	for _, i := range ph.items {
		if m.Message.Parts[i].State != "done" {
			return false
		}
	}
	return len(ph.items) > 0
}

// msgPhaseBody is renderPhaseBody: the thinking text, or a row per tool.
// live is the phase the turn is on now: thinking still coming in streams
// as the reply does (markdown.Stream), so that half-written syntax ("\n-"
// read as a heading's underline, "*" as a list item, "**" shown bare)
// doesn't redraw the block at another height on every delta, which made
// it shake (Discord: tangcuyu).
func (a *App) msgPhaseBody(c *ui.Context, p *theme.Palette, m *api.Message, segKey string, st *msgSegState, ph *msgPhase, phaseIdx int, live bool) {
	s := a.msgMarkdown(p)
	if ph.kind == "thinking" {
		k := ph.keysFor(segKey, phaseIdx)
		body := ui.Column(c.Key(k.wrap))
		if body.Hovered() {
			st.hoverPhase = phaseIdx
		}
		done := msgPhaseDone(m, ph)
		if a.msgRowCulled(c, body, k.cull, done) { // msg_toolcull.go
			return
		}
		body.Children(func() {
			var parts []string
			for _, i := range ph.items {
				if t := strings.TrimSpace(m.Message.Parts[i].Text); t != "" {
					parts = append(parts, t)
				}
			}
			src := a.mzThinkText(m, phaseIdx, strings.Join(parts, "\n\n")) // mz_src.go
			if live && !done {
				markdown.Stream(c, src, &s.think)
			} else {
				markdown.View(c, src, &s.think)
			}
		})
		return
	}
	keys := ph.keysFor(segKey, phaseIdx)
	for n, i := range ph.items {
		pt := &m.Message.Parts[i]
		if !pt.IsTool() {
			continue
		}
		k := keys.row(ph, n)
		rowKey := k.open
		forced := a.msgApprovalFor(pt.ToolCallID) != nil
		open := a.ux25ToolOpen(s.rows, rowKey, pt) || forced // ux25_toolexpand.go
		wrap := ui.Column(c.Key(k.key))
		if wrap.Hovered() {
			st.hoverPhase = phaseIdx
		}
		cullKey := k.open
		if !open {
			cullKey = k.close
		}
		if !forced && a.msgToolCulled(c, wrap, cullKey, pt) { // msg_toolcull.go
			continue
		}
		wrap.Children(func() {
			if a.msgToolRow(c, p, msgRowHeld(pt, a.msgHeld(pt)), open).Clicked() && !forced {
				a.w5FloorLetGo(c)
				s.rows[rowKey] = !open
			}
			a.msgCollapse(c, rowKey+"/detail", open, func() {
				ui.Column(c).Padding(chatTight, 0, 0, 0).Gap(chatStep).Children(func() { a.msgToolDetail(c, p, pt) })
			})
		})
	}
}

// msgToolRow is ActivityToolRow: `group/arow flex w-full items-baseline
// gap-1.5 rounded px-1.5 -mx-1.5 py-0.5 text-sm hover:bg-muted/60`.
func (a *App) msgToolRow(c *ui.Context, p *theme.Palette, r msgRowLabel, open bool) ui.Element {
	b := ui.ButtonBase(c).Margin(0, 4.875, 0, -4.875).Padding(1.625, 4.875).Gap(4.875).Radius(radiusXs).AlignItems(ui.Baseline)
	hov := b.Hovered()
	bg := p.Muted.Alpha(0)
	if hov {
		bg = p.Muted.Alpha(.6)
	}
	b.Background(bg).Transition(colorFade(hoverDuration)).Label(r.verb + " " + r.object)
	b.Children(func() {
		// items-baseline, with the marks self-center.
		mark := func(e ui.Element, size float32) {
			e.Shrink(0).AlignSelf(ui.Center)
		}
		if r.running {
			dot := ui.Column(c).Size(4.875, 4.875).Radius(999).Background(ui.Hex("#cba887").Alpha(.8))
			mark(dot, 4.875)
			g5PaintPulse(dot) // d4: animate-pulse's curve, cubic-bezier(.4,0,.6,1)
		}
		if r.waiting {
			mark(ui.Icon(c, luCircleAlert).Size(9.75, 9.75).TextColor(ui.Hex("#cba887").Alpha(.9)), 9.75)
		}
		if r.err {
			mark(ui.Icon(c, msgIcCircleX).Size(9.75, 9.75).TextColor(ui.Hex("#b37c77").Alpha(.8)), 9.75)
		}
		verbFg := p.Foreground.Alpha(.85)
		if r.err {
			verbFg = msgRed(p)
		}
		verb := ui.Text(c, r.verb).FontSize(textSm).LineHeight(lhSm).FontWeight(500).TextColor(verbFg)
		if msgLongVerb(r.verb) {
			// An ACP call's title (a whole command line) was NoWrap and
			// unshrinkable here, and ran past the chat column (Discord: watsonldac).
			verb.Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
		} else {
			verb.Shrink(0).NoWrap()
		}
		ui.Text(c, r.object).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
		if r.waiting {
			ui.Text(c, i18n.T("activity.needsApproval", "Needs your OK")).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(ui.Hex("#cba887")).Shrink(0).NoWrap()
		}
		if r.diff {
			ui.Row(c).Shrink(0).AlignItems(ui.Baseline).Children(func() {
				mono := func(s string, fg ui.Color, ml float32) {
					ui.Text(c, s).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(fg).MarginStart(ml).FontFeatures("tnum")
				}
				if r.plus > 0 {
					mono(fmt.Sprintf("+%d", r.plus), msgEmerald(p), 0)
				}
				if r.minus > 0 {
					ml := float32(0)
					if r.plus > 0 {
						ml = 3.25
					}
					mono(fmt.Sprintf("-%d", r.minus), msgRed(p), ml)
				}
			})
		}
		ic := ui.Icon(c, msgIcChevronDown).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(.5))
		mark(ic, 11.375)
		ic.Opacity(fadeValue(ic, "op", boolf(open || hov), hoverDuration))
		mcChevron(c, ic, open)
	})
	return b
}

// msgRed and msgGreen: the diff counts and lines. Softer than Tailwind's
// red-400/green-400, which glared on a dark chat.
func msgRed(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#be9392")
	}
	return ui.Hex("#9b6e6a")
}

func msgEmerald(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#8dbba3")
	}
	return ui.Hex("#668e79")
}

func msgGreen(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#8db19a")
	}
	return ui.Hex("#62846d")
}

// ---- CollapseRegion ----

type msgCollapseState struct {
	mounted bool
	h       float32
}

type msgCollapseKey struct{}
type msgCollapseFade struct{}

var msgCollapseEase = ui.CubicBezier(.22, 1, .36, 1)

// msgCollapse is CollapseRegion: the height eases between 0 and the
// content's over 240ms, the content fading over 180ms and nudged 2px; the
// first render takes the end state, and the content stays built through
// the close.
func (a *App) msgCollapse(c *ui.Context, key string, open bool, body func()) {
	s := a.msgState()
	st := s.collapse[key]
	if st == nil {
		st = &msgCollapseState{mounted: open}
		s.collapse[key] = st
	}
	if open {
		st.mounted = true
	}
	w := ui.Column(c.Key(key)).ClipY()
	target := boolf(open)
	snap := a.turnFoldSnaps(c, key) || c.Preferences().ReduceMotion || w3On()
	var v, o float32
	if snap {
		v = w.Jump(msgCollapseKey{}, target)
		o = w.Jump(msgCollapseFade{}, target)
	} else {
		od := 130 * time.Millisecond
		if open {
			od = 200 * time.Millisecond
		}
		v = w.Spring(msgCollapseKey{}, target, mcSpringSoft)
		o = w.AnimateWith(msgCollapseFade{}, target, od, hdcEaseOut)
	}
	if !open && (v <= 0.002 || w.Settled(msgCollapseKey{})) {
		st.mounted = false
	}
	if !st.mounted {
		w.Height(0)
		return
	}
	if v < 0.999 {
		w.Height(max(0, st.h*v))
	}
	if o < 0.999 {
		w.Opacity(min(max(o, 0), 1))
	}
	w.Children(func() {
		in := ui.Column(c.Key("in")).Shrink(0)
		if h := in.LayoutBounds().H; h > 0 {
			st.h = h
		}
		if v < 0.999 && !snap {
			in.Translate(0, -3*(1-v))
		}
		in.Children(body)
	})
}

// msgHeld reports whether a pending approval waits on the call.
func (a *App) msgHeld(pt *api.Part) bool {
	return pt.ToolCallID != "" && a.msgApprovalFor(pt.ToolCallID) != nil
}

type msgLiveSinceKey struct{}

// msgLiveSince is when the live turn began: its row's createdAt, unless
// that is missing or implausible (a clock apart, a reused row), then now.
func msgLiveSince(m *api.Message, now time.Time) time.Time {
	for _, s := range []string{m.CreatedAt, m.Timestamp} {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil && !t.After(now.Add(5*time.Second)) && now.Sub(t) < 6*time.Hour {
			return t
		}
	}
	return now
}

// msgElapsed is a live turn's clock: 12s, 1m 05s, 1h 02m.
// msgElapsedNext is how long after d msgElapsed takes another shape
// ("9s" to "10s", "59s" to "1m 00s"), 0 for never (mgClock).
func msgElapsedNext(d time.Duration) time.Duration {
	for _, at := range [...]time.Duration{10 * time.Second, time.Minute, 10 * time.Minute, time.Hour, 10 * time.Hour, 100 * time.Hour, 1000 * time.Hour} {
		if d < at {
			return at - d + 5*time.Millisecond
		}
	}
	return 0
}

func msgElapsed(d time.Duration) string {
	s := max(0, int(d/time.Second))
	switch {
	case s < 60:
		return fmt.Sprintf("%ds", s)
	case s < 3600:
		return fmt.Sprintf("%dm %02ds", s/60, s%60)
	}
	return fmt.Sprintf("%dh %02dm", s/3600, (s%3600)/60)
}
