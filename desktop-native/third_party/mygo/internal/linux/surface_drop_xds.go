//go:build linux && (amd64 || arm64)

package linux

import (
	"bytes"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"

	"github.com/egoist/mygo/internal/platform"
	"github.com/egoist/mygo/transfer"
)

// What a drag from another application holds, known while it is dragged
// over, as Chromium knows it (it reads the drag's data on enter):
//
//   - A text/uri-list names files only when it holds file URIs; a link
//     dragged from a browser is no file drag.
//   - The entry of an archive (File Roller, Ark), an image dragged from
//     Chrome or Firefox, offers XdndDirectSave0 (X11 only): no file yet,
//     the source writes one where the destination asks
//     (https://freedesktop.org/wiki/Specifications/XDS). As macOS' file
//     promises (darwin/surface_drop_promise.go) and Windows' virtual files,
//     the surface has it written into a new temporary folder and drops the
//     path.
//
// The uri-list is asked for on the first motion of a drag, and the drag's
// status given once it came (GTK lets a destination wait so).

const (
	xdsTarget    = "XdndDirectSave0"
	xdsFallback  = "application/octet-stream"
	uriListAtomN = "text/uri-list"
)

// gtkDropProbe is what a surface learned of the drag over it.
type gtkDropProbe struct {
	context  ptr // referenced
	pending  bool
	files    bool   // the uri-list holds file URIs
	name     string // the file XdndDirectSave0 proposes; "" when it offers none
	x, y     int32
	time     uint32
	dir      string // the folder the source was asked to save into
	fallback bool   // the source said F: its data comes as xdsFallback
	s        *surface
}

var (
	gtkDropProbes              = map[ptr]*gtkDropProbe{} // by drop target widget
	xdsBind                    sync.Once
	xdsOK                      bool
	gdkDragContextSourceWindow func(ptr) ptr
	gdkPropertyGet             func(win, prop, typ ptr, offset, length uint64, del int32, actualType *ptr, actualFormat, actualLength *int32, data *ptr) bool
	gdkPropertyChange          func(win, prop, typ ptr, format, mode int32, data *byte, n int32)
)

func xdsLoad() bool {
	xdsBind.Do(func() {
		xdsOK = bind(libGDK, &gdkDragContextSourceWindow, "gdk_drag_context_get_source_window") &&
			bind(libGDK, &gdkPropertyGet, "gdk_property_get") &&
			bind(libGDK, &gdkPropertyChange, "gdk_property_change")
	})
	return xdsOK
}

// xdsDropFormats adds to the formats a surface takes the targets an XDS
// drop asks for when it takes files: GTK hands a destination only the data
// of targets it registered.
func xdsDropFormats(formats []transfer.Format) []transfer.Format {
	if !slices.Contains(formats, transfer.FileList) {
		return formats
	}
	return append(slices.Clip(formats), xdsTarget, xdsFallback)
}

func gtkAtom(name string) ptr { return gdkAtomIntern(cs(name), false) }

// xdsName reads the file name an XDS source proposes, "" when it proposes
// none or the source window cannot be read (Wayland).
func xdsName(context ptr) string {
	if theBackend != nil && !theBackend.onX11 || !xdsLoad() {
		return ""
	}
	win := gdkDragContextSourceWindow(context)
	if win == 0 {
		return ""
	}
	var typ, data ptr
	var format, n int32
	if !gdkPropertyGet(win, gtkAtom(xdsTarget), 0, 0, 4096, 0, &typ, &format, &n, &data) || data == 0 {
		return ""
	}
	name := ""
	if format == 8 && n > 0 {
		name = string(unsafe.Slice(*(**byte)(unsafe.Pointer(&data)), n))
	}
	gFree(data)
	name = filepath.Base(strings.TrimRight(name, "\x00"))
	if name == "." || name == ".." || name == "/" || strings.ContainsRune(name, 0) {
		return ""
	}
	return name
}

