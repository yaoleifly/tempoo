package main

import (
	_ "embed"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

// makeDMG writes app into a compressed disk image at dmg, laid out as
// mygo's own disk images are (third_party/mygo/cmd/mygo/dmg.go): the app
// beside Applications, in an icon-view window without toolbar
// or sidebar, with the app's icon as the volume's, over a background
// picture that leads from one to the other.
func makeDMG(app, dmg string) error {
	work, err := os.MkdirTemp(filepath.Dir(dmg), ".dmg-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(work)

	src := filepath.Join(work, "src")
	appName := filepath.Base(app)
	if err := os.Mkdir(src, 0o755); err != nil {
		return err
	}
	// ditto keeps the bundle exactly as signed; --noclone because hdiutil
	// sizes the image by blocks, which a clone does not take.
	if err := command("", nil, "/usr/bin/ditto", "--noclone", app, filepath.Join(src, appName)); err != nil {
		return err
	}
	// Applications is a Finder alias carrying the system's Applications
	// folder icon: Finder draws no icon for a symlink to /Applications on
	// some Macs (a dashed box on macOS 26), and HFS+ keeps no resource
	// fork, hence no custom icon, on a symlink.
	appsIcon, err := os.ReadFile(applicationsFolderIcon)
	appsAlias := err == nil
	if appsAlias {
		err = writeAlias("/Applications", filepath.Join(src, "Applications"))
	}
	if err != nil {
		logf("Applications alias: %v; using a symlink", err)
		appsAlias = false
		if err := os.Symlink("/Applications", filepath.Join(src, "Applications")); err != nil {
			return err
		}
	}
	// The background is a TIFF holding both resolutions, which Finder
	// picks between by the screen's scale.
	bgDir := filepath.Join(src, ".background")
	if err := os.Mkdir(bgDir, 0o755); err != nil {
		return err
	}
	for name, b := range map[string][]byte{"bg.png": dmgBackground, "bg@2x.png": dmgBackground2x} {
		if err := os.WriteFile(filepath.Join(work, name), b, 0o644); err != nil {
			return err
		}
	}
	if err := command("", nil, "/usr/bin/tiffutil", "-cathidpicheck", filepath.Join(work, "bg.png"), filepath.Join(work, "bg@2x.png"),
		"-out", filepath.Join(bgDir, "background.tiff")); err != nil {
		return err
	}
	icon := filepath.Join(app, "Contents", "Resources", "AppIcon.icns")
	hasIcon := exists(icon)
	if hasIcon {
		if err := copyFile(icon, filepath.Join(src, ".VolumeIcon.icns"), 0o644); err != nil {
			return err
		}
	}

	// hdiutil sizes an image to its source folder with little to spare;
	// what goes in once it is mounted (the Applications icon, ~3 MB, and
	// the layout) needs room of its own.
	var size int64
	if err := filepath.Walk(src, func(_ string, fi os.FileInfo, err error) error {
		if err == nil {
			size += (fi.Size() + 4095) &^ 4095
		}
		return err
	}); err != nil {
		return err
	}
	size += size/10 + int64(len(appsIcon)) + 16<<20
	rw := filepath.Join(work, "rw.dmg")
	if err := hdiutilRetrying("create", "-ov", "-volname", envOr("TEMPOO_APP_NAME", "Tempoo"), "-srcfolder", src, "-size", fmt.Sprintf("%dk", size>>10),
		"-fs", "HFS+", "-fsargs", "-c c=64,a=16,e=16", "-format", "UDRW", rw); err != nil {
		return err
	}
	mnt := filepath.Join(work, "mnt")
	if err := os.Mkdir(mnt, 0o755); err != nil {
		return err
	}
	disk, err := hdiutilAttach("-readwrite", "-noverify", "-noautoopen", "-nobrowse", "-mountpoint", mnt, rw)
	if err != nil {
		return err
	}
	attached := true
	defer func() {
		if attached {
			_ = exec.Command("/usr/bin/hdiutil", "detach", "-force", disk).Run()
		}
	}()
	if hasIcon {
		if err := addFinderFlags(mnt, finderHasCustomIcon); err != nil {
			return err
		}
	}
	// The layout goes in once the image is mounted: it holds a bookmark to
	// the background as the mounted image has it.
	bg, err := bookmark(filepath.Join(mnt, ".background", "background.tiff"))
	if err != nil {
		return err
	}
	if err := writeDSStore(filepath.Join(mnt, ".DS_Store"), appName, bg); err != nil {
		return err
	}
	if appsAlias {
		if err := setCustomIcon(filepath.Join(mnt, "Applications"), appsIcon); err != nil {
			return err
		}
	}
	_ = os.RemoveAll(filepath.Join(mnt, ".fseventsd"))
	_ = os.RemoveAll(filepath.Join(mnt, ".Trashes"))
	if err := hdiutilRetrying("detach", disk); err != nil {
		return err
	}
	attached = false

	os.Remove(dmg)
	// macOS 27's "hdiutil convert" fails with "Resource temporarily
	// unavailable" and points at "diskutil image create from"; older
	// systems have no such verb.
	if exec.Command("/usr/sbin/diskutil", "image", "create", "from", "-h").Run() == nil {
		return command("", nil, "/usr/sbin/diskutil", "image", "create", "from", "--format", "ULMO", rw, dmg)
	}
	return command("", nil, "/usr/bin/hdiutil", "convert", rw, "-format", "ULMO", "-ov", "-o", dmg)
}

// hdiutilAttach attaches an image and returns its whole-disk device.
func hdiutilAttach(args ...string) (string, error) {
	out, err := output("", "/usr/bin/hdiutil", append([]string{"attach"}, args...)...)
	if err != nil {
		return "", err
	}
	for _, line := range strings.Split(out, "\n") {
		if f := strings.Fields(line); len(f) > 0 && strings.HasPrefix(f[0], "/dev/disk") {
			return f[0], nil
		}
	}
	return "", errors.New("hdiutil attach: no device attached\n" + out)
}

// hdiutilRetrying runs hdiutil again while it fails with "Resource busy"
// (Spotlight or an antivirus holding the image), waiting 2, 4, 8, 16s.
func hdiutilRetrying(args ...string) error {
	var err error
	for i := range 5 {
		if _, err = output("", "/usr/bin/hdiutil", args...); err == nil {
			return nil
		}
		if !strings.Contains(err.Error(), "Resource busy") {
			return err
		}
		if i < 4 {
			time.Sleep(time.Duration(2<<i) * time.Second)
		}
	}
	return err
}

const (
	applicationsFolderIcon = "/System/Library/CoreServices/CoreTypes.bundle/Contents/Resources/ApplicationsFolderIcon.icns"
	finderHasCustomIcon    = 0x0400
	// customIconID is the id of the 'icns' resource Finder reads as a
	// file's custom icon (kCustomIconResource).
	customIconID int16 = -16455
)

// writeAlias writes a Finder alias (bookmark file) at path resolving to
// target, through Foundation by JavaScript for Automation, which every Mac
// has; it also sets the alias flag in the file's FinderInfo.
func writeAlias(target, path string) error {
	const script = `ObjC.import("Foundation");
function run(argv) {
	var err = Ref();
	var data = $.NSURL.fileURLWithPath(argv[0]).bookmarkDataWithOptionsIncludingResourceValuesForKeysRelativeToURLError(1 << 10, undefined, undefined, err);
	if (data.isNil()) throw new Error("bookmark " + argv[0] + ": " + err[0].localizedDescription.js);
	if (!$.NSURL.writeBookmarkDataToURLOptionsError(data, $.NSURL.fileURLWithPath(argv[1]), 0, err)) throw new Error("write " + argv[1] + ": " + err[0].localizedDescription.js);
}`
	_, err := output("", "/usr/bin/osascript", "-l", "JavaScript", "-e", script, target, path)
	return err
}

// The window's background, at 1x and 2x (dmg/background.swift draws
// them).
var (
	//go:embed dmg/background.png
	dmgBackground []byte
	//go:embed dmg/background@2x.png
	dmgBackground2x []byte
)

// bookmark returns Foundation's bookmark to path.
func bookmark(path string) ([]byte, error) {
	const script = `ObjC.import("Foundation");
function run(argv) {
	var err = Ref();
	var data = $.NSURL.fileURLWithPath(argv[0]).bookmarkDataWithOptionsIncludingResourceValuesForKeysRelativeToURLError(0, undefined, undefined, err);
	if (data.isNil()) throw new Error("bookmark " + argv[0] + ": " + err[0].localizedDescription.js);
	return data.base64EncodedStringWithOptions(0).js;
}`
	out, err := output("", "/usr/bin/osascript", "-l", "JavaScript", "-e", script, path)
	if err != nil {
		return nil, err
	}
	return base64.StdEncoding.DecodeString(out)
}

// setCustomIcon gives a file icns as its custom icon: an 'icns' resource in
// its resource fork and kHasCustomIcon in its Finder flags.
func setCustomIcon(path string, icns []byte) error {
	if err := os.WriteFile(path+"/..namedfork/rsrc", iconResourceFork(icns), 0o644); err != nil {
		return err
	}
	return addFinderFlags(path, finderHasCustomIcon)
}

// iconResourceFork encodes a resource fork holding one resource, icns as
// 'icns' customIconID.
func iconResourceFork(icns []byte) []byte {
	be := binary.BigEndian
	const dataOff = 256
	data := be.AppendUint32(nil, uint32(len(icns)))
	data = append(data, icns...)
	// Map: header copy (16), next map (4), file ref (2), attributes (2),
	// type list and name list offsets (2+2); the type list (count-1, then
	// type, count-1, reference list offset from the type list); one
	// reference (id, no name, attributes + 3-byte data offset, reserved).
	m := make([]byte, 24)
	m = be.AppendUint16(m, 28)    // type list, from the map's start
	m = be.AppendUint16(m, 28+20) // name list (empty), after both lists
	m = be.AppendUint16(m, 0)     // one type
	m = append(m, "icns"...)
	m = be.AppendUint16(m, 0)  // one resource of it
	m = be.AppendUint16(m, 10) // its reference list, from the type list
	id := customIconID
	m = be.AppendUint16(m, uint16(id))
	m = be.AppendUint16(m, 0xffff) // no name
	m = be.AppendUint32(m, 0)      // attributes 0, data at offset 0
	m = be.AppendUint32(m, 0)
	hdr := be.AppendUint32(nil, dataOff)
	hdr = be.AppendUint32(hdr, uint32(dataOff+len(data)))
	hdr = be.AppendUint32(hdr, uint32(len(data)))
	hdr = be.AppendUint32(hdr, uint32(len(m)))
	copy(m, hdr)
	out := make([]byte, dataOff, dataOff+len(data)+len(m))
	copy(out, hdr)
	out = append(out, data...)
	return append(out, m...)
}

// addFinderFlags ORs flags into the Finder flags of path, at offset 8 of
// its com.apple.FinderInfo, keeping the rest (an alias's type and flag).
func addFinderFlags(path string, flags uint16) error {
	info := make([]byte, 32)
	if cur, err := output("", "/usr/bin/xattr", "-px", "com.apple.FinderInfo", path); err == nil {
		if b, err := hex.DecodeString(strings.Join(strings.Fields(cur), "")); err == nil && len(b) == 32 {
			info = b
		}
	}
	f := binary.BigEndian.Uint16(info[8:]) | flags
	binary.BigEndian.PutUint16(info[8:], f)
	return command("", nil, "/usr/bin/xattr", "-wx", "com.apple.FinderInfo", hex.EncodeToString(info), path)
}
