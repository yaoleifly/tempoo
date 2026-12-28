//go:build windows

package herdr

import (
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"
)

// Another process's folder, read from that process.
func TestProcessFolder(t *testing.T) {
	dir := t.TempDir()
	cmd := exec.Command("ping.exe", "-n", "20", "127.0.0.1")
	cmd.Dir = dir
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() { cmd.Process.Kill(); cmd.Wait() }()
	got := ""
	for i := 0; i < 50 && got == ""; i++ {
		got = processFolder(cmd.Process.Pid)
		time.Sleep(20 * time.Millisecond)
	}
	if !strings.EqualFold(got, dir) {
		t.Fatalf("processFolder = %q, want %q", got, dir)
	}
	own, _ := os.Getwd()
	if got := processFolder(os.Getpid()); !strings.EqualFold(got, own) {
		t.Fatalf("own folder = %q, want %q", got, own)
	}
	if got := processFolder(4); got != "" { // System
		t.Fatalf("folder of the system process = %q", got)
	}
}
