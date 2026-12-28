package bots

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/router"
)

func roomRouteCaller(t *testing.T, orch *Orchestrator) func(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	r := router.New("")
	Register(r, RoutesDeps{Orchestrator: orch})
	return func(method, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		var raw []byte
		if body != nil {
			if err := json.NewEncoder(&buf).Encode(body); err != nil {
				t.Fatal(err)
			}
			raw = buf.Bytes()
		}
		req := httptest.NewRequest(method, path, bytes.NewReader(raw))
		req.Header.Set("Content-Type", "application/json")
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		rt := r.Lookup(req)
		if rt == nil {
			t.Fatalf("route not found: %s %s", method, path)
		}
		if err := rt.Handler(rec, req, raw, false); err != nil {
			t.Fatalf("handler error on %s %s: %v", method, path, err)
		}
		return rec
	}
}

// A bot calling POST /api/rooms/:id/pause with its turn token pauses the room
// and stops every other thinking member, while keeping its own current turn
// alive so its question or final proposal reaches the room (GitHub: #310).
func TestRoomBotPauseKeepsCallerTurnAndStopsTeammates(t *testing.T) {
	g := newGroupFixture(t)
	doReq := roomRouteCaller(t, g.orch)

	var (
		mu             sync.Mutex
		desEntered     = make(chan StartBotTurnOpts, 1)
		teammateReady  = make(chan string, 2)
		teammateStop   = make(chan string, 2)
		desAllowFinish = make(chan struct{})
		desStopped     bool
	)

	g.host.mu.Lock()
	g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		if opts.BotID == g.des.ID {
			desEntered <- opts
			select {
			case <-stop:
				mu.Lock()
				desStopped = true
				mu.Unlock()
				return "", "stopped"
			case <-desAllowFinish:
				return "Proposal is ready — owner, please pick option A or B.", ""
			}
		}
		teammateReady <- opts.BotID
		<-stop
		teammateStop <- opts.BotID
		return "", "stopped"
	}
	g.host.mu.Unlock()

	g.owner(t, "Everyone, put together a proposal and check with me before shipping.")

	// Wait for the caller bot and both teammates to be actively thinking.
	var desOpts StartBotTurnOpts
	select {
	case desOpts = <-desEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("designer did not start its turn")
	}
	for i := 0; i < 2; i++ {
		select {
		case <-teammateReady:
		case <-time.After(3 * time.Second):
			t.Fatalf("only %d teammate(s) started thinking", i)
		}
	}

	tok := g.orch.Tokens.Issue(TurnTokenIdentity{
		BotID:        g.des.ID,
		ThreadID:     desOpts.ThreadID,
		RoomThreadID: g.room.ThreadID,
	})
	rec := doReq("POST", "/api/rooms/"+g.room.ThreadID+"/pause", map[string]any{"reason": "Need owner sign-off"}, map[string]string{
		"X-Alma-Turn-Token": tok,
	})
	if rec.Code != 200 {
		t.Fatalf("POST pause: %d %s", rec.Code, rec.Body.String())
	}

	// Both teammates must be stopped immediately.
	stoppedPeers := map[string]bool{}
	for i := 0; i < 2; i++ {
		select {
		case id := <-teammateStop:
			stoppedPeers[id] = true
		case <-time.After(3 * time.Second):
			t.Fatalf("expected 2 teammates to stop after pause, got %v", stoppedPeers)
		}
	}

	// The calling bot's own turn must still be alive so it can finish and post.
	close(desAllowFinish)
	waitForCondition(t, 3*time.Second, func() bool { return len(g.posts()) >= 1 })
	if !roomsIdle(g.orch, 3*time.Second) {
		t.Fatal("room did not settle to idle after caller posted its closing reply")
	}

	mu.Lock()
	wasStopped := desStopped
	mu.Unlock()
	if wasStopped {
		t.Fatal("caller bot turn was cancelled by its own room pause")
	}

	posts := g.posts()
	if len(posts) != 1 || posts[0].botID != g.des.ID || posts[0].text != "Proposal is ready — owner, please pick option A or B." {
		t.Fatalf("unexpected room posts after caller pause: %+v", posts)
	}
	room, err := g.orch.GetRoom(g.ctx, g.room.ThreadID)
	if err != nil || room == nil || !room.Paused || room.PauseReason == nil || *room.PauseReason != "Need owner sign-off" {
		t.Fatalf("room should stay paused with reason, got %+v err=%v", room, err)
	}
	// No additional turns should have been woken by the caller's closing post.
	if got := len(g.started()); got != 3 {
		t.Fatalf("expected exactly 3 turns total (no post-pause wakeups), got %d (%v)", got, g.started())
	}
	if gen := g.orch.GeneratingRooms(); len(gen) != 0 {
		t.Fatalf("expected no generating rooms after pause turn finished, got %v", gen)
	}
}

