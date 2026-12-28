//go:build windows

package terminal

import (
	"os"
	"strings"
	"testing"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func cmdSpec(t *testing.T, args ...string) Spec {
	return Spec{
		File: "cmd.exe",
		Args: args,
		Cwd:  t.TempDir(),
		Env:  []string{"SystemRoot=" + os.Getenv("SystemRoot"), "Path=" + os.Getenv("SystemRoot") + `\System32`, "PROMPT=$G", "ALMA_T=yes"},
	}
}

func waitFor(t *testing.T, what string, d time.Duration, ok func() bool) {
	t.Helper()
	deadline := time.Now().Add(d)
	for !ok() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestArgsToCommandLine(t *testing.T) {
	for _, tc := range []struct {
		file string
		args []string
		want string
	}{
		{"cmd.exe", nil, "cmd.exe"},
		{`C:\Program Files\sh.exe`, []string{"-c", "echo hi"}, `"C:\Program Files\sh.exe" -c "echo hi"`},
		{"a", []string{"", `say "x"`, `"quoted arg"`, `trail\`, `sp ace\`}, `a "" "say \"x\"" \"quoted arg\" trail\ "sp ace\\"`},
	} {
		if got := argsToCommandLine(tc.file, tc.args); got != tc.want {
			t.Errorf("argsToCommandLine(%q, %q) = %s, want %s", tc.file, tc.args, got, tc.want)
		}
	}
}

func TestConPTYMissingShell(t *testing.T) {
	_, err := startProc(Spec{File: "no-such-shell.exe", Cwd: `C:\`}, 80, 24)
	if err == nil || err.Error() != "File not found: " {
		t.Fatalf("relative: %v", err)
	}
	_, err = startProc(Spec{File: `C:\no\such.exe`, Cwd: `C:\`}, 80, 24)
	if err == nil || err.Error() != `File not found: C:\no\such.exe` {
		t.Fatalf("absolute: %v", err)
	}
}

// A bare name with no extension ("ssh", a remote workspace's terminal) is
// found on Path as name.exe (Discord: Ray).
func TestConPTYBareNameOnPath(t *testing.T) {
	m := NewManager(nil)
	defer m.Shutdown()
	spec := cmdSpec(t, "/c", "echo bare & exit /b 0")
	spec.File = "cmd"
	s, err := m.create(spec, "ws1", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "exit", 15*time.Second, func() bool { return m.get(s.id) == nil })
	if !strings.Contains(s.sb.s, "bare") {
		t.Fatalf("output %q", s.sb.s)
	}
}

func TestConPTYOutputAndExitCode(t *testing.T) {
	m := NewManager(nil)
	defer m.Shutdown()
	s, err := m.create(cmdSpec(t, "/c", "echo hi %ALMA_T% & exit /b 3"), "ws1", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "exit", 15*time.Second, func() bool { return m.get(s.id) == nil })
	if !strings.Contains(s.sb.s, "hi yes") {
		t.Fatalf("output %q", s.sb.s)
	}
	if err := s.proc.Resize(90, 30); err == nil || err.Error() != "Cannot resize a pty that has already exited" {
		t.Fatalf("resize after exit: %v", err)
	}
}

func TestConPTYExitCodeAndInputResize(t *testing.T) {
	m := NewManager(nil)
	defer m.Shutdown()
	s, err := m.create(cmdSpec(t), "ws1", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	if !m.resize(s.id, 101, 33, nil) {
		t.Fatal("resize")
	}
	m.write(s.id, []byte("mode con\r"))
	waitFor(t, "mode con", 15*time.Second, func() bool {
		sb, _ := m.scrollback(s.id)
		return strings.Contains(sb, "101") && strings.Contains(sb, "33")
	})
	p := s.proc
	m.write(s.id, []byte("exit 7\r"))
	waitFor(t, "exit", 15*time.Second, func() bool { return m.get(s.id) == nil })
	if code := p.Wait(); code != 7 {
		t.Fatalf("exit code %d", code)
	}
}

func TestConPTYStartsAtTheClientsSize(t *testing.T) {
	has := func(cols, rows string) func(string) bool {
		return func(out string) bool { return strings.Contains(out, cols) && strings.Contains(out, rows) }
	}
	spec := cmdSpec(t, "/k", "mode con")
	checkCreatedAt(t, spec, `{"workspaceId":"w1","cols":101,"rows":33}`, has("101", "33"), 1)
	checkCreatedAt(t, spec, `{"workspaceId":"w1"}`, has("80", "24"), 2)
}

func TestConPTYKillTakesTheTree(t *testing.T) {
	m := NewManager(nil)
	defer m.Shutdown()
	s, err := m.create(cmdSpec(t), "ws1", nil, nil, false, false)
	if err != nil {
		t.Fatal(err)
	}
	// A child of the shell that runs long: the kill must take it too.
	m.write(s.id, []byte("start /b ping -n 120 127.0.0.1 >nul & echo STARTED\r"))
	waitFor(t, "start", 15*time.Second, func() bool { sb, _ := m.scrollback(s.id); return strings.Count(sb, "STARTED") >= 2 })
	pid := findChild(t, s.proc.(*conPTY).process, "PING.EXE")
	h, err := windows.OpenProcess(windows.SYNCHRONIZE, false, pid)
	if err != nil {
		t.Fatalf("open child %d: %v", pid, err)
	}
	defer windows.CloseHandle(h)
	if ok, err := m.kill(s.id); !ok || err != nil {
		t.Fatalf("kill: %v %v", ok, err)
	}
	if ev, _ := windows.WaitForSingleObject(h, 10_000); ev != windows.WAIT_OBJECT_0 {
		t.Fatal("ping outlived the kill")
	}
}

// findChild finds a process named exe whose parent is the shell.
func findChild(t *testing.T, shell windows.Handle, exe string) uint32 {
	t.Helper()
	shellPID, err := windows.GetProcessId(shell)
	if err != nil {
		t.Fatal(err)
	}
	var pid uint32
	waitFor(t, exe, 10*time.Second, func() bool {
		snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
		if err != nil {
			return false
		}
		defer windows.CloseHandle(snap)
		var e windows.ProcessEntry32
		e.Size = uint32(unsafe.Sizeof(e))
		for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
			if e.ParentProcessID == shellPID && strings.EqualFold(windows.UTF16ToString(e.ExeFile[:]), exe) {
				pid = e.ProcessID
				return true
			}
		}
		return false
	})
	return pid
}
