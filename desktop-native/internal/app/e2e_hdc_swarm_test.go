//go:build e2e

package app

import (
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"
)

// hdcSwarmE2ESnap is a swarm at work: a coordinator, three workers, a
// helper, a question for the person.
func hdcSwarmE2ESnap(posts int) map[string]any {
	now := time.Now().UTC()
	at := func(m int) string { return now.Add(time.Duration(m-30) * time.Minute).Format(time.RFC3339) }
	all := []map[string]any{
		{"seq": 1, "agent": "coordinator", "kind": "brief", "to": []string{"api"}, "time": at(0),
			"text": "@api Add rate limiting to /v1/upload: a token bucket per API key, 60 req/min, 429 with Retry-After. Tests in server/limit_test.go."},
		{"seq": 2, "agent": "coordinator", "kind": "brief", "to": []string{"web"}, "time": at(1),
			"text": "@web Show the 429 in the upload dialog: a quiet line under the progress bar with the wait time. No toast."},
		{"seq": 3, "agent": "coordinator", "kind": "brief", "to": []string{"docs"}, "time": at(1),
			"text": "@docs Document the limit in docs/api.md once @api posts the final numbers."},
		{"seq": 4, "agent": "api", "to": []string{"coordinator"}, "time": at(9),
			"text": "Bucket is in. One question before I wire the headers: should internal keys (svc_*) be exempt? #1"},
		{"seq": 5, "agent": "coordinator", "to": []string{"you"}, "time": at(10),
			"text": "@you Should internal service keys (svc_*) skip the limit, or share it with everyone else?"},
		{"seq": 6, "agent": "api-h1", "to": []string{"api"}, "time": at(14),
			"text": "@api Load test done: p99 stays at 41 ms at 60 req/min, 429s start at exactly the 61st request."},
		{"seq": 7, "agent": "web", "to": []string{"coordinator"}, "kind": "done", "time": at(21),
			"text": "[done] The upload dialog shows \"Too many uploads — try again in 12 s\" under the bar; screenshot in web/shots/429.png."},
		{"seq": 8, "agent": "monitor", "kind": "stall", "to": []string{"coordinator"}, "time": at(26),
			"text": "docs has been waiting for 4 min with no post. @coordinator"},
	}
	if posts < len(all) {
		all = all[:posts]
	}
	return map[string]any{
		"etag": "e" + time.Now().Format("150405.000"), "me": "coordinator", "total": len(all),
		"swarm": map[string]any{"id": "s1", "title": "Rate-limit uploads", "createdAt": at(0), "updatedAt": at(26), "done": nil,
			"counts": map[string]any{"members": 5, "working": 2, "waiting": 2, "blocked": 0, "starting": 0, "stopped": 0, "done": 1, "workers": 4}, "stalls": 1},
		"members": []map[string]any{
			{"name": "coordinator", "role": "coordinator", "pane": "p1", "agent": "claude", "model": "claude-opus-5-5", "state": "waiting", "posts": 4, "unread": 1},
			{"name": "api", "role": "worker", "pane": "p2", "agent": "codex", "model": "gpt-5.5", "parent": "coordinator", "state": "working", "posts": 1,
				"activity": "Editing server/limit.go", "brief": "Rate limiting on /v1/upload", "unread": 1},
			{"name": "api-h1", "role": "worker", "pane": "p3", "agent": "pi", "model": "claude-sonnet-5-5", "parent": "api", "state": "working", "posts": 1,
				"activity": "Running go test ./server/...", "brief": "Load test the bucket"},
			{"name": "web", "role": "worker", "pane": "p4", "agent": "claude", "model": "claude-sonnet-5-5", "parent": "coordinator", "state": "waiting", "done": true, "posts": 1,
				"brief": "429 state in the upload dialog"},
			{"name": "docs", "role": "worker", "pane": "p5", "agent": "pi", "model": "claude-haiku-5-5", "parent": "coordinator", "state": "waiting", "posts": 0,
				"brief": "docs/api.md"},
		},
		"posts": all,
		"edges": []map[string]any{
			{"from": "coordinator", "to": "api", "count": 1, "last": 1}, {"from": "coordinator", "to": "web", "count": 1, "last": 2},
			{"from": "coordinator", "to": "docs", "count": 1, "last": 3}, {"from": "api", "to": "coordinator", "count": 1, "last": 4},
			{"from": "coordinator", "to": "you", "count": 1, "last": 5}, {"from": "api-h1", "to": "api", "count": 1, "last": 6},
			{"from": "web", "to": "coordinator", "count": 1, "last": 7},
		},
		"channels": []map[string]any{{"name": "main"}},
		"plan": map[string]any{
			"goal":  map[string]any{"title": "Rate-limit uploads", "line": "60 uploads a minute per API key, a clear 429 in the app, and the docs to match."},
			"tasks": map[string]any{"api": "Token bucket + Retry-After", "web": "429 line in the upload dialog", "docs": "Document the limit"},
			"threads": []map[string]any{
				{"id": "server", "title": "Server", "tasks": []string{"api", "api-h1"}},
				{"id": "client", "title": "App & docs", "tasks": []string{"web", "docs"}},
			},
		},
	}
}

