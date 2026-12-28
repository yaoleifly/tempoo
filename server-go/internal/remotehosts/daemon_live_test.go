//go:build !windows

package remotehosts

// Explicit opt-in: exercises the real SSH transport against a host the caller
// authorizes, without reading/writing project files or touching the app DB.

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/routetest"
)

func TestLiveRemoteTreeTimeoutIsolation(t *testing.T) {
	target, workspace, proof := os.Getenv("ALMA_LIVE_SSH_HOST"), os.Getenv("ALMA_LIVE_SSH_WORKSPACE"), os.Getenv("ALMA_LIVE_SSH_PROOF")
	if target == "" || workspace == "" || proof == "" {
		t.Skip("set ALMA_LIVE_SSH_HOST, ALMA_LIVE_SSH_WORKSPACE and ALMA_LIVE_SSH_PROOF for an authorized live test")
	}
	if runtime.GOOS == "windows" {
		t.Skip("SIGSTOP fault injection requires Unix")
	}
	db := routetest.DB(t, sshSchema)
	if _, err := db.Exec(`INSERT INTO remote_hosts VALUES ('live','live',?,NULL,NULL,'manual','x','x')`, target); err != nil {
		t.Fatal(err)
	}
	ds := &Daemons{DB: func() *sql.DB { return db }}
	ctx, cancel := context.WithTimeout(context.Background(), 170*time.Second)
	defer cancel()
	if _, err := ds.Call(ctx, "live", "hello", nil, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	warmStart := time.Now()
	tree, err := ds.Call(ctx, "live", "tree", map[string]any{"path": workspace}, DaemonCallTimeout)
	if err != nil {
		t.Fatal(err)
	}
	d := ds.get("live")
	d.mu.Lock()
	p := d.proc
	d.mu.Unlock()
	defer func() { d.mu.Lock(); current := d.proc; d.mu.Unlock(); d.dropProc(current); d.dropProc(p) }()
	h, _ := ds.host("live")
	result := map[string]any{"backend": "go", "phase": "helper-ready", "helperPID": p.cmd.Process.Pid, "masterBefore": masterUp(*h), "treeBytes": len(tree), "normalTreeSeconds": time.Since(warmStart).Seconds()}
	save := func() {
		b, _ := json.MarshalIndent(result, "", "  ")
		if err := os.WriteFile(proof, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := p.cmd.Process.Signal(syscall.SIGSTOP); err != nil {
		t.Fatal(err)
	}
	result["phase"] = "paused"
	result["startedAt"] = time.Now().UTC().Format(time.RFC3339Nano)
	save()
	start := time.Now()
	_, err = ds.Call(ctx, "live", "tree", map[string]any{"path": workspace}, DaemonCallTimeout)
	result["timeoutSeconds"] = time.Since(start).Seconds()
	if err == nil || !strings.Contains(err.Error(), "timed out (tree)") {
		t.Fatalf("expected tree RPC timeout, got %v", err)
	}
	result["error"] = err.Error()
	result["masterAfter"] = masterUp(*h)
	if result["masterBefore"] == true && result["masterAfter"] != true {
		t.Fatal("helper timeout closed the app's shared master")
	}
	if _, err := ds.Call(ctx, "live", "hello", nil, 15*time.Second); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	replacement := d.proc
	d.mu.Unlock()
	if replacement == p {
		t.Fatal("timed-out helper was reused")
	}
	result["replacementPID"] = replacement.cmd.Process.Pid
	result["phase"] = "passed"
	save()
}
