package server

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/threads"
)

// g179Start is a personalStart over fakes: busyFor answers busy that many
// times after the send.
type g179Start struct {
	p       personalStart
	frames  []string
	sent    bool
	busyNow bool
	busyFor int
	sleeps  int
	picked  string
	standIn bool
	pickOK  bool
}

func newG179Start(t *testing.T) *g179Start {
	db := routetest.DB(t, `CREATE TABLE x (a TEXT);`)
	g := &g179Start{sent: true, pickOK: true}
	clock := time.Unix(1_800_000_000, 0)
	g.p = personalStart{
		controls: func() bool { return true },
		db:       func() *sql.DB { return db },
		pick: func(_ context.Context, _ *sql.DB, _, preferred string) (string, bool, bool) {
			if g.picked != "" {
				return g.picked, g.standIn, g.pickOK
			}
			return preferred, false, g.pickOK
		},
		startTurn: func(_ string, frame []byte) (string, bool, bool) {
			g.frames = append(g.frames, string(frame))
			return "c1", g.sent, false
		},
		busy: func(string) bool {
			if len(g.frames) == 0 {
				return g.busyNow
			}
			if g.busyFor > 0 {
				g.busyFor--
				return true
			}
			return false
		},
		sleep: func(d time.Duration) { g.sleeps++; clock = clock.Add(d) },
		now:   func() time.Time { return clock },
	}
	return g
}

// G179: the personal agent's startTurn starts the generate_response
// generateChatResponse would get through StartTurn and returns when the
// turn is over.
func TestG179PersonalStartTurn(t *testing.T) {
	ctx := context.Background()
	g := newG179Start(t)
	g.busyFor = 3
	meta := jsonx.NewObject()
	meta.Set("personalRunId", "r1")
	ok, err := g.p.start(ctx, "t1", "openai:gpt", "do it", "dispatch", meta, "")
	if !ok || err != nil {
		t.Fatalf("start: %v %v", ok, err)
	}
	want := `{"type":"generate_response","data":{"threadId":"t1","model":"openai:gpt","userMessage":{"role":"user","parts":[{"type":"text","text":"do it"}]},"source":"dispatch","userMessageMetadata":{"personalRunId":"r1"}}}`
	if len(g.frames) != 1 || g.frames[0] != want {
		t.Fatalf("frames %v", g.frames)
	}
	if g.sleeps != 4 {
		t.Errorf("waited %d polls, want 4 (until the turn ended)", g.sleeps)
	}

	// Explicit reasoningEffort is forwarded in generate_response data.
	g = newG179Start(t)
	if ok, err := g.p.start(ctx, "t1", "openai:gpt", "deep", "dispatch", nil, "xhigh"); !ok || err != nil {
		t.Fatalf("start with effort: %v %v", ok, err)
	}
	if wantEffort := `{"type":"generate_response","data":{"threadId":"t1","model":"openai:gpt","userMessage":{"role":"user","parts":[{"type":"text","text":"deep"}]},"source":"dispatch","reasoningEffort":"xhigh"}}`; len(g.frames) != 1 || g.frames[0] != wantEffort {
		t.Errorf("effort frame = %s, want %s", g.frames, wantEffort)
	}

	// The picked model goes out; no metadata, no source: neither is sent.
	g = newG179Start(t)
	g.picked = "anthropic:claude"
	if ok, _ := g.p.start(ctx, "t1", "gone:model", "x", "", nil, ""); !ok {
		t.Fatal("not started")
	}
	if want := `{"type":"generate_response","data":{"threadId":"t1","model":"anthropic:claude","userMessage":{"role":"user","parts":[{"type":"text","text":"x"}]}}}`; g.frames[0] != want {
		t.Errorf("frame %s", g.frames[0])
	}

	// A model that stands in for the chat's own says so.
	g = newG179Start(t)
	g.picked, g.standIn = "anthropic:claude", true
	if ok, _ := g.p.start(ctx, "t1", "gone:model", "x", "", nil, ""); !ok {
		t.Fatal("not started")
	}
	if want := `{"type":"generate_response","data":{"threadId":"t1","model":"anthropic:claude","standInModel":true,"userMessage":{"role":"user","parts":[{"type":"text","text":"x"}]}}}`; g.frames[0] != want {
		t.Errorf("frame %s", g.frames[0])
	}

	// No pick (null): the given model, as `|| model`.
	g = newG179Start(t)
	g.picked, g.pickOK = "", true
	if ok, _ := g.p.start(ctx, "t1", "openai:gpt", "x", "routed", nil, ""); !ok || len(g.frames) != 1 {
		t.Fatal("not started with the given model")
	}

	// A cancelled caller stops waiting; the turn was still started.
	g = newG179Start(t)
	g.busyFor = 1 << 30
	cctx, cancel := context.WithCancel(ctx)
	g.p.sleep = func(time.Duration) { g.sleeps++; cancel() }
	if ok, err := g.p.start(cctx, "t1", "m", "x", "dispatch", nil, ""); !ok || err != nil || g.sleeps != 1 {
		t.Errorf("cancelled wait: %v %v %d", ok, err, g.sleeps)
	}
}

