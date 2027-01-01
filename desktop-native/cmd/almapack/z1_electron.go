package main

import (
	"archive/tar"
	"flag"
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/tc-hib/winres"
	"github.com/tc-hib/winres/version"
	"github.com/yetone/alma/desktop-native/internal/nupdate"
)

// The native app replaces the installed Electron Alma through Electron's
// own auto-update: it is published on the `latest` channel with
// electron-builder's names (nupdate/z1_latest.go), and each package is
// made to install over the Electron one:
//
//   - macOS: the same bundle identifier (com.yetone.alma), Alma.app, signed
//     by the same team, so Squirrel.Mac's designated requirement check
//     passes; ShipIt replaces the whole bundle.
//   - Windows: NsisUpdater runs the installer with `--updated /S
//     --force-run`. The installer uses Electron's uninstall entry (the
//     electron-builder GUID of com.yetone.alma), installs into Electron's
//     folder, removes Electron's files there and starts the app on
//     --force-run (z1NSIS).
//   - Linux: the AppImage replaces the running one; the deb and rpm are the
//     same package "alma", whose scripts move /usr/bin/alma from
//     Electron's /opt/Alma/alma (an update-alternatives link) to
//     /opt/alma/alma; the package also owns /opt/Alma/alma, a link to
//     /opt/alma/alma, which DebUpdater and RpmUpdater relaunch.
//
// The bundled Node is shipped as runtime/alma-server[.exe], so the server
// shows as Alma's in Activity Monitor, Task Manager and ps: on Windows with
// Alma's version information and icon; next to it a `node` link (macOS and
// Linux) for what the server spawns as node; Windows has no links in a zip
// or an installer, so the app makes runtime\node.exe, a hard link, when it
// starts the server (sidecar/z1_runtime.go).

// z1ElectronGUID is the GUID electron-builder derives from the appId
// com.yetone.alma: its NSIS uninstall entry and HKCU\Software key.
const z1ElectronGUID = "53efb302-dbc3-52a1-8bb5-041beae96976"

// z1ServerName is the bundled Node's name, without .exe.
const z1ServerName = "alma-server"

// z1Opts are the z1 flags.
type z1Opts struct {
	takeover bool
}

// z1Flags registers the z1 flags (before flag.Parse).
func (p *packer) z1Flags() {
	flag.BoolVar(&p.z1.takeover, "electron-takeover", os.Getenv("ALMA_ELECTRON_TAKEOVER") != "0", "install over Electron Alma: Windows uses its uninstall entry and folder and removes its files; deb/rpm move /usr/bin/alma from /opt/Alma (default on; ALMA_ELECTRON_TAKEOVER=0 turns it off)")
}

// z1RuntimeRel is the bundled Node of a target, relative to the resources.
func z1RuntimeRel(goos string) string {
	if goos == "windows" {
		return "alma-server/runtime/" + z1ServerName + ".exe"
	}
	return "alma-server/runtime/" + z1ServerName
}

// z1Runtime renames the staged runtime/<node> to alma-server: macOS and
// Linux keep a relative node link to it, Windows gets Alma's version
// information and icon.
func (p *packer) z1Runtime(dir, nodeName string) error {
	src := filepath.Join(dir, nodeName)
	name := z1ServerName
	if p.goos == "windows" {
		name += ".exe"
	}
	dst := filepath.Join(dir, name)
	os.Remove(dst)
	if p.goos == "windows" {
		err := z1PatchExe(src, dst, p.version, filepath.Join(p.wt, "resources", "icon.png"))
		os.Remove(src)
		return err
	}
	if err := os.Rename(src, dst); err != nil {
		return err
	}
	return os.Symlink(name, src)
}

