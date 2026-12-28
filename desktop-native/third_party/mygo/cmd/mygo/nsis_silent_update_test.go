package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestInstallerScriptSilentUpdateHardening(t *testing.T) {
	c := &Config{
		Name:       "Alma",
		Slug:       "alma",
		Identifier: "com.yetone.alma",
		Version:    "0.4.2758",
	}
	files := "  File \"C:\\stage\\Alma.exe\"\n  File /r \"C:\\stage\\alma-server\"\n"
	script, err := installerScript(c, `C:\stage\alma-setup-0.4.2758-amd64.exe`, "Alma.exe", files, "", "")
	if err != nil {
		t.Fatalf("installerScript: %v", err)
	}

	// CloseApp must only treat nsExec exit code "0" as success, never silently
	// accept "error", "timeout", or non-zero codes other than "1".
	if strings.Contains(script, `StrCmp $2 "1" 0 done`) {
		t.Fatal("CloseApp still uses StrCmp $2 \"1\" 0 done which ignores PowerShell errors/timeouts")
	}
	if got := strings.Count(script, `StrCmp $2 "0" done`); got != 4 {
		// 2 in CloseApp (interactive check + close), 2 in un.CloseApp.
		t.Fatalf("StrCmp $2 \"0\" done count = %d, want 4", got)
	}

	// Install CloseApp enables pre-flight binary lock check; un.CloseApp does not.
	installFn, rest, ok := strings.Cut(script, "Function un.CloseApp")
	if !ok {
		t.Fatal("missing Function un.CloseApp")
	}
	if !strings.Contains(installFn, `SetEnvironmentVariable(t "MYGO_APP_LOCK_CHECK", t "1")`) {
		t.Fatal("install CloseApp must enable MYGO_APP_LOCK_CHECK=1")
	}
	if !strings.Contains(installFn, `Kernel32::GetCurrentProcessId() i .r2`) || !strings.Contains(installFn, `SetEnvironmentVariable(t "MYGO_INSTALLER_PID", t r2)`) {
		t.Fatal("install CloseApp must pass MYGO_INSTALLER_PID without relying on WMI")
	}
	if !strings.Contains(installFn, `SetEnvironmentVariable(t "MYGO_INSTALLER_EXE", t "$EXEPATH")`) {
		t.Fatal("install CloseApp must pass MYGO_INSTALLER_EXE to avoid self-lock false positives")
	}
	unFn, _, _ := strings.Cut(rest, "FunctionEnd")
	if !strings.Contains(unFn, `SetEnvironmentVariable(t "MYGO_APP_LOCK_CHECK", t "")`) {
		t.Fatal("un.CloseApp must disable MYGO_APP_LOCK_CHECK")
	}

	// Extraction section must wrap File commands and WriteUninstaller with
	// ClearErrors + IfErrors retry + non-zero abort before writing registry metadata.
	sectionStart := strings.Index(script, "\nSection\n")
	sectionEnd := strings.Index(script, "\nSectionEnd\n")
	if sectionStart < 0 || sectionEnd < sectionStart {
		t.Fatal("missing install Section")
	}
	sec := script[sectionStart:sectionEnd]
	for _, want := range []string{
		"  Call CloseApp\n",
		"  mygo_extract_retry:\n",
		"  ClearErrors\n",
		"  SetOverwrite on\n",
		"  SetOutPath \"$INSTDIR\"\n",
		"  File /r \"C:\\stage\\alma-server\"\n",
		"  WriteUninstaller \"$INSTDIR\\Uninstall.exe\"\n",
		"  IfErrors mygo_extract_err mygo_extract_ok\n",
		"  mygo_extract_err:\n",
		"  IntCmp $R0 3 mygo_extract_fail 0 mygo_extract_fail\n",
		"  Goto mygo_extract_retry\n",
		"  mygo_extract_fail:\n",
		"  SetErrorLevel 2\n",
		"  Quit\n",
		"  mygo_extract_ok:\n",
	} {
		if !strings.Contains(sec, want) {
			t.Errorf("install Section missing %q", want)
		}
	}
	for _, line := range strings.Split(sec, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, ";") || strings.HasPrefix(trimmed, "#") {
			continue
		}
		if strings.Contains(trimmed, "SetOverwrite try") {
			t.Fatal("install Section must not use SetOverwrite try (it skips clearing read-only attributes)")
		}
	}
	idxClear := strings.Index(sec, "  ClearErrors\n")
	idxOverwrite := strings.Index(sec, "  SetOverwrite on\n")
	idxFile := strings.Index(sec, "  File /r \"C:\\stage\\alma-server\"\n")
	idxUninst := strings.Index(sec, "  WriteUninstaller ")
	idxIfErr := strings.Index(sec, "  IfErrors mygo_extract_err mygo_extract_ok\n")
	idxOK := strings.Index(sec, "  mygo_extract_ok:\n")
	idxReg := strings.Index(sec, `"DisplayVersion"`)
	if !(idxClear < idxOverwrite && idxOverwrite < idxFile && idxFile < idxUninst && idxUninst < idxIfErr && idxIfErr < idxOK && idxOK < idxReg) {
		t.Fatalf("unexpected extraction/verification ordering: clear=%d overwrite=%d file=%d uninst=%d ifErr=%d ok=%d reg=%d",
			idxClear, idxOverwrite, idxFile, idxUninst, idxIfErr, idxOK, idxReg)
	}

	// Every FileWrite line must fit comfortably inside NSIS's 1024-char string limit.
	for i, line := range strings.Split(script, "\n") {
		if strings.Contains(line, "FileWrite ") && len(line) > 512 {
			t.Errorf("line %d exceeds safe NSIS string length (%d > 512): %s", i+1, len(line), line)
		}
	}
}

