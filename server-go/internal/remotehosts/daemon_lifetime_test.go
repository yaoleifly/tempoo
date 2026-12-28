package remotehosts

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

type daemonTestInput struct {
	p        *daemonProc
	requests chan string
}

func (w *daemonTestInput) Write(b []byte) (int, error) {
	var req struct {
		ID     int    `json:"id"`
		Method string `json:"method"`
	}
	if err := json.Unmarshal(b, &req); err != nil {
		return 0, err
	}
	if w.requests != nil {
		w.requests <- req.Method
	}
	if req.Method == "hello" {
		raw, _ := json.Marshal(map[string]any{"id": req.ID, "result": map[string]any{"home": "/home/me"}})
		w.p.handleLine(raw)
	}
	return len(b), nil
}
func (*daemonTestInput) Close() error { return nil }

func testDaemonProc() *daemonProc {
	p := &daemonProc{cmd: &exec.Cmd{}, pending: map[int]chan daemonReply{}, closed: make(chan struct{})}
	p.stdin = &daemonTestInput{p: p, requests: make(chan string, 10)}
	return p
}

func TestDaemonTimeoutRetiresOnlyItsOwnRequests(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		d := &daemon{id: "one", ds: &Daemons{}}
		old := testDaemonProc()
		d.proc = old
		tree, peer := make(chan error, 1), make(chan error, 1)
		go func() { _, err := d.call(context.Background(), old, "tree", nil, 60*time.Second); tree <- err }()
		go func() { _, err := d.call(context.Background(), old, "readFile", nil, 120*time.Second); peer <- err }()
		synctest.Wait()
		time.Sleep(60 * time.Second)
		synctest.Wait()
		for name, ch := range map[string]chan error{"tree": tree, "peer": peer} {
			select {
			case err := <-ch:
				if err == nil || !strings.Contains(err.Error(), "timed out (tree)") {
					t.Fatalf("%s: %v", name, err)
				}
			default:
				t.Fatalf("%s was stranded by helper timeout", name)
			}
		}
		if d.proc != nil || len(old.pending) != 0 {
			t.Fatal("timed-out process was not retired")
		}
		if _, err := d.call(context.Background(), old, "hello", nil, time.Second); err == nil {
			t.Fatal("retired helper accepted a new request")
		}
		replacement := testDaemonProc()
		d.proc = replacement
		other := &daemon{id: "two", ds: &Daemons{}, proc: testDaemonProc()}
		// Simulate a late old timeout/close after the replacement was installed.
		d.dropProc(old)
		time.Sleep(121 * time.Second)
		for _, live := range []*daemon{d, other} {
			if _, err := live.call(context.Background(), live.proc, "hello", nil, time.Second); err != nil {
				t.Fatal(err)
			}
		}
		if d.proc != replacement {
			t.Fatal("old helper retired its replacement")
		}
	})
}

func TestDaemonCancellationLeavesOtherRequestsAndProcessUsable(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := testDaemonProc()
		d := &daemon{proc: p}
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { _, err := d.call(ctx, p, "tree", nil, time.Minute); done <- err }()
		synctest.Wait()
		cancel()
		synctest.Wait()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatal(err)
		}
		time.Sleep(2 * time.Minute)
		if _, err := d.call(context.Background(), p, "hello", nil, time.Second); err != nil {
			t.Fatal(err)
		}
		if d.proc != p || len(p.pending) != 0 {
			t.Fatal("cancel affected process ownership or leaked requests")
		}
	})
}
