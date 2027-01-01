package herdrtranscript

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// QueuedMessage is HerdrQueuedMessage. SendKeys are the keys that have the
// agent take what waits at its next step, when its screen names them; the
// apps know Claude Code's by themselves. Editable: the agent gives what
// waits back to be changed (POST /api/herdr/queue/take).
type QueuedMessage struct {
	ID, Text string
	SendKeys []string
	Editable bool
}

// QueueJS is the queue as res.json writes it.
func QueueJS(q []QueuedMessage) []any {
	out := make([]any, len(q))
	for i, m := range q {
		o := jsonx.NewObject()
		o.Set("id", m.ID)
		o.Set("text", m.Text)
		if len(m.SendKeys) > 0 {
			keys := make([]any, len(m.SendKeys))
			for j, k := range m.SendKeys {
				keys[j] = k
			}
			o.Set("send_keys", keys)
		}
		if m.Editable {
			o.Set("editable", true)
		}
		out[i] = o
	}
	return out
}

// ReplayQueue is replayQueue, for tests.
func ReplayQueue(buf []byte) (q []QueuedMessage, err error) {
	defer guard(&err)
	return replayQueue(buf), nil
}

// queueEntry is a message in Claude Code's queue, as its session file has it.
type queueEntry struct {
	time    any // `e.timestamp ?? ''`
	content string
	human   bool
}

func (q queueEntry) message() QueuedMessage {
	t, ok := q.time.(string)
	if !ok {
		unsure() // hash.update of a non-string throws
	}
	h := sha1.New()
	h.Write([]byte(t))
	h.Write([]byte{0})
	h.Write([]byte(q.content))
	return QueuedMessage{ID: hex.EncodeToString(h.Sum(nil))[:16], Text: trim(stripPlainMark(stripReminders(q.content)))}
}

// replayQueue is the user's messages that still wait, oldest first.
func replayQueue(buf []byte) []QueuedMessage {
	queue, _ := replayQueueLines(buf)
	out := []QueuedMessage{}
	for _, q := range queue {
		if q.human {
			out = append(out, q.message())
		}
	}
	return out
}

// replayQueueLines replays the queue-operation lines: enqueue adds a message,
// remove takes out the oldest with the same content, dequeue takes the
// oldest of the user's messages when there is one (else the oldest), and
// popAll, a line for each, took it back to the input box to be changed.
func replayQueueLines(buf []byte) (queue, popped []queueEntry) {
	needle := []byte(`"queue-operation"`)
	pos := 0
	for {
		rel := bytes.Index(buf[pos:], needle)
		if rel < 0 {
			break
		}
		at := pos + rel
		lineStart := bytes.LastIndexByte(buf[:at], '\n') + 1
		nl := bytes.IndexByte(buf[at:], '\n')
		if nl < 0 {
			break // still being written
		}
		nl += at
		pos = nl + 1
		e, ok := parseJSON(buf[lineStart:nl])
		if !ok || !is(e, "type", "queue-operation") {
			continue
		}
		content, _ := get(e, "content").(string)
		switch get(e, "operation") {
		case "enqueue":
			human := false
			if !isMachineMessage(content) {
				item := userItem("", "", content, nil)
				human = item != nil && item.Kind == "user"
			}
			queue = append(queue, queueEntry{time: orDefault(getU(e, "timestamp"), ""), content: content, human: human})
		case "dequeue":
			i := 0
			for j, q := range queue {
				if q.human {
					i = j
					break
				}
			}
			if i < len(queue) {
				queue = append(queue[:i], queue[i+1:]...)
			}
		case "remove", "popAll":
			for j, q := range queue {
				if q.content == content {
					if is(e, "operation", "popAll") {
						popped = append(popped, q)
					}
					queue = append(queue[:j], queue[j+1:]...)
					break
				}
			}
		}
	}
	return queue, popped
}

// WithdrawnMessage is one Claude Code gave back from its queue. Raw is what
// was sent to it; Human, whether the user wrote it (a note from another
// agent waits in the same queue).
type WithdrawnMessage struct {
	QueuedMessage
	Raw   string
	Human bool
}

// Queue is the user's messages waiting in Claude Code's queue and those it
// gave back to its input box, each oldest first.
func (t *Transcript) Queue() (waiting []QueuedMessage, withdrawn []WithdrawnMessage, err error) {
	defer guard(&err)
	if t.format() != Claude {
		return nil, nil, nil
	}
	buf, err := t.tail(queueTail)
	if err != nil {
		return nil, nil, err
	}
	_, popped := replayQueueLines(buf)
	for _, q := range popped {
		withdrawn = append(withdrawn, WithdrawnMessage{q.message(), q.content, q.human})
	}
	return replayQueue(buf), withdrawn, nil
}
