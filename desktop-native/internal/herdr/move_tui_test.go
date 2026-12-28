package herdr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Move to herdr TUI (Discord: xy): the chat's pane goes to the host's
// POST /api/herdr/move-to-tui, and its answer comes back as moved and
// stayed; an error is the host's own words.
func TestMoveToTui(t *testing.T) {
	var got []string
	answer := `{"moved":1,"skipped":[]}`
	status := 200
	mux := http.NewServeMux()
	mux.HandleFunc("/api/herdr/move-to-tui", func(w http.ResponseWriter, r *http.Request) {
		var b struct {
			PaneIDs []string `json:"pane_ids"`
		}
		_ = json.NewDecoder(r.Body).Decode(&b)
		got = b.PaneIDs
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = w.Write([]byte(answer))
	})
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	s := NewStore(BackendFor(LocalHostID, srv.URL, ""))
	ctx := context.Background()

	n, sk, err := s.MoveToTui(ctx, []string{"hc:p1"})
	if err != nil || n != 1 || len(sk) != 0 || len(got) != 1 || got[0] != "hc:p1" {
		t.Fatalf("moved %d, skipped %v, err %v, sent %v", n, sk, err, got)
	}

	answer = `{"moved":0,"skipped":[{"pane_id":"hc:p1","title":"fix","reason":"busy"}]}`
	n, sk, err = s.MoveToTui(ctx, []string{"hc:p1"})
	if err != nil || n != 0 || len(sk) != 1 || sk[0].Reason != "busy" {
		t.Fatalf("moved %d, skipped %+v, err %v", n, sk, err)
	}

	status, answer = 502, `{"error":{"code":"herdr_unavailable","message":"the herdr TUI is not running"}}`
	if _, _, err = s.MoveToTui(ctx, []string{"hc:p1"}); err == nil || !strings.Contains(err.Error(), "herdr TUI is not running") {
		t.Fatalf("err %v", err)
	}

	// An older Alma on the host has no such route.
	status, answer = 404, `not found`
	if _, _, err = s.MoveToTui(ctx, []string{"hc:p1"}); err == nil || !strings.Contains(err.Error(), "Update Alma") {
		t.Fatalf("err %v", err)
	}
}

// The menu item shows on a Herdr Core chat only while the herdr TUI runs
// beside it.
func TestCanMoveToTui(t *testing.T) {
	both := Snapshot{Workspaces: []Workspace{{ID: "hc:w1"}, {ID: "w2"}}}
	core := Snapshot{Workspaces: []Workspace{{ID: "hc:w1"}}}
	for _, c := range []struct {
		snap Snapshot
		pane string
		want bool
	}{
		{both, "hc:p1", true},
		{both, "p2", false},
		{core, "hc:p1", false},
		{both, "", false},
	} {
		if got := CanMoveToTui(State{Snapshot: c.snap}, c.pane); got != c.want {
			t.Errorf("CanMoveToTui(%v, %q) = %v, want %v", c.snap.Workspaces, c.pane, got, c.want)
		}
	}
	// Every chat left the herdr TUI, so it has no workspace, but it runs.
	if st := (State{Snapshot: core, Migration: Migration{Known: true, OnCore: 1}}); !CanMoveToTui(st, "hc:p1") || CanMoveToTui(st, "p2") {
		t.Error("an empty herdr TUI")
	}
}
