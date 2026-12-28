package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	fetch "github.com/egoist/mygo/internal/download"
	"github.com/egoist/mygo/internal/nsis"
)

// The Windows installer is built with NSIS: a per-user install in
// %LOCALAPPDATA%\Programs, where the app can update itself, with a Start
// menu shortcut, a desktop shortcut the finish page offers, and an
// uninstaller that Settings > Apps lists. Windows rarely has NSIS
// installed, so there mygo build downloads it when it needs it, as Tauri
// and electron-builder do; elsewhere makensis must be installed.

// makensis finds the NSIS compiler: an installed one or, on Windows, the
// one an earlier build downloaded.
func makensis() string {
	if p, err := exec.LookPath("makensis"); err == nil {
		return p
	}
	if runtime.GOOS == "windows" {
		for _, env := range []string{"ProgramFiles(x86)", "ProgramFiles"} {
			if p := filepath.Join(os.Getenv(env), "NSIS", "makensis.exe"); fileExists(p) {
				return p
			}
		}
		if dir := nsis.Dir(); dir != "" {
			return nsis.Executable(dir)
		}
	}
	return ""
}

// nsisCompiler returns the NSIS compiler, which it downloads on Windows
// when there is none, or "" on other systems without NSIS.
func nsisCompiler() (string, error) {
	if p := makensis(); p != "" || runtime.GOOS != "windows" {
		return p, nil
	}
	dir := nsis.Dir()
	if dir == "" {
		return "", errors.New("no cache directory to download NSIS into: install NSIS (makensis), or build with -skip-installer")
	}
	return downloadNSIS(dir)
}

// downloadNSIS downloads nsis.Release into dir, unless it is there
// already, and returns its makensis.
func downloadNSIS(dir string) (string, error) {
	if p := nsis.Executable(dir); p != "" {
		return p, nil
	}
	v := nsis.Release.Version
	t := con.start("Downloading NSIS " + v + " for the Windows installer")
	p, err := nsis.Download(context.Background(), dir, func(url string) fetch.File { return downloadFile(t, url, "") })
	if t.end(err, "Downloaded NSIS "+v) != nil {
		return "", fmt.Errorf("downloading NSIS %s (install it, https://nsis.sourceforge.io, or build with -skip-installer):\n%w", v, err)
	}
	return p, nil
}

// downloadHeaderTimeout is how long the CLI's downloads wait for a host to
// answer, so that one that takes connections and never answers gives way
// to the next copy.
var downloadHeaderTimeout = 30 * time.Second

// downloadFile is a download by the CLI of url, whose SHA-256 is sum: its
// progress shows on t, and a host that does not answer within
// downloadHeaderTimeout fails it.
func downloadFile(t *task, url, sum string) fetch.File {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ResponseHeaderTimeout = downloadHeaderTimeout
	return fetch.File{
		URL:    url,
		SHA256: sum,
		Client: &http.Client{Transport: transport, Timeout: 10 * time.Minute},
		Header: http.Header{"User-Agent": {"mygo/" + version}},
		Progress: func(total int64) io.Writer {
			return &downloadProgress{t: t, total: total}
		},
	}
}

// installerFileName is "<slug>-setup-<version>-<arch>.exe", as
// "my-app-setup-1.2.0-amd64.exe": each architecture's installer is named
// apart, so that the builds of two, uploaded to one release or bucket,
// keep both. install.ps1 finds it by installerPrefix.
func installerFileName(c *Config, goarch string) string {
	return installerPrefix(c) + fsName(c.Version) + "-" + goarch + ".exe"
}

// installerPrefix is what the names of the app's installers start with,
// before their version.
func installerPrefix(c *Config) string { return c.slug() + installerMark }

// installerMark follows the slug in the names of installers, which
// uploads publishes.
const installerMark = "-setup-"

// nsisFileCommands formats the File / File /r commands for installed entries
// in stage, placing the main executable exe last so an aborted update cannot
// advance the app binary (and its reported version) before sidecar directories
// and supporting files finish extracting.
func nsisFileCommands(stage, exe string, installed []string) string {
	var files strings.Builder
	var deferred []string
	for _, name := range installed {
		if strings.EqualFold(name, exe) {
			deferred = append(deferred, name)
			continue
		}
		p := filepath.Join(stage, name)
		if isDir(p) {
			fmt.Fprintf(&files, "  File /r %s\n", nsisString(p))
		} else {
			fmt.Fprintf(&files, "  File %s\n", nsisString(p))
		}
	}
	if files.Len() > 0 && len(deferred) > 0 {
		// Bail out before advancing the main executable if any sidecar or
		// supporting file failed to overwrite.
		files.WriteString("  IfErrors mygo_extract_err\n  SetOutPath \"$INSTDIR\"\n")
	}
	for _, name := range deferred {
		p := filepath.Join(stage, name)
		fmt.Fprintf(&files, "  File %s\n", nsisString(p))
	}
	return files.String()
}