// An update leaves a Start menu shortcut the user changed alone; a first
// install, and the installer opened by hand, write it.
func TestInstallerKeepsTheStartMenuShortcut(t *testing.T) {
	c := &Config{Name: "Alma", Slug: "alma", Identifier: "com.yetone.alma", Version: "0.4.2758"}
	script, err := installerScript(c, `C:\stage\a.exe`, "Alma.exe", "  File \"C:\\stage\\Alma.exe\"\n", "", "")
	if err != nil {
		t.Fatal(err)
	}
	last := 0
	for _, line := range []string{
		"IfSilent 0 mygo_shortcut\n",
		`ReadRegStr $R0 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\com.yetone.alma" "InstallLocation"`,
		`StrCmp $R0 "$INSTDIR" 0 mygo_shortcut`,
		`IfFileExists "$SMPROGRAMS\Alma.lnk" mygo_shortcut_kept`,
		"  mygo_shortcut:\n",
		`CreateShortCut "$SMPROGRAMS\Alma.lnk" "$INSTDIR\Alma.exe"`,
		"  mygo_shortcut_kept:\n",
		`WriteRegStr HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\com.yetone.alma" "InstallLocation"`,
	} {
		i := strings.Index(script[last:], line)
		if i < 0 {
			t.Fatalf("missing, or out of order: %s", line)
		}
		last += i
	}
}

// The page of the folder turns down one the user can't write in: without
// administrator rights that is Program Files, where NSIS's own answer is
// "Abort, Retry or Ignore?" at the first file.
func TestInstallerChecksTheFolder(t *testing.T) {
	c := &Config{Name: "Alma", Slug: "alma", Identifier: "com.yetone.alma", Version: "0.4.3156"}
	c.Windows.InstallDirName = "Alma Native"
	script, err := installerScript(c, `C:\stage\a.exe`, "Alma.exe", "  File \"C:\\stage\\Alma.exe\"\n", "", "")
	if err != nil {
		t.Fatal(err)
	}
	last := 0
	for _, line := range []string{
		"!define MUI_PAGE_CUSTOMFUNCTION_LEAVE CheckInstallDir\n!insertmacro MUI_PAGE_DIRECTORY\n",
		"Function CheckInstallDir\n",
		`FileOpen $0 "$INSTDIR\mygo-write-test.tmp" w`,
		"  IfErrors denied\n",
		`StrCpy $INSTDIR "$LOCALAPPDATA\Programs\Alma Native"`,
		`MessageBox MB_OK|MB_ICONEXCLAMATION "Alma can't write to this folder:`,
		"  Abort\n",
		"FunctionEnd\n",
		"\nSection\n",
	} {
		i := strings.Index(script[last:], line)
		if i < 0 {
			t.Fatalf("missing, or out of order: %s", line)
		}
		last += i
	}
	if n := strings.Count(script, "Call CheckInstallDir"); n != 0 {
		t.Fatalf("CheckInstallDir is called %d times outside its page: a silent update must not run it", n)
	}
}

