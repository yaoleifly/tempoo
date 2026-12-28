package terminal

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The size a create asks for is the PTY's from the start (postmortem 670);
// what is no window's size falls back to 80x24.
func TestFirstGrid(t *testing.T) {
	for _, tc := range []struct {
		cols, rows any
		want       grid
	}{
		{nil, nil, defaultGrid},
		{120.0, nil, defaultGrid},
		{"120", "40", defaultGrid},
		{120.0, 40.0, grid{120, 40}},
		{120.9, 40.9, grid{120, 40}},
		{1.0, 40.0, defaultGrid},
		{120.0, 0.0, defaultGrid},
		{-5.0, 40.0, defaultGrid},
		{math.NaN(), 40.0, defaultGrid},
		{math.Inf(1), 40.0, defaultGrid},
		{70000.0, 40.0, defaultGrid},
		{120.0, 40000.0, defaultGrid},
		{1000.0, 1000.0, grid{1000, 1000}},
	} {
		if got := firstGrid(tc.cols, tc.rows); got != tc.want {
			t.Errorf("firstGrid(%v, %v) = %v, want %v", tc.cols, tc.rows, got, tc.want)
		}
	}
}

// queueClient is a client whose frames stay queued.
func queueClient() *wsClient {
	c := &wsClient{done: make(chan struct{})}
	c.cond = sync.NewCond(&c.mu)
	return c
}

func (c *wsClient) resizes() (out []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, b := range c.queue {
		if strings.Contains(string(b), "terminal_resize") {
			out = append(out, string(b))
		}
	}
	return out
}

// checkCreatedAt creates a terminal over the route with body, whose shell
// prints its size, and says what a client of size 101x33 then sees.
func checkCreatedAt(t *testing.T, spec Spec, body string, prints func(out string) bool, wantResizes int) {
	t.Helper()
	m := NewManager(nil)
	defer m.Shutdown()
	args := make([]any, len(spec.Args))
	for i, a := range spec.Args {
		args[i] = a
	}
	env := make([]any, len(spec.Env))
	for i, e := range spec.Env {
		env[i] = e
	}
	so := jsonx.NewObject()
	so.Set("file", spec.File)
	so.Set("cwd", spec.Cwd)
	so.Set("args", args)
	so.Set("env", env)
	ans := jsonx.NewObject()
	ans.Set("spec", so)
	m.IdleSpec = func(context.Context, string, any, any) (*jsonx.Object, string) { return ans, "" }
	b, err := jsonx.Parse([]byte(body))
	if err != nil {
		t.Fatal(err)
	}
	code, out := m.routeCreate(b)
	if code != 200 {
		t.Fatalf("create: %d %s", code, jsonx.Marshal(out))
	}
	id := field(out, "sessionId").(string)
	last := ""
	deadline := time.Now().Add(20 * time.Second)
	for {
		last, _ = m.scrollback(id)
		if prints(last) {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s: the shell printed %q", body, last)
		}
		time.Sleep(30 * time.Millisecond)
	}
	c := queueClient()
	m.attach(id, c)
	m.resize(id, 101, 33, c)
	defer m.detach(id, c)
	if got := c.resizes(); len(got) != wantResizes {
		t.Fatalf("%s: size frames %v, want %d", body, got, wantResizes)
	}
	m.mu.Lock()
	s := m.byID[id]
	cols, rows := s.cols, s.rows
	m.mu.Unlock()
	if cols != 101 || rows != 33 {
		t.Fatalf("%s: the session is %vx%v", body, cols, rows)
	}
}
