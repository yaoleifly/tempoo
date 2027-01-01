//go:build darwin

package darwin

import (
	"errors"
	"image"
	"sync"
	"unsafe"

	"github.com/ebitengine/purego"
	"github.com/ebitengine/purego/objc"
)

// The snapshot as pixels (platform.RawCapturer): the CGImage under the
// NSImage WebKit hands back, copied out as RGBA. CapturePage's PNG costs a
// TIFF and a PNG encode on the main thread, and its reader a decode, for
// each frame of a page streamed to a phone.

var (
	rawOnce          sync.Once
	cgImageWidth     func(img uintptr) uintptr
	cgImageHeight    func(img uintptr) uintptr
	cgImageBPR       func(img uintptr) uintptr
	cgImageBPP       func(img uintptr) uintptr
	cgImageBPC       func(img uintptr) uintptr
	cgImageInfo      func(img uintptr) uint32
	cgImageProvider  func(img uintptr) uintptr
	cgProviderCopy   func(p uintptr) uintptr
	cfDataGetBytePtr func(d uintptr) unsafe.Pointer
	cfDataGetLength  func(d uintptr) int
)

func rawLoad() {
	rawOnce.Do(func() {
		purego.RegisterLibFunc(&cgImageWidth, libCG, "CGImageGetWidth")
		purego.RegisterLibFunc(&cgImageHeight, libCG, "CGImageGetHeight")
		purego.RegisterLibFunc(&cgImageBPR, libCG, "CGImageGetBytesPerRow")
		purego.RegisterLibFunc(&cgImageBPP, libCG, "CGImageGetBitsPerPixel")
		purego.RegisterLibFunc(&cgImageBPC, libCG, "CGImageGetBitsPerComponent")
		purego.RegisterLibFunc(&cgImageInfo, libCG, "CGImageGetBitmapInfo")
		purego.RegisterLibFunc(&cgImageProvider, libCG, "CGImageGetDataProvider")
		purego.RegisterLibFunc(&cgProviderCopy, libCG, "CGDataProviderCopyData")
		purego.RegisterLibFunc(&cfDataGetBytePtr, libCF, "CFDataGetBytePtr")
		purego.RegisterLibFunc(&cfDataGetLength, libCF, "CFDataGetLength")
	})
}

var errRawFormat = errors.New("mygo: snapshot pixels in an unhandled format")

// rawOffsets is where red, green, blue and alpha sit in a 32-bit pixel of
// the bitmap info, alpha -1 when the pixel has none.
func rawOffsets(info uint32) (r, g, b, a int, ok bool) {
	alpha := info & 0x1f      // kCGBitmapAlphaInfoMask
	order := info & 0x7000    // kCGBitmapByteOrderMask
	little := order == 0x2000 // kCGBitmapByteOrder32Little
	if order != 0 && order != 0x2000 && order != 0x4000 {
		return 0, 0, 0, 0, false
	}
	var first bool // alpha (or its skipped byte) before the colour
	switch alpha {
	case 1, 3, 5: // PremultipliedLast, Last, NoneSkipLast
	case 2, 4, 6: // PremultipliedFirst, First, NoneSkipFirst
		first = true
	default: // None (24-bit) or AlphaOnly
		return 0, 0, 0, 0, false
	}
	// In memory, big endian: RGBA or ARGB; little: ABGR or BGRA.
	switch {
	case !little && !first:
		r, g, b, a = 0, 1, 2, 3
	case !little && first:
		a, r, g, b = 0, 1, 2, 3
	case little && !first:
		a, b, g, r = 0, 1, 2, 3
	default:
		b, g, r, a = 0, 1, 2, 3
	}
	if alpha >= 5 {
		a = -1
	}
	return r, g, b, a, true
}

// rawFromImage copies an NSImage's pixels as RGBA.
func rawFromImage(img id) (*image.RGBA, error) {
	rawLoad()
	cg := uintptr(send(img, "CGImageForProposedRect:context:hints:", 0, 0, 0))
	if cg == 0 {
		return nil, errRawFormat
	}
	w, h := int(cgImageWidth(cg)), int(cgImageHeight(cg))
	stride := int(cgImageBPR(cg))
	if w <= 0 || h <= 0 || cgImageBPP(cg) != 32 || cgImageBPC(cg) != 8 || stride < w*4 {
		return nil, errRawFormat
	}
	ro, gO, bo, ao, ok := rawOffsets(cgImageInfo(cg))
	if !ok {
		return nil, errRawFormat
	}
	prov := cgImageProvider(cg)
	if prov == 0 {
		return nil, errRawFormat
	}
	data := cgProviderCopy(prov)
	if data == 0 {
		return nil, errRawFormat
	}
	defer cfRelease(data)
	n := cfDataGetLength(data)
	if n < stride*(h-1)+w*4 {
		return nil, errRawFormat
	}
	src := unsafe.Slice((*byte)(cfDataGetBytePtr(data)), n)
	out := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		s := src[y*stride : y*stride+w*4]
		d := out.Pix[y*out.Stride : y*out.Stride+w*4]
		if ro == 0 && gO == 1 && bo == 2 && ao == 3 {
			copy(d, s)
			continue
		}
		for x := 0; x < w*4; x += 4 {
			d[x], d[x+1], d[x+2] = s[x+ro], s[x+gO], s[x+bo]
			if ao < 0 {
				d[x+3] = 255
			} else {
				d[x+3] = s[x+ao]
			}
		}
	}
	return out, nil
}

// CapturePageRaw is CapturePageScaled (CapturePage for scale <= 0) as
// pixels (platform.RawCapturer).
func (w *window) CapturePageRaw(scale float64, cb func(*image.RGBA, error)) {
	w.captureRaw(func(width, backing float64) float64 {
		if scale <= 0 {
			return 0
		}
		return width * scale / backing
	}, cb)
}

// CapturePageWithin is CapturePageRaw at most px pixels wide
// (platform.WithinCapturer). (alma patch)
func (w *window) CapturePageWithin(px int, cb func(*image.RGBA, error)) {
	w.captureRaw(func(width, backing float64) float64 {
		if px <= 0 || float64(px) >= width*backing {
			return 0
		}
		return float64(px) / backing
	}, cb)
}

// captureRaw snapshots the page as wide as points says for the web view's
// width in points and its screen's pixels per point; 0 is as it is shown.
func (w *window) captureRaw(points func(width, backing float64) float64, cb func(*image.RGBA, error)) {
	withPool(func() {
		backing := 1.0
		if win := send(w.web, "window"); win != 0 {
			if f := msgFloat(win, sel("backingScaleFactor")); f > 0 {
				backing = f
			}
		}
		var conf id
		if pts := points(msgRect(w.web, sel("bounds")).Size.Width, backing); pts > 0 {
			conf = autorelease(send(send(class("WKSnapshotConfiguration"), "alloc"), "init"))
			send(conf, "setSnapshotWidth:", uintptr(msgFloatID(class("NSNumber"), sel("numberWithDouble:"), pts)))
		}
		blk := newBlock(func(_ objc.Block, img id, err id) {
			if err != 0 || img == 0 {
				cb(nil, nsError(err))
				return
			}
			withPool(func() { cb(rawFromImage(img)) })
		})
		defer blk.Release()
		send(w.web, "takeSnapshotWithConfiguration:completionHandler:", uintptr(conf), uintptr(blk))
	})
}
