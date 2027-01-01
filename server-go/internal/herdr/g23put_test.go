package herdr

import (
	"context"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// TestG23PutIdle: with Node idle and no herdr, put's body check and its
// pane_not_found come from here and the hub is not asked; a socket on
// disk, or Node up, leaves the route to Node.
func TestG23PutIdle(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("idleOffline is never sure on Windows")
	}
	f := newHub()
	reg, s := hubReg(f)
	s.DataDir = t.TempDir()
	home, err := os.MkdirTemp("/tmp", "g23p")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	env := map[string]string{"PATH": filepath.Join(home, "bin")}
	idle := true
	s.Idle = func(context.Context) (IdleEnv, bool) {
		return IdleEnv{Env: func(k string) string { return env[k] }, Home: home, Host: "h"}, idle
	}
	bad := `{"error":{"code":"bad_request","message":"expected {pane, name, data: base64}"}}`
	for _, body := range []string{"", "{}", `{"pane":" ","name":"a","data":""}`, `{"pane":"p1","name":"..","data":""}`,
		`{"pane":"p1","name":3,"data":""}`, `{"pane":"p1","name":"a"}`, `{"pane":"p1","name":"a","data":1}`} {
		wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/put", body, 400), bad)
	}
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/put", `{"pane":" p1 ","name":"dir/a.txt","data":"aGk="}`, 404),
		`{"error":{"code":"pane_not_found","message":"pane p1 is not open"}}`)
	if f.ops() != "" {
		t.Fatalf("idle put reached the hub: %s", f.ops())
	}
	idle = false
	if rec, err := routetest.Do(t, reg, "POST", "/api/herdr/put", `{"pane":"p1","name":"a","data":"aGk="}`); err == nil {
		t.Fatalf("Node up: answered %d %s", rec.Code, rec.Body.String())
	}
}

// TestPutRuntimeLocalAndMultipart verifies POST /api/herdr/put when Go owns
// herdr (ALMA_GO_HERDR=1, s.Runtime != nil): single-shot, dedup naming,
// multipart upload, --to resolution, and 404/409 errors.
func TestPutRuntimeLocalAndMultipart(t *testing.T) {
	dataDir := t.TempDir()
	paneDir := t.TempDir()
	homeDir := t.TempDir()
	snapObj, _ := jsonx.Parse([]byte(`{"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","cwd":` + jsonx.MarshalString(paneDir) + `},{"pane_id":"w1:p2","tab_id":"w1:t2","workspace_id":"w1"}]}`))
	old := &fakeBackend{
		socket:  "/x/herdr.sock",
		sockets: []string{"/x/herdr.sock"},
		snap:    func(*fakeBackend) (*jsonx.Object, error) { return snapObj.(*jsonx.Object).Clone(), nil },
	}
	rt := NewRuntime(RuntimeOptions{
		DataDir:         dataDir,
		Old:             old,
		NoCore:          true,
		Hub:             HerdrHubOptions{Present: func(p string) bool { return p == "/x/herdr.sock" }},
		Getenv:          func(string) string { return "" },
		Home:            homeDir,
		Lsof:            func(...string) string { return "" },
		ClaudeProcesses: func(context.Context) []string { return nil },
		ClaudeDirs:      func() []string { return nil },
		CodexHomes:      func() []string { return nil },
		Finders:         func(o SessionNamersOptions) SessionNamersOptions { return o },
	})
	rt.Start()
	t.Cleanup(rt.Stop)
	for !rt.Hub.Online() {
	}

	s := &Service{DataDir: dataDir, Runtime: rt}
	reg := router.New("")
	s.Register(reg)

	// Single-shot put into pane cwd, plus dedup on collision.
	o1 := routetest.Obj(t, reg, "POST", "/api/herdr/put", `{"pane":"w1:p1","name":"note.txt","data":"aGVsbG8="}`, 200)
	want1 := filepath.Join(paneDir, "note.txt")
	if o1.Val("path") != want1 || o1.Val("bytes") != float64(5) {
		t.Fatalf("single put: %s", o1)
	}
	if b, err := os.ReadFile(want1); err != nil || string(b) != "hello" {
		t.Fatalf("file content: %q %v", string(b), err)
	}
	o2 := routetest.Obj(t, reg, "POST", "/api/herdr/put", `{"pane":"w1:p1","name":"note.txt","data":"d29ybGQ="}`, 200)
	want2 := filepath.Join(paneDir, "note (1).txt")
	if o2.Val("path") != want2 || o2.Val("bytes") != float64(5) {
		t.Fatalf("dedup put: %s", o2)
	}

	// Multipart put with --to relative subfolder.
	p1 := routetest.Obj(t, reg, "POST", "/api/herdr/put", `{"pane":"w1:p1","name":"chunked.bin","to":"assets","data":"YWJj","upload":"put-chunk-1234","offset":0,"done":false}`, 200)
	if p1.Val("received") != float64(3) {
		t.Fatalf("part 1: %s", p1)
	}
	p2 := routetest.Obj(t, reg, "POST", "/api/herdr/put", `{"pane":"w1:p1","name":"chunked.bin","to":"assets","data":"ZGVm","upload":"put-chunk-1234","offset":3,"done":true}`, 200)
	wantChunk := filepath.Join(paneDir, "assets", "chunked.bin")
	if p2.Val("path") != wantChunk || p2.Val("bytes") != float64(6) {
		t.Fatalf("part 2: %s", p2)
	}
	if b, err := os.ReadFile(wantChunk); err != nil || string(b) != "abcdef" {
		t.Fatalf("chunked content: %q %v", string(b), err)
	}

	// Pane without cwd -> 409 no_folder; missing pane -> 404 pane_not_found.
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/put", `{"pane":"w1:p2","name":"x.txt","data":"YQ=="}`, 409),
		`{"error":{"code":"no_folder","message":"herdr doesn't say which folder w1:p2 is in; pass an absolute folder with --to"}}`)
	wantJSON(t, routetest.Obj(t, reg, "POST", "/api/herdr/put", `{"pane":"w1:missing","name":"x.txt","data":"YQ=="}`, 404),
		`{"error":{"code":"pane_not_found","message":"pane w1:missing is not open"}}`)
}

