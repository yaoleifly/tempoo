// Package ledger is the native port of shared/lib/threadStateLedger.ts: the
// single reconciliation rulebook for the open thread's message list
// (CLAUDE.md "Thread Message State", postmortem/011).
//
// The invariant: a snapshot may only remove a message it can prove is
// outdated — the id is tombstoned, or the snapshot is a server fetch
// requested after the message's last live write. Everything else is
// merge-only, and cache-originated objects never touch the message list.
//
// Keep this file in step with the TypeScript original; ledger_test.go ports
// its test table.
package ledger

import (
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
)

const (
	maxEntries            = 1000
	pendingReplacementTTL = 5 * time.Minute
	vanishGuardWindow     = 10 * time.Minute
	optimisticPrefix      = "optimistic-"
)

// Ledger holds the live-write stamps, tombstones and path drops of one
// client. It is safe for concurrent use.
type Ledger struct {
	// Now is the clock (ms epoch); tests replace it.
	Now func() int64

	mu                  sync.Mutex
	liveWrites          ordered
	tombstones          ordered
	pathDropped         ordered
	pendingReplacements ordered
	handshakeClaims     map[string]int64
}

// New returns an empty ledger on the wall clock.
func New() *Ledger {
	return &Ledger{Now: func() int64 { return time.Now().UnixMilli() }}
}

// IsOptimistic reports whether id is a client-side placeholder.
func IsOptimistic(id string) bool { return strings.HasPrefix(id, optimisticPrefix) }

// OptimisticID returns a new placeholder id.
func OptimisticID(suffix string) string { return optimisticPrefix + suffix }

// SendKey is a message's identity across the optimistic → server swap: the
// placeholder's id, which the client sends as optimisticId and the server
// keeps in its row's metadata, so every copy of the row carries it (the
// message_added echo, a fetch, a cached thread). A row with none is its
// own key.
//
// Whatever a client keeps per message on screen — the list's row key, the
// sent bubble's entry motion — is keyed by SendKey, never by ID: the ID
// changes when the server's row takes the placeholder's place, and state
// keyed by it starts over, which played the sent bubble's float-in a
// second time (postmortem/364).
func SendKey(m *api.Message) string {
	if oid := m.Metadata.OptimisticID; oid != "" {
		return oid
	}
	return m.ID
}

// MarkLiveWrite records that a live WebSocket event wrote this message.
func (l *Ledger) MarkLiveWrite(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.liveWrites.set(id, l.Now())
	l.pathDropped.del(id)
}

// LiveWriteTime returns the last live write of id.
func (l *Ledger) LiveWriteTime(id string) (int64, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.liveWrites.get(id)
}

// AddTombstone records an intentional removal (deletion, rollback).
func (l *Ledger) AddTombstone(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tombstones.set(id, l.Now())
}

// RemoveTombstone lifts an intentional-removal mark, for a delete the
// server refused: the message is allowed back from the next snapshot.
func (l *Ledger) RemoveTombstone(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.tombstones.del(id)
}

func (l *Ledger) IsTombstoned(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.tombstones.get(id)
	return ok
}

func (l *Ledger) IsPathDropped(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	_, ok := l.pathDropped.get(id)
	return ok
}

// MarkPendingReplacement registers a message being regenerated (retry).
func (l *Ledger) MarkPendingReplacement(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pendingReplacements.set(id, l.Now())
}

func (l *Ledger) ClearPendingReplacement(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pendingReplacements.del(id)
}

func (l *Ledger) IsPendingReplacement(id string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	at, ok := l.pendingReplacements.get(id)
	if !ok {
		return false
	}
	if time.Duration(l.Now()-at)*time.Millisecond > pendingReplacementTTL {
		l.pendingReplacements.del(id)
		return false
	}
	return true
}

func (l *Ledger) dropPath(id string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.pathDropped.set(id, l.Now())
}

