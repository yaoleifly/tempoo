//go:build e2e

package app

import (
	"bytes"
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The Keybindings, Secrets and Data tabs' extra shots, in the reference
// script's order (refC/ref.mjs): the recording field, the secret dialogs
// and list, the export picker and the bottom of the Data section. The
// Secrets extras end by sending one chat turn through the fake model, so
// the Data shot that follows has its "1 trails" ledger row.

func init() {
	g6Extras["keybindings"] = func(x *g6Ctx) {
		for _, k := range kbSConfigs {
			if k.id != kbSGroups[0].ids[0] {
				continue
			}
			v, _ := kbSValue(&x.a.sw, k)
			if err := x.tt.Click(kbLabel(v)); err != nil {
				x.t.Fatalf("the first shortcut's field: %v", err)
			}
		}
		g6cWait(x, 400*time.Millisecond)
		x.shot("kb-rec")
		x.tt.Key(0, ui.KeyEscape)
		g6cWait(x, 300*time.Millisecond)
		x.shot("kb-after-esc")
	}
	g6Extras["secrets"] = func(x *g6Ctx) {
		if err := x.tt.Click("Add secret"); err != nil {
			x.t.Fatalf("add secret: %v", err)
		}
		for i := 0; i < 14; i++ {
			x.tt.Advance(16 * time.Millisecond)
			x.tt.Frame()
			x.shot("sec-add-a" + strconv.Itoa(i))
		}
		g6cWait(x, 400*time.Millisecond)
		x.shot("sec-add")
		x.tt.Type("gh_token")
		x.tt.Key(0, ui.KeyTab)
		x.tt.Type("abc")
		g6cWait(x, 200*time.Millisecond)
		x.shot("sec-add-filled")
		x.tt.Key(0, ui.KeyEscape)
		g6cWait(x, 500*time.Millisecond)

		g6cPost(x, "/api/secrets", `{"name":"OPENAI_KEY","value":"v","note":"Personal key for scripts","env":true}`)
		g6cPost(x, "/api/secrets", `{"name":"GH_TOKEN","value":"v","note":null,"env":false}`)
		pageState[secSState](&x.a.sw, "secrets").loaded = false // the nav round trip re-reads it
		g6cWait(x, 1200*time.Millisecond)
		x.tt.Move(1, 1)
		g6cWait(x, 300*time.Millisecond)
		x.shot("sec-list")
		if err := x.tt.Click("Delete"); err != nil {
			x.t.Fatalf("delete: %v", err)
		}
		g6cWait(x, 500*time.Millisecond)
		x.shot("sec-del")
		x.tt.Key(0, ui.KeyEscape)
		g6cWait(x, 500*time.Millisecond)
		if err := x.tt.Click("Update value"); err != nil {
			x.t.Fatalf("update value: %v", err)
		}
		g6cWait(x, 500*time.Millisecond)
		x.shot("sec-edit")
		x.tt.Key(0, ui.KeyEscape)
		g6cWait(x, 500*time.Millisecond)

		g6cSeedTurn(x)
	}
	g6Extras["data"] = func(x *g6Ctx) {
		if err := x.tt.Click("Export…"); err != nil {
			x.t.Fatalf("export data: %v", err)
		}
		g6cWait(x, 600*time.Millisecond)
		x.shot("data-export")
		if err := x.tt.Click("Select none"); err != nil {
			x.t.Fatalf("select none: %v", err)
		}
		g6cWait(x, 300*time.Millisecond)
		x.shot("data-export-none")
		x.tt.Key(0, ui.KeyEscape)
		g6cWait(x, 500*time.Millisecond)
		x.tt.Move(600, 400)
		x.tt.Scroll(600, 400, 0, 2000)
		x.tt.Move(1, 1)
		g6cWait(x, 800*time.Millisecond)
		x.shot("data-bottom")
	}
}

// g6cWait lets d pass on the tester's clock as well as the wall clock:
// settle pumps posted work for d of real time, but a heavy page renders
// few frames in it, so animations would still be mid-way.
func g6cWait(x *g6Ctx, d time.Duration) {
	x.settle(d)
	x.tt.Advance(d)
	x.tt.Frame()
}

func g6cPost(x *g6Ctx, path, body string) {
	resp, err := http.Post(x.base+path, "application/json", bytes.NewReader([]byte(body)))
	if err != nil {
		x.t.Fatalf("POST %s: %v", path, err)
	}
	resp.Body.Close()
}

// g6cSeedTurn sends "Say hi" as the main window would (a.send creates the
// thread with the fake model and streams the reply over the socket),
// waits for the server's turn-end rearview entry, and leaves the Data
// section to read the ledger fresh.
func g6cSeedTurn(x *g6Ctx) {
	until := func(what string, d time.Duration, cond func() bool) {
		end := time.Now().Add(d)
		for !cond() {
			if time.Now().After(end) {
				x.t.Fatalf("timed out waiting for %s", what)
			}
			g6cWait(x, 50*time.Millisecond)
		}
	}
	a := x.a
	until("socket", 15*time.Second, func() bool { return a.connected })
	a.send("Say hi")
	until("thread created", 10*time.Second, func() bool { return a.current != "" })
	id := a.current
	until("assistant reply", 30*time.Second, func() bool {
		ts := a.states[id]
		if ts == nil || ts.data == nil || a.generating[id] {
			return false
		}
		for _, m := range ts.data.Messages {
			if m.Role() == "assistant" && strings.TrimSpace(messageText(&m)) != "" {
				return true
			}
		}
		return false
	})
	client := api.NewClient(x.base)
	until("rearview entry", 15*time.Second, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		s, err := client.RearviewStatus(ctx)
		return err == nil && s.Count >= 1
	})
	st := pageState[dataSState](&a.sw, "data")
	st.rvLoaded = false
}
