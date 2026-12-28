package herdr

import (
	"hash/fnv"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// agy holds a message sent while it works until its turn is over, and says
// so on its screen alone, one line each above its input box:
//
//	▸ First extra: write KIWI once.
//	▸ Second extra: write MANGO once. (alt+m to send immediately)
//	────────
//	>
//	────────
//	  Press up to edit queued messages
//
// The key sends all of them in at the agent's next step. Its transcript has
// a message only once the agent took it, so the chat reads the screen.

var (
	agyQueuedFooter = lazyre.New(`^Press up to edit queued messages\b`)
	agyQueuedKey    = lazyre.New(`\s*\(((?:ctrl|alt)\+[a-z0-9]) to send immediately\)$`)
)

// AgyQueuedOn is the messages an agy screen shows waiting, oldest first; ok
// is false when the screen can't say (a dialog or a panel has the input
// box's place). A line cut short ends in "…", or is one of asked, the
// messages sent from Alma. SendKeys, on the last, is the key that sends
// them now: none while they are on their way, or with a draft in the box,
// which the key would send too.
func AgyQueuedOn(screen string, asked []string) (q []herdrtranscript.QueuedMessage, ok bool) {
	lines := BlankHcNotes(crlf.Split(screen, -1))
	end := len(lines) - 1
	for end >= 0 && strings.TrimSpace(lines[end]) == "" {
		end--
	}
	if end < 0 {
		return nil, false
	}
	if !agyQueuedFooter.MatchString(strings.TrimSpace(lines[end])) {
		return nil, InputBoxShows(screen)
	}
	bottom := end - 1
	for bottom >= 0 && strings.TrimSpace(lines[bottom]) == "" {
		bottom--
	}
	if bottom < 0 || !agyRule(lines[bottom]) {
		return nil, false
	}
	top := bottom - 1
	for top >= 0 && !agyRule(lines[top]) {
		top--
	}
	if top < 0 {
		return nil, false
	}
	draft := strings.TrimPrefix(strings.TrimSpace(strings.Join(lines[top+1:bottom], "\n")), ">")
	var rows []string
	for i := top - 1; i >= 0; i-- {
		t := strings.TrimSpace(lines[i])
		if row, is := strings.CutPrefix(t, "▸ "); is && !strings.HasPrefix(row, "Thought for ") {
			rows = append(rows, row)
		} else if len(rows) > 0 || (t != "" && !strings.HasPrefix(t, "⎿")) {
			break
		}
	}
	used := make([]bool, len(asked))
	for i := len(rows) - 1; i >= 0; i-- {
		row, n := rows[i], len(q)
		var keys []string
		if i == 0 {
			if m := agyQueuedKey.FindStringSubmatch(row); m != nil {
				row = strings.TrimSuffix(row, m[0])
				if strings.TrimSpace(draft) == "" {
					keys = []string{m[1]}
				}
			}
		}
		q = append(q, herdrtranscript.QueuedMessage{
			ID: agyQueuedID(n, row), Text: agyQueuedText(row, asked, used), SendKeys: keys,
		})
	}
	return q, true
}

// agyRule is whether line is the edge of agy's input box.
func agyRule(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "──────") && strings.Trim(t, "─") == ""
}

// agyQueuedID stays the same while a message waits: its place, and how it
// starts, for the last line is cut shorter than the others (the key stands
// after it) until another message comes.
func agyQueuedID(n int, row string) string {
	start := []rune(strings.TrimRight(row, "."))
	if len(start) > 6 {
		start = start[:6]
	}
	h := fnv.New32a()
	_, _ = h.Write([]byte(string(start)))
	return "agy-queued-" + strconv.Itoa(n) + "-" + strconv.FormatUint(uint64(h.Sum32()), 36)
}

// agyQueuedText is the whole message behind a line: agy shows the first
// line of one, cut to the screen's width, with "..." for the rest.
func agyQueuedText(row string, asked []string, used []bool) string {
	row = strings.TrimPrefix(row, string(herdrtranscript.PlainMark))
	start, cut := strings.CutSuffix(row, "...")
	start = strings.Join(strings.Fields(start), " ")
	for i, text := range asked {
		if used[i] {
			continue
		}
		whole := strings.Join(strings.Fields(text), " ")
		if whole == start || whole == row || (cut && start != "" && strings.HasPrefix(whole, start)) {
			used[i] = true
			return text
		}
	}
	if cut {
		return strings.TrimRight(start, " ") + "…"
	}
	return row
}

