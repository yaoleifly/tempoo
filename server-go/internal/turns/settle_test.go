package turns

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/routetest"
)

type fakeStarter struct {
	mu     sync.Mutex
	busy   bool
	claims int
	sent   [][]byte
}

func (f *fakeStarter) ClaimIdle(string) (string, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.busy {
		return "", false
	}
	f.claims++
	return "c1", true
}

func (f *fakeStarter) SendClaimed(_, claim, client string, frame []byte) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if claim != "c1" || client != settleClientID {
		return false
	}
	f.sent = append(f.sent, frame)
	return true
}

type settleFixture struct {
	tr      *turn
	db      *sql.DB
	starter *fakeStarter
	mu      sync.Mutex
	entry   [2]string // owner, turn id; "" owner = no entry
	steers  []string
}

func newSettleFixture(t *testing.T, generating int) *settleFixture {
	t.Helper()
	db := routetest.DB(t, `CREATE TABLE chat_threads (id TEXT PRIMARY KEY, is_generating INTEGER NOT NULL DEFAULT 0, updated_at TEXT);`)
	if _, err := db.Exec(`INSERT INTO chat_threads (id, is_generating) VALUES ('th1', ?)`, generating); err != nil {
		t.Fatal(err)
	}
	f := &settleFixture{db: db, starter: &fakeStarter{}}
	r := &Runner{DB: func() *sql.DB { return db }, Threads: &fakeThreads{}, Starter: f.starter}
	r.GenEntry = func(string) (string, string, bool) {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.entry[0], f.entry[1], f.entry[0] != ""
	}
	r.SteerQueue = func(string) []string { return f.steers }
	f.tr = &turn{r: r, p: &nodebridge.TurnPrepareResponse{TurnID: "turn1", ThreadID: "th1"}}
	return f
}

func TestSettleLateSteerFollowUp(t *testing.T) {
	t.Setenv("ALMA_NODE_TURN_SETTLE", "")
	t.Setenv("ALMA_NODE_TURN_FINISH", "")
	f := newSettleFixture(t, 0)
	f.steers = []string{"s1"}
	s := f.tr.settle(context.Background())
	if s == nil || !s.FollowUp || s.Aborted || s.TakenOver || s.SafetyNet || len(s.Steers) != 1 {
		t.Fatalf("settle %+v", s)
	}
	// No claim before Node agrees.
	if f.starter.claims != 0 {
		t.Fatalf("claimed before Node's answer")
	}
	f.tr.settled(s, &nodebridge.TurnEndStateResponse{OK: true, Settled: "go", FollowUpModel: "p:m"})
	if len(f.starter.sent) != 1 {
		t.Fatalf("follow-ups sent: %d", len(f.starter.sent))
	}
	var frame struct {
		Type string         `json:"type"`
		Data map[string]any `json:"data"`
	}
	if err := json.Unmarshal(f.starter.sent[0], &frame); err != nil {
		t.Fatal(err)
	}
	if frame.Type != "generate_response" || frame.Data["threadId"] != "th1" || frame.Data["model"] != "p:m" ||
		frame.Data["source"] != "steering-followup" || frame.Data["userMessage"] != nil || frame.Data["goSettle"] != true {
		t.Fatalf("frame %s", f.starter.sent[0])
	}
	// The turn ran on a model standing in for the chat's own: its follow-up
	// does too, and says so.
	f = newSettleFixture(t, 0)
	f.steers = []string{"s1"}
	f.tr.p.GoEntered = &nodebridge.TurnEnteredFacts{Model: "p:other", StandIn: true}
	s = f.tr.settle(context.Background())
	f.tr.settled(s, &nodebridge.TurnEndStateResponse{OK: true, Settled: "go", FollowUpModel: "p:other"})
	if len(f.starter.sent) != 1 || !strings.Contains(string(f.starter.sent[0]), `"model":"p:other","standInModel":true,`) {
		t.Fatalf("stand-in follow-up %s", f.starter.sent)
	}
}

