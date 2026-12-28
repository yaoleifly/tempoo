package app

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type roomCreateRig struct {
	a    *App
	tt   *ui.Tester
	ch   chan func()
	mu   sync.Mutex
	seen []string // "METHOD path body"
	fail string   // this request is refused
}

func newRoomCreateRig(t *testing.T, dark bool) *roomCreateRig {
	t.Helper()
	fxWithLang(t, "en")
	t.Setenv("ALMA_NATIVE_PREFS", t.TempDir()+"/ui-prefs.json")
	r := &roomCreateRig{ch: make(chan func(), 256)}
	room := func(extra string) string {
		return `{"threadId":"rm1","title":"Launch","mode":"group","members":[
			{"botId":"b1","slug":"ava","name":"Ava","color":"#6b7280","description":"Writes the copy","enabled":true},
			{"botId":"b2","slug":"kit","name":"Kit","color":"#4b7f6b","enabled":true}` + extra + `]}`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, q *http.Request) {
		body, _ := io.ReadAll(q.Body)
		r.mu.Lock()
		if q.Method != http.MethodGet {
			r.seen = append(r.seen, q.Method+" "+q.URL.Path+" "+string(body))
		}
		fail := r.fail
		r.mu.Unlock()
		if fail == q.Method+" "+q.URL.Path {
			w.WriteHeader(500)
			w.Write([]byte(`{"error":"the server is busy"}`))
			return
		}
		switch q.Method + " " + q.URL.Path {
		case "POST /api/bots", "POST /api/bots/from-template":
			w.Write([]byte(`{"id":"b9","slug":"noa","name":"Noa","enabled":true}`))
		case "POST /api/rooms/rm1/members":
			w.Write([]byte(room(`,{"botId":"b9","slug":"noa","name":"Noa","enabled":true}`)))
		default:
			w.WriteHeader(404)
			w.Write([]byte(`{"error":"no"}`))
		}
	}))
	t.Cleanup(srv.Close)
	a := New()
	t.Cleanup(a.Close)
	r.a = a
	a.client = api.NewClient(srv.URL)
	a.post = func(fn func()) { r.ch <- fn }
	a.botsEnsureMaps()
	var rm api.BotRoom
	if err := json.Unmarshal([]byte(room("")), &rm); err != nil {
		t.Fatal(err)
	}
	own := "p1:sonnet"
	a.bots.rooms = []api.BotRoom{rm}
	a.bots.bots = []api.BotProfile{{ID: "b1", Slug: "ava", Name: "Ava", Model: &own, Enabled: true}, {ID: "b2", Slug: "kit", Name: "Kit", Enabled: true}}
	a.bots.templates = []api.BotTemplate{{ID: "designer", Name: "Designer"}, {ID: "writer", Name: "Writer"}}
	a.models = []api.Model{{ID: "p1:sonnet", Name: "Sonnet"}, {ID: "p1:mini", Name: "Mini"}, {ID: "p2:big", Name: "Big"}}
	a.defaultModel = "p1:mini"
	p := theme.Light()
	if dark {
		p = theme.Dark()
	}
	r.tt = ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Grow(1).Background(p.Background).Children(func() {
			a.botRoomBanner(c, p, &threadState{id: "rm1"})
		})
	}, 860, 560)
	r.tt.SetScale(2)
	r.tt.SetDark(dark)
	return r
}

func (r *roomCreateRig) frames(n int) {
	for i := 0; i < n; i++ {
		for more := true; more; {
			select {
			case fn := <-r.ch:
				fn()
			default:
				more = false
			}
		}
		r.tt.Advance(40 * time.Millisecond)
		r.tt.Frame()
	}
}

func (r *roomCreateRig) until(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		r.frames(1)
		if ok() {
			return
		}
	}
	t.Fatalf("never: %s; on screen %q", what, r.tt.Texts())
}

// create presses the dialog's own button: its heading says the same words.
func (r *roomCreateRig) create() {
	at := r.tt.FindAll("Create Bot")
	b := at[len(at)-1]
	r.tt.ClickAt(b.X+b.W/2, b.Y+b.H/2)
}

func (r *roomCreateRig) sent(prefix string) (out []string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.seen {
		if strings.HasPrefix(s, prefix) {
			out = append(out, s)
		}
	}
	return
}

