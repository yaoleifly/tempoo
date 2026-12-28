package sidecar

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The test binary doubles as a fake alma-server (ALMA_SERVER_CMD points
// at it): it answers /api/health on ALMA_PORT and reports its environment.
func TestMain(m *testing.M) {
	if os.Getenv("SIDECAR_FAKE_SERVER") == "1" {
		fakeServer()
	}
	os.Exit(m.Run())
}

// fakeServer is the fake alma-server. SIDECAR_FAKE_HANG=1 makes it a server
// that accepts and never answers (an old one whose Node half is gone);
// SIDECAR_FAKE_OFFSET=n listens n ports up, as a server finding its port
// taken does, and says so as server-go does.
func fakeServer() {
	if msg := os.Getenv("SIDECAR_FAKE_FAIL"); msg != "" {
		fmt.Println("[alma-server] starting")
		fmt.Fprintln(os.Stderr, msg)
		os.Exit(1)
	}
	port, _ := strconv.Atoi(os.Getenv("ALMA_PORT"))
	off, _ := strconv.Atoi(os.Getenv("SIDECAR_FAKE_OFFSET"))
	l, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port+off))
	if err != nil {
		os.Exit(2)
	}
	if os.Getenv("SIDECAR_FAKE_HANG") == "1" {
		var held []net.Conn
		for {
			c, err := l.Accept()
			if err != nil {
				os.Exit(0)
			}
			held = append(held, c)
		}
	}
	fmt.Printf("[alma-server] Go server on http://127.0.0.1:%d; Node on 127.0.0.1:1\n", port+off)
	// SIDECAR_FAKE_HEALTHY_AFTER: listening, but not answering healthy
	// until then (a daemon waiting on the keychain).
	healthyAt := time.Now()
	if d, err := time.ParseDuration(os.Getenv("SIDECAR_FAKE_HEALTHY_AFTER")); err == nil {
		healthyAt = healthyAt.Add(d)
	}
	http.HandleFunc("/api/health", func(w http.ResponseWriter, r *http.Request) {
		if time.Now().Before(healthyAt) {
			http.Error(w, "starting", http.StatusServiceUnavailable)
			return
		}
		payload := map[string]any{
			"status":  "ok",
			"dataDir": os.Getenv("ALMA_DATA_DIR"),
		}
		if os.Getenv("ALMA_DAEMON") == "1" {
			payload["daemon"] = true
		}
		if v := os.Getenv("SIDECAR_FAKE_VERSION"); v != "" {
			payload["version"] = v
		}
		if gv := os.Getenv("SIDECAR_FAKE_GO_VERSION"); gv != "" {
			payload["goVersion"] = gv
		}
		if os.Getenv("SIDECAR_FAKE_VERSION_MISMATCH") == "1" {
			payload["versionMismatch"] = true
		}
		if ep := os.Getenv("SIDECAR_FAKE_EXEC"); ep != "" {
			payload["execPath"] = ep
		}
		if u := os.Getenv("SIDECAR_FAKE_UID"); u != "" {
			if n, err := strconv.Atoi(u); err == nil {
				payload["uid"] = n
			}
		} else if uid := os.Getuid(); uid >= 0 {
			payload["uid"] = uid
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(payload)
	})
	http.Serve(l, nil)
	os.Exit(0)
}

func freePort(t *testing.T) int {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}

