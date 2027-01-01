package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// TestCronPostBackButton: a reply in a routine's run has Send to "…" among
// its actions and sends that reply; the question above it, a conversation of
// its own and a run that reports to no conversation have none (X: @bxgz233).
func TestCronPostBackButton(t *testing.T) {
	asked := make(chan string, 4)
	status := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/cron/post-back" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var b struct{ MessageID string }
		_ = json.NewDecoder(r.Body).Decode(&b)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		if status == http.StatusOK {
			_, _ = w.Write([]byte(`{"threadId":"home","messageId":"p1","already":false}`))
		} else {
			_, _ = w.Write([]byte(`{"error":"The conversation is busy"}`))
		}
		asked <- r.Method + " " + b.MessageID
	}))
	defer srv.Close()

	show := func(meta string, dark bool) (*App, *ui.Tester) {
		a := New()
		a.client = api.NewClient(srv.URL)
		p := theme.Light()
		if dark {
			p = theme.Dark()
		}
		a.threads = []api.Thread{{ID: "home", Title: "Trip to Kyoto"}}
		ts := a.state("run")
		ts.data = &api.ThreadWithMessages{Thread: api.Thread{ID: "run", Metadata: json.RawMessage(meta)}, Messages: []api.Message{
			versionsMsg(t, "u1", "user", "Tell me more about the second one.", 0, 1),
			versionsMsg(t, "a1", "assistant", "It opens at nine, and the queue is short before ten.", 0, 1),
		}}
		msgs := ts.data.Messages
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Grow(1).Background(p.Background).Padding(20).Children(func() {
				for i := range msgs {
					ui.Column(c.Key(msgs[i].ID)).Children(func() { a.msgRow(c, p, ts, msgs, i, false, true) })
				}
			})
		}, 760, 260)
		tt.SetScale(2)
		tt.SetDark(dark)
		botIMPump(tt)
		return a, tt
	}

	const label = "Send to “Trip to Kyoto”"
	for _, meta := range []string{`{}`, `{"isCron":true}`, `{"cronFor":"home"}`, `{"isCron":true,"cronFor":"run"}`} {
		a, tt := show(meta, false)
		if tt.HasText("Send to") {
			t.Errorf("%s has the button: %q", meta, tt.Texts())
		}
		a.Close()
	}
	a, tt := show(`{"isCron":true,"cronFor":"gone"}`, false)
	if !tt.HasText("Send to its conversation") {
		t.Errorf("a conversation outside the list: %q", tt.Texts())
	}
	a.Close()

	for _, dark := range []bool{false, true} {
		a, tt := show(`{"isCron":true,"cronFor":"home"}`, dark)
		if n := len(tt.FindAll(label)); n != 1 {
			t.Fatalf("%d buttons: %q", n, tt.Texts())
		}
		botIMShot(t, tt, map[bool]string{false: "postback-light.png", true: "postback-dark.png"}[dark])
		a.Close()
	}

	toast := func(a *App, tt *ui.Tester, want string) *toastItem {
		t.Helper()
		select {
		case got := <-asked:
			if got != "POST a1" {
				t.Fatalf("asked %q", got)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("nothing was asked")
		}
		for i := 0; i < 200; i++ {
			botIMPump(tt)
			for _, it := range a.toasts {
				if strings.Contains(it.title, want) {
					return it
				}
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatalf("no toast %q", want)
		return nil
	}
	a, tt = show(`{"isCron":true,"cronFor":"home"}`, false)
	defer a.Close()
	tt.Click(label)
	if it := toast(a, tt, "Sent to “Trip to Kyoto”"); it.action != "Open" || it.onAction == nil {
		t.Errorf("the toast opens nothing: %q", it.action)
	}
	if len(a.cronPosting) != 0 {
		t.Errorf("still posting: %v", a.cronPosting)
	}
	status = http.StatusConflict
	tt.Click(label)
	toast(a, tt, "The conversation is busy")
}