// A bot is made from the room's own members popover and joins that room; the one
// who made it stays in the room.
func TestRoomCreatesABotThatJoins(t *testing.T) {
	r := newRoomCreateRig(t, false)
	r.frames(3)
	for _, s := range []string{"Create Bot…", "Alma · Sonnet", "Alma · Mini"} {
		if r.tt.HasText(s) {
			t.Fatalf("the row at rest says %q: %q", s, r.tt.Texts())
		}
	}
	r.tt.Click("Members")
	r.frames(8)
	// Who runs on what: Ava on its own, Kit on the default.
	if !r.tt.HasText("Alma · Sonnet") || !r.tt.HasText("Alma · Mini") {
		t.Fatalf("the members don't say what they run on: %q", r.tt.Texts())
	}
	artThumbShot(t, r.tt, "room-members-light")
	r.tt.Click("Create Bot…")
	r.frames(12)
	artThumbShot(t, r.tt, "room-create-light")
	r.tt.Type("Noa")
	r.frames(2)
	r.create()
	r.until(t, "the dialog closes", func() bool { return !r.a.bots.roomCreate.open })
	if s := r.sent("POST /api/bots "); len(s) != 1 || !strings.Contains(s[0], `"Noa"`) {
		t.Fatalf("created %q", s)
	}
	if s := r.sent("POST /api/rooms/rm1/members"); len(s) != 1 || !strings.Contains(s[0], `"b9"`) {
		t.Fatalf("joined %q", s)
	}
	r.frames(12)
	if !r.tt.HasText("Noa") {
		t.Fatalf("the new member isn't in the row: %q", r.tt.Texts())
	}
}

// A bot that was made but could not join isn't made twice: the members
// popover offers it. One that could not be made leaves the dialog as it was typed.
func TestRoomCreateRefused(t *testing.T) {
	r := newRoomCreateRig(t, true)
	r.fail = "POST /api/bots"
	r.a.bots.roomMemberAddOpen = "rm1"
	r.frames(3)
	artThumbShot(t, r.tt, "room-members-dark")
	r.tt.Click("Create Bot…")
	r.frames(12)
	r.tt.Type("Noa")
	r.frames(2)
	r.create()
	r.until(t, "the refusal shows", func() bool { return r.a.bots.roomCreate.err != "" })
	r.frames(2)
	artThumbShot(t, r.tt, "room-create-dark")
	if rc := &r.a.bots.roomCreate; !rc.open || rc.busy || rc.name != "Noa" {
		t.Fatalf("after a refusal: open %v busy %v name %q", rc.open, rc.busy, rc.name)
	}
	r.mu.Lock()
	r.fail = "POST /api/rooms/rm1/members"
	r.mu.Unlock()
	r.tt.Click("+ Designer")
	r.until(t, "the dialog closes", func() bool { return !r.a.bots.roomCreate.open })
	if s := r.sent("POST /api/bots/from-template"); len(s) != 1 || !strings.Contains(s[0], `"designer"`) {
		t.Fatalf("created %q", s)
	}
	r.frames(12)
	if r.tt.HasText("Noa") {
		t.Fatalf("a bot that is not in the room is in its row: %q", r.tt.Texts())
	}
	r.tt.Click("Members")
	r.frames(8)
	if !r.tt.HasText("Add to room") || !r.tt.HasText("Noa") {
		t.Fatalf("the members popover doesn't offer the bot: %q", r.tt.Texts())
	}
}

// The model a member speaks with, in the server's order: its own, the
// room's, the default.
func TestRoomMemberModelOrder(t *testing.T) {
	r := newRoomCreateRig(t, false)
	a, room := r.a, &r.a.bots.rooms[0]
	line := func(id string) string { return a.botRoomModelLine(room, id) }
	if got := line("b1"); got != "Alma · Sonnet · set on this bot" {
		t.Errorf("own: %q", got)
	}
	if got := line("b2"); got != "Alma · Mini · default model" {
		t.Errorf("default: %q", got)
	}
	a.threads = append(a.threads, api.Thread{ID: "rm1", Model: "p2:big"})
	if got := line("b2"); got != "Alma · Big · the room's model" {
		t.Errorf("room: %q", got)
	}
	if got := line("b1"); got != "Alma · Sonnet · set on this bot" {
		t.Errorf("own in a room with a model: %q", got)
	}
}
