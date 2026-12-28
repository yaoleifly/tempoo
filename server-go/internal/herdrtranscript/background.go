package herdrtranscript

import (
	"bytes"
	"os"
	"runtime"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// bgCall is the tool call that started a background job.
type bgCall struct {
	name  any // `use.name ?? ''`, as written
	input any // `use.input ?? {}`
	// time is the call line's timestamp when it is a string.
	time    string
	hasTime bool
}

type bgInflight struct {
	done chan struct{}
	val  *bgCall
}

// backgroundCalls: the calls that started background jobs, by session file
// and call ID, nil for none. Looking one up reads only a little of the file
// (the job index says where the call is); in-flight lookups run outside the
// mutex with per-key singleflight deduplication. This process's own, as
// Node's is.
var backgroundCalls = struct {
	sync.Mutex
	m        map[string]*bgCall
	order    []string
	inflight map[string]*bgInflight
}{
	m:        map[string]*bgCall{},
	inflight: map[string]*bgInflight{},
}

// backgroundJob is what a finished background job ran and printed: the
// call that started it and the tail of its output file, as a tool the
// phone can show.
// at is where its notification's line starts (-1: not known).
func (t *Transcript) backgroundJob(raw string, at int64) *Tool {
	group := func(m []string) (string, bool) {
		if m == nil {
			return "", false
		}
		return m[1], true
	}
	taskID, hasTask := group(reTaskID.FindStringSubmatch(raw))
	outputFile, _ := group(reOutputFile.FindStringSubmatch(raw))
	inline, _ := group(reInlineResult.FindStringSubmatch(raw))
	knownUse, _ := group(reToolUseID.FindStringSubmatch(raw))
	var call *bgCall
	if hasTask {
		call = t.backgroundCall(taskID, knownUse, at)
	}
	result := ""
	if inline != "" {
		result = trim(unescapeXML(inline))
	}
	if result == "" && outputFile != "" {
		result = readOutputTail(unescapeXML(outputFile))
	}
	if call == nil && result == "" {
		return nil
	}
	input := obj()
	var command any
	if call != nil {
		command = get(call.input, "command")
	}
	cmd, isCmd := command.(string)
	if isCmd {
		input.Set("command", truncate(cmd, 4000))
	}
	for _, k := range []string{"description", "prompt"} {
		if call == nil {
			break
		}
		if v, ok := get(call.input, k).(string); !isCmd && ok {
			input.Set(k, truncate(v, 4000))
		}
	}
	var name any = "Bash"
	if !isCmd && call != nil {
		name = call.name
	}
	var inputV any = undef
	if input.Len() > 0 {
		inputV = input
	}
	var started any = undef
	if call != nil && call.hasTime {
		started = call.time
	}
	return newTool("id", taskID, "name", name, "input", inputV, "result", orUndef(truncateResult(result, 6000)), "done", true, "started_at", started)
}

// backgroundCall is the tool call whose result said it started job taskID,
// looked for back from at, where its notification is (the file's end when
// not known). Nil while the session is first being indexed: the call shows
// once it is (a 7 GB session takes seconds).
func (t *Transcript) backgroundCall(taskID, knownUse string, at int64) *bgCall {
	var job *jobEntry
	ready := jobIndexes.scan(t.Path, func(s *jobIndex) {
		entries := s.jobs[taskID]
		for i := len(entries) - 1; i >= 0; i-- {
			e := entries[i]
			if (at < 0 || e.at < at) && (knownUse == "" || e.use == knownUse) {
				job = &e
				break
			}
		}
	})
	jobIndexes.trim(maxJobIndexes)
	if !ready {
		return nil
	}
	useID := knownUse
	if job != nil {
		useID = job.use
	}
	if useID == "" {
		return nil
	}
	key := t.Path + "\x00" + useID
	backgroundCalls.Lock()
	if c, ok := backgroundCalls.m[key]; ok {
		backgroundCalls.Unlock()
		return c
	}
	if call, ok := backgroundCalls.inflight[key]; ok {
		backgroundCalls.Unlock()
		<-call.done
		return call.val
	}
	call := &bgInflight{done: make(chan struct{})}
	backgroundCalls.inflight[key] = call
	backgroundCalls.Unlock()

	var found *bgCall
	completed := false
	defer func() {
		backgroundCalls.Lock()
		delete(backgroundCalls.inflight, key)
		if completed {
			if _, exists := backgroundCalls.m[key]; !exists {
				backgroundCalls.order = append(backgroundCalls.order, key)
			}
			backgroundCalls.m[key] = found
			for len(backgroundCalls.order) > 5000 {
				delete(backgroundCalls.m, backgroundCalls.order[0])
				backgroundCalls.order = backgroundCalls.order[1:]
			}
		}
		backgroundCalls.Unlock()
		close(call.done)
	}()

	found = t.findBackgroundCall(useID, job, at)
	call.val = found
	completed = true
	return found
}

// jobLookback is JOB_LOOKBACK: how far back a call the job index did not
// see is looked for, from the result that named its job. The launch call
// is answered at once, so it is just before.
const jobLookback = 16 << 20

// findBackgroundCall reads call useID: where the index saw it, or else
// looked for back from the result that named the job (or the notice).
func (t *Transcript) findBackgroundCall(useID string, job *jobEntry, at int64) *bgCall {
	f, err := os.Open(t.Path)
	if err != nil {
		return nil
	}
	defer f.Close()
	sz, err := size(f)
	if err != nil {
		return nil
	}
	callAt := int64(-1)
	if job != nil {
		callAt = job.callAt
	}
	if callAt < 0 {
		// Not seen by the index (its start was cut off): look back for it
		// a little, a chunk at a time.
		from := sz
		if job != nil {
			from = job.at
		} else if at >= 0 && at <= sz {
			from = at
		}
		needle := []byte(`"id":"` + useID + `"`)
		callAt, err = lastIndexIn(f, needle, min(sz, from+int64(len(needle))), max(0, from-jobLookback))
		if err != nil {
			return nil
		}
	}
	if callAt < 0 {
		return nil
	}
	_, raw, err := lineAt(f, callAt, sz)
	if err != nil {
		return nil
	}
	callLine, ok := parseJSON(raw)
	if !ok {
		return nil
	}
	content, _ := get(get(callLine, "message"), "content").([]any)
	for _, b := range content {
		if !is(b, "type", "tool_use") || !is(b, "id", useID) {
			continue
		}
		c := &bgCall{name: orDefault(getU(b, "name"), ""), input: get(b, "input")}
		c.time, c.hasTime = get(callLine, "timestamp").(string)
		return c
	}
	return nil
}

// jobEntry is a result that named background job(s): where it is, the call
// it answered, and where that call is (-1 if unseen).
type jobEntry struct {
	at     int64
	use    string
	callAt int64
}

// jobIndex is one transcript's background jobs.
type jobIndex struct {
	// calls: calls whose result has not come yet, and where each is.
	calls map[string]int64
	// jobs: every result naming a background job, by the job's id, in
	// file order.
	jobs map[string][]jobEntry
}

func freshJobIndex() *jobIndex {
	return &jobIndex{calls: map[string]int64{}, jobs: map[string][]jobEntry{}}
}

// jobIndexes: each transcript's background jobs, read once, forward, as
// the file grows. A notification is matched to the call that started its
// job with no search at all: looking back through the file for each one, a
// 7 GB session with more notices than a cache holds kept the server busy
// for good.
var jobIndexes = func() *lineScans[*jobIndex] {
	c := newLineScans(freshJobIndex, indexJobLine)
	c.keep = keepJobs
	return c
}()

// maxJobIndexes is how many sessions' job indexes are kept (Node keeps
// 32). Above the chats read round after round, so none is read again from
// its start: with 34 Claude chats showing notices, a 32-index cache let
// each round drop and restart the index of every one (the multi-GB ones
// never finished). An index is a few maps of ids and offsets.
const maxJobIndexes = 256

// JobIndexSettled returns once a transcript's job index has read what it
// was reading.
func JobIndexSettled(file string) { jobIndexes.settled(file) }

var reJobNamed = lazyre.New(`(?:with ID: |\(ID: |\(task |agentId: )([A-Za-z0-9_-]{1,64})`)

// jobResultMax: a result naming a job is the short reply its launch got.
const jobResultMax = 1 << 20

// idAfter is the id that starts at line[i], up to its closing quote, read
// as latin1.
func idAfter(line []byte, i int) string {
	end := bytes.IndexByte(line[i:], '"')
	if end <= 0 || end > 256 {
		return ""
	}
	return latin1(line[i : i+end])
}

// indexOfFrom is buf.indexOf(needle, from).
func indexOfFrom(buf, needle []byte, from int) int {
	if from > len(buf) {
		return -1
	}
	i := bytes.Index(buf[from:], needle)
	if i < 0 {
		return -1
	}
	return from + i
}

// indexJobLine files a line's calls, and the results naming jobs, reading
// the line once: both marks hold "tool_use", found by its '_' (a byte few
// lines have many of), and the line is looked through for a job's name
// only when it holds a result. A session is read whole once per start
// (tens of GB on a busy Mac): searching it for each mark in turn took
// that many passes over every result.
func indexJobLine(s *jobIndex, line []byte, at int64) {
	var resultsAt [8]int
	results := resultsAt[:0]
	for i := 4; i+4 <= len(line); {
		u := bytes.IndexByte(line[i:], '_')
		if u < 0 {
			break
		}
		u += i
		i = u + 1
		p := u - 4 // where "tool_use" would start
		if p < 0 || u+4 > len(line) || string(line[p:u+4]) != "tool_use" {
			continue
		}
		if p >= 8 && string(line[p-8:p]) == `"type":"` && hasAt(line, u+4, `","id":"`) {
			if id := idAfter(line, u+12); id != "" {
				s.calls[id] = at
			}
		} else if p >= 1 && line[p-1] == '"' && hasAt(line, u+4, `_id":"`) {
			results = append(results, u+10)
		}
	}
	if len(results) == 0 {
		return
	}
	if len(line) <= jobResultMax && hasJobName(line) {
		indexJobResult(s, line, at)
	}
	for _, i := range results {
		delete(s.calls, idAfter(line, i))
	}
}

// hasAt reports whether line holds mark at i.
func hasAt(line []byte, i int, mark string) bool {
	return i+len(mark) <= len(line) && string(line[i:i+len(mark)]) == mark
}

// hasJobName reports whether line holds one of jobNamed, in two quick
// passes: one by 'I' ("with ID: ", "(ID: ", "agentId: "), one by '('
// ("(task ").
func hasJobName(line []byte) bool {
	for i := 0; ; {
		j := bytes.IndexByte(line[i:], 'I')
		if j < 0 {
			break
		}
		j += i
		i = j + 1
		switch {
		case hasAt(line, j, "ID: "):
			if j >= 1 && line[j-1] == '(' || j >= 5 && string(line[j-5:j]) == "with " {
				return true
			}
		case hasAt(line, j, "Id: "):
			if j >= 5 && string(line[j-5:j]) == "agent" {
				return true
			}
		}
	}
	for i := 0; ; {
		j := bytes.IndexByte(line[i:], '(')
		if j < 0 {
			return false
		}
		j += i
		if hasAt(line, j+1, "task ") {
			return true
		}
		i = j + 1
	}
}

// indexJobResult files a result naming background jobs under each job.
func indexJobResult(s *jobIndex, line []byte, at int64) {
	j, ok := parseJSON(line)
	if !ok {
		return // not a line we can read
	}
	blocks, _ := get(get(j, "message"), "content").([]any)
	use := get(firstOf(blocks, "tool_result"), "tool_use_id")
	if !truthy(use) {
		return
	}
	useID := jsonx.ToString(use)
	callAt := int64(-1)
	if c, ok := s.calls[useID]; ok {
		callAt = c
	}
	done := map[string]bool{}
	for _, m := range reJobNamed.FindAllStringSubmatch(decode(line), -1) {
		if done[m[1]] {
			continue
		}
		done[m[1]] = true
		// Its own copy: a piece of the line as a key keeps the whole line,
		// a result of up to MBs, for as long as the index lives.
		job := strings.Clone(m[1])
		s.jobs[job] = append(s.jobs[job], jobEntry{at: at, use: useID, callAt: callAt})
	}
}

// scanChunk is how much of a transcript a search reads at a time at the most.
// It starts with scanFirst, four times as much each time it has to go on: what
// is looked for is nearly always close by (a line's own ends, the call just
// before its result), and a session can hold thousands of jobs.
const (
	scanChunk = 4 << 20
	scanFirst = 64 << 10
)

// lastIndexBefore is the offset of the last needle lying wholly before
// limit, or -1.
func lastIndexBefore(f *os.File, needle []byte, limit int64) (int64, error) {
	return lastIndexIn(f, needle, limit, 0)
}

// lastIndexIn is the offset of the last needle lying wholly in
// [floor, limit), or -1.
func lastIndexIn(f *os.File, needle []byte, limit, floor int64) (int64, error) {
	n := int64(len(needle))
	hi, chunk := limit, max(int64(scanFirst), 2*n)
	for hi-floor >= n {
		lo := max(floor, hi-chunk)
		buf, err := readAt(f, lo, hi-lo)
		if err != nil {
			return -1, err
		}
		if i := bytes.LastIndex(buf, needle); i >= 0 {
			return lo + int64(i), nil
		}
		if lo == floor {
			break
		}
		hi = lo + n - 1 // a needle across lo is found by the next chunk
		chunk = max(chunk, min(4*chunk, scanChunk))
	}
	return -1, nil
}

// lineAt is the line around offset at, without its newline, and where it
// starts; the line ends at limit at the latest.
func lineAt(f *os.File, at, limit int64) (start int64, line []byte, err error) {
	nl, err := lastIndexBefore(f, []byte{'\n'}, at)
	if err != nil {
		return 0, nil, err
	}
	start = nl + 1
	end := limit
	for pos, chunk := at, int64(scanFirst); pos < limit; pos, chunk = pos+chunk, min(4*chunk, scanChunk) {
		buf, err := readAt(f, pos, min(chunk, limit-pos))
		if err != nil {
			return 0, nil, err
		}
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			end = pos + int64(i)
			break
		}
		if len(buf) == 0 {
			break
		}
	}
	line, err = readAt(f, start, end-start)
	return start, line, err
}

