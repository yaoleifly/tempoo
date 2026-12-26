package sidecar

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestFa6PathCacheHitAndInvalidate(t *testing.T) {
	tmp := t.TempDir()
	home := filepath.Join(tmp, "home")
	data := filepath.Join(tmp, "data")
	if err := os.MkdirAll(home, 0o755); err != nil {
		t.Fatal(err)
	}
	zshrc := filepath.Join(home, ".zshrc")
	if err := os.WriteFile(zshrc, []byte("export PATH=$PATH:/opt/test\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("ALMA_DATA_DIR", data)
	t.Setenv("SHELL", "/bin/zsh")
	t.Setenv("ALMA_FA6_NO_PATH_CACHE", "")

	if _, ok := fa6LoadCachedPath(); ok {
		t.Fatal("expected cold cache miss")
	}

	want := "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin"
	fa6SaveCachedPath(want)

	got, ok := fa6LoadCachedPath()
	if !ok || got != want {
		t.Fatalf("cache hit = (%q, %v), want (%q, true)", got, ok, want)
	}

	// Mutating .zshrc must invalidate the cached PATH immediately.
	future := time.Now().Add(2 * time.Second)
	if err := os.WriteFile(zshrc, []byte("export PATH=$PATH:/opt/test2\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(zshrc, future, future); err != nil {
		t.Fatal(err)
	}
	if _, ok := fa6LoadCachedPath(); ok {
		t.Fatal("expected cache invalidation after .zshrc update")
	}

	// Re-save and verify $SHELL change also invalidates.
	fa6SaveCachedPath(want)
	t.Setenv("SHELL", "/bin/bash")
	if _, ok := fa6LoadCachedPath(); ok {
		t.Fatal("expected cache invalidation after $SHELL change")
	}
}