func TestCloseAppPS1Hardening(t *testing.T) {
	for _, want := range []string{
		"Get-CimInstance Win32_Process -ErrorAction Stop",
		"Get-Process -ErrorAction Stop",
		"MYGO_INSTALLER_PID",
		"MYGO_INSTALLER_EXE",
		"if (-not $queried) { exit 3 }",
		"taskkill.exe",
		"Scripting.FileSystemObject",
		"ShortPath",
		`^\\\\\?\\`,
		"MYGO_APP_LOCK_CHECK",
		"[IO.FileAccess]::Write, [IO.FileShare]::Read",
		"ReparsePoint",
		"EnumerateFiles",
		".exe",
		".dll",
		".node",
	} {
		if !strings.Contains(closeAppPS1, want) {
			t.Errorf("closeAppPS1 missing %q", want)
		}
	}
	// Ensure no PowerShell 7-only operators sneak in (Windows ships PowerShell 5.1).
	for _, bad := range []string{" && ", " || ", " ?? "} {
		if strings.Contains(closeAppPS1, bad) {
			t.Errorf("closeAppPS1 contains non-PS5.1 token %q", bad)
		}
	}
	// NSIS FileWrite writes single-byte characters, so closeAppPS1 must stay pure ASCII.
	for i := 0; i < len(closeAppPS1); i++ {
		if closeAppPS1[i] >= 0x80 {
			t.Errorf("closeAppPS1 contains non-ASCII byte 0x%02x at offset %d", closeAppPS1[i], i)
			break
		}
	}
	// Verify FileWrite escaping round-trips back to closeAppPS1 verbatim.
	fn := nsisCloseApp(&Config{Name: "Alma"})
	first, _, _ := strings.Cut(fn, "FunctionEnd")
	var written strings.Builder
	for _, line := range strings.Split(first, "\n") {
		if text, ok := strings.CutPrefix(line, "  FileWrite $2 "); ok {
			text = strings.TrimSuffix(strings.TrimPrefix(text, `"`), `"`)
			written.WriteString(strings.NewReplacer(`$\r$\n`, "\n", `$\t`, "\t", `$\"`, `"`, `$$`, `$`).Replace(text))
		}
	}
	if written.String() != closeAppPS1 {
		t.Fatalf("FileWrite round-trip mismatch")
	}
	if pwsh, err := exec.LookPath("pwsh"); err == nil {
		path := filepath.Join(t.TempDir(), "close.ps1")
		if err := os.WriteFile(path, []byte(closeAppPS1), 0o644); err != nil {
			t.Fatal(err)
		}
		if out, err := exec.Command(pwsh, "-NoProfile", "-Command", "$null = [scriptblock]::Create((Get-Content -Raw '"+path+"'))").CombinedOutput(); err != nil {
			t.Fatalf("pwsh cannot parse closeAppPS1: %v\n%s", err, out)
		}
	}
}

func TestNSISFileCommandsPlacesMainExeLast(t *testing.T) {
	stage := t.TempDir()
	if err := os.WriteFile(filepath.Join(stage, "Alma.exe"), []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(stage, "alma-server", "go"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stage, "app-update.yml"), []byte("url: https://updates.alma.now/\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	got := nsisFileCommands(stage, "Alma.exe", []string{"Alma.exe", "alma-server", "app-update.yml"})
	idxDir := strings.Index(got, "File /r ")
	idxCfg := strings.Index(got, "app-update.yml")
	idxGuard := strings.Index(got, "IfErrors mygo_extract_err")
	idxExe := strings.Index(got, "Alma.exe")
	if !(idxDir >= 0 && idxCfg > idxDir && idxGuard > idxCfg && idxExe > idxGuard) {
		t.Fatalf("expected Alma.exe last behind IfErrors guard, got:\n%s", got)
	}
}

func TestInstallerScriptCompilesWhenMakensisAvailable(t *testing.T) {
	tool := makensis()
	if tool == "" {
		t.Skip("makensis not installed on this host")
	}
	stage := t.TempDir()
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(stage, "Alma.exe"), []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	srvDir := filepath.Join(stage, "alma-server", "go")
	if err := os.MkdirAll(srvDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srvDir, "alma-server.exe"), []byte("MZ"), 0o755); err != nil {
		t.Fatal(err)
	}
	c := &Config{
		Name:       "Alma",
		Slug:       "alma",
		Identifier: "com.yetone.alma",
		Version:    "0.4.2758",
	}
	out := filepath.Join(work, "setup.exe")
	files := nsisFileCommands(stage, "Alma.exe", []string{"Alma.exe", "alma-server"})
	script, err := installerScript(c, out, "Alma.exe", files, "", "")
	if err != nil {
		t.Fatalf("installerScript: %v", err)
	}
	nsi := filepath.Join(work, "installer.nsi")
	if err := writeNSIS(nsi, script); err != nil {
		t.Fatal(err)
	}
	if res, err := exec.Command(tool, "-V2", nsi).CombinedOutput(); err != nil {
		t.Fatalf("makensis failed: %v\n%s", err, res)
	}
}