// Even if a teammate posted to the room while the caller bot was thinking,
// calling alma room pause lets the caller deliver its closing escalation to
// the room rather than being HELD and dropped because the room is now paused.
func TestRoomBotPausePostsEvenWhenTeammatePostedEarlier(t *testing.T) {
	g := newGroupFixture(t)
	doReq := roomRouteCaller(t, g.orch)

	desEntered := make(chan StartBotTurnOpts, 1)
	desFinish := make(chan struct{})

	g.host.mu.Lock()
	g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		switch opts.BotID {
		case g.dev.ID:
			return "Backend draft is ready.", ""
		case g.des.ID:
			desEntered <- opts
			select {
			case <-stop:
				return "", "stopped"
			case <-desFinish:
				return "Pausing for owner approval on the combined plan.", ""
			}
		default:
			<-stop
			return "", "stopped"
		}
	}
	g.host.mu.Unlock()

	g.owner(t, "Draft the plan and pause when you need my call.")

	var desOpts StartBotTurnOpts
	select {
	case desOpts = <-desEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("designer did not start its turn")
	}
	// Wait until dev's post lands in the room, making designer's view older.
	waitForCondition(t, 3*time.Second, func() bool {
		for _, p := range g.posts() {
			if p.botID == g.dev.ID {
				return true
			}
		}
		return false
	})

	tok := g.orch.Tokens.Issue(TurnTokenIdentity{
		BotID:        g.des.ID,
		ThreadID:     desOpts.ThreadID,
		RoomThreadID: g.room.ThreadID,
	})
	rec := doReq("POST", "/api/rooms/"+g.room.ThreadID+"/pause", map[string]any{"reason": "Owner review needed"}, map[string]string{
		"X-Alma-Turn-Token": tok,
	})
	if rec.Code != 200 {
		t.Fatalf("POST pause: %d %s", rec.Code, rec.Body.String())
	}

	close(desFinish)
	waitForCondition(t, 3*time.Second, func() bool {
		for _, p := range g.posts() {
			if p.botID == g.des.ID {
				return true
			}
		}
		return false
	})
	if !roomsIdle(g.orch, 3*time.Second) {
		t.Fatal("room did not settle to idle")
	}
	room, _ := g.orch.GetRoom(g.ctx, g.room.ThreadID)
	if room == nil || !room.Paused {
		t.Fatalf("room should remain paused, got %+v", room)
	}
}

