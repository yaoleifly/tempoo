package threadshttp

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// The person's own message in a routine's run lists it from then on, and
// brings an archived one back (X: @bxgz233).
func TestFollowUpPatch(t *testing.T) {
	for _, c := range []struct{ meta, want string }{
		{`{"isCron":true,"cronFor":"home"}`, `{"cronFollowUp":true}`},
		{`{"isCron":true,"cronFollowUp":true}`, ""},
		{`{"isCron":true,"cronFollowUp":true,"gtdStatus":"archived"}`, `{"gtdStatus":"inbox","archivedFrom":null}`},
		{`{"isCron":true,"gtdStatus":"done"}`, `{"gtdStatus":"inbox","cronFollowUp":true}`},
		{`{"isCron":false}`, ""},
		{`{"cronFor":"home"}`, ""},
		{`[]`, ""},
	} {
		meta, err := jsonx.Parse([]byte(c.meta))
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if p := followUpPatch(meta, revivePatch(meta)); p != nil {
			got = string(jsonx.Marshal(p))
		}
		if got != c.want {
			t.Errorf("%s: %s, want %s", c.meta, got, c.want)
		}
	}
}

// ReviveOnSend: only a message written by hand lists the run.
func TestFollowUpIsListed(t *testing.T) {
	db, reg, _ := setup(t)
	thread(t, db, "home", "Trip notes", `{}`)
	thread(t, db, "run", "Daily check", `{"isCron":true,"cronFor":"home"}`)
	listed := func() int { return len(routetest.Want(t, reg, "GET", "/api/threads", "", 200).([]any)) }
	s := &Service{DB: func() *sql.DB { return db }, ThreadSync: func(context.Context, string, any) error { return nil },
		PersistImages: func(m []byte) ([]byte, bool) { return m, true },
		Reindex:       func(context.Context, *sql.DB, string) (bool, error) { return true, nil }}
	if !s.ReviveOnSend(context.Background(), "run", false) || listed() != 1 {
		t.Fatalf("a routine's own prompt: %d chats listed, want 1", listed())
	}
	if !s.ReviveOnSend(context.Background(), "run", true) || listed() != 2 {
		t.Fatalf("a message by hand: %d chats listed, want 2", listed())
	}
	thread(t, db, "live", "Daily check", `{"isCron":true,"cronFor":"home","activePath":["p"]}`)
	message(t, db, "p", "live", "", "2026-01-01T00:00:01.000Z", "2026-01-01T00:00:01.000Z")
	steer := func(meta string) {
		t.Helper()
		time.Sleep(2 * time.Millisecond) // the row is named after its millisecond
		if _, _, _, why := s.SaveSteerUser(context.Background(), "live", json.RawMessage(`{"role":"user","parts":[{"type":"text","text":"and tomorrow?"}]}`),
			json.RawMessage(meta), func(context.Context, string, any) error { return nil }, nil); why != "" {
			t.Fatal(why)
		}
	}
	if steer(`{"automated":true}`); listed() != 2 {
		t.Fatalf("steered by a machine: %d chats listed, want 2", listed())
	}
	if steer(`{}`); listed() != 3 {
		t.Fatalf("steered by hand: %d chats listed, want 3", listed())
	}
}

func TestRevivePatch(t *testing.T) {
	obj := func(s string) any {
		v, err := jsonx.Parse([]byte(s))
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	for _, c := range []struct {
		meta any
		want string // "" = nil
	}{
		{nil, ""},
		{obj(`[]`), ""},
		{obj(`{"gtdStatus":"inbox"}`), ""},
		{obj(`{"gtdStatus":"archived"}`), `{"gtdStatus":"inbox","archivedFrom":null}`},
		{obj(`{"gtdStatus":"archived","archivedFrom":"next"}`), `{"gtdStatus":"next","archivedFrom":null}`},
		{obj(`{"gtdStatus":"archived","archivedFrom":"archived"}`), `{"gtdStatus":"inbox","archivedFrom":null}`},
		{obj(`{"gtdStatus":"archived","archivedFrom":""}`), `{"gtdStatus":"inbox","archivedFrom":null}`},
		{obj(`{"gtdStatus":"archived","archivedFrom":7}`), `{"gtdStatus":"inbox","archivedFrom":null}`},
		{obj(`{"gtdStatus":"archived","archivedFrom":"done"}`), `{"gtdStatus":"inbox","archivedFrom":null}`},
		{obj(`{"gtdStatus":"done","labelIds":["x"]}`), `{"gtdStatus":"inbox"}`},
	} {
		p := revivePatch(c.meta)
		got := ""
		if p != nil {
			got = string(jsonx.Marshal(p))
		}
		if got != c.want {
			t.Errorf("%v: %s, want %s", c.meta, got, c.want)
		}
	}
}
