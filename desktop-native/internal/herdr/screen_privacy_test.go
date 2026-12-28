package herdr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// A computer's black monitors are asked for once a connection, only where
// it knows how, and never put back up over the head of whoever lifted them.
func TestPrivacyIsAskedForOnce(t *testing.T) {
	status := func(privacy any) map[string]any {
		m := map[string]any{"type": "status", "bound": true}
		if privacy != nil {
			m["privacyScreen"] = privacy
		}
		return m
	}
	for _, c := range []struct {
		name string
		want bool
		// What the computer says on each connection.
		conns [][]any
		// What it is told, over them all.
		told []bool
	}{
		{"not wanted", false, [][]any{{"off", "off"}}, nil},
		{"wanted", true, [][]any{{"off", "on", "on"}}, []bool{true}},
		{"known late", true, [][]any{{nil, "off", "on"}}, []bool{true}},
		{"an old Alma", true, [][]any{{nil, nil}}, nil},
		{"can't", true, [][]any{{"unsupported", "off"}}, nil},
		{"lifted there", true, [][]any{{"off", "on", "dismissed", "off"}}, []bool{true}},
		{"connected again", true, [][]any{{"off", "on"}, {"off", "on"}}, []bool{true, true}},
		{"lifted, connected again", true, [][]any{{"off", "dismissed"}, {"dismissed"}}, []bool{true}},
	} {
		sock := &liveSocket{ws: &websocket.Conn{}, out: make(chan []byte, 16)}
		l := &ScreenLive{sock: sock, rtc: &rtcLink{closed: true}}
		l.WantPrivacy(c.want)
		for i, conn := range c.conns {
			if i > 0 {
				l.dropped()
			}
			for _, s := range conn {
				l.receive(status(s))
			}
		}
		var told []bool
		for len(sock.out) > 0 {
			var m map[string]any
			if json.Unmarshal(<-sock.out, &m) == nil && m["type"] == "privacy_screen" {
				told = append(told, m["on"] == true)
			}
		}
		if !slices.Equal(told, c.told) {
			t.Errorf("%s: told %v, want %v", c.name, told, c.told)
		}
	}
}

// The switch reaches the computer, and its answer comes back.
func TestPrivacySwitchReachesTheComputer(t *testing.T) {
	asked := make(chan bool, 4)
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/screen", func(w http.ResponseWriter, r *http.Request) {
		c, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer c.CloseNow()
		say := func(state string) {
			b, _ := json.Marshal(map[string]any{"type": "status", "bound": true, "width": 320, "height": 200, "privacyScreen": state})
			_ = c.Write(context.Background(), websocket.MessageText, b)
		}
		say("off")
		for {
			_, data, err := c.Read(r.Context())
			if err != nil {
				return
			}
			var msg map[string]any
			if json.Unmarshal(data, &msg) == nil && msg["type"] == "privacy_screen" {
				on := msg["on"] == true
				asked <- on
				say(map[bool]string{true: "on", false: "off"}[on])
			}
		}
	})
	srv := httptest.NewServer(mux)
	defer srv.Close()
	l := NewScreenLive(&Backend{HostID: "win", Base: srv.URL}, func() {}, func(string) {})
	defer l.Close()
	is := func(want string) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); l.State().Privacy != want; time.Sleep(10 * time.Millisecond) {
			if time.Now().After(deadline) {
				t.Fatalf("privacy screen %q, want %q", l.State().Privacy, want)
			}
		}
	}
	is("off")
	for _, on := range []bool{true, false} {
		l.SetPrivacy(on)
		select {
		case got := <-asked:
			if got != on {
				t.Fatalf("the computer was asked for %v, want %v", got, on)
			}
		case <-time.After(10 * time.Second):
			t.Fatalf("the computer never heard of %v", on)
		}
		is(map[bool]string{true: "on", false: "off"}[on])
	}
}