func TestE2EHdcSwarm(t *testing.T) {
	for _, dark := range []bool{true, false} {
		name := "light"
		if dark {
			name = "dark"
		}
		t.Run(name, func(t *testing.T) {
			var mu sync.Mutex
			posts := 7
			hdcFakeSwarm = func(r *http.Request) any {
				mu.Lock()
				defer mu.Unlock()
				if r.URL.Query().Get("pane") != "p1" {
					return map[string]any{"swarm": nil}
				}
				return hdcSwarmE2ESnap(posts)
			}
			t.Cleanup(func() { hdcFakeSwarm = nil })
			e := hdcE2ESetup(t, dark)
			tt := e.tt
			tt.Frame()
			e.until(t, "the swarm strip", func() bool { return tt.HasText("Rate-limit uploads") })
			shot(t, tt, "hdc-swarm-strip-"+name)
			if err := tt.Click("Rate-limit uploads"); err != nil {
				t.Fatal(err)
			}
			// A question for the person opens the board first.
			e.until(t, "the panel", func() bool {
				return tt.HasText("Overview") && tt.HasText("Should internal service keys (svc_*) skip the limit, or share it with everyone else?")
			})
			if err := tt.Click("Overview"); err != nil {
				t.Fatal(err)
			}
			e.until(t, "the overview", func() bool { return tt.HasText("Server") })
			e.idle(400 * time.Millisecond)
			shot(t, tt, "hdc-swarm-overview-"+name)
			for _, tab := range []string{"Board", "Members", "Graph"} {
				if err := tt.Click(tab); err != nil {
					t.Fatal(tab, err)
				}
				e.idle(500 * time.Millisecond)
				if tab == "Board" {
					// A post comes in while the board is open.
					mu.Lock()
					posts = 8
					mu.Unlock()
					e.until(t, "the stall post", func() bool {
						return tt.HasText("docs has been waiting for 4 min with no post. ") || tt.HasText("Stalled")
					})
					e.idle(500 * time.Millisecond)
				}
				shot(t, tt, "hdc-swarm-"+tab+"-"+name)
			}
		})
	}
}

// A board longer than the panel opens at its end, where the news is; a long
// brief is cut short with a way to read on.
func TestE2EHdcSwarmLongBoard(t *testing.T) {
	brief := strings.TrimSpace(strings.Repeat("Read docs/limits.md first, then take the upload limit from end to end: the bucket, the headers, the tests. ", 14))
	hdcFakeSwarm = func(r *http.Request) any {
		if r.URL.Query().Get("pane") != "p1" {
			return map[string]any{"swarm": nil}
		}
		snap := hdcSwarmE2ESnap(4)
		posts := snap["posts"].([]map[string]any)
		for _, pp := range posts[:3] {
			pp["text"] = "@" + pp["to"].([]string)[0] + " " + brief
		}
		return snap
	}
	t.Cleanup(func() { hdcFakeSwarm = nil })
	e := hdcE2ESetup(t, true)
	tt := e.tt
	tt.Frame()
	e.until(t, "the swarm strip", func() bool { return tt.HasText("Rate-limit uploads") })
	if err := tt.Click("Rate-limit uploads"); err != nil {
		t.Fatal(err)
	}
	e.until(t, "the panel", func() bool { return tt.HasText("Overview") })
	if err := tt.Click("Board"); err != nil {
		t.Fatal(err)
	}
	e.idle(500 * time.Millisecond)
	shot(t, tt, "hdc-swarm-Board-long-dark")
	field, ok1 := tt.Find("Post to the board — @name wakes them")
	last, ok2 := tt.Find("#4")
	if !ok1 || !ok2 {
		t.Fatalf("the field %v, the last post %v: %q", ok1, ok2, tt.Texts())
	}
	if last.Y > field.Y || last.Y < field.Y-200 {
		t.Errorf("the board opened with its last post at %.0f, the field at %.0f: not at its end", last.Y, field.Y)
	}
	if !tt.HasText("More") {
		t.Error("a long brief has no More")
	}
}