func TestSettleNodeSettles(t *testing.T) {
	t.Setenv("ALMA_NODE_TURN_SETTLE", "")
	t.Setenv("ALMA_NODE_TURN_FINISH", "")
	f := newSettleFixture(t, 0)
	f.steers = []string{"s1"}
	s := f.tr.settle(context.Background())
	f.tr.settled(s, &nodebridge.TurnEndStateResponse{OK: true, Settled: "node", Reason: "reads differ"})
	f.tr.settled(s, nil)
	f.tr.settled(s, &nodebridge.TurnEndStateResponse{OK: true}) // an older Node
	if f.starter.claims != 0 || len(f.starter.sent) != 0 {
		t.Fatalf("Node settled, Go started a follow-up: %d claims, %d sent", f.starter.claims, len(f.starter.sent))
	}
}

func TestSettleBusyAtFollowUp(t *testing.T) {
	t.Setenv("ALMA_NODE_TURN_SETTLE", "")
	t.Setenv("ALMA_NODE_TURN_FINISH", "")
	f := newSettleFixture(t, 0)
	f.steers = []string{"s1"}
	s := f.tr.settle(context.Background())
	f.starter.busy = true
	f.tr.settled(s, &nodebridge.TurnEndStateResponse{OK: true, Settled: "go", FollowUpModel: "p:m"})
	if len(f.starter.sent) != 0 {
		t.Fatalf("a follow-up on a busy thread")
	}
}

func TestSettleAbortedOrTakenOver(t *testing.T) {
	t.Setenv("ALMA_NODE_TURN_SETTLE", "")
	t.Setenv("ALMA_NODE_TURN_FINISH", "")
	f := newSettleFixture(t, 1)
	f.steers = []string{"s1"}
	f.entry = [2]string{genreg.OwnerNode, ""}
	s := f.tr.settle(context.Background())
	if s == nil || !s.TakenOver || s.FollowUp || s.SafetyNet {
		t.Fatalf("taken over: %+v", s)
	}
	var gen int
	f.db.QueryRow(`SELECT is_generating FROM chat_threads WHERE id = 'th1'`).Scan(&gen)
	if gen != 1 {
		t.Fatalf("the safety net reset a thread another generation holds")
	}
	f.entry = [2]string{}
	f.tr.aborted = true
	s = f.tr.settle(context.Background())
	if s == nil || !s.Aborted || s.FollowUp || !s.SafetyNet {
		t.Fatalf("aborted: %+v", s)
	}
	f.db.QueryRow(`SELECT is_generating FROM chat_threads WHERE id = 'th1'`).Scan(&gen)
	if gen != 0 {
		t.Fatalf("the safety net left the thread generating")
	}
}

func TestSettleWaitsForNodeDelete(t *testing.T) {
	t.Setenv("ALMA_NODE_TURN_SETTLE", "")
	t.Setenv("ALMA_NODE_TURN_FINISH", "")
	f := newSettleFixture(t, 0)
	f.entry = [2]string{genreg.OwnerGo, "turn1"}
	go func() {
		time.Sleep(50 * time.Millisecond)
		f.mu.Lock()
		f.entry = [2]string{}
		f.mu.Unlock()
	}()
	if s := f.tr.settle(context.Background()); s == nil || s.TakenOver {
		t.Fatalf("after Node's delete: %+v", s)
	}
	old := settleWait
	settleWait = 30 * time.Millisecond
	t.Cleanup(func() { settleWait = old })
	f.entry = [2]string{genreg.OwnerGo, "turn1"}
	if s := f.tr.settle(context.Background()); s != nil {
		t.Fatalf("Node's delete never came, Go settled: %+v", s)
	}
}

func TestSettleSwitches(t *testing.T) {
	for _, env := range []string{"ALMA_NODE_TURN_SETTLE", "ALMA_NODE_TURN_FINISH"} {
		t.Run(env, func(t *testing.T) {
			t.Setenv("ALMA_NODE_TURN_SETTLE", "")
			t.Setenv("ALMA_NODE_TURN_FINISH", "")
			t.Setenv(env, "1")
			f := newSettleFixture(t, 0)
			if s := f.tr.settle(context.Background()); s != nil {
				t.Fatalf("%s=1: Go settled", env)
			}
		})
	}
}