// z1PatchExe writes src with the version information and icon of Alma's
// server to dst. The Authenticode signature of Node goes: it no longer
// matches.
func z1PatchExe(src, dst, ver, iconPNG string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	rs, err := winres.LoadFromEXE(in)
	if err != nil {
		rs = &winres.ResourceSet{}
	}
	// Node's own icons and version information go: Explorer shows the
	// first group icon, and a second version resource would be Node's.
	type res struct {
		typ, id winres.Identifier
		lang    uint16
	}
	var drop []res
	rs.Walk(func(typ, id winres.Identifier, lang uint16, _ []byte) bool {
		if typ == winres.RT_GROUP_ICON || typ == winres.RT_ICON || typ == winres.RT_VERSION {
			drop = append(drop, res{typ, id, lang})
		}
		return true
	})
	for _, d := range drop {
		rs.Set(d.typ, d.id, d.lang, nil)
	}
	if f, err := os.Open(iconPNG); err == nil {
		img, err := png.Decode(f)
		f.Close()
		if err != nil {
			return fmt.Errorf("%s: %w", iconPNG, err)
		}
		icon, err := winres.NewIconFromResizedImage(img, nil)
		if err != nil {
			return err
		}
		if err := rs.SetIcon(winres.ID(1), icon); err != nil {
			return err
		}
	} else {
		logf("warning: no icon for %s: %v", filepath.Base(dst), err)
	}
	var vi version.Info
	for k, v := range map[string]string{
		version.FileDescription:  "Alma Server",
		version.ProductName:      "Alma",
		version.CompanyName:      "yetone",
		version.OriginalFilename: filepath.Base(dst),
		version.InternalName:     z1ServerName,
		version.FileVersion:      ver,
		version.ProductVersion:   ver,
		version.LegalCopyright:   "Copyright © yetone",
	} {
		if err := vi.Set(version.LangDefault, k, v); err != nil {
			return err
		}
	}
	// The numbers (the fixed part), after the strings, so that they set
	// them in the one translation; then the strings again.
	vi.SetFileVersion(z1FileVersion(ver))
	vi.SetProductVersion(z1FileVersion(ver))
	vi.Set(version.LangDefault, version.FileVersion, ver)
	vi.Set(version.LangDefault, version.ProductVersion, ver)
	rs.SetVersionInfo(vi)
	out, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := in.Seek(0, 0); err != nil {
		out.Close()
		return err
	}
	err = rs.WriteToEXE(out, in, winres.WithAuthenticode(winres.RemoveSignature), winres.ForceCheckSum())
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(dst)
		return fmt.Errorf("%s: %w", filepath.Base(dst), err)
	}
	return os.Chmod(dst, 0o755)
}

// z1FileVersion is ver as the four numbers of a Windows file version.
func z1FileVersion(ver string) string {
	ver, _, _ = strings.Cut(ver, "-")
	ver, _, _ = strings.Cut(ver, "+")
	parts := strings.Split(ver, ".")
	out := make([]string, 4)
	for i := range out {
		out[i] = "0"
		if i < len(parts) {
			if n, err := strconv.ParseUint(parts[i], 10, 16); err == nil {
				out[i] = strconv.FormatUint(n, 10)
			}
		}
	}
	return strings.Join(out, ".")
}

// z1Config adds the takeover settings to the generated mygo.json, last
// (after x4Config, which may replace the windows map with the signing
// command).
func (p *packer) z1Config(cfg map[string]any) error {
	if p.goos == "darwin" && p.z1.takeover {
		dir := filepath.Join(p.proj, "z1")
		if err := z1SquirrelStub(dir); err != nil {
			return err
		}
		mac := cfg["macos"].(map[string]any)
		mac["frameworks"] = []string{filepath.Join(dir, "Squirrel.framework")}
		return nil
	}
	if p.goos != "windows" {
		return nil
	}
	win, _ := cfg["windows"].(map[string]any)
	if win == nil {
		win = map[string]any{}
	}
	if d := strings.TrimSpace(p.k2.winInstallDir); d != "" {
		win["installDirName"] = d
	}
	id, _ := cfg["identifier"].(string)
	if err := p.fa6Include(win, id); err != nil { // fa6_win.go: z1NSIS and the other hooks
		return err
	}
	cfg["windows"] = win
	return nil
}

// z1NSIS is the takeover's part of the installer include (fa6_win.go
// runs its macros from the hooks). z1Init: an
// Electron install in a folder the user chose (HKCU\Software\<guid>
// InstallLocation; Electron's uninstall entry has none) is installed over
// there. z1Install: Electron's files and key go; its desktop and
// taskbar shortcuts stay (they point at $INSTDIR\Alma.exe and carry
// Electron's AppUserModelID, com.yetone.alma, which the native app sets
// too: internal/app/fa6_aumid_windows.go); on
// --force-run (NsisUpdater's quitAndInstall(isSilent, isForceRunAfter))
// the app starts, as electron-builder's installer does. The app's own
// updates run the installer with /S /D=<folder> and start the app
// themselves.
const z1NSIS = `
; z1 (cmd/almapack/z1_electron.go): install over Electron Alma.
!macro z1Init
  Push $0
  ReadRegStr $0 HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\` + z1ElectronGUID + `" "InstallLocation"
  StrCmp $0 "" 0 z1_init_done
  ReadRegStr $0 HKCU "Software\` + z1ElectronGUID + `" "InstallLocation"
  StrCmp $0 "" z1_init_done
  IfFileExists "$0\*.*" 0 z1_init_done
  StrCpy $INSTDIR $0
  z1_init_done:
  Pop $0
