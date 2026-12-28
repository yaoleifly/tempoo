package threads

import (
	"testing"

	"github.com/yetone/alma/server-go/internal/genreg"
)

// A bot room has no turn of its own: a client that joins while its members
// think hears of it only if the snapshot names the room (Discord: LagunAPaTa).
func TestSnapshotNamesWorkingRooms(t *testing.T) {
	svc := &Service{ctl: &Controls{Gen: &genreg.Registry{}}}
	empty := `{"type":"generating_snapshot","data":{"ids":[],"compacting":[]}}`

	// No room at work: both frames are what they were.
	svc.LiveRooms = func() []string { return nil }
	if got := string(svc.localSnapshot()); got != empty {
		t.Fatalf("local, idle rooms = %s, want %s", got, empty)
	}
	if got := string(svc.withLiveRooms([]byte(empty))); got != empty {
		t.Fatalf("bridged, idle rooms = %s, want %s", got, empty)
	}

	svc.LiveRooms = func() []string { return []string{"room1", "lane1"} }
	svc.HiddenThread = func(id string) bool { return id == "lane1" }
	want := `{"type":"generating_snapshot","data":{"ids":["room1"],"compacting":[]}}`
	if got := string(svc.localSnapshot()); got != want {
		t.Fatalf("local = %s, want %s", got, want)
	}
	if got := string(svc.shownSnapshot(svc.withLiveRooms([]byte(empty)))); got != want {
		t.Fatalf("bridged = %s, want %s", got, want)
	}

	// Beside a turn, once, and with the rest of the frame kept.
	node := `{"type":"generating_snapshot","data":{"ids":["t1","room1"],"compacting":["t2"],"subagents":["t3"]}}`
	if got := string(svc.shownSnapshot(svc.withLiveRooms([]byte(node)))); got != node {
		t.Fatalf("named twice = %s, want %s", got, node)
	}
	node = `{"type":"generating_snapshot","data":{"ids":["t1"],"compacting":["t2"],"subagents":["t3"]}}`
	want = `{"type":"generating_snapshot","data":{"ids":["t1","room1"],"compacting":["t2"],"subagents":["t3"]}}`
	if got := string(svc.shownSnapshot(svc.withLiveRooms([]byte(node)))); got != want {
		t.Fatalf("beside a turn = %s, want %s", got, want)
	}

	// Any other frame passes.
	other := `{"type":"message_added","data":{"ids":[]}}`
	if got := string(svc.withLiveRooms([]byte(other))); got != other {
		t.Fatalf("other frame = %s", got)
	}
}
