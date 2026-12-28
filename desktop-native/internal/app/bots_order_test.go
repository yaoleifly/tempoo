package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
)

// boRig is a sidebar of four bots on a computer that keeps their order, or
// one too old to (arranged left out of its answer).
type boRig struct {
	*testing.T
	a      *App
	tt     *ui.Tester
	posted chan func()

	mu       sync.Mutex
	ids      []string // the computer's order
	arranged bool
	old      bool
	puts     [][]string
	fail     bool
}

func boBots() map[string]api.BotProfile {
	return map[string]api.BotProfile{
		"alma":     {ID: "alma", Slug: "alma", Name: "Alma", Color: "#8a7ae6", Enabled: true, IsDefault: true},
		"designer": {ID: "designer", Slug: "designer", Name: "Designer", Color: "#e0805a", Enabled: true},
		"off":      {ID: "off", Slug: "off", Name: "Sleeper", Color: "#888888"},
		"pm":       {ID: "pm", Slug: "pm", Name: "Product Manager", Color: "#3fa37a", Enabled: true},
		"writer":   {ID: "writer", Slug: "writer", Name: "Writer", Color: "#4a83d8", Enabled: true},
	}
}

var boMade = []string{"alma", "designer", "off", "pm", "writer"}

func newBoRig(t *testing.T, old bool) *boRig {
	t.Helper()
	r := &boRig{T: t, ids: slices.Clone(boMade), old: old, posted: make(chan func(), 64)}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		r.mu.Lock()
		defer r.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch {
		case req.Method == "PUT" && req.URL.Path == "/api/bots/order":
			var body struct {
				IDs []string `json:"ids"`
			}
			_ = json.NewDecoder(req.Body).Decode(&body)
			r.puts = append(r.puts, body.IDs)
			if r.fail {
				w.WriteHeader(500)
				_, _ = w.Write([]byte(`{"error":"the disk is full"}`))
				return
			}
			if r.arranged = len(body.IDs) > 0; !r.arranged {
				r.ids = slices.Clone(boMade)
			} else {
				all := boBots()
				var list []api.BotProfile
				for _, id := range r.ids {
					list = append(list, all[id])
				}
				for i, b := range botsInOrder(list, body.IDs) {
					r.ids[i] = b.ID
				}
			}
			_, _ = w.Write([]byte(`{"success":true}`))
		case req.URL.Path == "/api/bots":
			all := boBots()
			list := []api.BotProfile{}
			for _, id := range r.ids {
				list = append(list, all[id])
			}
			out := map[string]any{"bots": list, "proposals": []any{}}
			if !r.old {
				out["arranged"] = r.arranged
			}
			_ = json.NewEncoder(w).Encode(out)
		case req.URL.Path == "/api/rooms":
			_, _ = w.Write([]byte(`{"rooms":[]}`))
		case req.URL.Path == "/api/threads":
			_, _ = w.Write([]byte(`[]`))
		default:
			_, _ = w.Write([]byte(`{}`))
		}
	}))
	t.Cleanup(srv.Close)
	a, _ := liveApp()
	a.post = func(fn func()) { r.posted <- fn }
	a.client = api.NewClient(srv.URL)
	a.sidebarShown = true
	a.settingsTree = map[string]any{"ui": map[string]any{sbBotsUIKey: map[string]any{"bots": true, "rooms": true}}}
	r.a, r.tt = a, ui.NewTester(a.View, 1100, 760)
	r.frames(4)
	r.until("the bots are read", func() bool { return a.bots.loaded })
	return r
}

func (r *boRig) frames(n int) {
	for range n {
		r.tt.Advance(16 * time.Millisecond)
		r.tt.Frame()
	}
}

func (r *boRig) until(what string, cond func() bool) {
	r.Helper()
	end := time.After(5 * time.Second)
	for !cond() {
		select {
		case fn := <-r.posted:
			fn()
			r.tt.Frame()
		case <-end:
			r.Fatalf("timed out: %s", what)
		}
	}
	r.frames(20)
}

// shown is the bots' rows from the top.
func (r *boRig) shown() string {
	r.Helper()
	type row struct {
		id string
		y  float32
	}
	var rows []row
	for id, b := range boBots() {
		if at, ok := r.tt.Find(b.Name); ok && at.X < 280 {
			rows = append(rows, row{id, at.Y})
		}
	}
	slices.SortFunc(rows, func(x, y row) int { return int(x.y - y.y) })
	var ids []string
	for _, x := range rows {
		ids = append(ids, x.id)
	}
	return strings.Join(ids, " ")
}

func (r *boRig) want(what, order string) {
	r.Helper()
	if got := r.shown(); got != order {
		r.Errorf("%s: %q, want %q", what, got, order)
	}
}

func (r *boRig) sent() [][]string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.puts)
}

