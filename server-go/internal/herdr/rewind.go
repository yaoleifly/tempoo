package herdr

// Rewinding a chat to before one of the user's messages, as Claude Code's
// /rewind does (electron/herdr/rewind.ts): the conversation goes on from a
// copy of the session cut just before that message (a new session; the
// old one stays as it was), and the code can go back to the snapshot Alma
// took then (checkpoints.go).
//
// Each agent keeps its session its own way, so the cut is made its own way:
//
//   - Claude Code: the lines before the message, with the session id
//     changed (`claude --resume <new>` reads the last message as the leaf).
//   - Codex: the rollout up to the `task_started` of the turn the message
//     began, with the session_meta's id changed (`codex resume <new>`).
//   - pi and omp: a branched session, as pi's own /fork writes one: a new
//     header naming the old file, then the entries leading to the message.
//   - Antigravity (agy) rewinds itself (`/rewind`); see AgyRewindKeys.

import (
	"bytes"
	"crypto/rand"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// RewindPoint is RewindPoint: a message the chat can be rewound to.
type RewindPoint struct {
	ID, Text, Time string // Time "" is undefined
	Images         []herdrtranscript.Image
	// At and End are where the message's line starts and ends in the
	// session file (-1 for agy, which rewinds itself).
	At, End int64
	// When the agent was last busy before the message, and first busy
	// after it (ms; nil when it wasn't).
	ActivityBefore, ActivityAfter *float64
}

const rewindChunk = 4 * 1024 * 1024

func rewindActive(kind string) bool {
	return kind == "assistant" || kind == "thinking" || kind == "tool"
}

// eachLine is eachLine: fn with every whole line of file from `from` on
// and where it starts; answers where the first line not read yet starts.
// A last line still being written is left out: it isn't whole yet. fn's
// line is good only until it returns.
func eachLine(file string, fn func(line []byte, at int64), from int64) (int64, error) {
	f, err := os.Open(file)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return 0, err
	}
	size := st.Size()
	if from >= size {
		return from, nil
	}
	// One buffer for the whole read: a line begun is moved to its front, and
	// it grows only for a line longer than it.
	buf := make([]byte, min(int64(rewindChunk), size-from))
	have, base := 0, from // buf[:have] is the line begun, at base
	for pos := from; pos < size; {
		if have == len(buf) {
			buf = append(buf, make([]byte, len(buf))...)
		}
		n := min(int64(len(buf)-have), size-pos)
		k, err := f.ReadAt(buf[have:have+int(n)], pos)
		if err != nil && !errors.Is(err, io.EOF) {
			return 0, err
		}
		if k == 0 {
			break // cut short meanwhile
		}
		pos += int64(k)
		read, start := buf[:have+k], 0
		for {
			nl := bytes.IndexByte(read[start:], '\n')
			if nl < 0 {
				break
			}
			nl += start
			if nl > start {
				fn(read[start:nl], base+int64(start))
			}
			start = nl + 1
		}
		have = copy(buf, read[start:])
		base += int64(start)
	}
	return base, nil
}

// RewindPoints is rewindPoints: the user's messages in a session file,
// oldest first, with what the agent did around each. Queued messages
// (taken in mid-turn) aren't points: the turn they joined had already
// begun.
func RewindPoints(t *herdrtranscript.Transcript) ([]RewindPoint, error) {
	if t.Format == herdrtranscript.Agy {
		return agyPoints(t)
	}
	points := []RewindPoint{}
	var lastActive *float64
	t = t.WithoutJobs()
	_, err := eachLine(t.Path, func(line []byte, at int64) {
		items, err := t.Parse(line, nil)
		if err != nil {
			return
		}
		for _, it := range items {
			if it.Kind == "user" && !it.Queued {
				points = append(points, RewindPoint{ID: it.ID, Text: it.Text, Time: it.Time, Images: it.Images, At: at, End: at + int64(len(line)), ActivityBefore: lastActive})
			} else if rewindActive(it.Kind) {
				ms, ok := cron.DateParseISO(it.Time)
				if !ok {
					continue
				}
				lastActive = &ms
				for i := len(points) - 1; i >= 0 && points[i].ActivityAfter == nil; i-- {
					points[i].ActivityAfter = &ms
				}
			}
		}
	}, 0)
	if err != nil {
		return nil, err
	}
	return points, nil
}

