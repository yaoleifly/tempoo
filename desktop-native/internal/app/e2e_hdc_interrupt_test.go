//go:build e2e

package app

// ⌘Enter while the agent works stops the turn (the Stop button's Esc)
// and sends the message once the turn has ended; a plain Enter only
// sends it.

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestE2EHdcInterruptSend(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	fx := hdcLoadFixture(t)
	inner := hdcFakeHerdr(t, fx)
	var mu sync.Mutex
	var calls []string // "agent.prompt <text>" / "pane.send_keys <keys>"
	// The agent takes a while to stop after Esc, as in the middle of a command.
	const winds = 1200 * time.Millisecond
	var escAt, promptAt time.Time
	u, _ := url.Parse(inner.URL)
	proxy := httputil.NewSingleHostReverseProxy(u)
	front := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/herdr/rpc" {
			body, _ := io.ReadAll(r.Body)
			r.Body = io.NopCloser(bytes.NewReader(body))
			var req struct {
				Method string `json:"method"`
				Params struct {
					Keys []string `json:"keys"`
					Text string   `json:"text"`
				} `json:"params"`
			}
			json.Unmarshal(body, &req)
			var answer map[string]any
			mu.Lock()
			ended := !escAt.IsZero() && time.Since(escAt) > winds
			switch req.Method {
			case "agent.prompt":
				calls = append(calls, "prompt "+req.Params.Text)
				promptAt = time.Now()
			case "pane.send_keys":
				calls = append(calls, "keys "+strings.Join(req.Params.Keys, ","))
				if escAt.IsZero() {
					escAt = time.Now()
				}
			case "pane.get":
				answer = map[string]any{"pane": map[string]any{"agent_status": map[bool]string{false: "working", true: "idle"}[ended]}}
			case "pane.read":
				if ended {
					answer = map[string]any{"read": map[string]any{"text": "✻ Sautéed for 2s · done 11:01 PM\n\n────\n❯ \n────"}}
				}
			}
			mu.Unlock()
			if answer != nil {
				json.NewEncoder(w).Encode(map[string]any{"result": answer})
				return
			}
		}
		proxy.ServeHTTP(w, r)
	}))
	t.Cleanup(front.Close)
	b := herdr.NewChatBackend("local", front.URL)
	var sel *hdcSel
	hdcTestSelect = func(a *App) *hdcSel {
		if sel == nil {
			cp := fx.pane("p1")
			if cp.AgentStatus != "working" {
				t.Fatalf("p1 is %s; the test wants a working pane", cp.AgentStatus)
			}
			sel = &hdcSel{HostID: "local", HostName: "This Mac", Backend: b, Pane: cp}
		}
		return sel
	}
	t.Cleanup(func() { hdcTestSelect = nil })
	p := &pump{ch: make(chan func(), 4096)}
	a := New()
	a.post = p.post
	view := func(c *ui.Context) {
		pl := a.palette(c)
		cgDocRoot(ui.Box(c).Fill().Background(pl.Background)).Children(func() {
			ui.Column(c.Key("hdc-e2e-main")).Fill().Padding(39, 0, 0, 266).Children(func() {
				a.hdcPane(c, pl)
			})
		})
	}
	tt := ui.NewTester(view, 1280, 820)
	tt.SetScale(2)
	t.Cleanup(a.Close)
	e := &hdcE2E{a: a, tt: tt, p: p, cur: "p1"}
	e.until(t, "working transcript", func() bool { return tt.HasText("Keep the ledger merge-only") })

	send := func(text string, mods ui.Modifiers) string {
		t.Helper()
		mu.Lock()
		n := len(calls)
		mu.Unlock()
		r := e.find(t, "Attach files") // the textarea is above the toolbar
		tt.ClickAt(r.X+200, r.Y-25)
		e.idle(200 * time.Millisecond)
		tt.Type(text)
		e.idle(100 * time.Millisecond)
		tt.Key(mods, ui.KeyEnter)
		var got string
		e.p.until(t, "prompt for "+text, 10*time.Second, tt, func() bool {
			mu.Lock()
			defer mu.Unlock()
			for _, c := range calls[n:] {
				if strings.HasPrefix(c, "prompt ") {
					got = strings.Join(calls[n:], " | ")
					return true
				}
			}
			return false
		})
		e.idle(300 * time.Millisecond)
		return got
	}
	if got := send("Use the ledger instead", ui.Cmd); !strings.HasPrefix(got, "keys esc | prompt Use the ledger instead") {
		t.Fatalf("⌘Enter: %s; want Esc, then the prompt", got)
	}
	mu.Lock()
	waited := promptAt.Sub(escAt)
	mu.Unlock()
	if waited < winds {
		t.Fatalf("the prompt went %v after Esc, into the turn that was still ending", waited)
	}
	if got := send("And add a test", 0); strings.Contains(got, "keys esc") || !strings.HasPrefix(got, "prompt And add a test") {
		t.Fatalf("Enter: %s; want only the prompt", got)
	}
}
