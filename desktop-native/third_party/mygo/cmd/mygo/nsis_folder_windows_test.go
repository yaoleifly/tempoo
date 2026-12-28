package main

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
	"unsafe"
)

// TestInstallerFolderPage runs a real installer in a folder its user can't
// write in, as C:\Program Files is without administrator rights, and clicks
// through it. It needs MYGO_TEST_NSIS=1: it downloads NSIS when there is
// none, and installs a small fixture for the user, which it removes again.
func TestInstallerFolderPage(t *testing.T) {
	if os.Getenv("MYGO_TEST_NSIS") == "" {
		t.Skip("MYGO_TEST_NSIS is not set")
	}
	compiler, err := nsisCompiler()
	if err != nil {
		t.Fatal(err)
	}
	const name = "Mygo Folder Test"
	dir := t.TempDir()
	payload := filepath.Join(dir, "fixture.exe")
	if err := os.WriteFile(payload, []byte("not a program"), 0o644); err != nil {
		t.Fatal(err)
	}
	denied := filepath.Join(dir, "denied")
	if err := os.Mkdir(denied, 0o755); err != nil {
		t.Fatal(err)
	}
	icacls := func(args ...string) {
		if out, err := exec.Command("icacls", append([]string{denied}, args...)...).CombinedOutput(); err != nil {
			t.Fatalf("icacls %v: %v\n%s", args, err, out)
		}
	}
	// *S-1-1-0 is Everyone. A denial holds for administrators too.
	icacls("/deny", "*S-1-1-0:(OI)(CI)(W)")
	defer icacls("/remove:d", "*S-1-1-0")
	own := filepath.Join(os.Getenv("LOCALAPPDATA"), "Programs", name)
	// The shortcut comes after every file.
	lnk := filepath.Join(os.Getenv("APPDATA"), `Microsoft\Windows\Start Menu\Programs`, name+".lnk")
	for _, f := range []string{own, lnk} {
		if fileExists(f) {
			t.Fatalf("%s is there already: remove it first", f)
		}
	}
	uninstall := func(t *testing.T) {
		// NSIS takes _?= only as the last words of the line, without quotes.
		// It makes the uninstaller stay where it is, so Run waits for it.
		exe := filepath.Join(own, "Uninstall.exe")
		cmd := exec.Command(exe)
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: `"` + exe + `" /S _?=` + own}
		if err := cmd.Run(); err != nil {
			t.Errorf("uninstall: %v", err)
		}
		_ = os.RemoveAll(own) // the uninstaller itself
		if fileExists(lnk) {
			t.Errorf("%s is left behind", lnk)
		}
	}

	build := func(t *testing.T, edit func(string) string) string {
		c := &Config{Name: name, Slug: "mygo-folder-test", Identifier: "dev.mygo.foldertest", Version: "1.0.0"}
		setup := filepath.Join(dir, "setup.exe")
		script, err := installerScript(c, setup, "fixture.exe", "  File "+nsisString(payload)+"\n", "", "")
		if err != nil {
			t.Fatal(err)
		}
		nsi := filepath.Join(dir, "setup.nsi")
		if err := os.WriteFile(nsi, []byte(edit(script)), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(compiler, "/V2", nsi).CombinedOutput(); err != nil {
			t.Fatalf("makensis: %v\n%s", err, out)
		}
		return setup
	}
	open := func(t *testing.T, setup string) (*exec.Cmd, uintptr) {
		cmd := exec.Command(setup)
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
		w := waitDialog(t, cmd.Process.Pid, 0)
		var edit uintptr
		for end := time.Now().Add(20 * time.Second); edit == 0; time.Sleep(50 * time.Millisecond) {
			if edit = folderField(w); edit == 0 && time.Now().After(end) {
				t.Fatal("no folder page")
			}
		}
		setText(edit, filepath.Join(denied, name))
		return cmd, w
	}

	t.Run("without the check", func(t *testing.T) {
		setup := build(t, func(s string) string {
			return strings.Replace(s, "!define MUI_PAGE_CUSTOMFUNCTION_LEAVE CheckInstallDir\n", "", 1)
		})
		cmd, w := open(t, setup)
		click(w, 1)
		box := waitDialog(t, cmd.Process.Pid, w)
		if msg := boxText(box); !strings.Contains(msg, "Error opening file for writing") {
			t.Fatalf("the box says %q", msg)
		}
	})

	t.Run("with it", func(t *testing.T) {
		cmd, w := open(t, build(t, func(s string) string { return s }))
		click(w, 1)
		box := waitDialog(t, cmd.Process.Pid, w)
		msg := boxText(box)
		t.Log(msg)
		for _, want := range []string{"can't write to this folder", filepath.Join(denied, name), "administrator rights", own} {
			if !strings.Contains(msg, want) {
				t.Errorf("the box doesn't say %q", want)
			}
		}
		procPostMessage.Call(box, wmClose, 0, 0)
		for end := time.Now().Add(20 * time.Second); text(folderField(w)) != own; time.Sleep(50 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatalf("the page has %q, want %q", text(folderField(w)), own)
			}
		}
		click(w, 1)
		defer uninstall(t)
		for end := time.Now().Add(90 * time.Second); !fileExists(lnk); time.Sleep(100 * time.Millisecond) {
			if time.Now().After(end) {
				t.Fatal("the second click didn't install")
			}
		}
		for _, f := range []string{"fixture.exe", "Uninstall.exe"} {
			if !fileExists(filepath.Join(own, f)) {
				t.Errorf("%s is not installed", f)
			}
		}
		if fileExists(filepath.Join(own, "mygo-write-test.tmp")) {
			t.Error("the check left its file behind")
		}
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	})

	// An update runs the installer with no page, so nothing is asked.
	t.Run("silent", func(t *testing.T) {
		setup := build(t, func(s string) string { return s })
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		defer uninstall(t)
		if out, err := exec.CommandContext(ctx, setup, "/S").CombinedOutput(); err != nil {
			t.Fatalf("setup /S: %v\n%s", err, out)
		}
		if !fileExists(filepath.Join(own, "fixture.exe")) {
			t.Error("fixture.exe is not installed")
		}
	})
}