// agyPoints is agyPoints: agy's points as its chat shows them (its own
// rewinds already applied), with no place in the file (At and End -1).
func agyPoints(t *herdrtranscript.Transcript) ([]RewindPoint, error) {
	page, err := t.ReadBefore(-1, math.MaxInt)
	if err != nil {
		return nil, err
	}
	points := []RewindPoint{}
	var lastActive *float64
	for _, it := range page.Items {
		if it.Kind == "user" && !it.Queued {
			points = append(points, RewindPoint{ID: it.ID, Text: it.Text, Time: it.Time, Images: it.Images, At: -1, End: -1, ActivityBefore: lastActive})
		} else if rewindActive(it.Kind) {
			ms, ok := cron.DateParseISO(it.Time)
			if !ok {
				continue
			}
			lastActive = &ms
			for i := len(points) - 1; i >= 0 && points[i].ActivityAfter == nil; i-- {
				points[i].ActivityAfter = &ms
			}
		}
	}
	return points, nil
}

// CheckpointWindow is checkpointWindow: the window a code snapshot for p
// must fall in: after the agent last worked before the message, and before
// it began on it. A first message looks back no further than a few
// minutes, so a snapshot of some other chat in the same worktree days
// before isn't taken for its start.
func CheckpointWindow(p RewindPoint) (after, before *float64) {
	after = p.ActivityBefore
	if after == nil {
		if sent, ok := cron.DateParseISO(p.Time); ok && p.Time != "" {
			v := sent - 5*60_000
			after = &v
		}
	}
	return after, p.ActivityAfter
}

// ChatTurn is ChatTurn: a message the user sent, as the chat's message
// rail lists it; Queued was taken in mid-turn, a bubble of its own.
type ChatTurn struct {
	ID, Text string
	Queued   bool
}

// JS is the turn as the route answers it.
func (c ChatTurn) JS() *jsonx.Object {
	o := obj("id", c.ID, "text", c.Text)
	if c.Queued {
		o.Set("queued", true)
	}
	return o
}

// chatTurnText is TURN_TEXT: what a rail mark carries of a message.
const chatTurnText = 400

type turnIndex struct {
	// mu is held while the session is read, so its readers wait for one
	// read, and those of other sessions for none.
	mu        sync.Mutex
	read      bool // once whole
	size, end int64
	turns     []ChatTurn
	// branch is agy's: the branch read (AgyBranch); a rewind, in the file
	// or only in agy's index, changes it.
	branch string
}

// clipTurn is chatTurns' clip: a rail mark carries the first
// chatTurnText UTF-16 units of a message.
func clipTurn(id, text string, queued bool) ChatTurn {
	if len(u16(text)) > chatTurnText {
		text, _ = utf16Prefix(text, chatTurnText)
	}
	return ChatTurn{ID: id, Text: text, Queued: queued}
}

// agyTurns is agyTurns: the messages the user sent among agy's items; one
// taken in mid-turn is no turn of its own.
func agyTurns(items []*herdrtranscript.Item) []ChatTurn {
	var out []ChatTurn
	for _, it := range items {
		if it.Kind == "user" && !it.Queued {
			out = append(out, clipTurn(it.ID, it.Text, false))
		}
	}
	return out
}

// agyChatTurns is chatTurns' agy branch. It reads the file whole only the
// first time, or when the file shrank or was rewound: a weeks-long agy
// session's file parsed anew for every message sent held the server up
// each time (X: @Orz_C). Called with known.mu held.
func agyChatTurns(t *herdrtranscript.Transcript, size int64, known *turnIndex) ([]ChatTurn, error) {
	branch, err := t.AgyBranch()
	if err != nil {
		return nil, err
	}
	switch {
	case !known.read || size < known.size || known.branch != branch:
		page, err := t.ReadBefore(-1, math.MaxInt)
		if err != nil {
			return nil, err
		}
		known.read, known.size, known.end, known.turns, known.branch = true, size, page.End, agyTurns(page.Items), branch
	case size != known.size:
		items, next, err := t.ReadFrom(known.end, map[string]*herdrtranscript.Item{})
		if err != nil {
			return nil, err
		}
		// A step held back for its whole copy is read on the next call.
		seen := size
		if next < size {
			seen = -1
		}
		known.size, known.end, known.turns = seen, next, append(slices.Clone(known.turns), agyTurns(items)...)
	}
	return orNoTurns(known.turns), nil
}

