package sidecar

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestFa6CLIWrapper(t *testing.T) {
	bundle := t.TempDir()
	if _, _, ok := fa6CLIWrapper(bundle, "/h", `C:\L`, "darwin", ""); ok {
		t.Fatal("a wrapper without a bundled CLI")
	}
	cli := filepath.Join(bundle, "resources", "cli", "alma")
	_ = os.MkdirAll(filepath.Dir(cli), 0o755)
	_ = os.WriteFile(cli, []byte("x"), 0o644)
	bun := filepath.Join(bundle, "resources", "bun", "bun")

	path, content, ok := fa6CLIWrapper(bundle, "/h", "", "linux", "")
	if !ok || path != filepath.Join("/h", ".local", "bin", "tempoo") || content != "#!/bin/bash\nexec \""+fa6ShellQuote(bun)+"\" \""+fa6ShellQuote(cli)+"\" \"$@\"\n" {
		t.Errorf("posix: %q %q", path, content)
	}
	// cli-wrapper.ts posixCliWrapperContent('/m/bun', '/m/cli', '/a/Al"ma.AppImage')
	want := "#!/bin/bash\n" +
		"if [ ! -x \"/m/bun\" ]; then\n" +
		"    echo \"alma: Alma is not running. Start it first: \\\"/a/Al\\\"ma.AppImage\\\"\" >&2\n" +
		"    echo \"      App flags go to the AppImage itself, e.g. \\\"/a/Al\\\"ma.AppImage\\\" --ozone-platform=x11\" >&2\n" +
		"    exit 1\n" +
		"fi\n" +
		"exec \"/m/bun\" \"/m/cli\" \"$@\"\n"
	if got := fa6PosixWrapper("/m/bun", "/m/cli", `/a/Al"ma.AppImage`); got != want {
		t.Errorf("AppImage:\n%s\nwant\n%s", got, want)
	}
	path, content, _ = fa6CLIWrapper(bundle, "/h", `C:\L`, "windows", "")
	if path != filepath.Join(`C:\L`, "Alma", "bin", "alma.cmd") || content != "@echo off\r\n\""+filepath.Join(bundle, "resources", "bun", "bun.exe")+"\" \""+cli+"\" %*\r\n" {
		t.Errorf("windows: %q %q", path, content)
	}
	if !fa6PathHas(`C:\a;c:\l\alma\bin\;D:\x`, `C:\L\Alma\bin`) || fa6PathHas(`C:\a`, `C:\L\Alma\bin`) {
		t.Error("fa6PathHas")
	}
}

// fa6InstallFixture puts a bundled CLI next to the test binary and points HOME
// at an empty folder, and returns the bundled CLI, the wrapper's path and the
// wrapper's content.
func fa6InstallFixture(t *testing.T) (cli, path, content string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("Fa6InstallCLI changes the user's PATH on Windows")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	bundle := BundleDir(exe)
	if _, err := os.Lstat(bundle); err == nil {
		t.Skipf("%s exists already", bundle)
	}
	t.Cleanup(func() { _ = os.RemoveAll(bundle) })
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("APPIMAGE", "")
	t.Setenv("ALMA_FA6_NO_CLI", "")
	cli = filepath.Join(bundle, "resources", "cli", "alma")
	fa6WriteTestFile(t, cli, "bundled CLI")
	path, content, ok := fa6CLIWrapper(bundle, home, "", runtime.GOOS, "")
	if !ok {
		t.Fatal("no wrapper for the bundled CLI")
	}
	return cli, path, content
}

func fa6WriteTestFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
}

func fa6TestSymlink(t *testing.T, target, path string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err != nil {
		t.Skipf("symlinks unavailable: %v", err)
	}
}

// fa6CheckWrapper checks that path is the wrapper itself, a regular
// executable file.
func fa6CheckWrapper(t *testing.T, path, content string) {
	t.Helper()
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !st.Mode().IsRegular() || st.Mode().Perm()&0o100 == 0 {
		t.Errorf("wrapper mode = %v, want a regular executable file", st.Mode())
	}
	if b, err := os.ReadFile(path); err != nil || string(b) != content {
		t.Errorf("wrapper = %q (%v), want %q", b, err, content)
	}
}

// Issue #226: ~/.local/bin/alma linked to the bundled CLI, and the install
// wrote the wrapper over the CLI inside the signed app.
func TestFa6InstallCLIReplacesLinkToBundledCLI(t *testing.T) {
	cli, path, content := fa6InstallFixture(t)
	fa6TestSymlink(t, cli, path)
	Fa6InstallCLI()
	if b, err := os.ReadFile(cli); err != nil || string(b) != "bundled CLI" {
		t.Errorf("bundled CLI = %q (%v), want it untouched", b, err)
	}
	fa6CheckWrapper(t, path, content)
}

func TestFa6InstallCLIReplacesDanglingLink(t *testing.T) {
	_, path, content := fa6InstallFixture(t)
	fa6TestSymlink(t, filepath.Join(t.TempDir(), "gone", "alma"), path)
	Fa6InstallCLI()
	fa6CheckWrapper(t, path, content)
}

func TestFa6InstallCLIRegularFile(t *testing.T) {
	_, path, content := fa6InstallFixture(t)
	Fa6InstallCLI() // a first install
	fa6CheckWrapper(t, path, content)

	// The right content already: not written again.
	old := time.Now().Add(-time.Hour).Truncate(time.Second)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Fatal(err)
	}
	Fa6InstallCLI()
	if st, err := os.Stat(path); err != nil || !st.ModTime().Equal(old) {
		t.Errorf("an up-to-date wrapper was written again (%v)", err)
	}

	// Another app's wrapper, not executable: rewritten.
	fa6WriteTestFile(t, path, "old wrapper")
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatal(err)
	}
	Fa6InstallCLI()
	fa6CheckWrapper(t, path, content)
}