const (
	wmSetText = 0x000C
	wmGetText = 0x000D
	wmClose   = 0x0010
	wmCommand = 0x0111
)

var (
	user32                = syscall.NewLazyDLL("user32.dll")
	procEnumWindows       = user32.NewProc("EnumWindows")
	procWindowProcess     = user32.NewProc("GetWindowThreadProcessId")
	procGetClassName      = user32.NewProc("GetClassNameW")
	procFindWindowEx      = user32.NewProc("FindWindowExW")
	procGetDlgItem        = user32.NewProc("GetDlgItem")
	procSendMessage       = user32.NewProc("SendMessageW")
	procPostMessage       = user32.NewProc("PostMessageW")
	procIsWindowVisible   = user32.NewProc("IsWindowVisible")
	procGetWindowText     = user32.NewProc("GetWindowTextW")
	enumWindowsPid        uint32
	enumWindowsSeen       []string
	enumWindowsNot, found uintptr
	enumWindows           = syscall.NewCallback(func(w, _ uintptr) uintptr {
		var pid uint32
		procWindowProcess.Call(w, uintptr(unsafe.Pointer(&pid)))
		var class [64]uint16
		procGetClassName.Call(w, uintptr(unsafe.Pointer(&class[0])), uintptr(len(class)))
		visible, _, _ := procIsWindowVisible.Call(w)
		if pid == enumWindowsPid {
			var title [128]uint16
			procGetWindowText.Call(w, uintptr(unsafe.Pointer(&title[0])), uintptr(len(title)))
			enumWindowsSeen = append(enumWindowsSeen, fmt.Sprint(syscall.UTF16ToString(class[:]), "|", syscall.UTF16ToString(title[:]), "|", visible))
		}
		if pid == enumWindowsPid && w != enumWindowsNot && syscall.UTF16ToString(class[:]) == "#32770" {
			found = w
			return 0
		}
		return 1
	})
)

// waitDialog waits for a dialog of the process other than not.
func waitDialog(t *testing.T, pid int, not uintptr) uintptr {
	t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(50 * time.Millisecond) {
		enumWindowsPid, enumWindowsNot, found, enumWindowsSeen = uint32(pid), not, 0, nil
		procEnumWindows.Call(enumWindows, 0)
		if found != 0 {
			return found
		}
	}
	t.Fatalf("no dialog; windows seen: %q", enumWindowsSeen)
	return 0
}

// folderField is the text field of the folder page, or 0 on another page.
func folderField(w uintptr) uintptr {
	class, _ := syscall.UTF16PtrFromString("#32770")
	page, _, _ := procFindWindowEx.Call(w, 0, uintptr(unsafe.Pointer(class)), 0)
	if page == 0 {
		return 0
	}
	edit, _, _ := procGetDlgItem.Call(page, 1019)
	return edit
}

func click(w uintptr, id uintptr) {
	button, _, _ := procGetDlgItem.Call(w, id)
	procPostMessage.Call(w, wmCommand, id, button)
}

func setText(w uintptr, s string) {
	p, _ := syscall.UTF16PtrFromString(s)
	procSendMessage.Call(w, wmSetText, 0, uintptr(unsafe.Pointer(p)))
}

func text(w uintptr) string {
	var b [2048]uint16
	procSendMessage.Call(w, wmGetText, uintptr(len(b)), uintptr(unsafe.Pointer(&b[0])))
	return syscall.UTF16ToString(b[:])
}

// boxText is what a message box says.
func boxText(w uintptr) string {
	label, _, _ := procGetDlgItem.Call(w, 0xFFFF)
	return text(label)
}