func (r *boRig) mid(name string) (float32, float32) {
	r.Helper()
	at, ok := r.tt.Find(name)
	if !ok {
		r.Fatalf("no %q: %v", name, r.tt.Texts())
	}
	return at.X + at.W/2, at.Y + at.H/2
}

// drag takes name's row and holds it over another's.
func (r *boRig) drag(name, over string) (x, y float32) {
	r.Helper()
	x, y = r.mid(name)
	r.tt.Press(x, y)
	r.tt.Move(x, y+3)
	_, to := r.mid(over)
	for i := 1; i <= 8; i++ {
		r.tt.Move(x, y+(to-y)*float32(i)/8)
		r.frames(1)
	}
	r.frames(12)
	return x, to
}

// The few bots used most go to the top: a row is dragged there, the others
// make way as it goes, and the computer keeps the order (X: @ycyc0421).
func TestBotRowsDragIntoOrder(t *testing.T) {
	r := newBoRig(t, false)
	r.want("as made", "alma designer pm writer")

	x, y := r.drag("Writer", "Designer")
	r.want("while the row is held", "alma writer designer pm")
	artThumbShot(t, r.tt, "bots-order-held")
	if n := len(r.sent()); n != 0 {
		t.Errorf("%d orders sent before the row was let go", n)
	}
	r.tt.Release(x, y)
	r.frames(2)
	r.want("let go", "alma writer designer pm")
	r.until("the order is kept", func() bool { return r.a.bots.order.saving == nil && !r.a.bots.loading })
	if got := r.sent(); len(got) != 1 || !slices.Equal(got[0], []string{"writer", "designer", "pm"}) {
		t.Errorf("sent %v", got)
	}
	r.want("as the computer answers it", "alma writer designer pm")
	if r.a.current != "t1" {
		t.Errorf("letting the row go opened a chat: %q", r.a.current)
	}
	artThumbShot(t, r.tt, "bots-order-kept")

	// Down again, one place.
	x, y = r.drag("Writer", "Designer")
	r.tt.Release(x, y)
	r.until("the second order is kept", func() bool { return len(r.sent()) == 2 && r.a.bots.order.saving == nil && !r.a.bots.loading })
	r.want("down one place", "alma designer writer pm")

	// The default bot is first and stays there.
	x, y = r.drag("Product Manager", "Alma")
	r.tt.Release(x, y)
	r.frames(2)
	if got := r.shown(); !strings.HasPrefix(got, "alma ") {
		t.Errorf("a row went over the default bot: %q", got)
	}
	r.until("the third order is kept", func() bool { return r.a.bots.order.saving == nil && !r.a.bots.loading })

	// The menu puts back the order they were made in, and then has no such
	// item.
	r.tt.RightClick("Writer")
	if err := r.tt.ChooseMenuItem("Restore Default Order"); err != nil {
		t.Fatal(err)
	}
	r.until("the order is put back", func() bool { return r.shown() == "alma designer pm writer" && !r.a.bots.loading })
	if got := r.sent(); len(got[len(got)-1]) != 0 {
		t.Errorf("sent %v to put it back", got[len(got)-1])
	}
	r.tt.RightClick("Writer")
	if err := r.tt.ChooseMenuItem("Restore Default Order"); err == nil {
		t.Error("the menu offers to restore the order the bots are in")
	}
}

// An order the computer could not keep goes back to what it has, and says so.
func TestBotOrderNotKept(t *testing.T) {
	r := newBoRig(t, false)
	r.mu.Lock()
	r.fail = true
	r.mu.Unlock()
	x, y := r.drag("Writer", "Designer")
	r.tt.Release(x, y)
	r.until("the order is refused", func() bool { return len(r.sent()) == 1 && r.a.bots.order.saving == nil && !r.a.bots.loading })
	r.want("refused", "alma designer pm writer")
}

// A computer older than the order gets no rows that seem to move and then
// jump back.
func TestBotRowsHoldStillOnAnOlderComputer(t *testing.T) {
	r := newBoRig(t, true)
	x, y := r.drag("Writer", "Designer")
	r.want("while the row is held", "alma designer pm writer")
	r.tt.Release(x, y)
	r.frames(4)
	if got := r.sent(); len(got) != 0 {
		t.Errorf("sent %v", got)
	}
}

// Escape or a drop outside the rows ends the drag; nothing is left faded.
func TestBotDragEndsAnywhere(t *testing.T) {
	r := newBoRig(t, false)
	r.drag("Writer", "Product Manager")
	r.tt.Move(800, 400)
	r.frames(2)
	r.tt.Release(800, 400)
	r.frames(4)
	if r.a.bots.order.dragged != "" {
		t.Error("the drag did not end")
	}
	r.until("the order is kept", func() bool { return r.a.bots.order.saving == nil && !r.a.bots.loading })
	r.want("let go over the chat", "alma designer writer pm")
}