// writeInstaller builds installerFileName in stage from the app files
// installed, built for goarch, the executable exe among them, and returns
// its path, or "" without NSIS.
func writeInstaller(c *Config, stage, work, exe, goarch string, installed []string) (string, error) {
	tool, err := nsisCompiler()
	if err != nil {
		return "", err
	}
	if tool == "" {
		warnf("Skipping the Windows installer: install NSIS (makensis), or build with -skip-installer")
		return "", nil
	}
	out := filepath.Join(stage, installerFileName(c, goarch))
	files := nsisFileCommands(stage, exe, installed)
	icon := ""
	if c.Icon != "" {
		src, err := os.ReadFile(c.path(c.Icon))
		if err != nil {
			return "", err
		}
		ico, err := pngToICO(src)
		if err != nil {
			return "", err
		}
		path := filepath.Join(work, "installer.ico")
		if err := os.WriteFile(path, ico, 0o644); err != nil {
			return "", err
		}
		icon = "!define MUI_ICON " + nsisString(path) + "\n!define MUI_UNICON " + nsisString(path) + "\n"
	}
	signing, env, err := uninstallerSigning(c, tool)
	if err != nil {
		return "", err
	}
	script, err := installerScript(c, out, exe, files, icon, signing)
	if err != nil {
		return "", err
	}
	nsi := filepath.Join(work, "installer.nsi")
	if err := writeNSIS(nsi, script); err != nil {
		return "", err
	}
	t := con.start("Creating " + filepath.Base(out))
	if signing != "" {
		t.set("signing Uninstall.exe")
	}
	cmd := exec.Command(tool, "-V2", nsi)
	cmd.Env = append(os.Environ(), env...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.fail()
		return "", fmt.Errorf("makensis: %v\n%s", err, out)
	}
	t.done("Created " + filepath.Base(out))
	return out, nil
}

