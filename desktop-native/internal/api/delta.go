package api

import (
	"bytes"
	"encoding/json"
	"sort"
	"unicode/utf8"
)

// Delta is one streaming delta (electron/streaming-delta-types.ts).
type Delta struct {
	Type         string `json:"type"`
	MessageID    string `json:"messageId"`
	ThreadID     string `json:"threadId"`
	StreamEpoch  string `json:"streamEpoch,omitempty"`
	Seq          int64  `json:"seq"`
	PartIndex    int    `json:"partIndex"`
	HasPartIndex bool   `json:"-"`
	PartType     string `json:"partType,omitempty"`
	Text         string `json:"text,omitempty"`
	Part         *Part  `json:"part,omitempty"`
	ToolCallID   string `json:"toolCallId,omitempty"`

	Updates  map[string]json.RawMessage `json:"updates,omitempty"`
	InputKey string                     `json:"inputKey,omitempty"`

	Output             json.RawMessage `json:"output,omitempty"`
	State              string          `json:"state,omitempty"`
	ErrorText          string          `json:"errorText,omitempty"`
	Input              json.RawMessage `json:"input,omitempty"`
	ParentToolCallID   string          `json:"parentToolCallId,omitempty"`
	AsyncAgentLaunched bool            `json:"asyncAgentLaunched,omitempty"`

	Stream   *StreamOutput              `json:"stream,omitempty"`
	Metadata map[string]json.RawMessage `json:"metadata,omitempty"`
}