!macroend

!macro z1Install
  Push $R0
  Push $R1
  Delete "$INSTDIR\Uninstall Alma.exe"
  Delete "$INSTDIR\chrome_100_percent.pak"
  Delete "$INSTDIR\chrome_200_percent.pak"
  Delete "$INSTDIR\resources.pak"
  Delete "$INSTDIR\d3dcompiler_47.dll"
  Delete "$INSTDIR\dxcompiler.dll"
  Delete "$INSTDIR\dxil.dll"
  Delete "$INSTDIR\ffmpeg.dll"
  Delete "$INSTDIR\libEGL.dll"
  Delete "$INSTDIR\libGLESv2.dll"
  Delete "$INSTDIR\vk_swiftshader.dll"
  Delete "$INSTDIR\vk_swiftshader_icd.json"
  Delete "$INSTDIR\vulkan-1.dll"
  Delete "$INSTDIR\icudtl.dat"
  Delete "$INSTDIR\snapshot_blob.bin"
  Delete "$INSTDIR\v8_context_snapshot.bin"
  Delete "$INSTDIR\LICENSE.electron.txt"
  Delete "$INSTDIR\LICENSES.chromium.html"
  RMDir /r "$INSTDIR\locales"
  RMDir /r "$INSTDIR\resources"
  RMDir /r "$INSTDIR\swiftshader"
  DeleteRegKey HKCU "Software\` + z1ElectronGUID + `"
  DeleteRegValue HKCU "Software\Microsoft\Windows\CurrentVersion\Uninstall\` + z1ElectronGUID + `" "EstimatedSize"
  ${GetParameters} $R0
  ClearErrors
  ${GetOptions} $R0 "--force-run" $R1
  IfErrors z1_no_run
  Exec '"$INSTDIR\Alma.exe"'
  z1_no_run:
  Pop $R1
  Pop $R0