func orNoTurns(turns []ChatTurn) []ChatTurn {
	if turns == nil {
		return []ChatTurn{}
	}
	return turns
}

// TurnIndexes are chatTurns' turnIndexes: what was read of each session,
// the 32 last used.
type TurnIndexes struct {
	mu    sync.Mutex
	byKey map[string]*turnIndex
	order []string
}

// of is what is known of a session's messages, now the last used.
func (x *TurnIndexes) of(file string) *turnIndex {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.byKey == nil {
		x.byKey = map[string]*turnIndex{}
	}
	known := x.byKey[file]
	if known == nil {
		known = &turnIndex{}
		x.byKey[file] = known
	}
	x.order = slices.DeleteFunc(x.order, func(k string) bool { return k == file })
	x.order = append(x.order, file)
	// A handful of sessions are open at a time; the oldest goes first.
	if len(x.order) > 32 {
		delete(x.byKey, x.order[0])
		x.order = x.order[1:]
	}
	return known
}

// ChatTurns is chatTurns: every message the user
// sent in the session, oldest first, the rail's marks. A session file only
// grows, so what was read is kept and only what came after it is read
// again; a file that shrank (rewritten) is read anew.
func (x *TurnIndexes) ChatTurns(t *herdrtranscript.Transcript) ([]ChatTurn, error) {
	known := x.of(t.Path)
	known.mu.Lock()
	defer known.mu.Unlock()
	st, err := os.Stat(t.Path)
	if err != nil {
		return nil, err
	}
	size := st.Size()
	if t.Format == herdrtranscript.Agy {
		return agyChatTurns(t, size, known)
	}
	if !known.read || size != known.size {
		from, turns := known.end, slices.Clone(known.turns)
		if size < known.size {
			from, turns = 0, nil
		}
		// Only what the user said is kept, so no job is looked up and no
		// picture stored for it.
		words := t.Words()
		end, err := eachLine(t.Path, func(line []byte, _ int64) {
			if !words.MayHoldUser(line) {
				return
			}
			items, err := words.Parse(line, nil)
			if err != nil {
				return
			}
			for _, it := range items {
				if it.Kind == "user" {
					turns = append(turns, clipTurn(it.ID, it.Text, it.Queued))
				}
			}
		}, from)
		if err != nil {
			return nil, err
		}
		known.read, known.size, known.end, known.turns = true, size, end, turns
	}
	return orNoTurns(known.turns), nil
}

// Fork is Fork: the new session, its id (Claude Code, Codex) or file
// (pi, omp); SessionID is the id herdr names the pane's session by.
type Fork struct {
	Session, SessionID, File string
}

func readRange(file string, start, end int64) ([]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b := make([]byte, end-start)
	n, err := f.ReadAt(b, start)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, err
	}
	return b[:n], nil
}

// lineSpans is lineSpans: buf's lines as [start, end) pairs.
func lineSpans(buf []byte) [][2]int {
	var out [][2]int
	for pos := 0; pos < len(buf); {
		nl := bytes.IndexByte(buf[pos:], '\n')
		if nl < 0 {
			nl = len(buf)
		} else {
			nl += pos
		}
		if nl > pos {
			out = append(out, [2]int{pos, nl})
		}
		pos = nl + 1
	}
	return out
}

func writeNew(file string, data []byte) error {
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	tmp := file + ".tmp-" + strconv.Itoa(os.Getpid())
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o666)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Rename(tmp, file)
}

// randomUUID is crypto.randomUUID().
func randomUUID() string {
	var b [16]byte
	rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}

var claudeSessionIDField = lazyre.New(`"sessionId":"[0-9a-fA-F-]{8,}"`)

// ForkClaude is forkClaude: a copy of Claude Code's session file up to the
// message at `at`, as a new session ("" newID: a random one).
func ForkClaude(file string, at int64, newID string) (Fork, error) {
	if newID == "" {
		newID = randomUUID()
	}
	head, err := readRange(file, 0, at)
	if err != nil {
		return Fork{}, err
	}
	spans := lineSpans(head)
	cut := len(spans)
	// What it wrote for the prompt just before it: the file-history
	// snapshot, a dequeued prompt.
	for cut > 0 {
		sp := spans[cut-1]
		v, err := jsonx.Parse(head[sp[0]:sp[1]])
		if err != nil {
			break
		}
		typ := ""
		if o := objOf(v); o != nil {
			typ, _ = o.Val("type").(string)
		}
		if !(typ == "file-history-snapshot" || typ == "queue-operation" || strings.HasPrefix(typ, "api-request")) {
			break
		}
		cut--
	}
	kept := ""
	if cut > 0 {
		kept = string(head[:spans[cut-1][1]]) + "\n"
	}
	out := claudeSessionIDField.ReplaceAllLiteralString(kept, `"sessionId":"`+newID+`"`)
	dest := filepath.Join(filepath.Dir(file), newID+".jsonl")
	if err := writeNew(dest, []byte(out)); err != nil {
		return Fork{}, err
	}
	return Fork{Session: newID, SessionID: newID, File: dest}, nil
}