// UnmarshalJSON tracks whether "partIndex" was explicitly supplied on the wire
// so part_add can treat an explicit in-range index idempotently while legacy
// payloads omitting partIndex continue appending.
func (d *Delta) UnmarshalJSON(data []byte) error {
	type alias Delta
	var raw struct {
		alias
		PartIndex *int `json:"partIndex"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	*d = Delta(raw.alias)
	if raw.PartIndex != nil {
		d.PartIndex = *raw.PartIndex
		d.HasPartIndex = true
	}
	return nil
}

// MaxStreamTail bounds streamingOutput stdout/stderr (characters).
const MaxStreamTail = 100_000

// MaxPendingDeltas bounds out-of-order / early deltas buffered per message.
const MaxPendingDeltas = 512

// MessageStreamWatermark extracts the authoritative server-side (streamEpoch,
// streamSeq) attached to a live-overlaid snapshot. hasSeq reports whether the
// snapshot explicitly carried a numeric streamSeq (including 0 for an empty
// initial assistant message).
func MessageStreamWatermark(m *Message) (epoch string, seq int64, hasSeq bool) {
	if m == nil || len(m.Metadata.Extra) == 0 {
		return "", 0, false
	}
	if raw, ok := m.Metadata.Extra["streamEpoch"]; ok {
		_ = json.Unmarshal(raw, &epoch)
	}
	if raw, ok := m.Metadata.Extra["streamSeq"]; ok {
		var n int64
		if json.Unmarshal(raw, &n) == nil && n >= 0 {
			seq = n
			hasSeq = true
		} else {
			var f float64
			if json.Unmarshal(raw, &f) == nil && f >= 0 {
				seq = int64(f)
				hasSeq = true
			}
		}
	}
	return epoch, seq, hasSeq
}

// isOutOfBandDelta reports deltas emitted asynchronously outside the message's
// StreamingDeltaTracker sequence space (stdout/stderr chunks and Bash tool
// side-channel part_update with partIndex == -1, numbered by bashDeltaSeq).
func isOutOfBandDelta(d Delta) bool {
	return d.Type == "tool_output_streaming" || (d.Type == "part_update" && d.PartIndex == -1 && d.ToolCallID != "")
}

func appendTail(s, add string) string {
	s += add
	if n := utf8.RuneCountInString(s); n > MaxStreamTail {
		r := []rune(s)
		s = string(r[n-MaxStreamTail:])
	}
	return s
}

// Accumulator rebuilds one streaming message from deltas, honouring the
// server's (streamEpoch, seq) ordering (src/lib/deltaAccumulator.ts).
type Accumulator struct {
	Msg     Message
	Epoch   string
	LastSeq int64
	seeded  bool
	// waiting: the message the deltas build on is not here yet (AwaitBase)
	waiting bool
	pending map[int64]Delta
	// streaming output for tool parts that have not been added yet
	pendingStream map[string]*StreamOutput
	// monotonic read-only diagnostic counters for this accumulator
	PartAddDeduped int64
	StaleSnapshots int64
}

// NewAccumulator starts from a (cloned) message, seeding its watermark when
// the snapshot carries streamEpoch / streamSeq.
func NewAccumulator(m Message) *Accumulator {
	cloned := m.Clone()
	epoch, seq, hasSeq := MessageStreamWatermark(&cloned)
	return &Accumulator{
		Msg:           cloned,
		Epoch:         epoch,
		LastSeq:       seq,
		seeded:        hasSeq,
		pending:       map[int64]Delta{},
		pendingStream: map[string]*StreamOutput{},
	}
}

// HasGap reports whether at least one out-of-order delta is stalled waiting
// for an earlier sequence number.
func (a *Accumulator) HasGap() bool { return len(a.pending) > 0 }

// PendingCount returns how many deltas are buffered behind a missing seq.
func (a *Accumulator) PendingCount() int { return len(a.pending) }

// AwaitBase holds the sequenced deltas from now on, because the message they
// build on is not here: their part indexes would name the wrong parts, or
// none. Rebase gives it. A stream that starts at its first delta needs none.
func (a *Accumulator) AwaitBase() { a.waiting = true }

// Waiting reports whether deltas are held until Rebase.
func (a *Accumulator) Waiting() bool { return a.waiting }

// Show puts a copy of the message of an unknown sequence on screen until
// Rebase brings one the held deltas can follow.
func (a *Accumulator) Show(m Message) {
	if !a.waiting {
		return
	}
	snap := m.Clone()
	preserveLiveToolParts(&a.Msg, &snap)
	a.Msg = snap
}

// Rebase takes the server's own copy of the message as of seq, and adds the
// deltas held behind it. It reports whether the copy was used: one older
// than what is here is not, unless this accumulator waits for its base.
func (a *Accumulator) Rebase(m Message, seq int64) bool {
	if !a.waiting && (seq < a.LastSeq || seq == a.LastSeq && len(a.pending) == 0) {
		return false
	}
	snap := m.Clone()
	if snapEpoch, _, _ := MessageStreamWatermark(&snap); snapEpoch != "" {
		a.Epoch = snapEpoch
		for s, d := range a.pending {
			if d.StreamEpoch != "" && d.StreamEpoch != a.Epoch {
				delete(a.pending, s)
			}
		}
	}
	preserveLiveToolParts(&a.Msg, &snap)
	a.Msg = snap
	a.LastSeq, a.seeded, a.waiting = seq, true, false
	for s := range a.pending {
		if s <= seq {
			delete(a.pending, s)
		}
	}
	a.drainPending()
	return true
}

// hold buffers a delta of a stream that waits for its base. A full buffer
// lets the oldest go: the base will be newer than those.
func (a *Accumulator) hold(d Delta) {
	if _, have := a.pending[d.Seq]; !have && len(a.pending) >= MaxPendingDeltas {
		oldest := d.Seq
		for s := range a.pending {
			oldest = min(oldest, s)
		}
		if oldest == d.Seq {
			return
		}
		delete(a.pending, oldest)
	}
	a.pending[d.Seq] = d
}

// AdoptSnapshotEarly attaches deltas that arrived before a row was first
// discovered via an authoritative HTTP fetch (when message_added was lost).
// Watermarked snapshots filter and replay strictly by seq; legacy snapshots
// step over buffered gaps while rescuing terminal tool states.
func (a *Accumulator) AdoptSnapshotEarly(early []Delta) bool {
	if len(early) == 0 {
		return false
	}
	if a.seeded || a.LastSeq > 0 || a.Epoch != "" {
		return a.Apply(early)
	}
	for _, d := range early {
		if isOutOfBandDelta(d) {
			a.apply(d)
			continue
		}
		if d.Seq > 0 && len(a.pending) < MaxPendingDeltas {
			a.pending[d.Seq] = d
		}
	}
	return a.ReconcileSnapshot(a.Msg, true)
}

// Apply folds in a batch and reports whether the message changed.
func (a *Accumulator) Apply(batch []Delta) bool {
	ds := batch
	if len(batch) > 1 {
		ds = append([]Delta(nil), batch...)
		sort.SliceStable(ds, func(i, j int) bool { return ds[i].Seq < ds[j].Seq })
	}
	changed := false
	for _, d := range ds {
		if isOutOfBandDelta(d) {
			if d.StreamEpoch != "" && a.Epoch != "" && d.StreamEpoch != a.Epoch {
				continue
			}
			a.apply(d)
			changed = true
			continue
		}
		if d.StreamEpoch != "" {
			if a.Epoch == "" {
				a.Epoch = d.StreamEpoch
			} else if d.StreamEpoch != a.Epoch {
				continue
			}
		}
		if a.waiting {
			if d.Seq != 1 || len(a.Msg.Message.Parts) > 0 {
				a.hold(d)
				continue
			}
			a.waiting = false // the start of the stream: nothing came before
		}
		if d.Seq <= a.LastSeq {
			continue
		}
		if (a.LastSeq > 0 || a.seeded || len(a.Msg.Message.Parts) == 0) && d.Seq > a.LastSeq+1 {
			if _, exists := a.pending[d.Seq]; exists || len(a.pending) < MaxPendingDeltas {
				a.pending[d.Seq] = d
			}
			continue
		}
		a.apply(d)
		a.LastSeq = d.Seq
		changed = true
		if a.drainPending() {
			changed = true
		}
	}
	return changed
}

func (a *Accumulator) drainPending() bool {
	drained := false
	for len(a.pending) > 0 {
		n, ok := a.pending[a.LastSeq+1]
		if !ok {
			break
		}
		delete(a.pending, n.Seq)
		a.apply(n)
		a.LastSeq = n.Seq
		drained = true
	}
	return drained
}

func (a *Accumulator) findTool(id string) int {
	for i := range a.Msg.Message.Parts {
		if a.Msg.Message.Parts[i].ToolCallID == id && id != "" {
			return i
		}
	}
	return -1
}

func (a *Accumulator) resolveIndex(d Delta) int {
	if d.PartIndex >= 0 && d.PartIndex < len(a.Msg.Message.Parts) {
		return d.PartIndex
	}
	if d.ToolCallID != "" {
		return a.findTool(d.ToolCallID)
	}
	return -1
}

func (a *Accumulator) part(i int) *Part {
	if i < 0 || i >= len(a.Msg.Message.Parts) {
		return nil
	}
	return &a.Msg.Message.Parts[i]
}

func (a *Accumulator) apply(d Delta) {
	switch d.Type {
	case "text_append":
		if p := a.part(d.PartIndex); p != nil && (p.Type == "text" || p.Type == "reasoning") {
			p.Text += d.Text
			p.State = "streaming"
		}
	case "text_done":
		if p := a.part(a.resolveIndex(d)); p != nil {
			p.State = "done"
		}
	case "part_add":
		if d.Part == nil {
			return
		}
		np := *d.Part
		if np.ToolCallID != "" && a.findTool(np.ToolCallID) >= 0 {
			a.PartAddDeduped++
			return
		}
		if d.HasPartIndex && d.PartIndex >= 0 && d.PartIndex < len(a.Msg.Message.Parts) {
			a.PartAddDeduped++
			return
		}
		if s, ok := a.pendingStream[np.ToolCallID]; ok && np.ToolCallID != "" {
			c := *s
			np.Stream = &c
			delete(a.pendingStream, np.ToolCallID)
		}
		a.Msg.Message.Parts = append(a.Msg.Message.Parts, np)
	case "part_update":
		i := d.PartIndex
		if i == -1 && d.ToolCallID != "" {
			i = a.findTool(d.ToolCallID)
		}
		if p := a.part(i); p != nil {
			_ = p.Merge(d.Updates)
		}
	case "tool_input_append":
		p := a.part(d.PartIndex)
		if p == nil || !p.IsTool() {
			return
		}
		if in, ok := appendToInput(p.Input, d.InputKey, d.Text); ok {
			p.Input = in
			return
		}
		in := map[string]any{}
		if len(p.Input) > 0 {
			_ = json.Unmarshal(p.Input, &in)
		}
		cur, _ := in[d.InputKey].(string)
		in[d.InputKey] = cur + d.Text
		p.Input, _ = json.Marshal(in)
	case "tool_output_set":
		p := a.part(a.resolveIndex(d))
		if p == nil || !p.IsTool() {
			return
		}
		if toolOutputSame(p, d) {
			return
		}
		up := map[string]json.RawMessage{}
		if len(d.Output) > 0 {
			up["output"] = d.Output
		} else {
			up["output"] = json.RawMessage("null")
		}
		st, _ := json.Marshal(d.State)
		up["state"] = st
		var newIn map[string]any
		if len(d.Input) > 0 && json.Unmarshal(d.Input, &newIn) == nil && newIn != nil {
			old := map[string]any{}
			if len(p.Input) > 0 {
				_ = json.Unmarshal(p.Input, &old)
			}
			for k, v := range newIn {
				old[k] = v
			}
			up["input"], _ = json.Marshal(old)
		}
		if d.ErrorText != "" {
			up["errorText"], _ = json.Marshal(d.ErrorText)
		}
		if d.ParentToolCallID != "" {
			if !hasParentToolCall(p) {
				up["parentToolCallId"], _ = json.Marshal(d.ParentToolCallID)
			}
		}
		if d.AsyncAgentLaunched {
			up["asyncAgentLaunched"] = json.RawMessage("true")
		}
		_ = p.Merge(up)
	case "tool_output_streaming":
		if d.Stream == nil {
			return
		}
		i := d.PartIndex
		if i == -1 && d.ToolCallID != "" {
			i = a.findTool(d.ToolCallID)
		}
		p := a.part(i)
		if p == nil {
			if d.ToolCallID == "" {
				return
			}
			s := a.pendingStream[d.ToolCallID]
			if s == nil {
				s = &StreamOutput{}
				a.pendingStream[d.ToolCallID] = s
			}
			s.Stdout = appendTail(s.Stdout, d.Stream.Stdout)
			s.Stderr = appendTail(s.Stderr, d.Stream.Stderr)
			return
		}
		if !p.IsTool() {
			return
		}
		if p.Stream == nil {
			p.Stream = &StreamOutput{}
		}
		if d.Stream.Stdout != "" {
			p.Stream.Stdout = appendTail(p.Stream.Stdout, d.Stream.Stdout)
		}
		if d.Stream.Stderr != "" {
			p.Stream.Stderr = appendTail(p.Stream.Stderr, d.Stream.Stderr)
		}
	case "metadata_update":
		_ = a.Msg.Metadata.Merge(d.Metadata)
	}
}

// toolOutputSame reports a tool_output_set that says what the part already
// says. A server that takes every string output for a new one sends all of a
// bubble's outputs again with each word (#581).
func toolOutputSame(p *Part, d Delta) bool {
	if len(d.Output) == 0 || d.State != p.State || !bytes.Equal(d.Output, p.Output) ||
		d.ErrorText != "" && d.ErrorText != p.ErrorText || len(d.Input) > 0 && !bytes.Equal(d.Input, p.Input) {
		return false
	}
	if d.ParentToolCallID != "" && !hasParentToolCall(p) {
		return false
	}
	if d.AsyncAgentLaunched {
		if v, ok := rawMember(p.Raw, "asyncAgentLaunched"); !ok || string(v) != "true" {
			return false
		}
	}
	return true
}

func hasParentToolCall(p *Part) bool {
	v, _ := rawMember(p.Raw, "parentToolCallId")
	var id string
	_ = json.Unmarshal(v, &id)
	return id != ""
}

func textLen(m *Message) int {
	n := 0
	for _, p := range m.Message.Parts {
		if p.Type == "text" || p.Type == "reasoning" {
			n += len(p.Text)
		}
	}
	return n
}

func partExtraRaw(p *Part, key string) (json.RawMessage, bool) {
	if p == nil || len(p.Raw) == 0 || p.Raw[0] != '{' {
		return nil, false
	}
	v, ok := rawMember(p.Raw, key)
	if !ok || len(v) == 0 || string(v) == "null" || string(v) == `""` || string(v) == "false" {
		return nil, false
	}
	return v, true
}

func mergeMetadataAndTools(acc, snap *Message) {
	if b, err := json.Marshal(snap.Metadata); err == nil {
		up := map[string]json.RawMessage{}
		if json.Unmarshal(b, &up) == nil {
			delete(up, "streamEpoch")
			delete(up, "streamSeq")
			_ = acc.Metadata.Merge(up)
		}
	}
	for _, sp := range snap.Message.Parts {
		if sp.ToolCallID == "" {
			continue
		}
		for i := range acc.Message.Parts {
			ap := &acc.Message.Parts[i]
			if ap.ToolCallID != sp.ToolCallID {
				continue
			}
			up := map[string]json.RawMessage{}
			allowStateUpdate := (ap.State != sp.State && (!stateRegresses(ap.State, sp.State) || isResumedTaskTransition(ap, &sp))) ||
				isNewTaskRunOutcome(ap, &sp)
			if allowStateUpdate {
				up["state"], _ = json.Marshal(sp.State)
				if len(sp.Output) > 0 {
					up["output"] = sp.Output
				}
				if sp.ErrorText != "" {
					up["errorText"], _ = json.Marshal(sp.ErrorText)
				} else {
					up["errorText"] = nil
				}
			}
			for _, key := range []string{"parentToolCallId", "asyncAgentLaunched"} {
				if v, ok := partExtraRaw(&sp, key); ok {
					if _, has := partExtraRaw(ap, key); !has {
						up[key] = v
					}
				}
			}
			var si map[string]any
			if len(sp.Input) > 0 && !bytes.Equal(sp.Input, ap.Input) && json.Unmarshal(sp.Input, &si) == nil && si != nil {
				old := map[string]any{}
				if len(ap.Input) > 0 {
					_ = json.Unmarshal(ap.Input, &old)
				}
				changed := false
				for k, v := range si {
					if oldStr, okOld := old[k].(string); okOld {
						if newStr, okNew := v.(string); okNew && len(newStr) < len(oldStr) {
							continue // never truncate a streaming tool_input_append string
						}
					}
					old[k] = v
					changed = true
				}
				if changed {
					up["input"], _ = json.Marshal(old)
				}
			}
			if len(up) > 0 {
				_ = ap.Merge(up)
			}
			break
		}
	}
}

func preserveLiveToolParts(acc, snap *Message) {
	live := map[string]*Part{}
	for i := range acc.Message.Parts {
		if p := &acc.Message.Parts[i]; p.ToolCallID != "" {
			live[p.ToolCallID] = p
		}
	}
	for i := range snap.Message.Parts {
		p := &snap.Message.Parts[i]
		old, ok := live[p.ToolCallID]
		if !ok || p.ToolCallID == "" {
			continue
		}
		if old.Stream != nil && p.Stream == nil {
			p.Stream = old.Stream
		}
		up := map[string]json.RawMessage{}
		if stateRegresses(old.State, p.State) && !isResumedTaskTransition(old, p) {
			up["state"], _ = json.Marshal(old.State)
			if len(old.Output) > 0 {
				up["output"] = old.Output
			}
			if old.ErrorText != "" {
				up["errorText"], _ = json.Marshal(old.ErrorText)
			}
		}
		for _, key := range []string{"parentToolCallId", "asyncAgentLaunched"} {
			if v, ok := partExtraRaw(old, key); ok {
				if _, has := partExtraRaw(p, key); !has {
					up[key] = v
				}
			}
		}
		if len(up) > 0 {
			_ = p.Merge(up)
		}
	}
}

// MergeSnapshot folds a non-authoritative message_updated snapshot into the
// accumulator while preserving newer streamed state and buffered gaps.
func (a *Accumulator) MergeSnapshot(s Message) {
	a.ReconcileSnapshot(s, false)
}

// ReconcileSnapshot folds a server message snapshot into the accumulator.
//
// When the snapshot carries an authoritative (streamEpoch, streamSeq) watermark:
//   - A new epoch replaces the base state and discards pending deltas from the
//     old epoch.
//   - A strictly older seq (snapSeq < LastSeq) only merges metadata and
//     non-regressing tool fields, leaving streamed parts and pending intact.
//   - A current or newer seq (snapSeq >= LastSeq) replaces the base state (even
//     if text became shorter), preserves client-only streaming stdout/stderr
//     tails and terminal tool states, advances LastSeq to snapSeq, drops pending
//     entries <= snapSeq, and immediately drains contiguous pending deltas above
//     snapSeq so no in-flight text or part_add is skipped.
//
// Legacy snapshots without streamSeq fall back to length/part comparison when
// non-authoritative (without dropping pending gaps) and step past buffered gaps
// while rescuing terminal tool_output_set deltas when authoritative.
func (a *Accumulator) ReconcileSnapshot(s Message, authoritative bool) bool {
	snap := s.Clone()
	acc := &a.Msg
	snapEpoch, snapSeq, snapHasSeq := MessageStreamWatermark(&snap)

	if snapEpoch != "" && a.Epoch != "" && snapEpoch != a.Epoch {
		a.Msg = snap
		a.Epoch = snapEpoch
		a.LastSeq = snapSeq
		a.seeded = snapHasSeq
		a.waiting = false
		a.pending = map[int64]Delta{}
		a.pendingStream = map[string]*StreamOutput{}
		return true
	}

	if snapHasSeq && (snapSeq > 0 || snapEpoch != "") {
		if a.Epoch == "" && snapEpoch != "" {
			a.Epoch = snapEpoch
		}
		a.seeded = true
		if a.Epoch != "" {
			for seq, d := range a.pending {
				if d.StreamEpoch != "" && d.StreamEpoch != a.Epoch {
					delete(a.pending, seq)
				}
			}
		}
		if !a.waiting && snapSeq < a.LastSeq {
			a.StaleSnapshots++
			mergeMetadataAndTools(acc, &snap)
			return true
		}
		preserveLiveToolParts(acc, &snap)
		a.Msg = snap
		a.LastSeq = snapSeq
		a.waiting = false
		for seq := range a.pending {
			if seq <= snapSeq {
				delete(a.pending, seq)
			}
		}
		a.drainPending()
		return true
	}

	if a.Epoch == "" && snapEpoch != "" {
		a.Epoch = snapEpoch
	}

	ahead := a.LastSeq > 0 && textLen(acc) >= textLen(&snap) && len(acc.Message.Parts) >= len(snap.Message.Parts)
	if ahead && !authoritative {
		a.StaleSnapshots++
		mergeMetadataAndTools(acc, &snap)
		return true
	}

	var finished []Delta
	if len(a.pending) > 0 {
		var newest int64
		for seq, d := range a.pending {
			if seq > newest {
				newest = seq
			}
			if d.Type == "tool_output_set" && terminalToolState(d.State) {
				finished = append(finished, d)
			}
		}
		sort.SliceStable(finished, func(i, j int) bool { return finished[i].Seq < finished[j].Seq })
		if newest > a.LastSeq {
			a.LastSeq = newest
		}
		a.pending = map[int64]Delta{}
	}
	preserveLiveToolParts(acc, &snap)
	if len(snap.Message.Parts) > 0 || !ahead {
		a.Msg = snap
	} else {
		mergeMetadataAndTools(acc, &snap)
	}
	for _, d := range finished {
		p := a.part(a.resolveIndex(d))
		if p != nil && p.IsTool() && !terminalToolState(p.State) {
			a.apply(d)
		}
	}
	return true
}

// Finalize marks every still-streaming text/reasoning part done (turn end) and
// reports whether any part transitioned out of the streaming state.
func (a *Accumulator) Finalize() bool {
	changed := false
	for i := range a.Msg.Message.Parts {
		if a.Msg.Message.Parts[i].State == "streaming" {
			a.Msg.Message.Parts[i].State = "done"
			changed = true
		}
	}
	return changed
}

// stateRegresses: a snapshot older than the stream would put a finished tool
// back to running (Discord: tangcuyu, rows stuck on "Reading").
func stateRegresses(from, to string) bool {
	return terminalToolState(from) && !terminalToolState(to)
}

func terminalToolState(s string) bool {
	return s == "output-available" || s == "output-error" || s == "output-denied"
}

func isTaskToolPart(p *Part) bool {
	if p == nil || !p.IsTool() {
		return false
	}
	name := p.Tool()
	return name == "Task" || name == "Agent"
}

func taskOutputMeta(raw json.RawMessage) (taskID, status, updatedAt string) {
	if len(raw) == 0 || raw[0] != '{' {
		return "", "", ""
	}
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil {
		return "", "", ""
	}
	if id, _ := m["taskId"].(string); id != "" {
		taskID = id
	} else if id, _ := m["task_id"].(string); id != "" {
		taskID = id
	}
	status, _ = m["status"].(string)
	updatedAt, _ = m["updatedAt"].(string)
	return taskID, status, updatedAt
}

func isNonTerminalTaskStatus(status string) bool {
	switch status {
	case "running", "resumed", "created", "async_launched", "queued", "pending", "in_progress":
		return true
	}
	return false
}

func taskTimestampNotOlder(oldAt, nextAt string) bool {
	if oldAt == "" || nextAt == "" {
		return true
	}
	return nextAt >= oldAt
}

// isResumedTaskTransition reports whether a server snapshot intentionally moved
// a finished/errored Task tool part back to running with a brand-new resumed
// taskId. A stale snapshot from before the previous run finished cannot carry a
// different taskId with a running status and non-older timestamp.
func isResumedTaskTransition(old, next *Part) bool {
	if !isTaskToolPart(next) || !stateRegresses(old.State, next.State) {
		return false
	}
	nextID, nextStatus, nextAt := taskOutputMeta(next.Output)
	if nextID == "" || !isNonTerminalTaskStatus(nextStatus) {
		return false
	}
	oldID, _, oldAt := taskOutputMeta(old.Output)
	return nextID != oldID && taskTimestampNotOlder(oldAt, nextAt)
}

// isNewTaskRunOutcome reports a Task part whose terminal output moved to a
// different, non-older taskId (e.g. a resumed run finishing with the same
// terminal state as the prior run).
func isNewTaskRunOutcome(old, next *Part) bool {
	if !isTaskToolPart(next) || !terminalToolState(next.State) {
		return false
	}
	nextID, _, nextAt := taskOutputMeta(next.Output)
	if nextID == "" {
		return false
	}
	oldID, _, oldAt := taskOutputMeta(old.Output)
	return nextID != oldID && taskTimestampNotOlder(oldAt, nextAt)
}