// dropProbe returns what is known of the foreign drag of context over
// widget, asking for its uri-list on its first motion. wait reports that
// the answer is to come (through probeData).
func dropProbe(s *surface, widget, context ptr, x, y int32, time uint32) (p *gtkDropProbe, wait bool) {
	if src := gtkDataSources[gtkDragGetSourceWidget(context)]; src != nil {
		return nil, false // a drag of this process: its data is known
	}
	p = gtkDropProbes[widget]
	if p == nil || p.context != context {
		dropProbeDone(widget)
		names := contextTargets(context)
		uris, xds := slices.Contains(names, uriListAtomN), slices.Contains(names, xdsTarget)
		if !uris && !xds {
			return nil, false
		}
		dropEventsWatch()
		p = &gtkDropProbe{context: gObjectRef(context), s: s}
		if xds {
			p.name = xdsName(context)
		}
		gtkDropProbes[widget] = p
		if uris {
			p.pending = true
			gtkDragGetData(widget, context, gtkAtom(uriListAtomN), time)
		}
	}
	p.x, p.y, p.time = x, y, time
	return p, p.pending
}

// dropProbeOf is the probe of context over widget, nil when there is none
// or its uri-list has not come (it then counts toward the drop).
func dropProbeOf(widget, context ptr) *gtkDropProbe {
	p := gtkDropProbes[widget]
	if p == nil || p.context != context {
		return nil
	}
	if p.pending {
		dropProbeDone(widget)
		return nil
	}
	return p
}

// A probe goes when its drag leaves the window or drops (a drop that
// takes it lets it go once its data came): GTK signals drag-leave to a
// widget only while its last motion was taken, and on Wayland GDK keeps one
// drag context for every drag, so a probe held on would be a later drag's.
// GDK's drag events say it for every window; GTK still handles each.

const (
	gdkDragEnter = 22
	gdkDragLeave = 23
	gdkDropStart = 26
)

var (
	dropEventsOnce     sync.Once
	gdkEventHandlerSet func(fn, data, notify ptr)
	gtkMainDoEvent     func(event ptr)
	cbDropEvents       ptr
	cbProbesRelease    ptr
)

func dropEventsWatch() {
	dropEventsOnce.Do(func() {
		if !bind(libGDK, &gdkEventHandlerSet, "gdk_event_handler_set") || !bind(libGTK, &gtkMainDoEvent, "gtk_main_do_event") {
			return
		}
		cbProbesRelease = purego.NewCallback(func(context ptr) int32 {
			probesRelease(context)
			return 0
		})
		cbDropEvents = purego.NewCallback(func(event, data ptr) {
			// GdkEventDND: type, window, send_event, context.
			ev := *(*unsafe.Pointer)(unsafe.Pointer(&event))
			kind := *(*int32)(ev)
			switch kind {
			case gdkDragEnter:
				probesRelease(*(*ptr)(unsafe.Add(ev, 24)))
			case gdkDragLeave, gdkDropStart:
				gIdleAddFull(0, cbProbesRelease, *(*ptr)(unsafe.Add(ev, 24)), 0)
			}
			gtkMainDoEvent(event)
			// Over a part that takes nothing GTK signals no drag-leave, and
			// the surface would think it dragged over for good (alma patch).
			if s := gtkDragOver; s != nil && (kind == gdkDragLeave || kind == gdkDropStart) {
				s.dataDragLeft()
			}
		})
		gdkEventHandlerSet(cbDropEvents, 0, 0)
	})
}

// probesRelease lets go the probes of context but one a drop is reading.
func probesRelease(context ptr) {
	for widget, p := range gtkDropProbes {
		if p.context != context || p.s != nil && p.s.dataDrop != nil && p.s.dataDrop.context == context {
			continue
		}
		dropProbeDone(widget)
	}
}

func dropProbeDone(widget ptr) {
	if p := gtkDropProbes[widget]; p != nil {
		delete(gtkDropProbes, widget)
		gObjectUnref(p.context)
	}
}

// applyProbe corrects the offer of a drag (gtkOffer) with its probe: a
// uri-list of no file is no file drag, and an XDS source's file is one.
func applyProbe(p *gtkDropProbe, d *platform.DataDragEvent, targets map[transfer.Format]ptr) {
	if p == nil || p.files {
		return
	}
	d.HasFiles = false
	d.Offer.Formats = slices.DeleteFunc(d.Offer.Formats, func(f transfer.Format) bool { return f == transfer.FileList })
	delete(targets, transfer.FileList)
	if p.name != "" {
		d.HasFiles = true
		d.Offer.Formats = append(d.Offer.Formats, transfer.FileList)
		targets[transfer.FileList] = gtkAtom(xdsTarget)
	}
}