// IsFreshThreadEntrySnapshot: a route-entry snapshot may seed empty live
// state only when it was requested after the navigation began.
func IsFreshThreadEntrySnapshot(snapshotThreadID, expectedThreadID string, fetchRequestedAt *int64, entryFence int64) bool {
	return expectedThreadID != "" && snapshotThreadID == expectedThreadID && fetchRequestedAt != nil && *fetchRequestedAt > entryFence
}

// IsGenuineEntryFetch: a fresh entry fetch newer than any fetch already folded in.
func IsGenuineEntryFetch(snapshotThreadID, expectedThreadID string, fetchRequestedAt *int64, entryFence int64, lastApplied *int64) bool {
	if !IsFreshThreadEntrySnapshot(snapshotThreadID, expectedThreadID, fetchRequestedAt, entryFence) {
		return false
	}
	return lastApplied == nil || *fetchRequestedAt > *lastApplied
}

// Application is how to fold an incoming thread object into live state.
type Application int

const (
	// Reconcile: genuine server fetch, authoritative with the recency fence.
	Reconcile Application = iota
	// Block: no live state and not the owning handshake; keep loading.
	Block
	// CacheMetadata: thread metadata only, never the message list.
	CacheMetadata
)

// DecideSnapshotApplication is THE decision (precedence matters).
func DecideSnapshotApplication(isGenuineFetch, hasLiveState, isNewChatHandshake bool) Application {
	if isGenuineFetch {
		return Reconcile
	}
	if !hasLiveState && !isNewChatHandshake {
		return Block
	}
	return CacheMetadata
}