// firstOf is `blocks.find(b => b?.type === typ)`.
func firstOf(blocks []any, typ string) any {
	for _, b := range blocks {
		if is(b, "type", typ) {
			return b
		}
	}
	return nil
}

func decode(b []byte) string { return jsonx.DecodeUTF8(b) }

// readOutputTail is the last part of a background job's output file.
func readOutputTail(file string) string {
	if !nodeIsAbs(file) || !strings.HasSuffix(file, ".output") {
		return ""
	}
	f, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer f.Close()
	size, err := size(f)
	if err != nil {
		return ""
	}
	head, err := readAt(f, 0, min(size, 2))
	if err != nil {
		return ""
	}
	if string(head) == `{"` {
		return lastAssistantText(f, size)
	}
	n := min(size, 8000)
	buf, err := readAt(f, size-n, n)
	if err != nil {
		return ""
	}
	text := stripANSI(decode(buf))
	if n < size {
		text = "…" + text[strings.IndexByte(text, '\n')+1:]
	}
	return trim(text)
}

// lastAssistantText: a subagent's output file is its JSONL transcript; its
// last words.
func lastAssistantText(f *os.File, size int64) string {
	n := min(size, 512*1024)
	buf, err := readAt(f, size-n, n)
	if err != nil {
		return ""
	}
	lines := strings.Split(decode(buf), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := trim(lines[i])
		if !strings.HasPrefix(line, "{") || !strings.Contains(line, `"assistant"`) {
			continue
		}
		if text := assistantText(line); text != "" {
			return text
		}
	}
	return ""
}

func assistantText(line string) string {
	rec, ok := parseJSONString(line)
	if !ok || !is(rec, "type", "assistant") {
		return ""
	}
	content, ok := get(get(rec, "message"), "content").([]any)
	if !ok {
		return ""
	}
	var parts []string
	for _, b := range content {
		if b == nil {
			return "" // `b.type` of null throws; the catch skips the line
		}
		if s, ok := get(b, "text").(string); ok && is(b, "type", "text") {
			parts = append(parts, s)
		}
	}
	return trim(join(parts, "\n"))
}

// nodeIsAbs is Node's path.isAbsolute on this OS.
func nodeIsAbs(p string) bool {
	if runtime.GOOS != "windows" {
		return strings.HasPrefix(p, "/")
	}
	if p == "" {
		return false
	}
	if p[0] == '/' || p[0] == '\\' {
		return true
	}
	c := p[0] | 0x20
	return len(p) > 2 && c >= 'a' && c <= 'z' && p[1] == ':' && (p[2] == '/' || p[2] == '\\')
}
