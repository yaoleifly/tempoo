package sidecar

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestTempooIsolationDefaults(t *testing.T) {
	if DefaultPort == 23001 {
		t.Fatal("DefaultPort must not collide with official Alma (23001)")
	}
	if DefaultPort != 23101 {
		t.Fatalf("DefaultPort = %d, want 23101", DefaultPort)
	}
	t.Setenv("ALMA_DATA_DIR", "/tmp/custom-tempoo-data")
	if got := DataDir(); got != "/tmp/custom-tempoo-data" {
		t.Fatalf("DataDir() with env = %q, want /tmp/custom-tempoo-data", got)
	}
	t.Setenv("ALMA_DATA_DIR", "")
	if runtime.GOOS == "darwin" {
		got := DataDir()
		if !strings.HasSuffix(got, filepath.Join("Application Support", "Tempoo")) {
			t.Fatalf("DataDir() on darwin = %q, want suffix Application Support/Tempoo", got)
		}
	}
}

func TestTempooCLIWrapperDoesNotClobberAlma(t *testing.T) {
	bundle := t.TempDir()
	cli := filepath.Join(bundle, "resources", "cli", "alma")
	if err := os.MkdirAll(filepath.Dir(cli), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cli, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	p, _, ok := fa6CLIWrapper(bundle, "/Users/test", "/Users/test/AppData/Local", "darwin", "")
	if !ok {
		t.Fatal("expected ok = true")
	}
	if filepath.Base(p) != "tempoo" {
		t.Fatalf("cli wrapper path = %q, want basename tempoo", p)
	}
}