!macroend
`

// z1LinkScript points /usr/bin/alma at the native app: Electron's deb and
// rpm made it an update-alternatives link to /opt/Alma/alma, which the
// upgrade removes.
const z1LinkScript = `if command -v update-alternatives >/dev/null 2>&1; then update-alternatives --remove alma /opt/Alma/alma >/dev/null 2>&1 || true; fi
if command -v alternatives >/dev/null 2>&1; then alternatives --remove alma /opt/Alma/alma >/dev/null 2>&1 || true; fi
if [ -L /usr/bin/alma ] || [ ! -e /usr/bin/alma ]; then ln -sf /opt/alma/alma /usr/bin/alma; fi
`

// z1CompatDir and z1CompatLink keep Electron's executable path working:
// the old app's updater (DebUpdater, RpmUpdater) relaunches
// /opt/Alma/alma once the package manager returns, so the native package
// owns /opt/Alma/alma as a link to /opt/alma/alma. It is a file of the
// package (not made by a script), so neither dpkg nor rpm removes it with
// the old package's files: both keep a path the new package also ships.
const (
	z1CompatDir  = "opt/Alma"
	z1CompatLink = z1CompatDir + "/alma"
)

// z1WithCompatLink adds /opt/Alma and the /opt/Alma/alma link when
// takeover is on.
func (p *packer) z1WithCompatLink(entries []x4Entry, opt string) []x4Entry {
	if !p.z1.takeover || opt == z1CompatDir {
		return entries
	}
	var mt int64
	for _, e := range entries {
		if e.name == opt {
			mt = e.mt
		}
	}
	return append(entries,
		x4Entry{name: z1CompatDir, mode: 0o755, typ: tar.TypeDir, mt: mt},
		x4Entry{name: z1CompatLink, mode: 0o777, typ: tar.TypeSymlink, link: "/" + opt + "/alma", mt: mt})
}

// z1SweepScript removes the empty directories Electron's files leave in
// /opt/Alma: electron-builder's rpm (fpm) does not own its directories,
// so an upgrade leaves the tree. /opt/Alma itself and its alma link are
// the native package's.
const z1SweepScript = `if [ -d /opt/Alma ]; then find /opt/Alma -mindepth 1 -depth -type d -empty -delete 2>/dev/null || true; fi
`

// z1RPMPostTrans runs after the whole transaction, so after the old
// package's files and its %postun are gone (rpm runs the new %post
// before those): the link is set again and the old tree swept.
func (p *packer) z1RPMPostTrans() string {
	if !p.z1.takeover {
		return ""
	}
	return z1LinkScript + z1SweepScript
}

// z1UnlinkScript removes the link when the package goes ($1: deb remove
// or purge, rpm 0).
const z1UnlinkScript = `case "$1" in remove|purge|0) if [ "$(readlink /usr/bin/alma 2>/dev/null)" = /opt/alma/alma ]; then rm -f /usr/bin/alma; fi ;; esac
`

// z1RPMPostIn and z1RPMPostUn are the rpm's scripts.
func (p *packer) z1RPMPostIn() string {
	if !p.z1.takeover {
		return x4RPMScript
	}
	return x4RPMScript + z1LinkScript
}

func (p *packer) z1RPMPostUn() string {
	if !p.z1.takeover {
		return x4RPMScript
	}
	return x4RPMScript + z1UnlinkScript
}

// z1DebControl adds postinst and postrm to a deb's control entries.
func (p *packer) z1DebControl(control []x4Entry) []x4Entry {
	if !p.z1.takeover {
		return control
	}
	var out []x4Entry
	var mt int64
	for _, e := range control {
		if e.name == "postinst" || e.name == "postrm" {
			continue
		}
		if e.name == "control" {
			mt = e.mt
		}
		out = append(out, e)
	}
	return append(out,
		x4Entry{name: "postinst", mode: 0o755, typ: tar.TypeReg, mt: mt, data: []byte("#!/bin/sh\n" + x4RPMScript + z1LinkScript + z1SweepScript)},
		x4Entry{name: "postrm", mode: 0o755, typ: tar.TypeReg, mt: mt, data: []byte("#!/bin/sh\n" + x4RPMScript + z1UnlinkScript)},
	)
}

// z1FeedPath sets the feed's path and sha512 to the file electron-builder
// puts there: the installer on Windows, the AppImage on Linux, the arm64
// zip on macOS (the feed lists both architectures).
func (p *packer) z1FeedPath(feed *nupdate.Feed) {
	var want string
	switch p.goos {
	case "windows":
		want = nupdate.ArtifactName(p.version, p.goos, p.goarch, "exe")
	case "linux":
		want = nupdate.ArtifactName(p.version, p.goos, p.goarch, "AppImage")
	case "darwin":
		want = nupdate.ArtifactName(p.version, p.goos, "arm64", "zip")
	}
	for i, f := range feed.Files {
		if f.URL == want {
			feed.Path, feed.SHA512 = f.URL, f.SHA512
			// First, too: electron-updater's AppImageUpdater matches
			// ".AppImage" against the lowercased URL, misses, and takes the
			// first file that is not a deb, rpm or pacman (it took the zip).
			copy(feed.Files[1:i+1], feed.Files[:i])
			feed.Files[0] = f
			return
		}
	}
}

// z1Or is s, or else def.
func z1Or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

// Squirrel.Mac's ShipIt, which installs the update for Electron Alma,
// relaunches the app by running the ShipIt of the bundle it installed,
// Contents/Frameworks/Squirrel.framework/Resources/ShipIt, as
// `ShipIt ___launch___ <app>`. The native app has no Squirrel: without
// this stand-in the posix_spawn fails and Alma, quit for "Restart now",
// never comes back. It opens the app it is in; signing the app signs it
// (a framework without code: an Info.plist and the script).
func z1SquirrelStub(dir string) error {
	fw := filepath.Join(dir, "Squirrel.framework")
	if err := os.RemoveAll(fw); err != nil {
		return err
	}
	res := filepath.Join(fw, "Versions", "A", "Resources")
	if err := os.MkdirAll(res, 0o755); err != nil {
		return err
	}
	if err := os.Symlink("A", filepath.Join(fw, "Versions", "Current")); err != nil {
		return err
	}
	if err := os.Symlink(filepath.Join("Versions", "Current", "Resources"), filepath.Join(fw, "Resources")); err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(res, "Info.plist"), []byte(z1SquirrelPlist), 0o644); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(res, "ShipIt"), []byte(z1ShipIt), 0o755)
}

// z1ShipIt opens the app holding it: $0 is
// <app>/Contents/Frameworks/Squirrel.framework/Resources/ShipIt.
const z1ShipIt = `#!/bin/sh
# Alma (native): Squirrel.Mac's ShipIt runs this to relaunch Alma after
# installing the update over Electron Alma (cmd/almapack/z1_electron.go).
exec /usr/bin/open "${0%/Contents/Frameworks/*}"
`

const z1SquirrelPlist = `<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleIdentifier</key>
	<string>com.yetone.alma.squirrel-relaunch</string>
	<key>CFBundleName</key>
	<string>Squirrel</string>
	<key>CFBundlePackageType</key>
	<string>FMWK</string>
	<key>CFBundleShortVersionString</key>
	<string>1.0</string>
	<key>CFBundleVersion</key>
	<string>1</string>
</dict>
</plist>
`