// probeData takes the uri-list a probe asked for, and reports whether it
// was that.
func probeData(widget, context, sel ptr) *gtkDropProbe {
	p := gtkDropProbes[widget]
	if p == nil || p.context != context || !p.pending || gtkSelectionDataTarget(sel) != gtkAtom(uriListAtomN) {
		return nil
	}
	p.pending = false
	n, data := gtkSelectionDataGetLength(sel), gtkSelectionDataGetData(sel)
	if n > 0 && n <= 64<<20 && data != 0 {
		buf := unsafe.Slice(*(**byte)(unsafe.Pointer(&data)), n)
		files, _ := transfer.New(transfer.NewItem(transfer.Bytes(transfer.URIList, bytes.Clone(buf)))).Files()
		p.files = len(files) > 0
	}
	return p
}

// probedMotion gives a drag's status once its probe answered, as
// cbSurfaceDragMotion does.
func (s *surface) probedMotion(p *gtkDropProbe) {
	d, targets := gtkOffer(p.context)
	applyProbe(p, d, targets)
	s.dataDragOver(float64(p.x), float64(p.y), d)
	gdkDragStatus(p.context, gtkOperations(d.Operation), p.time)
}

// xdsPrepare asks the XDS source of a drop to save into a new temporary
// folder, or takes its target out of pending when it cannot.
func xdsPrepare(widget, context ptr, pending map[ptr][]transfer.Format) {
	atom := gtkAtom(xdsTarget)
	if _, ok := pending[atom]; !ok {
		return
	}
	p := gtkDropProbes[widget]
	ok := p != nil && p.context == context && p.name != "" && xdsLoad()
	var win ptr
	if ok {
		win = gdkDragContextSourceWindow(context)
		ok = win != 0
	}
	if ok {
		dir, err := os.MkdirTemp("", "mygo-drop-")
		if ok = err == nil; ok {
			p.dir, p.fallback = dir, false
			uri := []byte(fileURI(filepath.Join(dir, p.name)))
			gdkPropertyChange(win, atom, gtkAtom("text/plain"), 8, 0, &uri[0], int32(len(uri)))
		}
	}
	if !ok {
		delete(pending, atom)
	}
}

// xdsData turns the answer of an XDS source into the uri-list of the
// files it saved: S, it saved; F, it sends the file's data, asked for
// with again; anything else, it failed. Other data is returned as is.
func xdsData(widget, context, atom ptr, buf []byte, again func(atom ptr)) []byte {
	p := gtkDropProbes[widget]
	if p == nil || p.context != context || p.dir == "" {
		return buf
	}
	switch {
	case atom == gtkAtom(xdsTarget):
		if len(buf) > 0 && buf[0] == 'S' {
			return xdsFiles(p.dir)
		}
		if len(buf) > 0 && buf[0] == 'F' && slices.Contains(contextTargets(context), xdsFallback) {
			p.fallback = true
			again(gtkAtom(xdsFallback))
			return nil
		}
		os.Remove(p.dir)
		return nil
	case atom == gtkAtom(xdsFallback) && p.fallback:
		p.fallback = false
		if os.WriteFile(filepath.Join(p.dir, p.name), buf, 0o644) != nil {
			return nil
		}
		return xdsFiles(p.dir)
	}
	return buf
}

// xdsFiles is the uri-list of what a folder holds: the file asked for, or,
// for an archive's entries, all a source extracted next to it.
func xdsFiles(dir string) []byte {
	entries, _ := os.ReadDir(dir)
	var uris []string
	for _, e := range entries {
		uris = append(uris, fileURI(filepath.Join(dir, e.Name())))
	}
	if len(uris) == 0 {
		os.Remove(dir)
		return nil
	}
	return []byte(strings.Join(uris, "\r\n") + "\r\n")
}

func contextTargets(context ptr) []string {
	var names []string
	for l := gdkDragContextTargets(context); l != 0; l = field[ptr](l, 8) {
		names = append(names, takeStr(gdkAtomName(field[ptr](l, 0))))
	}
	return names
}