var (
	codexActiveType = lazyre.New(`"type":"(function_call|custom_tool_call|local_shell_call|reasoning|web_search_call)"`)
	codexAssistant  = lazyre.New(`"role":"assistant"`)
	codexEventMsg   = lazyre.New(`"type":"event_msg"`)
)

// codexActive is codexActive: a rollout line that shows the agent at work
// (a reply, a tool call, reasoning).
func codexActive(line string) bool {
	if !strings.Contains(line, `"response_item"`) {
		return false
	}
	return codexActiveType.MatchString(line) || codexAssistant.MatchString(line)
}

// ForkCodex is forkCodex: a copy of Codex's rollout file up to the turn
// the message at `at` began, as a new session, filed under now's day.
func ForkCodex(file string, at int64, newID string, now time.Time) (Fork, error) {
	if newID == "" {
		newID = randomUUID()
	}
	head, err := readRange(file, 0, at)
	if err != nil {
		return Fork{}, err
	}
	spans := lineSpans(head)
	if len(spans) == 0 {
		return Fork{}, errors.New("the session has no header")
	}
	cut := len(spans)
	// Back to the turn's start, unless the message was sent into a turn
	// already under way.
	for i := len(spans) - 1; i > 0; i-- {
		line := string(head[spans[i][0]:spans[i][1]])
		if codexActive(line) {
			break
		}
		if strings.Contains(line, `"task_started"`) && codexEventMsg.MatchString(line) {
			cut = i
			break
		}
	}
	v, err := jsonx.Parse(head[spans[0][0]:spans[0][1]])
	if err != nil {
		return Fork{}, err
	}
	first := objOf(v)
	var payload *jsonx.Object
	if first != nil {
		payload = objOf(first.Val("payload"))
	}
	if first == nil || first.Val("type") != "session_meta" || payload == nil {
		return Fork{}, errors.New("the session has no session_meta")
	}
	payload.Set("id", newID)
	if payload.Has("session_id") {
		payload.Set("session_id", newID)
	}
	rest := ""
	if cut > 1 {
		rest = string(head[spans[1][0]:spans[cut-1][1]]) + "\n"
	}
	out := jsonx.MarshalString(first) + "\n" + rest
	// Codex looks sessions up by date folder under its sessions root.
	sep := string(filepath.Separator)
	root := filepath.Dir(file)
	if i := strings.LastIndex(file, sep+"sessions"+sep); i >= 0 {
		root = file[:i+len(sep+"sessions")]
	}
	day := filepath.Join(root, now.Format("2006"), now.Format("01"), now.Format("02"))
	dest := filepath.Join(day, "rollout-"+now.Format("2006-01-02T15-04-05")+"-"+newID+".jsonl")
	if err := writeNew(dest, []byte(out)); err != nil {
		return Fork{}, err
	}
	return Fork{Session: newID, SessionID: newID, File: dest}, nil
}

