package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"testing"

	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// A turn stopped (or superseded by a resend with another model) during its
// pre-send compaction must not write its model back over the turn that
// replaced it (X: Xezn_w). Node's markGenerating has the same guard
// (turnMayMarkGenerating).
func TestPresendGeneratingSkipsAStoppedTurn(t *testing.T) {
	db := routetest.DB(t, `CREATE TABLE chat_threads (id TEXT PRIMARY KEY, is_generating INTEGER NOT NULL DEFAULT 0, model TEXT, updated_at TEXT);`)
	if _, err := db.Exec(`INSERT INTO chat_threads (id, is_generating, model) VALUES ('th1', 1, 'p:new-model')`); err != nil {
		t.Fatal(err)
	}
	r := &Runner{DB: func() *sql.DB { return db }, Threads: &fakeThreads{}}
	read := func() string {
		var m string
		if err := db.QueryRow(`SELECT model FROM chat_threads WHERE id = 'th1'`).Scan(&m); err != nil {
			t.Fatal(err)
		}
		return m
	}

	old := &turn{r: r, p: &nodebridge.TurnPrepareResponse{TurnID: "old", ThreadID: "th1"}, cancel: func() {}}
	old.abort()
	if err := old.presendGenerating(context.Background(), "p:old-model"); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != "p:new-model" {
		t.Fatalf("a stopped turn wrote its model back: %q", got)
	}

	live := &turn{r: r, p: &nodebridge.TurnPrepareResponse{TurnID: "live", ThreadID: "th1"}, cancel: func() {}}
	if err := live.presendGenerating(context.Background(), "p:live-model"); err != nil {
		t.Fatal(err)
	}
	if got := read(); got != "p:live-model" {
		t.Fatalf("a live turn's model = %q", got)
	}
}

type generatingThreads struct {
	*fakeThreads
	last string
}

func (g *generatingThreads) Broadcast(_ context.Context, typ string, data any, _ []string) error {
	if typ == "thread_generating" {
		b, _ := json.Marshal(data)
		g.last = string(b)
	}
	return nil
}

// A turn that went over to a backup model (chat.fallbackModels) leaves the
// thread on the model its person chose, and says the event's is this turn's
// only, as Node's ephemeralModel turns do.
func TestPresendGeneratingOnABackupKeepsTheThreadsModel(t *testing.T) {
	db := routetest.DB(t, `CREATE TABLE chat_threads (id TEXT PRIMARY KEY, is_generating INTEGER NOT NULL DEFAULT 0, model TEXT, updated_at TEXT);`)
	if _, err := db.Exec(`INSERT INTO chat_threads (id, is_generating, model, updated_at) VALUES ('th1', 0, 'p:chosen', 'old')`); err != nil {
		t.Fatal(err)
	}
	th := &generatingThreads{fakeThreads: &fakeThreads{}}
	r := &Runner{DB: func() *sql.DB { return db }, Threads: th}
	for _, c := range []struct{ backup, model, want, ev string }{
		{"stand-in", "p:other", "p:chosen", `{"id":"th1","isGenerating":true,"model":"p:other","ephemeralModel":true}`},
		{"p:backup", "p:backup", "p:chosen", `{"id":"th1","isGenerating":true,"model":"p:backup","ephemeralModel":true}`},
		{"", "p:next", "p:next", `{"id":"th1","isGenerating":true,"model":"p:next"}`},
	} {
		tn := &turn{r: r, p: &nodebridge.TurnPrepareResponse{TurnID: "t", ThreadID: "th1"}, cancel: func() {}}
		if c.backup == "stand-in" { // Go picked it because the chat's own cannot answer
			tn.p.GoEntered = &nodebridge.TurnEnteredFacts{Model: c.model, StandIn: true}
		} else if c.backup != "" {
			tn.p.Retry = &nodebridge.TurnRetryState{Model: c.backup}
		}
		if err := tn.presendGenerating(context.Background(), c.model); err != nil {
			t.Fatal(err)
		}
		var on int
		var model, at string
		if err := db.QueryRow(`SELECT is_generating, model, updated_at FROM chat_threads WHERE id = 'th1'`).Scan(&on, &model, &at); err != nil {
			t.Fatal(err)
		}
		if on != 1 || model != c.want || at == "old" {
			t.Fatalf("backup %q: generating %d, model %q, updated %q", c.backup, on, model, at)
		}
		if th.last != c.ev {
			t.Fatalf("backup %q: event %s", c.backup, th.last)
		}
	}
}
