package sidecar

import (
	"os"
	"path/filepath"
	"testing"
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
