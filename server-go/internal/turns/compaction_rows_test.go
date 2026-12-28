package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/store"
)

// rowsHistory is n earlier turns and the user's new message, as rows on the
// active path, as UI messages and as what the request sends. Every request
// carries more than its row does: placed is put in front of each user text
// (saved memory and context are, turncontexts.go).
func rowsHistory(t *testing.T, n int, placed string) (*sql.DB, []any, []ai.ModelMessage) {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "rows.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	if _, err := db.Exec(`
		CREATE TABLE chat_threads (id TEXT PRIMARY KEY, title TEXT, metadata TEXT, updated_at TEXT);
		CREATE TABLE chat_messages (
			id TEXT PRIMARY KEY, thread_id TEXT, parent_id TEXT, slot_id TEXT, depth INTEGER,
			parent_tool_call_id TEXT, message TEXT, timestamp TEXT, metadata TEXT, created_at TEXT, updated_at TEXT
		);`); err != nil {
		t.Fatal(err)
	}
	var path []string
	var ui []any
	var model []ai.ModelMessage
	add := func(id, role, text, sent string) {
		msg := fmt.Sprintf(`{"id":%q,"role":%q,"parts":[{"type":"text","text":%q}]}`, id, role, text)
		at := fmt.Sprintf("2026-12-27T00:%02d:00.000Z", len(path))
		if _, err := db.Exec(`INSERT INTO chat_messages (id, thread_id, slot_id, depth, message, timestamp, metadata, created_at, updated_at) VALUES (?,?,?,?,?,?,?,?,?)`,
			"th--"+id, "th", "th--"+id, len(path), msg, at, `{}`, at, at); err != nil {
			t.Fatal(err)
		}
		path = append(path, "th--"+id)
		if sent == "" {
			return // the live bubble
		}
		v, err := jsonx.Parse([]byte(msg))
		if err != nil {
			t.Fatal(err)
		}
		ui = append(ui, v)
		model = append(model, ai.ModelMessage{Role: role, Parts: []ai.ModelPart{{Type: "text", Text: sent}}})
	}
	for i := range n {
		ask := fmt.Sprintf("Ask %d. %s", i, strings.Repeat("question ", 250))
		answer := fmt.Sprintf("Answer %d. %s", i, strings.Repeat("analysis ", 250))
		add(fmt.Sprintf("u%d", i), "user", ask, placed+ask)
		add(fmt.Sprintf("a%d", i), "assistant", answer, answer)
	}
	now := fmt.Sprintf("Ask %d. Fix the parser.", n)
	add(fmt.Sprintf("u%d", n), "user", now, now)
	add("live", "assistant", "Working on it.", "")
	meta, _ := json.Marshal(map[string]any{"activePath": path})
	if _, err := db.Exec(`INSERT INTO chat_threads (id, title, metadata, updated_at) VALUES ('th', 'T', ?, '2026-12-27T00:59:00.000Z')`, string(meta)); err != nil {
		t.Fatal(err)
	}
	return db, ui, model
}

// TestCompactionMarksWhatTheRequestLeftOut: the rows marked compacted are the
// ones the request no longer carries. They were chosen by a second split,
// priced over the rows alone, which kept far more than the request did: the
// next turn began with that history again and was compacted again, every
// turn (Discord: krin).
func TestCompactionMarksWhatTheRequestLeftOut(t *testing.T) {
	for _, tc := range []struct {
		name  string
		turns int
	}{
		{"more rows kept than sent", 12},
		{"every row would fit", 4},
	} {
		t.Run(tc.name, func(t *testing.T) {
			db, ui, model := rowsHistory(t, tc.turns, strings.Repeat("remembered ", 9_000))
			raw, _ := json.Marshal(model)
			tt, b, _, _ := nodeLessCompactTurn(t, func(p *nodebridge.TurnPrepareResponse) {
				p.ModelMessages = raw
				p.UIMessagesForCompaction = jsonx.Marshal(ui)
			})
			tt.storageID = "th--live"
			tt.r.DB = func() *sql.DB { return db }
			marked := map[string]bool{}
			saves := 0
			tt.r.PersistCompaction = func(_ context.Context, _ *sql.DB, body []byte) ([]string, error) {
				saves++
				var got struct {
					Marks []struct {
						ID string `json:"id"`
					} `json:"marks"`
				}
				if err := json.Unmarshal(body, &got); err != nil {
					return nil, err
				}
				for _, m := range got.Marks {
					marked[m.ID] = true
				}
				return nil, nil
			}
			c := tt.newCompaction(nil, nil)
			c.startCall()
			step := append(append([]ai.ModelMessage(nil), model...),
				ai.ModelMessage{Role: "assistant", Parts: []ai.ModelPart{{Type: "text", Text: "Reading the parser."}}},
				ai.ModelMessage{Role: "user", Parts: []ai.ModelPart{{Type: "text", Text: "Tool result: ok"}}})
			out, _ := c.step(tt.ctx, overWindowStep(1), step, []string{"Bash", "Grep"}, func() {})
			if out == nil || b.compacts != 0 {
				t.Fatalf("the step was not compacted in Go (Node calls %d)", b.compacts)
			}
			if c.liveCompaction() != nil {
				t.Fatal("this compaction is saved at once, not at the turn's end")
			}
			if saves != 1 {
				t.Fatalf("the compaction was saved %d times, want once", saves)
			}
			sent := ""
			for _, m := range out {
				for _, p := range m.Parts {
					sent += p.Text + "\n"
				}
			}
			left := 0
			for i := range tc.turns {
				kept := strings.Contains(sent, fmt.Sprintf("Answer %d. ", i))
				if !kept {
					left++
				}
				for _, id := range []string{fmt.Sprintf("th--u%d", i), fmt.Sprintf("th--a%d", i)} {
					if marked[id] == kept {
						t.Errorf("%s: marked %v, still in the request %v", id, marked[id], kept)
					}
				}
			}
			if left == 0 || left == tc.turns {
				t.Fatalf("%d of %d turns left out: the case needs a split between them", left, tc.turns)
			}
			if marked[fmt.Sprintf("th--u%d", tc.turns)] || marked["th--live"] {
				t.Error("the running turn's own rows are marked")
			}
		})
	}
}
