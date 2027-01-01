package ledger

import (
	"reflect"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// Port of shared/lib/threadStateLedger.test.ts. Keep the two in step.

const now0 = int64(1_800_000_000_000)

func newL() *Ledger {
	l := New()
	l.Now = func() int64 { return now0 }
	return l
}

type mo struct {
	depth        *int
	slot         string
	optimisticID string
	preview      bool
	thread       string
}

func ip(n int) *int { return &n }

func msg(id, role string, o ...mo) api.Message {
	m := api.Message{
		ID: id, ThreadID: "t1",
		Message: api.UIMessage{ID: id, Role: role, Parts: []api.Part{{Type: "text", Text: "text-" + id}}},
	}
	if len(o) > 0 {
		m.Metadata.Depth = o[0].depth
		m.Metadata.SlotID = o[0].slot
		m.Metadata.OptimisticID = o[0].optimisticID
		m.Metadata.FromNewChatPreview = o[0].preview
		if o[0].thread != "" {
			m.ThreadID = o[0].thread
		}
	}
	return m
}

func th(ms ...api.Message) *api.ThreadWithMessages {
	return &api.ThreadWithMessages{Thread: api.Thread{ID: "t1", Title: "T"}, Messages: ms}
}

func ids(t *api.ThreadWithMessages) []string {
	out := []string{}
	for _, m := range t.Messages {
		out = append(out, m.ID)
	}
	return out
}

func eq(t *testing.T, got, want []string) {
	t.Helper()
	if len(got) == 0 && len(want) == 0 {
		return
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}
}

func i64(n int64) *int64 { return &n }

// foldIn mirrors ChatLayout's fold-in (and the native app's): decide, then apply.
func foldIn(l *Ledger, prev, incoming *api.ThreadWithMessages, fetchRequestedAt *int64, entryFence int64, lastApplied *int64, handshake bool) *api.ThreadWithMessages {
	genuine := IsGenuineEntryFetch(incoming.ID, incoming.ID, fetchRequestedAt, entryFence, lastApplied)
	switch DecideSnapshotApplication(genuine, prev != nil, handshake) {
	case Reconcile:
		t, _ := l.ReconcileSnapshot(prev, incoming, *fetchRequestedAt)
		return t
	case Block:
		return prev
	}
	return l.ApplyCacheMetadata(prev, incoming)
}

func TestApplyCacheMetadataKeepsLive(t *testing.T) {
	l := newL()
	live := th(msg("user1", "user"), msg("assistant1", "assistant"))
	stale := th(msg("user1", "user"))
	stale.IsGenerating = false
	live.IsGenerating = true
	r := l.ApplyCacheMetadata(live, stale)
	eq(t, ids(r), []string{"user1", "assistant1"})
	if r.IsGenerating {
		t.Fatal("metadata not applied")
	}
}

func TestApplyCacheMetadataSecondTurnWipe(t *testing.T) {
	l := newL()
	live := th(msg("user1", "user"), msg("assistant1", "assistant"), msg("optimistic-2", "user", mo{depth: ip(2), slot: "optimistic-2"}))
	frozen := th(msg("optimistic-1", "user", mo{depth: ip(0), slot: "optimistic-1"}))
	eq(t, ids(l.ApplyCacheMetadata(live, frozen)), []string{"user1", "assistant1", "optimistic-2"})
	eq(t, ids(l.ApplyCacheMetadata(nil, th(msg("user1", "user")))), []string{"user1"})
}

func TestEntryFence(t *testing.T) {
	f := int64(200)
	cases := []struct {
		snap, exp string
		at        *int64
		want      bool
	}{{"t1", "t1", i64(199), false}, {"t1", "t1", i64(201), true}, {"other", "t1", i64(201), false}, {"t1", "t1", nil, false}}
	for _, c := range cases {
		if got := IsFreshThreadEntrySnapshot(c.snap, c.exp, c.at, f); got != c.want {
			t.Errorf("%+v: got %v", c, got)
		}
	}
}

func TestNewChatHandshakeOneShot(t *testing.T) {
	l := newL()
	pre := func() *api.ThreadWithMessages {
		return th(msg("optimistic-1", "user", mo{depth: ip(0), preview: true}))
	}
	for range 3 {
		if !l.IsActiveNewChatHandshake("t1", 1000, pre()) {
			t.Fatal("owning entry refused")
		}
	}
	if l.IsActiveNewChatHandshake("t1", 2000, pre()) || l.IsActiveNewChatHandshake("t1", 3000, pre()) {
		t.Fatal("later navigation honoured the handshake (switch-back clobber)")
	}
	t2 := &api.ThreadWithMessages{Thread: api.Thread{ID: "t2"}, Messages: []api.Message{msg("optimistic-9", "user", mo{preview: true, thread: "t2"})}}
	if !l.IsActiveNewChatHandshake("t2", 2000, t2) || !l.IsActiveNewChatHandshake("t1", 1000, pre()) {
		t.Fatal("per-thread claims interfere")
	}
}

func TestHandshakeReleasedByRealData(t *testing.T) {
	l := newL()
	pre := th(msg("optimistic-1", "user", mo{depth: ip(0), preview: true}))
	if l.IsActiveNewChatHandshake("t1", 1000, th(msg("user1", "user"))) || l.IsActiveNewChatHandshake("t1", 1000, nil) || l.IsActiveNewChatHandshake("", 1000, pre) {
		t.Fatal("ordinary thread treated as handshake")
	}
	if !l.IsActiveNewChatHandshake("t1", 1000, pre) {
		t.Fatal()
	}
	if l.IsActiveNewChatHandshake("t1", 1000, th(msg("user1", "user"), msg("assistant1", "assistant"))) {
		t.Fatal()
	}
	if !l.IsActiveNewChatHandshake("t1", 4000, pre) {
		t.Fatal("claim not released")
	}
}

func TestReconcileKeepsLaterLiveWrites(t *testing.T) {
	l := newL()
	requestedAt := now0 - 1000
	l.MarkLiveWrite("assistant1")
	live := th(msg("user1", "user"), msg("assistant1", "assistant"))
	r, _ := l.ReconcileSnapshot(live, th(msg("user1", "user")), requestedAt)
	eq(t, ids(r), []string{"user1", "assistant1"})
}

func TestReconcilePrefersLiveCopy(t *testing.T) {
	l := newL()
	l.MarkLiveWrite("assistant1")
	lc := msg("assistant1", "assistant")
	lc.Message.Parts[0].Text = "full streamed text"
	sc := msg("assistant1", "assistant")
	sc.Message.Parts[0].Text = "partial"
	r, _ := l.ReconcileSnapshot(th(msg("user1", "user"), lc), th(msg("user1", "user"), sc), now0-1000)
	if r.Messages[1].Message.Parts[0].Text != "full streamed text" {
		t.Fatal("stale DB row won")
	}
}

func TestReconcileVersionSwitchDrops(t *testing.T) {
	l := newL()
	l.MarkLiveWrite("assistant1-v1")
	live := th(msg("user1", "user"), msg("assistant1-v1", "assistant"))
	r, dropped := l.ReconcileSnapshot(live, th(msg("user1", "user"), msg("assistant1-v2", "assistant")), now0+1000)
	eq(t, ids(r), []string{"user1", "assistant1-v2"})
	eq(t, dropped, []string{"assistant1-v1"})
	if lost := l.FindIllegitimatelyLost(live, r); len(lost) != 0 {
		t.Fatal("guard would resurrect a path-dropped message")
	}
}

func TestReconcileNeverResurrectsTombstones(t *testing.T) {
	l := newL()
	l.AddTombstone("deleted1")
	r, _ := l.ReconcileSnapshot(th(msg("user1", "user")), th(msg("user1", "user"), msg("deleted1", "assistant")), now0)
	eq(t, ids(r), []string{"user1"})
}

func TestReconcileOptimisticPlaceholder(t *testing.T) {
	l := newL()
	opt := msg("optimistic-9", "user", mo{depth: ip(2), slot: "optimistic-9"})
	live := th(msg("user1", "user"), opt)
	r, _ := l.ReconcileSnapshot(live, th(msg("user1", "user")), now0)
	eq(t, ids(r), []string{"user1", "optimistic-9"})
	real := msg("user2", "user", mo{depth: ip(2), slot: "optimistic-9"})
	r, _ = l.ReconcileSnapshot(live, th(msg("user1", "user"), real), now0)
	eq(t, ids(r), []string{"user1", "user2"})
}

func TestVanishGuard(t *testing.T) {
	l := newL()
	l.MarkLiveWrite("assistant1")
	prev := th(msg("user1", "user"), msg("assistant1", "assistant"))
	next := th(msg("user1", "user"))
	lost := l.FindIllegitimatelyLost(prev, next)
	if len(lost) != 1 || lost[0].ID != "assistant1" {
		t.Fatalf("lost %v", lost)
	}
	eq(t, ids(l.RestoreLost(prev, next, lost)), []string{"user1", "assistant1"})
}

func TestVanishGuardLegitimate(t *testing.T) {
	l := newL()
	l.MarkLiveWrite("deleted1")
	l.AddTombstone("deleted1")
	l.MarkLiveWrite("v1")
	prev := th(msg("deleted1", "assistant"), msg("optimistic-3", "user"), msg("v1", "assistant", mo{slot: "slot-a"}), msg("history1", "user"))
	next := th(msg("v2", "assistant", mo{slot: "slot-a"}))
	if lost := l.FindIllegitimatelyLost(prev, next); len(lost) != 0 {
		t.Fatalf("flagged %v", lost)
	}
}

func TestPendingReplacement(t *testing.T) {
	l := newL()
	l.MarkLiveWrite("assistant1")
	l.MarkPendingReplacement("assistant1")
	prev := th(msg("user1", "user"), msg("assistant1", "assistant"))
	next := th(msg("user1", "user"))
	if len(l.FindIllegitimatelyLost(prev, next)) != 0 {
		t.Fatal()
	}
	l.ClearPendingReplacement("assistant1")
	if len(l.FindIllegitimatelyLost(prev, next)) != 1 {
		t.Fatal()
	}
}

func TestSlotReplacementTruncates(t *testing.T) {
	l := newL()
	for _, id := range []string{"assistant1", "user2", "assistant2"} {
		l.MarkLiveWrite(id)
	}
	base := th(msg("user1", "user"), msg("assistant1", "assistant", mo{slot: "slot-1"}), msg("user2", "user"), msg("assistant2", "assistant"))
	merged := l.Merge(base, msg("assistant1-v2", "assistant", mo{slot: "slot-1"}))
	eq(t, ids(merged), []string{"user1", "assistant1-v2"})
	if len(l.FindIllegitimatelyLost(base, merged)) != 0 {
		t.Fatal("truncated tail flagged")
	}
	eq(t, ids(base), []string{"user1", "assistant1", "user2", "assistant2"}) // input untouched
}

func TestMergeOptimistic(t *testing.T) {
	l := newL()
	m := l.Merge(th(msg("optimistic-1", "user", mo{depth: ip(0), slot: "optimistic-1"})), msg("user1", "user", mo{depth: ip(0)}))
	eq(t, ids(m), []string{"user1"})
	if m.Messages[0].Metadata.SlotID != "optimistic-1" {
		t.Fatal("slot not kept")
	}
	stale := th(msg("optimistic-old", "user", mo{depth: ip(0), slot: "optimistic-old"}), msg("assistant1", "assistant", mo{depth: ip(1), slot: "assistant1"}))
	eq(t, ids(l.Merge(stale, msg("user2", "user", mo{depth: ip(2), slot: "user2"}))), []string{"optimistic-old", "assistant1", "user2"})
}

func TestReconcileKeepsLiveSlot(t *testing.T) {
	l := newL()
	r, _ := l.ReconcileSnapshot(th(msg("user1", "user", mo{depth: ip(0), slot: "stable-slot"})), th(msg("user1", "user", mo{depth: ip(0), slot: "different-slot"})), now0)
	if r.Messages[0].Metadata.SlotID != "stable-slot" {
		t.Fatal()
	}
}

func TestOptimisticIDExact(t *testing.T) {
	l := newL()
	base := th(msg("user1", "user", mo{depth: ip(0), slot: "user1"}), msg("assistant1", "assistant", mo{depth: ip(1), slot: "assistant1"}), msg("optimistic-7", "user", mo{depth: ip(2), slot: "optimistic-7"}))
	m := l.Merge(base, msg("user-steer-9", "user", mo{depth: ip(3), slot: "user-steer-9", optimisticID: "optimistic-7"}))
	eq(t, ids(m), []string{"user1", "assistant1", "user-steer-9"})
	if m.Messages[2].Metadata.SlotID != "optimistic-7" {
		t.Fatal()
	}
	eq(t, ids(l.Merge(th(msg("user1", "user", mo{depth: ip(0), slot: "user1"})), msg("user-steer-9", "user", mo{depth: ip(1), slot: "user-steer-9", optimisticID: "optimistic-gone"}))), []string{"user1", "user-steer-9"})
	b2 := th(msg("user1", "user", mo{depth: ip(0), slot: "user1"}), msg("optimistic-7", "user", mo{depth: ip(1), slot: "optimistic-7"}))
	eq(t, ids(l.Merge(b2, msg("assistant2", "assistant", mo{depth: ip(1), slot: "assistant2"}))), []string{"user1", "optimistic-7", "assistant2"})

	live := th(msg("user1", "user"), msg("optimistic-7", "user", mo{depth: ip(1), slot: "optimistic-7"}))
	healed, _ := l.ReconcileSnapshot(live, th(msg("user1", "user"), msg("user-steer-9", "user", mo{depth: ip(1), slot: "user-steer-9", optimisticID: "optimistic-7"})), now0)
	eq(t, ids(healed), []string{"user1", "user-steer-9"})
	kept, _ := l.ReconcileSnapshot(live, th(msg("user1", "user")), now0)
	eq(t, ids(kept), []string{"user1", "optimistic-7"})
}

func TestDecideTruthTable(t *testing.T) {
	for _, g := range []bool{true, false} {
		for _, h := range []bool{true, false} {
			for _, n := range []bool{true, false} {
				want := CacheMetadata
				if g {
					want = Reconcile
				} else if !h && !n {
					want = Block
				}
				if got := DecideSnapshotApplication(g, h, n); got != want {
					t.Errorf("(%v,%v,%v) = %v, want %v", g, h, n, got, want)
				}
			}
		}
	}
}

func TestReDeliveredFetchIsCachePatch(t *testing.T) {
	if IsGenuineEntryFetch("t1", "t1", i64(500), 100, i64(500)) {
		t.Fatal("already-applied fetch reconciled again")
	}
	if IsGenuineEntryFetch("t1", "t1", i64(450), 100, i64(500)) {
		t.Fatal("out-of-order older fetch must not reconcile over newer applied fetch")
	}
	if !IsGenuineEntryFetch("t1", "t1", i64(501), 100, i64(500)) {
		t.Fatal()
	}
}

// e2e replay A4: re-entering a home-created thread while another generates
// shows all messages, never the stale 1-message array.
func TestReplaySwitchBackClobber(t *testing.T) {
	l := newL()
	prewarm := th(msg("optimistic-1", "user", mo{depth: ip(0), preview: true}))
	// First entry owns the handshake.
	if !l.IsActiveNewChatHandshake("t1", 1000, prewarm) {
		t.Fatal()
	}
	// Re-entry later: no live state, same immortal pre-warm → block.
	hs := l.IsActiveNewChatHandshake("t1", 5000, prewarm)
	if got := foldIn(l, nil, prewarm, nil, 5000, nil, hs); got != nil {
		t.Fatalf("stale pre-warm seeded history: %v", ids(got))
	}
	// The entry refresh arrives: everything shows.
	full := th(msg("user1", "user"), msg("assistant1", "assistant"), msg("user2", "user"), msg("assistant2", "assistant"))
	eq(t, ids(foldIn(l, nil, full, i64(5001), 5000, nil, false)), []string{"user1", "assistant1", "user2", "assistant2"})
}

func TestTombstoneDurability(t *testing.T) {
	l := newL()
	l.MarkLiveWrite("a1")
	live := th(msg("user1", "user"), msg("a1", "assistant"))
	l.AddTombstone("a1")
	after := th(msg("user1", "user"))
	cached := l.ApplyCacheMetadata(after, th(msg("user1", "user"), msg("a1", "assistant")))
	eq(t, ids(cached), []string{"user1"})
	r, _ := l.ReconcileSnapshot(after, th(msg("user1", "user"), msg("a1", "assistant")), now0-5000)
	eq(t, ids(r), []string{"user1"})
	if len(l.FindIllegitimatelyLost(live, after)) != 0 {
		t.Fatal()
	}
}

// SendKey is what the client keys per-message UI state by (postmortem/364):
// the placeholder and every server copy that echoes its optimisticId agree.
func TestSendKey(t *testing.T) {
	opt := api.Message{ID: OptimisticID("1"), Metadata: api.Meta{OptimisticID: OptimisticID("1")}}
	srv := api.Message{ID: "srv-1", Metadata: api.Meta{OptimisticID: OptimisticID("1")}}
	other := api.Message{ID: "srv-2"}
	if SendKey(&opt) != SendKey(&srv) {
		t.Fatalf("placeholder %q and its server row %q differ", SendKey(&opt), SendKey(&srv))
	}
	if SendKey(&other) != "srv-2" {
		t.Fatalf("a row with no send is keyed %q, want its id", SendKey(&other))
	}
}

func TestVanishGuardRestoresInPlace(t *testing.T) {
	l := newL()
	l.MarkLiveWrite("user2")
	prev := th(msg("assistant1", "assistant"), msg("user2", "user"), msg("compaction1", "assistant"), msg("assistant2", "assistant"))
	next := th(msg("assistant1", "assistant"), msg("compaction1", "assistant"), msg("assistant2", "assistant"))
	lost := l.FindIllegitimatelyLost(prev, next)
	eq(t, ids(l.RestoreLost(prev, next, lost)), []string{"assistant1", "user2", "compaction1", "assistant2"})
}

func TestRemoveTombstoneLetsFetchRestoreRefusedDelete(t *testing.T) {
	l := newL()
	l.AddTombstone("m1")
	l.AddTombstone("m3")
	prev := th(msg("m1", "user"), msg("m2", "assistant"))
	snap := th(msg("m1", "user"), msg("m2", "assistant"), msg("m3", "assistant"))
	r, _ := l.ReconcileSnapshot(prev, snap, now0)
	eq(t, ids(r), []string{"m2"})

	l.RemoveTombstone("m1")
	if l.IsTombstoned("m1") || !l.IsTombstoned("m3") {
		t.Fatal("RemoveTombstone must lift only the refused delete's tombstone")
	}
	r2, _ := l.ReconcileSnapshot(r, snap, now0+1)
	eq(t, ids(r2), []string{"m1", "m2"})
	l.RemoveTombstone("m1") // idempotent when absent
}
