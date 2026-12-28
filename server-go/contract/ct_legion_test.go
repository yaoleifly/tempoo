//go:build contract

package contract

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// TestLegionCommanderKeepsItsOrders: an Alma chat that commands a squad has
// the task and the standing orders in its context at every turn, not only in
// its first message (postmortem 609). With CT_SLOW=1 it then waits for the
// real clock: a commander that ends its turn with nobody at work is told to
// carry on after three minutes.
func TestLegionCommanderKeepsItsOrders(t *testing.T) {
	c := newClient(t)
	llm := ctLLM(t)
	model := b6Provider(t, c, "moonshot", llm.URL+"/v1", "mock-ct-legion", nil)
	llm.SetDefault(mockllm.Reply{Text: "I will think about it."})
	op := ctDeploy(t, c, model)
	lead := strings.TrimPrefix(str(op["lead"]), "alma:")

	orders := func(r *mockllm.Request) bool {
		all := string(mustJSON(r.JSON))
		return strings.Contains(all, "legion-orders") && strings.Contains(all, "Nobody pushes to main")
	}
	if _, ok := llm.WaitFor(30*time.Second, func(r *mockllm.Request) bool {
		return r.Stream && strings.Contains(r.LastUserText(), "Ship the export") && orders(r)
	}); !ok {
		t.Fatalf("the first turn lacks the orders (%d requests)", len(llm.Requests()))
	}
	sock := wsDial(t, "/ws/threads")
	mark := sock.mark()
	sock.send(map[string]any{"type": "generate_response", "data": map[string]any{
		"threadId": lead, "model": model, "userMessage": map[string]any{"role": "user", "parts": []any{mcText("how is it going")}},
	}})
	turnEvents(t, sock, mark, lead)
	if _, ok := llm.WaitFor(30*time.Second, func(r *mockllm.Request) bool {
		return r.Stream && strings.Contains(r.LastUserText(), "how is it going") && orders(r)
	}); !ok {
		t.Fatal("a later turn lacks the orders")
	}

	if os.Getenv("CT_SLOW") == "" {
		return
	}
	start := time.Now()
	if _, ok := llm.WaitFor(5*time.Minute, func(r *mockllm.Request) bool {
		return r.Stream && strings.Contains(r.LastUserText(), "The operation stands still") && orders(r)
	}); !ok {
		t.Fatal("nobody woke the commander")
	}
	if d := time.Since(start); d < 2*time.Minute {
		t.Fatal("woken too early", d)
	} else {
		t.Log("woken after", d)
	}
}

// ctDeploy sends a squad of Alma chats out, with no briefing to confirm.
func ctDeploy(t *testing.T, c *ctClient, model string) map[string]any {
	t.Helper()
	ws := ctWorkspace(t, c, t.TempDir())
	squad := c.post("/api/legion/scaffold", map[string]any{"projectId": ws["id"], "template": "light"}).Want(201).Obj()
	sid := str(squad["id"])
	t.Cleanup(func() { c.post("/api/legion/squad/delete", map[string]any{"squad": sid}) })
	units, _ := c.get("/api/legion/roster").Want(200).Obj()["units"].([]any)
	for _, u := range units {
		c.post("/api/legion/unit/update", map[string]any{"unit": u.(map[string]any)["id"], "agent": "alma", "model": model}).Want(200)
	}
	c.post("/api/legion/squad/update", map[string]any{"squad": sid, "orders": map[string]any{"confirmBrief": false}}).Want(200)
	op := c.post("/api/legion/deploy", map[string]any{"squad": sid, "task": "Ship the export. Never touch the billing code."}).Want(201).Obj()
	op, _ = op["op"].(map[string]any)
	t.Cleanup(func() { c.post("/api/legion/debrief", map[string]any{"op": op["id"], "end": "test over"}) })
	return op
}

// TestLegionStopInTheCommandersChat: the Stop of the commander's own chat
// ends its members' turns too, nobody is woken by what they had to report,
// and Resume sends the commander on (postmortem 697).
func TestLegionStopInTheCommandersChat(t *testing.T) {
	if ctServer() != "go" {
		t.Skip("the old Node twin has no stop")
	}
	c := newClient(t)
	llm := ctLLM(t)
	model := b6Provider(t, c, "moonshot", llm.URL+"/v1", "mock-ct-legion-stop", nil)
	llm.SetDefault(mockllm.Reply{Text: "Carrying on."})
	held := mockllm.Reply{Text: "Working on it", Hold: true}
	llm.On(func(r *mockllm.Request) bool {
		return r.Stream && strings.Contains(r.LastUserText(), "Ship the export")
	}, held)
	llm.On(func(r *mockllm.Request) bool {
		return r.Stream && strings.Contains(r.LastUserText(), "Write the CSV writer")
	}, held)
	op := ctDeploy(t, c, model)
	lead := strings.TrimPrefix(str(op["lead"]), "alma:")
	running := func(text string) {
		t.Helper()
		if _, ok := llm.WaitFor(30*time.Second, func(r *mockllm.Request) bool { return r.Stream && strings.Contains(r.LastUserText(), text) }); !ok {
			t.Fatalf("no turn with %q (%d requests)", text, len(llm.Requests()))
		}
	}
	running("Ship the export")
	view := func() map[string]any {
		o, _ := c.get("/api/legion/op?op=" + str(op["id"])).Want(200).Obj()["op"].(map[string]any)
		return o
	}
	var callsign string
	for _, m := range view()["members"].([]any) {
		if m := m.(map[string]any); m["role"] != "cmd" {
			callsign = str(m["callsign"])
		}
	}
	c.post("/api/legion/spawn", map[string]any{"op": op["id"], "self": op["lead"], "callsign": callsign, "text": "Write the CSV writer"}).Want(201)
	running("Write the CSV writer")

	sock := wsDial(t, "/ws/threads")
	sock.send(map[string]any{"type": "stop_generation", "data": map[string]any{"threadId": lead}})
	if !llm.WaitAborts(30*time.Second, 2) {
		t.Fatalf("%d of the two turns ended", llm.Aborts())
	}
	eventually(t, 15*time.Second, "the operation stopped", func() bool { o := view(); return o["paused"] == true && o["pausedWhy"] == "stop" })
	n := len(llm.Requests())
	time.Sleep(6 * time.Second)
	for _, r := range llm.Requests()[n:] {
		if r.Stream {
			t.Fatalf("a turn started after the stop: %q", r.LastUserText())
		}
	}
	c.post("/api/legion/spawn", map[string]any{"op": op["id"], "self": op["lead"], "callsign": callsign, "text": "More"}).Want(409)

	c.post("/api/legion/pause", map[string]any{"op": op["id"], "paused": false}).Want(200)
	if _, ok := llm.WaitFor(30*time.Second, func(r *mockllm.Request) bool {
		return r.Stream && strings.Contains(r.LastUserText(), "Stopped in the middle")
	}); !ok {
		t.Fatal("Resume did not send the commander on")
	}
}
