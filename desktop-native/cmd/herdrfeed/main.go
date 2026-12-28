// Command herdrfeed stands in front of a real alma-server and replaces its
// /ws/herdr with a synthetic herdr of many agents, a few of them working,
// whose titles tick about once a second: the stream a busy herdr sends a
// desktop that sits idle. Everything else is proxied to the real server.
// It is how the desktop's idle cost with a big herdr is measured on a test
// machine without anyone's real agents (perf: deskidle).
//
// Set as ALMA_SERVER_CMD, it starts the server itself:
//
//	ALMA_SERVER_CMD=herdrfeed HERDRFEED_SERVER=/path/alma-server ...
//
// It listens on ALMA_PORT and runs HERDRFEED_SERVER on ALMA_PORT+50.
// HERDRFEED_PANES (480) panes in HERDRFEED_SPACES (11) workspaces,
// HERDRFEED_WORKING (11) of them working; HERDRFEED_EVERY (1s) between
// deltas.
package main

import (
	"context"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/coder/websocket"

	"github.com/yetone/alma/desktop-native/internal/herdr/herdrsynth"
)

func envInt(k string, def int) int {
	if n, err := strconv.Atoi(os.Getenv(k)); err == nil && n > 0 {
		return n
	}
	return def
}

func main() {
	port := envInt("ALMA_PORT", 23001)
	back := port + 50
	if srv := os.Getenv("HERDRFEED_SERVER"); srv != "" {
		cmd := exec.Command(srv, os.Args[1:]...)
		cmd.Env = append(os.Environ(), "ALMA_PORT="+strconv.Itoa(back))
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		if err := cmd.Start(); err != nil {
			log.Fatal(err)
		}
		go func() {
			_ = cmd.Wait()
			os.Exit(0)
		}()
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		go func() {
			<-sig
			_ = cmd.Process.Signal(syscall.SIGTERM)
			time.Sleep(2 * time.Second)
			os.Exit(0)
		}()
	}
	every := time.Second
	if d, err := time.ParseDuration(os.Getenv("HERDRFEED_EVERY")); err == nil && d > 0 {
		every = d
	}
	f := &feed{Feed: herdrsynth.Feed{
		Panes:   envInt("HERDRFEED_PANES", 480),
		Spaces:  envInt("HERDRFEED_SPACES", 11),
		Working: envInt("HERDRFEED_WORKING", 11),
	}, every: every}
	target, _ := url.Parse("http://127.0.0.1:" + strconv.Itoa(back))
	proxy := httputil.NewSingleHostReverseProxy(target)
	mux := http.NewServeMux()
	mux.HandleFunc("/ws/herdr", f.serve)
	// What the app asks beside the stream: whether there is a herdr, and
	// the agents' chats, a reply each.
	answer := func(path string, v func(*http.Request) any) {
		mux.HandleFunc(path, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(v(r))
		})
	}
	answer("/api/herdr/info", func(*http.Request) any { return map[string]any{"online": true} })
	answer("/api/herdr/chat", func(r *http.Request) any {
		pane := r.URL.Query().Get("pane")
		return map[string]any{"session_id": "s-" + pane, "page": map[string]any{"start": 0, "end": 2, "items": []any{
			map[string]any{"id": pane + "-0", "kind": "user", "text": "Refactor the module and add tests.", "time": "2026-12-20T09:59:00Z"},
			map[string]any{"id": pane + "-1", "kind": "assistant", "text": "I'm reading the module first.", "time": "2026-12-20T10:00:00Z"},
		}}}
	})
	answer("/api/herdr/chat/last", func(r *http.Request) any {
		var in struct{ Panes []string }
		_ = json.NewDecoder(r.Body).Decode(&in)
		last := map[string]any{}
		for _, p := range in.Panes {
			last[p] = map[string]any{"id": p + "-1", "time": "2026-12-20T10:00:00Z"}
		}
		return map[string]any{"last": last}
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if os.Getenv("HERDRFEED_LOG") != "" {
			log.Printf("herdrfeed: %s %s", r.Method, r.URL.Path)
		}
		proxy.ServeHTTP(w, r)
	})
	log.Printf("herdrfeed: :%d -> :%d, %d panes", port, back, f.Panes)
	log.Fatal(http.ListenAndServe("127.0.0.1:"+strconv.Itoa(port), mux))
}

type feed struct {
	herdrsynth.Feed
	every time.Duration
}

func (f *feed) serve(w http.ResponseWriter, r *http.Request) {
	c, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer c.CloseNow()
	log.Printf("herdrfeed: %s connected", r.URL.RequestURI())
	ctx := r.Context()
	send := func(v any) error {
		b, _ := json.Marshal(v)
		wctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		return c.Write(wctx, websocket.MessageText, b)
	}
	go func() { // reads keep the socket alive and see its close
		for {
			if _, _, err := c.Read(ctx); err != nil {
				return
			}
		}
	}()
	seq := 1
	for _, m := range []any{
		map[string]any{"type": "herdr", "online": true},
		map[string]any{"type": "snapshot", "seq": seq, "snapshot": f.Snapshot()},
		map[string]any{"type": "pins", "tabs": []any{}},
		map[string]any{"type": "groups", "groups": map[string]any{}},
		map[string]any{"type": "later", "tabs": map[string]any{}},
		map[string]any{"type": "done", "tabs": map[string]any{}},
		map[string]any{"type": "archived", "count": 0},
		map[string]any{"type": "migrate", "legacy": 0, "core": "running"},
	} {
		if send(m) != nil {
			return
		}
	}
	t := time.NewTicker(f.every)
	defer t.Stop()
	for tick := 1; ; tick++ {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if f.Working == 0 {
			continue
		}
		seq++
		if send(f.Delta(seq, tick)) != nil {
			return
		}
	}
}