// A pause initiated by the user (no turn token) or from an unrelated/invalid
// token stops every thinking member immediately, as before.
func TestRoomPauseWithoutInRoomTokenStopsAllBots(t *testing.T) {
	cases := []struct {
		name  string
		token func(g *groupFixture, desOpts StartBotTurnOpts) string
	}{
		{
			name:  "user pause (no token)",
			token: func(*groupFixture, StartBotTurnOpts) string { return "" },
		},
		{
			name:  "forged token",
			token: func(*groupFixture, StartBotTurnOpts) string { return "not-a-valid-token" },
		},
		{
			name: "token from another room",
			token: func(g *groupFixture, desOpts StartBotTurnOpts) string {
				return g.orch.Tokens.Issue(TurnTokenIdentity{
					BotID:        g.des.ID,
					ThreadID:     "other-lane",
					RoomThreadID: "other-room",
				})
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			g := newGroupFixture(t)
			doReq := roomRouteCaller(t, g.orch)

			entered := make(chan StartBotTurnOpts, 3)
			stopped := make(chan string, 3)
			g.host.mu.Lock()
			g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
				entered <- opts
				<-stop
				stopped <- opts.BotID
				return "", "stopped"
			}
			g.host.mu.Unlock()

			g.owner(t, "Everyone think about this.")
			var desOpts StartBotTurnOpts
			for i := 0; i < 3; i++ {
				select {
				case o := <-entered:
					if o.BotID == g.des.ID {
						desOpts = o
					}
				case <-time.After(3 * time.Second):
					t.Fatalf("only %d bots started thinking", i)
				}
			}

			headers := map[string]string{}
			if tok := tc.token(g, desOpts); tok != "" {
				headers["X-Alma-Turn-Token"] = tok
			}
			rec := doReq("POST", "/api/rooms/"+g.room.ThreadID+"/pause", map[string]any{"reason": "hold on"}, headers)
			if rec.Code != 200 {
				t.Fatalf("POST pause: %d %s", rec.Code, rec.Body.String())
			}

			for i := 0; i < 3; i++ {
				select {
				case <-stopped:
				case <-time.After(3 * time.Second):
					t.Fatalf("only %d/3 bots stopped on %s", i, tc.name)
				}
			}
			if !roomsIdle(g.orch, 3*time.Second) {
				t.Fatal("room not idle after pause")
			}
			if posts := g.posts(); len(posts) != 0 {
				t.Fatalf("expected no posts after full pause, got %+v", posts)
			}
		})
	}
}

// PUT /api/rooms/:id with paused=true from an in-room bot token also keeps
// the caller's active turn alive while cancelling teammates.
func TestRoomPutPauseByCallerBotPreservesTurn(t *testing.T) {
	g := newGroupFixture(t)
	doReq := roomRouteCaller(t, g.orch)

	desEntered := make(chan StartBotTurnOpts, 1)
	teammateReady := make(chan string, 2)
	teammateStop := make(chan string, 2)
	desFinish := make(chan struct{})

	g.host.mu.Lock()
	g.host.turnFn = func(opts StartBotTurnOpts, stop <-chan struct{}) (string, string) {
		if opts.BotID == g.des.ID {
			desEntered <- opts
			select {
			case <-stop:
				return "", "stopped"
			case <-desFinish:
				return "Paused via PUT — ready for your review.", ""
			}
		}
		teammateReady <- opts.BotID
		<-stop
		teammateStop <- opts.BotID
		return "", "stopped"
	}
	g.host.mu.Unlock()

	g.owner(t, "Review and pause.")
	var desOpts StartBotTurnOpts
	select {
	case desOpts = <-desEntered:
	case <-time.After(3 * time.Second):
		t.Fatal("designer did not start")
	}
	for i := 0; i < 2; i++ {
		select {
		case <-teammateReady:
		case <-time.After(3 * time.Second):
			t.Fatalf("only %d teammate(s) started", i)
		}
	}

	tok := g.orch.Tokens.Issue(TurnTokenIdentity{
		BotID:        g.des.ID,
		ThreadID:     desOpts.ThreadID,
		RoomThreadID: g.room.ThreadID,
	})
	rec := doReq("PUT", "/api/rooms/"+g.room.ThreadID, map[string]any{"paused": true, "pauseReason": "Ready for review"}, map[string]string{
		"X-Alma-Turn-Token": tok,
	})
	if rec.Code != 200 {
		t.Fatalf("PUT room pause: %d %s", rec.Code, rec.Body.String())
	}
	for i := 0; i < 2; i++ {
		select {
		case <-teammateStop:
		case <-time.After(3 * time.Second):
			t.Fatalf("only %d/2 teammates stopped", i)
		}
	}

	close(desFinish)
	waitForCondition(t, 3*time.Second, func() bool { return len(g.posts()) >= 1 })
	if !roomsIdle(g.orch, 3*time.Second) {
		t.Fatal("room not idle")
	}
	posts := g.posts()
	if len(posts) != 1 || posts[0].botID != g.des.ID {
		t.Fatalf("unexpected posts: %+v", posts)
	}
}
