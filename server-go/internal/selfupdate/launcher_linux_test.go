package selfupdate

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestLauncherServer is the server of TestServiceStartsDownloadedCopy: the
// first copy installs the next and asks for a restart, the next cleans up.
func TestLauncherServer(t *testing.T) {
	pending := os.Getenv("ALMA_TEST_PENDING")
	if pending == "" {
		t.Skip("run by TestServiceStartsDownloadedCopy")
	}
	home, versions := os.Getenv("ALMA_SERVER_HOME"), os.Getenv("ALMA_SERVER_VERSIONS")
	if os.Rename(pending, filepath.Join(versions, "0.4.1200")) == nil {
		os.Exit(RelaunchExitCode)
	}
	u := New(Options{Current: filepath.Base(home), Arch: "x64", Platform: "linux", VersionsDir: versions, Home: home})
	u.MarkHealthy()
	u.Cleanup()
	os.WriteFile(os.Getenv("ALMA_TEST_RAN"), []byte(filepath.Base(home)), 0o644)
	os.Exit(0)
}

// The real launcher, started the way a service whose ExecStart names a
// downloaded copy starts it: after an update that path must still start.
func TestServiceStartsDownloadedCopy(t *testing.T) {
	script, err := os.ReadFile("../../../electron/headless/alma-server-launcher.sh")
	if err != nil {
		t.Skip(err)
	}
	tmp := t.TempDir()
	data, pending, ran := filepath.Join(tmp, "data"), filepath.Join(tmp, "next"), filepath.Join(tmp, "ran")
	versions := filepath.Join(data, "server", "versions")
	copyAt := func(root, version string) {
		for name, text := range map[string]string{
			"VERSION":         version + "\n",
			"bin/alma-server": string(script),
			"runtime/node":    "#!/bin/sh\n",
			"lib/server.mjs":  "",
			"go/alma-server":  "#!/bin/sh\nexec '" + os.Args[0] + "' -test.run '^TestLauncherServer$'\n",
		} {
			p := filepath.Join(root, name)
			os.MkdirAll(filepath.Dir(p), 0o755)
			if err := os.WriteFile(p, []byte(text), 0o755); err != nil {
				t.Fatal(err)
			}
		}
	}
	copyAt(filepath.Join(versions, "0.4.1100"), "0.4.1100")
	copyAt(pending, "0.4.1200")
	service := filepath.Join(versions, "0.4.1100", "bin", "alma-server")
	for _, start := range []string{"first", "after the update"} {
		os.Remove(ran)
		cmd := exec.Command(service, "serve", "--data-dir", data)
		cmd.Env = append(os.Environ(), "ALMA_TEST_PENDING="+pending, "ALMA_TEST_RAN="+ran, "HOME="+tmp)
		out, err := cmd.CombinedOutput()
		got, _ := os.ReadFile(ran)
		if err != nil || strings.TrimSpace(string(got)) != "0.4.1200" {
			t.Fatalf("%s start: %v, ran %q\n%s", start, err, got, out)
		}
	}
}
