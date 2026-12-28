package herdr

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func eventsSnap(t *testing.T, status string) *jsonx.Object {
	return jobj(t, `{"workspaces":[{"workspace_id":"w1","label":"w"}],"tabs":[{"tab_id":"w1:t1","workspace_id":"w1"}],
		"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","agent_status":"`+status+`","cwd":"/w"}]}`)
}

// next is the queue's next message, nil when none comes in a moment.
func nextEvent(t *testing.T, q *EventQueue, wait time.Duration) *jsonx.Object {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	raw, err := q.Next(ctx)
	if err != nil {
		return nil
	}
	return jobj(t, string(raw))
}

// A client on /ws/herdr hears what it missed, the pins, the archived
// count and the move's state, then the hub's snapshots: whole, or as
// deltas with ?delta=1.
func TestRuntimeEvents(t *testing.T) {
	dir, home := t.TempDir(), t.TempDir()
	idle, working := eventsSnap(t, "idle"), eventsSnap(t, "working")
	clock := newFakeClock()
	timers := &runtimeTimers{}
	old := snapsClient(idle, idle, working)
	r := NewRuntime(RuntimeOptions{
		DataDir:         dir,
		Old:             old,
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(s string) bool { return s == hereSock }, Home: home, Clock: clock},
		Now:             func() float64 { return 1_800_000_000_000 },
		After:           timers.after,
		Every:           timers.everyMs,
		Getenv:          func(string) string { return "" },
		Home:            home,
		Lsof:            noLsof,
		ClaudeProcesses: noClaudes,
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	r.Start()
	defer r.Stop()
	clock.Advance(2 * time.Second)
	r.Listener.Wait()
	if r.Hub.CurrentSnapshot() == nil {
		t.Fatal("no snapshot")
	}

	phone, desktop := NewEventQueue(), NewEventQueue()
	leavePhone := r.JoinEvents(EventsOptions{Phone: true, Send: phone.Send, Pins: func() []any { return []any{"w1:t1"} }, PinnedWorkspaces: func() []any { return []any{"w2"} }, Archived: func() int { return 3 }})
	leaveDesktop := r.JoinEvents(EventsOptions{Deltas: true, Send: desktop.Send})
	defer leaveDesktop()
	if _, err := os.Stat(filepath.Join(dir, "phone-seen")); err != nil {
		t.Fatalf("the phone was not seen: %v", err)
	}
	for _, q := range []*EventQueue{phone, desktop} {
		var types []string
		for range 5 {
			m := nextEvent(t, q, time.Second)
			if m == nil {
				t.Fatalf("connect messages %v", types)
			}
			types = append(types, jsonx.ToString(m.Val("type")))
			switch m.Val("type") {
			case "herdr":
				if m.Val("online") != true {
					t.Fatalf("herdr %s", jsonx.MarshalString(m))
				}
			case "pins":
				want := `{"type":"pins","tabs":["w1:t1"],"workspaces":["w2"]}`
				if q == desktop {
					want = `{"type":"pins","tabs":[],"workspaces":[]}`
				}
				if got := jsonx.MarshalString(m); got != want {
					t.Fatalf("pins %s", got)
				}
			case "archived":
				want := 3.0
				if q == desktop {
					want = 0
				}
				if m.Val("count") != want {
					t.Fatalf("archived %s", jsonx.MarshalString(m))
				}
			case "migrate":
				if got := jsonx.MarshalString(m); got != `{"type":"migrate","legacy":1,"core":"unsupported"}` {
					t.Fatalf("migrate %s", got)
				}
			}
		}
		if got := strings.Join(types, " "); got != "herdr snapshot pins archived migrate" {
			t.Fatalf("connect messages %s", got)
		}
	}

	// herdr changes: the phone hears the whole snapshot, the desktop what changed.
	var toPhone, toDesktop *jsonx.Object
	for i := 0; i < 20 && (toPhone == nil || toDesktop == nil); i++ {
		clock.Advance(2 * time.Second)
		r.Listener.Wait()
		for m := nextEvent(t, phone, 20*time.Millisecond); m != nil; m = nextEvent(t, phone, 20*time.Millisecond) {
			if m.Val("type") == "snapshot" && strings.Contains(jsonx.MarshalString(m), `"working"`) {
				toPhone = m
			}
		}
		for m := nextEvent(t, desktop, 20*time.Millisecond); m != nil; m = nextEvent(t, desktop, 20*time.Millisecond) {
			if m.Val("type") == "snapshot" {
				t.Fatalf("the delta client heard a whole snapshot again: %s", jsonx.MarshalString(m))
			}
			if m.Val("type") == "snapshot_delta" {
				toDesktop = m
			}
		}
	}
	if toPhone == nil || toDesktop == nil {
		t.Fatalf("after the change: phone %v, desktop %v", toPhone != nil, toDesktop != nil)
	}
	if !strings.Contains(jsonx.MarshalString(toDesktop), `"working"`) {
		t.Fatalf("delta %s", jsonx.MarshalString(toDesktop))
	}

	// A client that left hears nothing more.
	r.Listener.Wait()
	for nextEvent(t, phone, 50*time.Millisecond) != nil {
	}
	leavePhone()
	r.Hub.Notify(obj("type", "moved"))
	if m := nextEvent(t, phone, 50*time.Millisecond); m != nil {
		t.Fatalf("after leaving: %s", jsonx.MarshalString(m))
	}
	heard := false
	for m := nextEvent(t, desktop, time.Second); m != nil && !heard; m = nextEvent(t, desktop, time.Second) {
		heard = m.Val("type") == "moved"
	}
	if !heard {
		t.Fatal("the desktop did not hear moved")
	}
}

// Without deltas a snapshot the same as the last one sent is left out;
// one the socket skipped goes out next time.
func TestEventSender(t *testing.T) {
	var sent []string
	ok := true
	send := func(raw []byte) bool {
		if !ok {
			return false
		}
		sent = append(sent, string(raw))
		return true
	}
	a := obj("type", "snapshot", "snapshot", obj("panes", []any{}))
	b := obj("type", "snapshot", "snapshot", obj("panes", []any{obj("pane_id", "p")}))
	status := obj("type", "status", "change", obj("pane_id", "p"))
	out := eventSender(false, false, send)
	out(a)
	out(a)
	out(status)
	out(status)
	ok = false
	out(b)
	ok = true
	out(b)
	out(b)
	if len(sent) != 4 || !strings.Contains(sent[3], `"pane_id":"p"`) || sent[1] != sent[2] {
		t.Fatalf("sent %q", sent)
	}
	sent = nil
	out = eventSender(false, true, send)
	out(a)
	out(a)
	if len(sent) != 2 {
		t.Fatalf("no dedup: %q", sent)
	}
	sent = nil
	out = eventSender(true, false, send)
	out(a)
	out(b)
	if len(sent) != 2 || !strings.HasPrefix(sent[0], `{"type":"snapshot"`) || !strings.HasPrefix(sent[1], `{"type":"snapshot_delta"`) {
		t.Fatalf("deltas %q", sent)
	}
}

func TestEventQueue(t *testing.T) {
	q := NewEventQueue()
	big := bytes.Repeat([]byte("x"), 1<<20)
	for i := range 4 {
		if !q.Send(big) {
			t.Fatalf("send %d skipped", i)
		}
	}
	if q.Send([]byte("{}")) {
		t.Fatal("4 MiB waiting, still queued")
	}
	if raw, err := q.Next(context.Background()); err != nil || len(raw) != 1<<20 {
		t.Fatalf("next %d %v", len(raw), err)
	}
	if !q.Send([]byte(`{"n":1}`)) {
		t.Fatal("skipped after one went out")
	}
	for range 3 {
		if _, err := q.Next(context.Background()); err != nil {
			t.Fatal(err)
		}
	}
	if raw, _ := q.Next(context.Background()); string(raw) != `{"n":1}` {
		t.Fatalf("order: %q", raw)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if _, err := q.Next(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("empty: %v", err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := q.Next(context.Background())
		done <- err
	}()
	q.Close()
	if err := <-done; !errors.Is(err, ErrEventsClosed) {
		t.Fatalf("closed: %v", err)
	}
	if q.Send([]byte("{}")) {
		t.Fatal("queued after close")
	}
}

func TestEventsMirrorNode(t *testing.T) {
	src := readNodeSource(t, "index.ts")
	for _, line := range []string{
		"serveEvents(service, ws, url.searchParams.get('client') !== 'desktop', url.searchParams.get('delta') === '1');",
		"if (phone) svc.markPhoneSeen();",
		"if (ws.readyState !== ws.OPEN || ws.bufferedAmount >= 4 * 1024 * 1024) return false;",
		"if (message.type === 'snapshot' && process.env.ALMA_NO_WS_SNAPSHOT_DEDUP !== '1') {",
		"if (hash === lastSnapshotHash) return;",
		"const send: (message: HerdrHubMessage) => void = deltas ? snapshotSender(sendJson) : sendDeduped;",
		"const { initial, leave } = svc.hub.join(send);\n    initial.forEach(send);\n    send({ type: 'pins', tabs: svc.pins.list(), workspaces: svc.pins.listWorkspaces() });\n    send({ type: 'groups', groups: svc.groups.list() });\n    send({ type: 'later', tabs: svc.later.list() });\n    send({ type: 'archived', count: svc.archivedCount() });\n    send(svc.migrateMessage());\n    svc.hub.kick();",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("index.ts no longer has %q", line)
		}
	}
}