// isoUTC is Date.prototype.toISOString.
func isoUTC(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05.000Z") }

// ForkPi is forkPi: pi's (or omp's) session file branched off just before
// messageID, as a new session file beside it.
func ForkPi(file, messageID, newID string, now time.Time) (Fork, error) {
	return forkPiAt(file, messageID, newID, now, false)
}

// ForkPiTail is forkPiTail: pi's (or omp's) session file branched off at
// its latest entry (keeping the whole conversation up to now).
func ForkPiTail(file, newID string, now time.Time) (Fork, error) {
	return forkPiAt(file, "", newID, now, true)
}

func forkPiAt(file, messageID, newID string, now time.Time, includeTarget bool) (Fork, error) {
	if newID == "" {
		newID = randomUUID()
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return Fork{}, err
	}
	lines := strings.Split(string(raw), "\n")
	header := -1
	type entry struct {
		i int
		e *jsonx.Object
	}
	entries := map[string]entry{}
	lastID := ""
	parsed := make([]any, len(lines))
	has := make([]bool, len(lines))
	for i, line := range lines {
		if jsonx.TrimJS(line) == "" {
			continue
		}
		v, err := jsonx.Parse([]byte(line))
		if err != nil {
			continue
		}
		parsed[i], has[i] = v, true
		e := objOf(v)
		if e == nil {
			continue
		}
		if e.Val("type") == "session" && header < 0 {
			header = i
		} else if id, ok := e.Val("id").(string); ok {
			entries[id] = entry{i, e}
			lastID = id
		}
	}
	if header < 0 {
		return Fork{}, errors.New("the session has no header")
	}
	targetID := messageID
	if targetID == "" {
		targetID = lastID
		includeTarget = true
	}
	target, ok := entries[targetID]
	if !ok {
		return Fork{}, errors.New("the message is not in the session")
	}
	var chain []int
	if includeTarget {
		chain = append(chain, target.i)
	}
	seen := map[string]bool{targetID: true}
	for id, _ := target.e.Val("parentId").(string); id != "" && !seen[id]; {
		seen[id] = true
		hit, ok := entries[id]
		if !ok {
			break
		}
		chain = append(chain, hit.i)
		id, _ = hit.e.Val("parentId").(string)
	}
	slices.Sort(chain)
	var out []string
	// Lines outside the tree before the header (omp's title) stay.
	for i := 0; i < header; i++ {
		if !has[i] || !jsonx.Truthy(parsed[i]) {
			continue
		}
		if e := objOf(parsed[i]); e == nil || (!e.Has("parentId") && e.Val("type") != "session") {
			out = append(out, lines[i])
		}
	}
	h := objOf(parsed[header]).Clone()
	h.Set("id", newID)
	h.Set("timestamp", isoUTC(now))
	h.Set("parentSession", file)
	out = append(out, jsonx.MarshalString(h))
	for _, i := range chain {
		out = append(out, lines[i])
	}
	stamp := strings.NewReplacer(":", "-", ".", "-").Replace(isoUTC(now))
	dest := filepath.Join(filepath.Dir(file), stamp+"_"+newID+".jsonl")
	if err := writeNew(dest, []byte(strings.Join(out, "\n")+"\n")); err != nil {
		return Fork{}, err
	}
	return Fork{Session: dest, SessionID: newID, File: dest}, nil
}

// AgyRewindKeys is agyRewindKeys: the keys that pick a message in agy's
// /rewind list. The list has the branch's messages oldest first and a
// "(current)" row under them, which it opens on; back is how many messages
// from the end the one wanted is (1 for the last).
func AgyRewindKeys(back int) []string {
	out := make([]string, max(1, back))
	for i := range out {
		out[i] = "up"
	}
	return out
}

var (
	agyRewindTitle = lazyre.New(`^[` + jsSpace + `]*Rewind Conversation\b`)
	agySelected    = lazyre.New(`^[` + jsSpace + `]*[>❯›][` + jsSpace + `]+([^\n\r\x{2028}\x{2029}]*[^` + jsSpace + `])[` + jsSpace + `]*$`)
)

// AgySelectedRow is agySelectedRow: the row agy's /rewind list has
// selected, out of its screen; ok false when the list isn't up.
func AgySelectedRow(screen string) (string, bool) {
	lines := strings.Split(screen, "\n")
	top := slices.IndexFunc(lines, agyRewindTitle.MatchString)
	if top < 0 {
		return "", false
	}
	for _, l := range lines[top+1:] {
		if m := agySelected.FindStringSubmatch(l); m != nil {
			return m[1], true
		}
	}
	return "", false
}

var rowEllipsis = lazyre.New(`(…|\.\.\.)$`)

// AgyRowMatches is agyRowMatches: whether agy's row (one line, cut to the
// screen) shows text.
func AgyRowMatches(row, text string) bool {
	norm := func(s string) string { return jsonx.TrimJS(jsSpaces.ReplaceAllString(s, " ")) }
	r := u16(rowEllipsis.ReplaceAllString(norm(row), ""))
	t := u16(norm(text))
	n := min(len(r), len(t), 40)
	return n > 0 && slices.Equal(r[:n], t[:n])
}