// IsActiveNewChatHandshake: the first route entry to see a new-chat
// preview claims it; only that entry's fence is honoured.
func (l *Ledger) IsActiveNewChatHandshake(threadID string, entryFence int64, cached *api.ThreadWithMessages) bool {
	if threadID == "" {
		return false
	}
	hasPreview := false
	if cached != nil {
		for i := range cached.Messages {
			m := &cached.Messages[i]
			if IsOptimistic(m.ID) && m.Metadata.FromNewChatPreview {
				hasPreview = true
				break
			}
		}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.handshakeClaims == nil {
		l.handshakeClaims = map[string]int64{}
	}
	if !hasPreview {
		delete(l.handshakeClaims, threadID)
		return false
	}
	claimed, ok := l.handshakeClaims[threadID]
	if !ok {
		l.handshakeClaims[threadID] = entryFence
		return true
	}
	return claimed == entryFence
}

func withSlot(m api.Message, slot string) api.Message {
	m.Metadata.SlotID = slot
	return m
}

func depthEq(a, b *int) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// Merge merges one live message into a thread (message_added and snapshot
// reconciliation). It replaces the optimistic placeholder in the same slot,
// keeps slot ids stable, and truncates forward when a message replaces an
// existing slot (edit-resend). The input is not modified.
func (l *Ledger) Merge(thread *api.ThreadWithMessages, msg api.Message) *api.ThreadWithMessages {
	if thread.ID != msg.ThreadID {
		return thread
	}
	msgs := thread.Messages
	replaceAt := func(i int, m api.Message) *api.ThreadWithMessages {
		out := *thread
		out.Messages = append([]api.Message(nil), msgs...)
		out.Messages[i] = m
		return &out
	}
	for i := range msgs {
		if msgs[i].ID == msg.ID {
			if s := msgs[i].Metadata.SlotID; s != "" && s != msg.Metadata.SlotID {
				msg = withSlot(msg, s)
			}
			return replaceAt(i, msg)
		}
	}
	// Exact reconciliation through the echoed optimistic id.
	if oid := msg.Metadata.OptimisticID; oid != "" {
		for i := range msgs {
			if msgs[i].ID == oid && IsOptimistic(msgs[i].ID) {
				if s := msgs[i].Metadata.SlotID; s != "" && s != msg.Metadata.SlotID {
					msg = withSlot(msg, s)
				}
				return replaceAt(i, msg)
			}
		}
	}
	// Legacy positional fallback: same depth AND role.
	for i := range msgs {
		if IsOptimistic(msgs[i].ID) && depthEq(msgs[i].Metadata.Depth, msg.Metadata.Depth) && msgs[i].Role() == msg.Role() {
			if s := msgs[i].Metadata.SlotID; s != "" && s != msg.Metadata.SlotID {
				msg = withSlot(msg, s)
			}
			return replaceAt(i, msg)
		}
	}
	if slot := msg.Metadata.SlotID; slot != "" {
		for i := range msgs {
			if msgs[i].Metadata.SlotID == slot && msgs[i].ID != msg.ID {
				for _, d := range msgs[i:] {
					if d.ID != msg.ID {
						l.dropPath(d.ID)
					}
				}
				out := *thread
				out.Messages = append(append([]api.Message(nil), msgs[:i]...), msg)
				return &out
			}
		}
	}
	out := *thread
	out.Messages = append(append([]api.Message(nil), msgs...), msg)
	return &out
}

func (l *Ledger) withoutTombstones(t *api.ThreadWithMessages) *api.ThreadWithMessages {
	out := *t
	out.Messages = make([]api.Message, 0, len(t.Messages))
	for _, m := range t.Messages {
		if !l.IsTombstoned(m.ID) {
			out.Messages = append(out.Messages, m)
		}
	}
	return &out
}

// ReconcileSnapshot folds a server fetch into live state. requestedAt is
// when the fetch was INITIATED: messages live-written after it cannot be
// removed by it. It returns the new thread and the ids it dropped.
func (l *Ledger) ReconcileSnapshot(prev, snapshot *api.ThreadWithMessages, requestedAt int64) (*api.ThreadWithMessages, []string) {
	var dropped []string
	if prev == nil || prev.ID != snapshot.ID {
		return l.withoutTombstones(snapshot), dropped
	}
	prevByID := make(map[string]*api.Message, len(prev.Messages))
	for i := range prev.Messages {
		prevByID[prev.Messages[i].ID] = &prev.Messages[i]
	}
	base := make([]api.Message, 0, len(snapshot.Messages))
	for _, sm := range snapshot.Messages {
		if l.IsTombstoned(sm.ID) {
			continue
		}
		live, ok := prevByID[sm.ID]
		if !ok {
			base = append(base, sm)
			continue
		}
		lt, _ := l.LiveWriteTime(sm.ID)
		chosen := sm
		if lt > requestedAt {
			chosen = *live
		}
		if s := live.Metadata.SlotID; s != "" && chosen.Metadata.SlotID != s {
			chosen = withSlot(chosen, s)
		}
		base = append(base, chosen)
	}
	merged := *snapshot
	merged.Messages = base
	cur := &merged
	baseIDs := map[string]bool{}
	slots := map[string]bool{}
	claims := map[string]bool{}
	for _, m := range base {
		baseIDs[m.ID] = true
		if m.Metadata.SlotID != "" {
			slots[m.Metadata.SlotID] = true
		}
		if m.Metadata.OptimisticID != "" {
			claims[m.Metadata.OptimisticID] = true
		}
	}
	for k, lm := range prev.Messages {
		if baseIDs[lm.ID] || l.IsTombstoned(lm.ID) {
			continue
		}
		if IsOptimistic(lm.ID) {
			if claims[lm.ID] {
				continue
			}
			if s := lm.Metadata.SlotID; s != "" && slots[s] {
				continue
			}
			cur = l.mergeHeld(cur, lm, prev.Messages, k)
			continue
		}
		if lt, ok := l.LiveWriteTime(lm.ID); ok && lt > requestedAt {
			cur = l.mergeHeld(cur, lm, prev.Messages, k)
		} else {
			dropped = append(dropped, lm.ID)
			if ok {
				l.dropPath(lm.ID)
			}
		}
	}
	return cur, dropped
}

// ApplyCacheMetadata applies a cache-originated object: metadata only.
func (l *Ledger) ApplyCacheMetadata(prev, cached *api.ThreadWithMessages) *api.ThreadWithMessages {
	if prev == nil || prev.ID != cached.ID {
		return l.withoutTombstones(cached)
	}
	out := *cached
	out.Messages = prev.Messages
	return &out
}

// FindIllegitimatelyLost is the vanish guard: messages that disappeared
// between prev and next of the same thread without a legitimate cause.
// A non-empty result is a P0 bug in whatever produced next.
func (l *Ledger) FindIllegitimatelyLost(prev, next *api.ThreadWithMessages) []api.Message {
	if prev == nil || next == nil || prev.ID != next.ID {
		return nil
	}
	ids := map[string]bool{}
	slots := map[string]bool{}
	for _, m := range next.Messages {
		ids[m.ID] = true
		if m.Metadata.SlotID != "" {
			slots[m.Metadata.SlotID] = true
		}
	}
	now := l.Now()
	var lost []api.Message
	for _, m := range prev.Messages {
		switch {
		case ids[m.ID], IsOptimistic(m.ID):
			continue
		case m.Metadata.SlotID != "" && slots[m.Metadata.SlotID]:
			continue
		case l.IsTombstoned(m.ID), l.IsPathDropped(m.ID), l.IsPendingReplacement(m.ID):
			continue
		}
		if lt, ok := l.LiveWriteTime(m.ID); ok && time.Duration(now-lt)*time.Millisecond < vanishGuardWindow {
			lost = append(lost, m)
		}
	}
	return lost
}

// RestoreLost merges lost messages back, each where it stood in prev.
func (l *Ledger) RestoreLost(prev, next *api.ThreadWithMessages, lost []api.Message) *api.ThreadWithMessages {
	at := make(map[string]int, len(lost))
	if prev != nil {
		for k := range prev.Messages {
			at[prev.Messages[k].ID] = k
		}
	}
	for _, m := range lost {
		if k, ok := at[m.ID]; ok {
			next = l.mergeHeld(next, m, prev.Messages, k)
		} else {
			next = l.Merge(next, m)
		}
	}
	return next
}

// mergeHeld is Merge for prev[k], a message the list already held that is
// going back in (a snapshot that lacks it, the vanish guard). Merge's last
// resort is the end of the list, which is right for a message new to the
// thread and wrong for one that had rows after it: a user message a fetch
// did not have went below the reply streaming to it, and that reply, no
// longer last, read as the end of the answer before it.
// It goes back before the first row that followed it in prev and is still
// in the list; with none (it was last), at the end as before.
func (l *Ledger) mergeHeld(cur *api.ThreadWithMessages, m api.Message, prev []api.Message, k int) *api.ThreadWithMessages {
	n := len(cur.Messages)
	next := l.Merge(cur, m)
	last := len(next.Messages) - 1
	if len(next.Messages) != n+1 || next.Messages[last].ID != m.ID {
		return next // replaced a row, or replaced a slot's tail: not an append
	}
	for _, after := range prev[k+1:] {
		for i := 0; i < last; i++ {
			got := &next.Messages[i]
			if got.ID == after.ID || IsOptimistic(after.ID) && got.Metadata.OptimisticID == after.ID {
				moved := next.Messages[last]
				copy(next.Messages[i+1:], next.Messages[i:last])
				next.Messages[i] = moved
				return next
			}
		}
	}
	return next
}

// ordered is an insertion-ordered map bounded to maxEntries, as the
// TypeScript Maps are (the oldest keys go first).
type ordered struct {
	m    map[string]int64
	keys []string
}

func (o *ordered) get(k string) (int64, bool) {
	v, ok := o.m[k]
	return v, ok
}

func (o *ordered) set(k string, v int64) {
	if o.m == nil {
		o.m = map[string]int64{}
	}
	if _, ok := o.m[k]; !ok {
		o.keys = append(o.keys, k)
	}
	o.m[k] = v
	if len(o.m) > maxEntries {
		for len(o.m) > maxEntries && len(o.keys) > 0 {
			old := o.keys[0]
			o.keys = o.keys[1:]
			delete(o.m, old)
		}
	}
}

func (o *ordered) del(k string) {
	if _, ok := o.m[k]; !ok {
		return
	}
	delete(o.m, k)
	for i, key := range o.keys {
		if key == k {
			o.keys = append(o.keys[:i], o.keys[i+1:]...)
			break
		}
	}
}
