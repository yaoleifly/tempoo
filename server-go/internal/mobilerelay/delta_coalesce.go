package mobilerelay

import (
	"bytes"
	"encoding/json"
	"sync"
	"time"
)

// threadDeltaCoalescer batches consecutive `/ws/threads` `message_delta` text
// frames for the same (threadId, messageId) over a short window (32 ms ≈ 30 Hz)
// before sealing and sending them over a remote relay tunnel.
//
// In real usage (`mobile-relay.log`), fast token streaming emitted 900+ tiny
// `message_delta` frames per minute (~160 B envelope + AEAD tag + relay header
// + Cloudflare DO hop + client commit/layout pass per frame). Batching into one
// `deltas: [...]` array while preserving EVERY individual delta element (and
// its exact `seq` so client DeltaAccumulator gap checks `d.seq == lastSeq + 1`
// stay 100% satisfied) cuts frame count, AEAD seals, DO messages, and mobile
// redraws ~5x-10x while staying silky at ~30 Hz. Paired with E2E `gz: 1`
// raw-deflate, the repeated delta keys compress away almost completely.
//
// Ordering is strictly preserved: any non-`message_delta` frame (such as
// `message_added`, `message_updated`, `generation_completed`, `generation_error`)
// or a switch to another (threadId, messageId) flushes buffered deltas first.
const (
	deltaCoalesceWindow   = 32 * time.Millisecond
	deltaCoalesceMaxBytes = 16 * 1024
)

var messageDeltaPrefix = []byte(`{"type":"message_delta"`)

type threadDeltaCoalescer struct {
	window time.Duration
	emit   func(data []byte)

	// emitMu serializes every emission (timer flush, non-delta push,
	// message-switch/overflow push, close) so a timer goroutine that took a
	// delta batch can never be overtaken by a concurrent generation_completed
	// or newer delta batch. Lock order is always emitMu -> mu.
	emitMu sync.Mutex

	mu        sync.Mutex
	closed    bool
	threadID  string
	messageID string
	timestamp string
	deltas    []json.RawMessage
	firstRaw  []byte // fast path when only 1 frame arrived before flush
	approxLen int
	timer     *time.Timer
}

func newThreadDeltaCoalescer(window time.Duration, emit func(data []byte)) *threadDeltaCoalescer {
	if window <= 0 {
		window = deltaCoalesceWindow
	}
	return &threadDeltaCoalescer{window: window, emit: emit}
}

// push accepts one raw UTF-8 text frame from `/ws/threads`. Returns immediately;
// frames are emitted via emit in strict FIFO order.
func (c *threadDeltaCoalescer) push(data []byte) {
	if !bytes.HasPrefix(data, messageDeltaPrefix) {
		c.emitMu.Lock()
		c.mu.Lock()
		out := c.takeLocked()
		closed := c.closed
		c.mu.Unlock()
		if out != nil {
			c.emit(out)
		}
		if !closed {
			c.emit(data)
		}
		c.emitMu.Unlock()
		return
	}
	var env struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp,omitempty"`
		Data      struct {
			ThreadID  string            `json:"threadId"`
			MessageID string            `json:"messageId"`
			Deltas    []json.RawMessage `json:"deltas"`
		} `json:"data"`
	}
	if json.Unmarshal(data, &env) != nil || env.Type != "message_delta" ||
		env.Data.ThreadID == "" || env.Data.MessageID == "" || len(env.Data.Deltas) == 0 {
		c.emitMu.Lock()
		c.mu.Lock()
		out := c.takeLocked()
		closed := c.closed
		c.mu.Unlock()
		if out != nil {
			c.emit(out)
		}
		if !closed {
			c.emit(data)
		}
		c.emitMu.Unlock()
		return
	}
	c.emitMu.Lock()
	var toEmit []byte
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		c.emitMu.Unlock()
		return
	}
	if len(c.deltas) > 0 && (c.threadID != env.Data.ThreadID || c.messageID != env.Data.MessageID) {
		toEmit = c.takeLocked()
	}
	if len(c.deltas) == 0 {
		c.firstRaw = data
	} else {
		c.firstRaw = nil
	}
	c.threadID = env.Data.ThreadID
	c.messageID = env.Data.MessageID
	if env.Timestamp != "" {
		c.timestamp = env.Timestamp
	}
	c.deltas = append(c.deltas, env.Data.Deltas...)
	c.approxLen += len(data)
	var overflow []byte
	if c.approxLen >= deltaCoalesceMaxBytes {
		overflow = c.takeLocked()
	} else if c.timer == nil {
		c.timer = time.AfterFunc(c.window, c.flush)
	}
	c.mu.Unlock()
	if toEmit != nil {
		c.emit(toEmit)
	}
	if overflow != nil {
		c.emit(overflow)
	}
	c.emitMu.Unlock()
}

func (c *threadDeltaCoalescer) takeLocked() []byte {
	if c.timer != nil {
		c.timer.Stop()
		c.timer = nil
	}
	if len(c.deltas) == 0 {
		return nil
	}
	if c.firstRaw != nil {
		out := c.firstRaw
		c.threadID, c.messageID, c.timestamp = "", "", ""
		c.deltas, c.firstRaw, c.approxLen = nil, nil, 0
		return out
	}
	var buf bytes.Buffer
	buf.Grow(c.approxLen)
	buf.WriteString(`{"type":"message_delta","data":{"threadId":`)
	tid, _ := json.Marshal(c.threadID)
	buf.Write(tid)
	buf.WriteString(`,"messageId":`)
	mid, _ := json.Marshal(c.messageID)
	buf.Write(mid)
	buf.WriteString(`,"deltas":[`)
	for i, d := range c.deltas {
		if i > 0 {
			buf.WriteByte(',')
		}
		buf.Write(d)
	}
	buf.WriteString(`]}`)
	if c.timestamp != "" {
		buf.WriteString(`,"timestamp":`)
		ts, _ := json.Marshal(c.timestamp)
		buf.Write(ts)
	}
	buf.WriteByte('}')
	c.threadID, c.messageID, c.timestamp = "", "", ""
	c.deltas, c.firstRaw, c.approxLen = nil, nil, 0
	return buf.Bytes()
}

// flush immediately emits any pending batched message_delta.
func (c *threadDeltaCoalescer) flush() {
	c.emitMu.Lock()
	c.mu.Lock()
	out := c.takeLocked()
	c.mu.Unlock()
	if out != nil {
		c.emit(out)
	}
	c.emitMu.Unlock()
}

// close flushes remaining buffered deltas and prevents later timer fires.
func (c *threadDeltaCoalescer) close() {
	c.emitMu.Lock()
	c.mu.Lock()
	c.closed = true
	out := c.takeLocked()
	c.mu.Unlock()
	if out != nil {
		c.emit(out)
	}
	c.emitMu.Unlock()
}