func TestResolveBundle(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "alma-server")
	node := filepath.Join(dir, "runtime", "node")
	if runtime.GOOS == "windows" {
		node += ".exe"
	}
	if resolveBundle(dir) != nil {
		t.Fatal("resolved an empty bundle")
	}
	for _, p := range []string{node, filepath.Join(dir, "lib", "server.mjs")} {
		os.MkdirAll(filepath.Dir(p), 0o755)
		os.WriteFile(p, nil, 0o755)
	}
	l := resolveBundle(dir)
	if l == nil || !l.Bundled || !l.GoMissing || l.Name != node || len(l.Args) != 1 || !strings.HasSuffix(l.Args[0], "server.mjs") {
		t.Fatalf("launch %+v", l)
	}
	if !strings.Contains(strings.Join(l.Env, "\n"), "ALMA_RESOURCES_PATH="+filepath.Join(dir, "resources")) || !slices.Contains(l.Env, "ALMA_APP_PATH="+dir) {
		t.Fatalf("env %v", l.Env)
	}

	// With the Go server bundled, it starts and runs Node; ALMA_GO_SERVER=0
	// starts Node alone.
	goServer := filepath.Join(dir, "go", "alma-server")
	if runtime.GOOS == "windows" {
		goServer += ".exe"
	}
	os.MkdirAll(filepath.Dir(goServer), 0o755)
	os.WriteFile(goServer, nil, 0o755)
	l = resolveBundle(dir)
	if l == nil || !l.Bundled || !l.GoServer || l.GoMissing || l.BundleDir != dir || l.Name != goServer || len(l.Args) != 0 ||
		!slices.Contains(l.Env, "ALMA_NODE_BIN="+node) || !slices.Contains(l.Env, "ALMA_NODE_SERVER="+filepath.Join(dir, "lib", "server.mjs")) ||
		!slices.Contains(l.Env, "ALMA_APP_PATH="+dir) {
		t.Fatalf("Go launch %+v", l)
	}
	t.Setenv("ALMA_GO_SERVER", "0")
	if l = resolveBundle(dir); l == nil || l.Name != node || l.GoMissing {
		t.Fatalf("ALMA_GO_SERVER=0 launch %+v", l)
	}
}

func TestBundleDir(t *testing.T) {
	if runtime.GOOS == "darwin" {
		if got := BundleDir("/Applications/Alma.app/Contents/MacOS/Alma"); got != "/Applications/Alma.app/Contents/Resources/alma-server" {
			t.Fatal(got)
		}
		return
	}
	exe := filepath.Join(t.TempDir(), "alma")
	if got := BundleDir(exe); got != filepath.Join(filepath.Dir(exe), "alma-server") {
		t.Fatal(got)
	}
}

func TestStartWithoutAttach(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("ALMA_SERVER_CMD", exe)
	port := freePort(t)
	data := t.TempDir()
	s, err := StartWith(context.Background(), Options{Port: port, DataDir: data, Env: []string{"SIDECAR_FAKE_SERVER=1"}})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Stop()
	if !s.Owned || s.Port != port {
		t.Fatalf("server %+v", s)
	}
	resp, err := http.Get(s.BaseURL + "/api/health")
	if err != nil {
		t.Fatal(err)
	}
	var b strings.Builder
	buf := make([]byte, 512)
	n, _ := resp.Body.Read(buf)
	b.Write(buf[:n])
	resp.Body.Close()
	if !strings.Contains(b.String(), filepath.Base(data)) {
		t.Fatalf("server did not get the data dir: %s", b.String())
	}
	// Attach finds the running one instead of starting another.
	s2, err := StartWith(context.Background(), Options{Port: port, Attach: true})
	if err != nil || s2.Owned {
		t.Fatalf("attach: %+v %v", s2, err)
	}
}

func TestCommandStripsBundleIdentifier(t *testing.T) {
	t.Setenv("__CFBundleIdentifier", "com.yetone.alma")
	cmd := command(&Launch{Name: "node", Args: []string{"server.mjs"}, Env: []string{"EXTRA=1"}}, 23001, Options{})
	for _, kv := range cmd.Env {
		if strings.HasPrefix(kv, "__CFBundleIdentifier=") {
			t.Fatalf("sidecar command inherited %q", kv)
		}
	}
	if !slices.Contains(cmd.Env, "ALMA_PORT=23001") || !slices.Contains(cmd.Env, "EXTRA=1") {
		t.Fatalf("missing expected env entries: %v", cmd.Env)
	}
}