// G179: what Go leaves to Node's op (ok false, nothing started).
func TestG179PersonalStartTurnNode(t *testing.T) {
	ctx := context.Background()
	for name, set := range map[string]func(g *g179Start){
		"busy (Node steers)": func(g *g179Start) { g.busyNow = true },
		"no controls":        func(g *g179Start) { g.p.controls = func() bool { return false } },
		"no database":        func(g *g179Start) { g.p.db = func() *sql.DB { return nil } },
		"model pick":         func(g *g179Start) { g.pickOK = false },
		"not sent":           func(g *g179Start) { g.sent = false },
		"no model at all":    func(g *g179Start) { g.picked = "" },
	} {
		g := newG179Start(t)
		set(g)
		model := "m"
		if name == "no model at all" {
			model = ""
		}
		ok, err := g.p.start(ctx, "t1", model, "x", "dispatch", nil, "")
		if ok || httpx.DeferWhy(err) == "" { // G375: it says why
			t.Errorf("%s: %v %v", name, ok, err)
		}
		if name != "not sent" && len(g.frames) != 0 {
			t.Errorf("%s: sent %v", name, g.frames)
		}
	}
	if ok, _ := newG179Start(t).p.start(ctx, "", "m", "x", "dispatch", nil, ""); ok {
		t.Error("no thread: started")
	}
}

// G179: NodeHost.StartTurn takes Go's start, else asks Node; the kill
// switch leaves the hook unset.
func TestG179NodeHostStartTurn(t *testing.T) {
	var asked int
	h := &personal.NodeHost{Call: func(context.Context, any, bool) (any, error) {
		asked++
		return nil, nil
	}}
	goOK, goErr := true, error(nil)
	h.GoStartTurn = func(context.Context, string, string, string, string, *jsonx.Object, string) (bool, error) { return goOK, goErr }
	ctx := context.Background()
	if err := h.StartTurn(ctx, "t", "m", "x", "dispatch", nil, ""); err != nil || asked != 0 {
		t.Fatalf("Go start: %v, Node asked %d", err, asked)
	}
	goErr = errors.New("boom")
	if err := h.StartTurn(ctx, "t", "m", "x", "dispatch", nil, ""); err == nil || asked != 0 {
		t.Fatalf("Go start error: %v, Node asked %d", err, asked)
	}
	goOK, goErr = false, nil
	if err := h.StartTurn(ctx, "t", "m", "x", "dispatch", nil, ""); err != nil || asked != 1 {
		t.Fatalf("Node start: %v, Node asked %d", err, asked)
	}

	s := &Server{Threads: &threads.Service{}}
	h2 := &personal.NodeHost{}
	s.personalStartTurnGo(h2)
	if h2.GoStartTurn == nil {
		t.Error("hook not set")
	}
	t.Setenv(personalStartNodeKey, "1")
	h3 := &personal.NodeHost{}
	s.personalStartTurnGo(h3)
	if h3.GoStartTurn != nil {
		t.Error("kill switch: hook set")
	}
}