// installerScript returns the NSIS script of the installer out, which
// installs the files that the File commands files list, the executable exe
// among them, with the icon and signing commands of writeInstaller.
func installerScript(c *Config, out, exe, files, icon, signing string) (string, error) {
	uninstallKey := `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + c.Identifier
	if c.Windows.UninstallKey != "" {
		uninstallKey = `Software\Microsoft\Windows\CurrentVersion\Uninstall\` + c.Windows.UninstallKey
	}
	shortcut := nsisEscape(c.shortcutName()) + ".lnk"
	register, unregister := nsisAssociations(c, exe)
	langs, err := c.languages()
	if err != nil {
		return "", err
	}
	languages, err := nsisLanguageMacros(langs)
	if err != nil {
		return "", err
	}
	include, install, uninstall, err := nsisHooks(c)
	if err != nil {
		return "", err
	}
	extractFailed := nsisString(c.windowsName() + " could not update all files because one or more files are in use. Quit " + c.windowsName() + ", then try again.")
	return `Unicode true
ManifestDPIAware true
SetCompressor /SOLID lzma
` + nsisName(c.windowsName()) + `
OutFile ` + nsisString(out) + `
` + signing + `InstallDir "$LOCALAPPDATA\Programs\` + nsisEscape(c.installDirName()) + `"
; An installed app is updated in its folder, the one the user chose or the
; one of a version with another windows.installDirName, as install.ps1 and
; the app's own updates do.
InstallDirRegKey HKCU ` + nsisString(uninstallKey) + ` "InstallLocation"
RequestExecutionLevel user
BrandingText " "
` + icon + `!define MUI_FINISHPAGE_RUN "$INSTDIR\` + nsisEscape(exe) + `"
!define MUI_FINISHPAGE_SHOWREADME
!define MUI_FINISHPAGE_SHOWREADME_TEXT "$(MYGO_DESKTOP_SHORTCUT)"
!define MUI_FINISHPAGE_SHOWREADME_FUNCTION CreateDesktopShortcut
!include "MUI2.nsh"
; alma patch: a folder this user can't write in is turned down on its page.
!define MUI_PAGE_CUSTOMFUNCTION_LEAVE CheckInstallDir
!insertmacro MUI_PAGE_DIRECTORY
!insertmacro MUI_PAGE_INSTFILES
!insertmacro MUI_PAGE_FINISH
!insertmacro MUI_UNPAGE_CONFIRM
!insertmacro MUI_UNPAGE_INSTFILES
` + languages + include + `
` + nsisCloseApp(c) + nsisCheckInstallDir(c) + `
Section
  Push "$INSTDIR"
  Call CloseApp
  ; In silent mode (/S), NSIS skips locked files on File / File /r, sets the
  ; error flag and keeps going: without ClearErrors + IfErrors, a partial
  ; install (e.g. locked sidecar binary) would silently exit 0. SetOverwrite on
  ; clears read-only attributes before overwriting (unlike SetOverwrite try),
  ; and we retry with CloseApp and abort non-zero if any file still fails.
  StrCpy $R0 0
  mygo_extract_retry:
  ClearErrors
  SetOverwrite on
  SetOutPath "$INSTDIR"
` + files + `  WriteUninstaller "$INSTDIR\Uninstall.exe"
  IfErrors mygo_extract_err mygo_extract_ok
  mygo_extract_err:
  IntOp $R0 $R0 + 1
  IntCmp $R0 3 mygo_extract_fail 0 mygo_extract_fail
  Sleep 1000
  Push "$INSTDIR"
  Call CloseApp
  Goto mygo_extract_retry
  mygo_extract_fail:
  MessageBox MB_OK|MB_ICONSTOP ` + extractFailed + ` /SD IDOK
  SetErrorLevel 2
  Quit
  mygo_extract_ok:
  SetOutPath "$INSTDIR"
` + nsisRenamedShortcuts(c) + `  ; A silent update leaves the Start menu's shortcut as it is: it may start
  ; the app through a script, or with arguments.
  IfSilent 0 mygo_shortcut
  ReadRegStr $R0 HKCU ` + nsisString(uninstallKey) + ` "InstallLocation"
  StrCmp $R0 "$INSTDIR" 0 mygo_shortcut
  IfFileExists "$SMPROGRAMS\` + shortcut + `" mygo_shortcut_kept
  mygo_shortcut:
  CreateShortCut "$SMPROGRAMS\` + shortcut + `" "$INSTDIR\` + nsisEscape(exe) + `"
  mygo_shortcut_kept:
` + nsisUninstallEntry(c, uninstallKey, exe) + register + install + `SectionEnd

; The finish page offers it, so silent installs (/S) make none.
Function CreateDesktopShortcut
  SetOutPath "$INSTDIR"
  CreateShortCut "$DESKTOP\` + shortcut + `" "$INSTDIR\` + nsisEscape(exe) + `"
FunctionEnd

; Deletes the shortcut on the stack, trying again for 5 s while it is in
; use: Explorer opens a new shortcut a few seconds after it appears, not
; sharing it for deletion, and Delete fails meanwhile. It succeeds when
; there is no shortcut.
Function un.DeleteShortcut
  Exch $0
  Push $1
  StrCpy $1 50
  retry:
    ClearErrors
    Delete $0
    IfErrors 0 done
    IntOp $1 $1 - 1
    IntCmp $1 0 done
    Sleep 100
    Goto retry
  done:
  Pop $1
  Pop $0
FunctionEnd

Section "Uninstall"
  Push "$INSTDIR"
  Call un.CloseApp
  Push "$SMPROGRAMS\` + shortcut + `"
  Call un.DeleteShortcut
  Push "$DESKTOP\` + shortcut + `"
  Call un.DeleteShortcut
  DeleteRegKey HKCU ` + nsisString(uninstallKey) + `
` + unregister + uninstall + `  ; Last, so that the app's folder is gone once the uninstall is done:
  ; the uninstaller runs from a copy of itself that nothing waits for.
  RMDir /r "$INSTDIR"
SectionEnd
`, nil
}

// nsisCheckInstallDir returns the function that runs when the user leaves
// the page of the folder. (alma patch)
//
// The installer asks for no administrator rights, so in Program Files, the
// folder many people pick, it could write nothing: NSIS then asked "Abort,
// Retry or Ignore?" at the first file, and Ignore went on to an install
// with nothing in it. The function writes a file there first. When it
// can't, it says why, puts the app's own folder on the page and stays on
// it, so the next click on Install works. A silent install (/S) shows no
// page and runs none of this.
func nsisCheckInstallDir(c *Config) string {
	own := `$LOCALAPPDATA\Programs\` + nsisEscape(c.installDirName())
	name := nsisEscape(c.windowsName())
	return `
Function CheckInstallDir
  Push $0
  Push $1
  ClearErrors
  CreateDirectory "$INSTDIR"
  IfErrors denied
  FileOpen $0 "$INSTDIR\mygo-write-test.tmp" w
  IfErrors denied
  FileClose $0
  Delete "$INSTDIR\mygo-write-test.tmp"
  Goto done
  denied:
  ; The app's own folder, when even that one fails, has no better one to
  ; offer: the install says what is wrong with it.
  StrCmp "$INSTDIR" "` + own + `" done
  StrCpy $1 "$INSTDIR"
  StrCpy $INSTDIR "` + own + `"
  FindWindow $0 "#32770" "" $HWNDPARENT
  GetDlgItem $0 $0 1019
  SendMessage $0 ${WM_SETTEXT} 0 "STR:$INSTDIR"
  MessageBox MB_OK|MB_ICONEXCLAMATION "` + name + ` can't write to this folder:$\n$1$\n$\nIt installs for you only, without administrator rights, so it needs a folder of yours.$\n$\nClick Install to use this one:$\n$INSTDIR" /SD IDOK
  Pop $1
  Pop $0
  Abort
  done:
  Pop $1
  Pop $0
FunctionEnd
`
}

// nsisHooks returns the commands that let windows.installerInclude, a
// script of the app's own, add to the installer, as electron-builder's
// include does: include includes it, after MUI2.nsh and the languages, so
// that its macros can use them, and runs its customInit macro in
// .onInit; install runs its customInstall macro at the end of the install,
// once the files are in $INSTDIR, and uninstall its customUnInstall macro
// before the uninstaller removes $INSTDIR. Each macro runs only when the
// script defines it, and silent installs (/S) run them too. They are all
// "" without windows.installerInclude, which leaves the script as it was.
func nsisHooks(c *Config) (include, install, uninstall string, err error) {
	if c.Windows.InstallerInclude == "" {
		return "", "", "", nil
	}
	path := c.path(c.Windows.InstallerInclude)
	if info, err := os.Stat(path); err != nil || info.IsDir() {
		return "", "", "", fmt.Errorf("windows.installerInclude: %s is not a file (the path is relative to the project's directory)", path)
	}
	include = `!include ` + nsisString(path) + `
!ifmacrodef customInit
Function .onInit
  !insertmacro customInit
FunctionEnd
!endif
`
	install = `  !ifmacrodef customInstall
    !insertmacro customInstall
  !endif
`
	uninstall = `  !ifmacrodef customUnInstall
    !insertmacro customUnInstall
  !endif
`
	return include, install, uninstall, nil
}

// nsisName returns the Name command of the installer, which titles its
// pages: name, and the same with doubled ampersands where it has any, which
// the texts of buttons and labels need lest "&" underline the next letter.
func nsisName(name string) string {
	if !strings.Contains(name, "&") {
		return "Name " + nsisString(name)
	}
	return "Name " + nsisString(name) + " " + nsisString(strings.ReplaceAll(name, "&", "&&"))
}

// nsisRenamedShortcuts returns the installer commands that remove the
// shortcuts an earlier version made under the name when windows.displayName
// names them otherwise: the Start menu's goes, and a desktop one is made
// again under the new name, as the user chose to have one.
func nsisRenamedShortcuts(c *Config) string {
	old := c.executableName()
	if strings.EqualFold(old, c.shortcutName()) {
		return ""
	}
	old = nsisEscape(old) + ".lnk"
	return `  Delete "$SMPROGRAMS\` + old + `"
  IfFileExists "$DESKTOP\` + old + `" 0 +3
  Delete "$DESKTOP\` + old + `"
  Call CreateDesktopShortcut
`
}

// nsisUninstallEntry returns the installer commands that write the entry
// of the app in Settings > Apps, under uninstallKey.
func nsisUninstallEntry(c *Config, uninstallKey, exe string) string {
	var b strings.Builder
	str := func(name, value string) {
		fmt.Fprintf(&b, "  WriteRegStr HKCU %s %s %s\n", nsisString(uninstallKey), nsisString(name), value)
	}
	str("DisplayName", nsisString(c.windowsName()))
	str("DisplayVersion", nsisString(c.Version))
	str("DisplayIcon", `"$INSTDIR\`+nsisEscape(exe)+`"`)
	if p := c.publisher(); p != "" {
		str("Publisher", nsisString(p))
	}
	str("InstallLocation", `"$INSTDIR"`)
	str("UninstallString", `'"$INSTDIR\Uninstall.exe"'`)
	str("QuietUninstallString", `'"$INSTDIR\Uninstall.exe" /S'`)
	fmt.Fprintf(&b, "  WriteRegDWORD HKCU %s \"NoModify\" 1\n", nsisString(uninstallKey))
	fmt.Fprintf(&b, "  WriteRegDWORD HKCU %s \"NoRepair\" 1\n", nsisString(uninstallKey))
	return b.String()
}

// closeAppPS1 is the PowerShell that quits the processes of the app,
// those whose executables are in the folder $env:MYGO_APP_DIR: it asks
// their windows to close and, after 10 s, stops those still running, as an
// app in the tray or menu bar keeps running without windows. With
// $env:MYGO_APP_CHECK=1, it only tells whether any runs: exit code 2 when
// one does. With $env:MYGO_APP_LOCK_CHECK=1 (install/update), it also waits
// until existing executables/DLLs/native addons under the folder can be
// opened exclusively for write, re-stopping any process that respawns, so
// files are never partially overwritten. Exit code 1 is for processes that
// did not stop or files that stayed locked; exit code 3 is when both CIM
// and Get-Process failed to enumerate processes.
const closeAppPS1 = `$ErrorActionPreference = 'SilentlyContinue'
$rawDir = $env:MYGO_APP_DIR
if (-not $rawDir) { exit 0 }
$dirs = New-Object System.Collections.Generic.List[string]
function Add-NormDir([string]$p) {
	if (-not $p) { return }
	$p = $p -replace '^\\\\\?\\', ''
	$p = $p.Replace('/', '\').TrimEnd('\') + '\'
	foreach ($d in $dirs) {
		if ($d.Equals($p, [StringComparison]::OrdinalIgnoreCase)) { return }
	}
	[void]$dirs.Add($p)
}
Add-NormDir $rawDir
try { Add-NormDir ([IO.Path]::GetFullPath($rawDir)) } catch {}
try {
	if (Test-Path -LiteralPath $rawDir) {
		$item = Get-Item -LiteralPath $rawDir -ErrorAction Stop
		Add-NormDir $item.FullName
		foreach ($t in @($item.Target)) { Add-NormDir $t }
		try {
			$fso = New-Object -ComObject Scripting.FileSystemObject
			$folder = $fso.GetFolder($rawDir)
			Add-NormDir $folder.Path
			Add-NormDir $folder.ShortPath
		} catch {}
	}
} catch {}
# Not the installer, which starts this.
$installer = 0
if ($env:MYGO_INSTALLER_PID) { [void][int]::TryParse($env:MYGO_INSTALLER_PID, [ref]$installer) }
if ($installer -eq 0) {
	try {
		$selfProc = Get-CimInstance Win32_Process -Filter "ProcessId=$PID" -ErrorAction Stop
		if ($selfProc) { $installer = [int]$selfProc.ParentProcessId }
	} catch {}
}
function Test-InAppDir([string]$path) {
	if (-not $path) { return $false }
	$norm = ($path -replace '^\\\\\?\\', '').Replace('/', '\')
	foreach ($d in $dirs) {
		if ($norm.StartsWith($d, [StringComparison]::OrdinalIgnoreCase)) { return $true }
	}
	return $false
}
function Get-AppProcessIds {
	$seen = @{}
	$queried = $false
	try {
		$cims = @(Get-CimInstance Win32_Process -ErrorAction Stop)
		$queried = $true
		foreach ($c in $cims) {
			$id = [int]$c.ProcessId
			if ($id -ne $PID -and $id -ne $installer -and (Test-InAppDir $c.ExecutablePath)) {
				$seen[$id] = $true
			}
		}
	} catch {}
	try {
		$procs = @(Get-Process -ErrorAction Stop)
		$queried = $true
		foreach ($p in $procs) {
			$id = [int]$p.Id
			if ($id -eq $PID -or $id -eq $installer) { continue }
			$path = $null
			try { $path = $p.Path } catch {}
			if (-not $path) { try { $path = $p.MainModule.FileName } catch {} }
			if (Test-InAppDir $path) { $seen[$id] = $true }
		}
	} catch {}
	if (-not $queried) { exit 3 }
	return @($seen.Keys)
}
function Stop-AppProcesses([int[]]$ids, [int]$graceSec, [int]$forceSec) {
	if ($ids.Count -eq 0) { return }
	$procs = @()
	foreach ($id in $ids) {
		try {
			$p = Get-Process -Id $id -ErrorAction Stop
			[void]$p.CloseMainWindow()
			$procs += $p
		} catch {}
	}
	$deadline = (Get-Date).AddSeconds($graceSec)
	foreach ($p in $procs) {
		$left = [int]($deadline - (Get-Date)).TotalMilliseconds
		if ($left -lt 0) { $left = 0 }
		try { [void]$p.WaitForExit($left) } catch {}
	}
	$round = 0
	$forceDeadline = (Get-Date).AddSeconds($forceSec)
	while ((Get-Date) -lt $forceDeadline) {
		$rem = @(Get-AppProcessIds)
		if ($rem.Count -eq 0) { return }
		foreach ($id in $rem) {
			$killed = $false
			try { Stop-Process -Id $id -Force -ErrorAction Stop; $killed = $true } catch {}
			if (-not $killed -or $round -gt 0) {
				try { & "$env:SystemRoot\System32\taskkill.exe" /F /PID $id 2>$null | Out-Null } catch {}
			}
		}
		$round++
		Start-Sleep -Milliseconds 250
	}
}
function Test-FileLocked([string]$path) {
	try {
		if (([IO.File]::GetAttributes($path) -band [IO.FileAttributes]::ReadOnly) -ne 0) { return $false }
		# Match NSIS's CreateFile(GENERIC_WRITE, FILE_SHARE_READ): executing
		# images and write-locked files fail, while Explorer/AV shared readers do not.
		$s = [IO.File]::Open($path, [IO.FileMode]::Open, [IO.FileAccess]::Write, [IO.FileShare]::Read)
		$s.Close()
		return $false
	} catch [IO.FileNotFoundException] {
		return $false
	} catch [IO.DirectoryNotFoundException] {
		return $false
	} catch {
		return $true
	}
}
$installerExe = ''
if ($env:MYGO_INSTALLER_EXE) {
	$installerExe = ($env:MYGO_INSTALLER_EXE -replace '^\\\\\?\\', '').Replace('/', '\')
}
function Get-LockedAppFiles {
	if ($dirs.Count -eq 0) { return @() }
	$root = $dirs[0].TrimEnd('\')
	if (-not (Test-Path -LiteralPath $root)) { return @() }
	$locked = @()
	$stack = New-Object System.Collections.Generic.Stack[string]
	$stack.Push($root)
	while ($stack.Count -gt 0) {
		$cur = $stack.Pop()
		try {
			foreach ($sub in [IO.Directory]::EnumerateDirectories($cur)) {
				if (([IO.File]::GetAttributes($sub) -band [IO.FileAttributes]::ReparsePoint) -eq 0) {
					$stack.Push($sub)
				}
			}
		} catch {}
		try {
			foreach ($f in [IO.Directory]::EnumerateFiles($cur)) {
				if ($installerExe -and $f.Equals($installerExe, [StringComparison]::OrdinalIgnoreCase)) { continue }
				$ext = [IO.Path]::GetExtension($f).ToLowerInvariant()
				if ($ext -eq '.exe' -or $ext -eq '.dll' -or $ext -eq '.node') {
					if (Test-FileLocked $f) { $locked += $f }
				}
			}
		} catch {}
	}
	return @($locked)
}
$running = @(Get-AppProcessIds)
if ($env:MYGO_APP_CHECK -eq '1') {
	if ($running.Count -gt 0) { exit 2 }
	exit 0
}
if ($running.Count -gt 0) {
	Stop-AppProcesses $running 10 10
}
if (@(Get-AppProcessIds).Count -gt 0) { exit 1 }
if ($env:MYGO_APP_LOCK_CHECK -eq '1') {
	$lockDeadline = (Get-Date).AddSeconds(10)
	$locked = @(Get-LockedAppFiles)
	while ($locked.Count -gt 0) {
		$rem = @(Get-AppProcessIds)
		if ($rem.Count -gt 0) { Stop-AppProcesses $rem 2 5 }
		if ((Get-Date) -ge $lockDeadline) { exit 1 }
		Start-Sleep -Milliseconds 250
		$still = @()
		foreach ($p in $locked) {
			if (Test-FileLocked $p) { $still += $p }
		}
		if ($still.Count -eq 0) {
			$locked = @(Get-LockedAppFiles)
		} else {
			$locked = $still
		}
	}
}
exit 0
`

// nsisCloseApp returns the installer and uninstaller functions CloseApp,
// which quit the app running from the folder on the stack before its
// files are replaced or deleted (closeAppPS1). A silent install or
// uninstall (/S), as an update runs, quits it without asking; the others
// ask first and stop when the user cancels. Windows without PowerShell go
// on as before.
func nsisCloseApp(c *Config) string {
	// NSIS strings hold 1024 characters, too few for the script on the
	// command line: the installer writes it to a file, line by line, which
	// PowerShell reads, named by the environment, as quotes would not do
	// for every path. Execution policies do not apply to a command.
	var write strings.Builder
	for _, line := range strings.SplitAfter(closeAppPS1, "\n") {
		if line != "" {
			write.WriteString("  FileWrite $2 " + nsisString(strings.TrimSuffix(line, "\n")+"\r\n") + "\n")
		}
	}
	command := `'"$1" -NoProfile -NonInteractive -ExecutionPolicy Bypass -Command "& ([scriptblock]::Create([IO.File]::ReadAllText($$env:MYGO_APP_SCRIPT)))"'`
	running := nsisString(c.windowsName() + " is running. Close it to continue?")
	stuck := nsisString(c.windowsName() + " is still running. Quit it, then try again.")
	var out strings.Builder
	for _, prefix := range []string{"", "un."} {
		lockCheck := "1"
		if prefix != "" {
			lockCheck = ""
		}
		out.WriteString(`; Quits the app running from the folder on the stack.
Function ` + prefix + `CloseApp
  Exch $0
  Push $1
  Push $2
  ; The PowerShell of the system's own architecture, not the 32-bit one
  ; that a 32-bit installer would otherwise start.
  StrCpy $1 "$WINDIR\Sysnative\WindowsPowerShell\v1.0\powershell.exe"
  IfFileExists $1 +2
  StrCpy $1 "$SYSDIR\WindowsPowerShell\v1.0\powershell.exe"
  IfFileExists $1 0 done
  InitPluginsDir
  ClearErrors
  FileOpen $2 "$PLUGINSDIR\close-app.ps1" w
  IfErrors fail
` + write.String() + `  FileClose $2
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_APP_SCRIPT", t "$PLUGINSDIR\close-app.ps1")'
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_APP_DIR", t r0)'
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_APP_LOCK_CHECK", t "` + lockCheck + `")'
  System::Call 'Kernel32::GetCurrentProcessId() i .r2'
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_INSTALLER_PID", t r2)'
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_INSTALLER_EXE", t "$EXEPATH")'
  IfSilent close
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_APP_CHECK", t "1")'
  nsExec::Exec ` + command + `
  Pop $2
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_APP_CHECK", t "")'
  StrCmp $2 "0" done
  StrCmp $2 "2" 0 close
  MessageBox MB_OKCANCEL|MB_ICONEXCLAMATION ` + running + ` IDOK close
  Abort
  close:
  System::Call 'Kernel32::SetEnvironmentVariable(t "MYGO_APP_CHECK", t "")'
  nsExec::Exec ` + command + `
  Pop $2
  StrCmp $2 "0" done
  fail:
  MessageBox MB_OK|MB_ICONSTOP ` + stuck + ` /SD IDOK
  SetErrorLevel 2
  Quit
  done:
  Pop $2
  Pop $1
  Pop $0
FunctionEnd

`)
	}
	return out.String()
}

// uninstallerSigning returns the NSIS command that signs the uninstaller
// of a signed app, and the environment makensis needs to run it. makensis
// writes the uninstaller to a temporary file, runs the command with it and
// puts the signed file into the installer. The command runs mygo, which
// signs the uninstaller as it signs the app (runSignUninstaller); its path
// goes through the environment, since NSIS reads "$" in the script as its
// own syntax.
func uninstallerSigning(c *Config, tool string) (script string, env []string, err error) {
	if !c.Windows.signs() {
		return "", nil, nil
	}
	if major, minor := nsisVersion(tool); major < 3 || major == 3 && minor < 8 {
		warnf("Not signing Uninstall.exe: that needs NSIS 3.08 or later, not %s", tool)
		return "", nil, nil
	}
	self, err := os.Executable()
	if err != nil {
		return "", nil, err
	}
	settings, err := json.Marshal(signSettings{Root: c.root, Windows: c.Windows})
	if err != nil {
		return "", nil, err
	}
	signer := `"%` + signerEnv + `%"`
	if runtime.GOOS != "windows" {
		signer = `"$` + signerEnv + `"`
	}
	// "= 0" stops the build when signing fails; NSIS ignores the exit code
	// otherwise.
	return "!uninstfinalize '" + signer + ` sign-uninstaller "%1"' = 0` + "\n",
		[]string{signerEnv + "=" + self, signSettingsEnv + "=" + string(settings)}, nil
}

// nsisVersion returns the version of the NSIS compiler tool, or zeros when
// it does not tell.
func nsisVersion(tool string) (major, minor int) {
	out, err := exec.Command(tool, "-VERSION").Output()
	if err == nil {
		// "v3.13", or "v3.08-3" for a distribution's build.
		fmt.Sscanf(strings.TrimPrefix(strings.TrimSpace(string(out)), "v"), "%d.%d", &major, &minor)
	}
	return major, minor
}

// nsisAssociations returns the installer commands that register, and
// unregister, the file associations and URL schemes of the app for the
// user, opening them with exe.
func nsisAssociations(c *Config, exe string) (register, unregister string) {
	var r, u strings.Builder
	open := `'"$INSTDIR\` + nsisEscape(exe) + `" "%1"'`
	prefix := strings.Map(func(r rune) rune {
		if r < 0x80 && (r == '.' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return r
		}
		return -1
	}, c.Identifier)
	for _, fa := range c.FileAssociations {
		for _, ext := range fa.Ext {
			progID := prefix + "." + strings.ToLower(ext)
			class := `Software\Classes\` + progID
			fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"\" %s\n", nsisString(class), nsisString(fa.Name))
			fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"\" \"$INSTDIR\\%s,0\"\n", nsisString(class+`\DefaultIcon`), nsisEscape(exe))
			fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"\" %s\n", nsisString(class+`\shell\open\command`), open)
			fmt.Fprintf(&r, "  WriteRegStr HKCU %s %s \"\"\n", nsisString(`Software\Classes\.`+ext+`\OpenWithProgids`), nsisString(progID))
			fmt.Fprintf(&u, "  DeleteRegKey HKCU %s\n", nsisString(class))
			fmt.Fprintf(&u, "  DeleteRegValue HKCU %s %s\n", nsisString(`Software\Classes\.`+ext+`\OpenWithProgids`), nsisString(progID))
		}
	}
	for _, scheme := range c.URLSchemes {
		key := `Software\Classes\` + scheme
		fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"\" %s\n", nsisString(key), nsisString("URL:"+c.windowsName()))
		fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"URL Protocol\" \"\"\n", nsisString(key))
		fmt.Fprintf(&r, "  WriteRegStr HKCU %s \"\" %s\n", nsisString(key+`\shell\open\command`), open)
		fmt.Fprintf(&u, "  DeleteRegKey HKCU %s\n", nsisString(key))
	}
	if r.Len() > 0 {
		// Tell Explorer the associations changed.
		notify := "  System::Call 'shell32::SHChangeNotify(i 0x08000000, i 0, p 0, p 0)'\n"
		r.WriteString(notify)
		u.WriteString(notify)
	}
	return r.String(), u.String()
}

// writeNSIS writes the installer's script to path as UTF-8 with a byte order
// mark. The script starts with `Unicode true`, and NSIS reads a script
// without a BOM as ANSI, in the machine's code page, so a name or a path with
// a non-ASCII character, such as 望言字幕导出 or a folder named 中文, would
// not match the files it installs: makensis reports "no files found".
func writeNSIS(path, script string) error {
	b := append([]byte{0xEF, 0xBB, 0xBF}, script...)
	return os.WriteFile(path, b, 0o644)
}

// nsisEscape escapes text for an NSIS string in double quotes.
func nsisEscape(s string) string {
	return strings.NewReplacer(`$`, `$$`, `"`, `$\"`, "\n", `$\n`, "\r", `$\r`, "\t", `$\t`).Replace(s)
}

func nsisString(s string) string { return `"` + nsisEscape(s) + `"` }

// downloadProgress shows how much of a download arrived on t.
type downloadProgress struct {
	t     *task
	n     int64
	total int64 // or -1
}

func (p *downloadProgress) Write(b []byte) (int, error) {
	p.n += int64(len(b))
	if p.total > 0 {
		p.t.set(fmt.Sprintf("%s of %s", formatSize(p.n), formatSize(p.total)))
	} else {
		p.t.set(formatSize(p.n))
	}
	return len(b), nil
}