// agyQueues is what each agy pane's screen last said of its queue, and the
// messages Alma sent to a pane lately, whole.
type agyQueues struct {
	mu    sync.Mutex
	seen  map[string]agyQueueSeen
	asked map[string][]agyAsked
}

type agyQueueSeen struct {
	at float64
	q  []herdrtranscript.QueuedMessage
}

type agyAsked struct {
	at   float64
	text string
}

const (
	agyAskedKeep = 16
	agyAskedFor  = 2 * 60 * 60_000 // ms
	agyQueuedFor = 60_000          // ms a queue is remembered with no look
)

// prompted keeps a message sent to a pane, for the queue's cut lines.
func (a *agyQueues) prompted(pane, text string, now float64) {
	if pane == "" || strings.TrimSpace(text) == "" || len(text) > 64*1024 {
		return
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.asked == nil {
		a.asked = map[string][]agyAsked{}
	}
	for id, l := range a.asked {
		if l[len(l)-1].at < now-agyAskedFor {
			delete(a.asked, id)
		}
	}
	l := append(a.asked[pane], agyAsked{now, text})
	if len(l) > agyAskedKeep {
		l = append([]agyAsked(nil), l[len(l)-agyAskedKeep:]...)
	}
	a.asked[pane] = l
}

func (a *agyQueues) askedOf(pane string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []string
	for _, x := range a.asked[pane] {
		out = append(out, x.text)
	}
	return out
}

// agyQueued is the messages waiting in an agy pane: what its screen said at
// most maxAge ms ago, else what it says now. A screen that can't say leaves
// what was known; ok is false when nothing is.
func (r *Runtime) agyQueued(pane string, maxAge float64) (q []herdrtranscript.QueuedMessage, ok bool) {
	a := &r.agyQueue
	now := r.o.Now()
	a.mu.Lock()
	seen, had := a.seen[pane]
	a.mu.Unlock()
	if had && seen.at > now-maxAge {
		return seen.q, true
	}
	if r.Sources == nil || r.Sources.Readers == nil || r.Sources.Readers.Call == nil {
		return nil, false
	}
	res, err := r.Sources.Readers.Call("pane.read", obj("pane_id", pane, "source", "visible", "format", "text"), 3*time.Second)
	if err != nil {
		return seen.q, had
	}
	text, is := paneReadText(res)
	if !is {
		return seen.q, had
	}
	q, ok = AgyQueuedOn(text, a.askedOf(pane))
	if !ok {
		// A question takes the input box's place while the messages wait on.
		return seen.q, had && r.rewindStatus(pane) != "idle"
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen == nil {
		a.seen = map[string]agyQueueSeen{}
	}
	for id, s := range a.seen {
		if s.at < now-agyQueuedFor {
			delete(a.seen, id)
		}
	}
	a.seen[pane] = agyQueueSeen{at: now, q: q}
	return q, true
}

// agyQueueLook is how old an agy queue may be when the chat asks, in ms: a
// tick's worth while it works, and seldom while it rests, when none can
// wait.
const (
	agyQueueLook     = 900
	agyQueueLookIdle = 6_000
)

// sendAgyQueue sends agy's queue when it moved. The look at the screen runs
// off the tick, as the model config's does.
func (c *ChatStream) sendAgyQueue() {
	if c.agyQueueAsking {
		return
	}
	age := float64(agyQueueLookIdle)
	if status := c.r.rewindStatus(c.pane); status == "working" || status == "blocked" || (c.queued != "" && c.queued != "[]") {
		age = agyQueueLook
	}
	now := c.r.o.Now()
	if c.agyQueueAt != 0 && c.agyQueueAt > now-age {
		return
	}
	c.agyQueueAt = now
	c.agyQueueAsking = true
	done := make(chan struct{})
	c.agyQueueDone = done
	go func() {
		defer close(done)
		q, ok := c.r.agyQueued(c.pane, agyQueueLook/2)
		c.mu.Lock()
		defer c.mu.Unlock()
		c.agyQueueAsking = false
		if ok && !c.stopped {
			c.sayQueue(q)
		}
	}()
}

// promptedText is an agent.prompt's pane and message.
func promptedText(method string, params any) (pane, text string, ok bool) {
	if method != "agent.prompt" {
		return "", "", false
	}
	p, is := jsonx.AsObject(params)
	if !is {
		return "", "", false
	}
	pane, _ = p.Val("target").(string)
	text, ok = p.Val("text").(string)
	return pane, text, ok
}