// TestPlacePutRemoteMachine verifies remote herdr-core file.read collision
// probing and file.write placement plus the 8 MB size guard.
func TestPlacePutRemoteMachine(t *testing.T) {
	tmp := t.TempDir()
	f1 := filepath.Join(tmp, "part1")
	_ = os.WriteFile(f1, []byte("hi"), 0o600)
	var wrote string
	out, status, code, msg := placePut(putOptions{
		file:    f1,
		bytes:   2,
		name:    "a.txt",
		pane:    "hc:box/t3",
		cwd:     "/home/u/proj",
		machine: "box",
		coreCall: func(method string, params any, _ time.Duration) (any, error) {
			po, _ := jsonx.AsObject(params)
			switch method {
			case "file.read":
				if po.Val("path") == "/home/u/proj/a.txt" {
					return obj("data", "eA=="), nil
				}
				return nil, &RPCError{Code: "not_found", Message: "missing"}
			case "file.write":
				wrote, _ = po.Val("path").(string)
				return obj("path", wrote), nil
			}
			return nil, &RPCError{Code: "unknown", Message: method}
		},
	})
	if status != 0 || code != "" || msg != "" || out.Val("path") != "/home/u/proj/a (1).txt" || out.Val("machine") != "box" || wrote != "/home/u/proj/a (1).txt" {
		t.Fatalf("remote put: status=%d code=%q msg=%q out=%v wrote=%q", status, code, msg, out, wrote)
	}

	// Files over 4 MiB (e.g. 9 MiB) stream in 4 MiB machine.exec chunks instead
	// of failing at the old 8 MiB ceiling.
	f2 := filepath.Join(tmp, "part2")
	big := make([]byte, 9*1024*1024)
	big[0], big[len(big)-1] = 0xAA, 0x55
	_ = os.WriteFile(f2, big, 0o600)
	var execChunks int
	out, status, code, msg = placePut(putOptions{
		file:    f2,
		bytes:   int64(len(big)),
		name:    "clip.mp4",
		pane:    "hc:box/t3",
		cwd:     "/home/u",
		machine: "box",
		coreCall: func(method string, params any, _ time.Duration) (any, error) {
			po, _ := jsonx.AsObject(params)
			switch method {
			case "file.read":
				return nil, &RPCError{Code: "not_found", Message: "missing"}
			case "machine.exec":
				if in, ok := po.Val("input").(string); ok && in != "" {
					execChunks++
				}
				return obj("code", float64(0), "stdout", "L2hvbWUvdS9jbGlwLm1wNAo="), nil
			}
			return nil, &RPCError{Code: "unknown", Message: method}
		},
	})
	if status != 0 || code != "" || msg != "" || out.Val("path") != "/home/u/clip.mp4" || execChunks != 3 {
		t.Fatalf("chunked remote put: status=%d code=%q msg=%q out=%v chunks=%d", status, code, msg, out, execChunks)
	}

	// Over 512 MiB is still refused cleanly with 413 too_large.
	f3 := filepath.Join(tmp, "part3")
	_ = os.WriteFile(f3, []byte("x"), 0o600)
	_, status, code, _ = placePut(putOptions{
		file:    f3,
		bytes:   513 * 1024 * 1024,
		name:    "huge.bin",
		pane:    "hc:box/t3",
		cwd:     "/home/u",
		machine: "box",
	})
	if status != http.StatusRequestEntityTooLarge || code != "too_large" {
		t.Fatalf("remote cap: status=%d code=%q", status, code)
	}
}
