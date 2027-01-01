package ui

import (
	"bytes"
	"encoding/binary"
	"image"
	_ "image/gif"  // DecodeBitmap
	_ "image/jpeg" // DecodeBitmap
	_ "image/png"  // DecodeBitmap
	"math"

	_ "golang.org/x/image/bmp"  // DecodeBitmap
	_ "golang.org/x/image/webp" // DecodeBitmap

	xdraw "golang.org/x/image/draw"

	"github.com/egoist/mygo/internal/scene"
)

// Bitmap is an image to show with Image. Create it once: converting an
// image is not free.
type Bitmap struct {
	img  *scene.Image
	w, h int
	// levels are the bitmap halved again and again, made as it shows
	// smaller, for drawing it smoothly: levels[k] is 2^(k+1) times
	// smaller.
	levels []*scene.Image
	// fresh counts the levels made from the current picture; Update
	// keeps the others to redo in place, so their textures stay too.
	fresh int
	// pixelated draws each pixel as a square of its color.
	pixelated bool
	// decode decodes again the data DecodeBitmap decoded, which re-makes
	// the pixels after ReleasePixels: nil for bitmaps NewBitmap made,
	// canvases' and ones Update changed, which keep their pixels. A
	// function, so that apps that decode no bitmap don't link decoding.
	// released tells that ReleasePixels dropped the pixels of the base
	// image and of the levels, to keep only the textures of a GPU
	// renderer, which re-upload from decode and drop them again once
	// uploaded. All of this runs on the main thread, as drawing does.
	decode   func() (*scene.Image, error)
	released bool
	// fits are the bitmap at the sizes in pixels it last showed whole at,
	// when those are small (fitted, alma patch), the latest first: one
	// picture shown at a few sizes at once (an avatar in a list and in its
	// header) keeps one for each, not making one again each time it paints
	// at the other size.
	fits []bitmapFit
}

// bitmapFit is a fitted copy; fresh tells that it is of the current
// picture.
type bitmapFit struct {
	img   *scene.Image
	fresh bool
}

// fitKeep is how many sizes a bitmap keeps fitted copies of.
const fitKeep = 4

// Pixelated draws the bitmap's pixels as squares of their colors where it
// shows larger than its size, as pixel art draws, instead of blending
// neighbors smoothly. At whole multiples of its size, each pixel is a
// square of whole pixels of the screen; at others, squares of even sizes
// whose edges blend across one pixel of the screen, so that none is wider
// than the next and they glide when they move, as Ebitengine's
// FilterPixelated. Where it shows smaller, it is as smooth as any. It
// returns the bitmap.
func (b *Bitmap) Pixelated() *Bitmap {
	b.pixelated = true
	return b
}

// NewBitmap converts img.
func NewBitmap(img image.Image) *Bitmap {
	s := scene.NewImage(img)
	return &Bitmap{img: s, w: s.W, h: s.H}
}

// DecodeBitmap decodes a PNG, JPEG, GIF (its first frame), WebP or BMP
// image. A JPEG photo shows upright, as its camera's EXIF orientation
// says. The bitmap keeps data, without a copy, to decode it again after
// ReleasePixels.
func DecodeBitmap(data []byte) (*Bitmap, error) {
	s, err := decodeImage(data)
	if err != nil {
		return nil, err
	}
	return &Bitmap{img: s, w: s.W, h: s.H, decode: func() (*scene.Image, error) { return decodeImage(data) }}, nil
}

// DecodeBitmapWithin is DecodeBitmap for a picture only shown small: halved
// while both its sides stay at least side pixels, so that a 512-pixel icon
// shown at 16 points holds the pixels of a 128-pixel one. Shown at up to
// side/2 pixels it looks as DecodeBitmap's does, to the pixel: that draws
// from the same halvings, and keeps the larger ones for nothing. (alma patch)
func DecodeBitmapWithin(data []byte, side int) (*Bitmap, error) {
	decode := func() (*scene.Image, error) {
		s, err := decodeImage(data)
		for err == nil && side > 0 && min(s.W, s.H) >= 2*side {
			s = halve(s)
		}
		return s, err
	}
	s, err := decode()
	if err != nil {
		return nil, err
	}
	return &Bitmap{img: s, w: s.W, h: s.H, decode: decode}, nil
}

// NewBitmapWithin is NewBitmap for a picture only shown small, as
// DecodeBitmapWithin is DecodeBitmap. (alma patch)
func NewBitmapWithin(img image.Image, side int) *Bitmap {
	s := scene.NewImage(img)
	for side > 0 && min(s.W, s.H) >= 2*side {
		s = halve(s)
	}
	return &Bitmap{img: s, w: s.W, h: s.H}
}

// decodeImage decodes the bytes to a premultiplied RGBA bitmap, upright
// as a JPEG's EXIF orientation says.
func decodeImage(data []byte) (*scene.Image, error) {
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	s := scene.NewImage(img)
	if o := exifOrientation(data); o > 1 {
		s = orient(s, o)
	}
	return s, nil
}

// DecodeUpright is image.Decode for a picture that is edited or sent on: a
// JPEG photo comes back the way it is to show, as its EXIF orientation says,
// for an encoder writes the pixels and leaves the orientation behind.
func DecodeUpright(data []byte) (image.Image, string, error) {
	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if o := exifOrientation(data); o > 1 {
		s := orient(scene.NewImage(img), o)
		return &image.RGBA{Pix: s.Pix, Stride: 4 * s.W, Rect: image.Rect(0, 0, s.W, s.H)}, format, nil
	}
	return img, format, nil
}

// Update shows img in place of the bitmap's picture, for one that changes
// as video does: the GPU keeps the bitmap's texture and uploads the new
// pixels, where a new Bitmap a frame would make a texture each, and keep
// each for a while. An *image.RGBA of rows 4×width bytes long from the
// origin, as image.NewRGBA makes, is taken as it is, without a copy:
// don't change its pixels until the next Update. Call it on the main
// thread, in the view or through Window.Update, which redraws the window
// to show it.
func (b *Bitmap) Update(img image.Image) {
	if b.img.Scene != nil {
		return // a canvas's: Canvas.Draw draws it
	}
	// The picture is no longer data's: the bitmap keeps its pixels again,
	// and its levels made of the last one are redone in place, in
	// buffers of their own (smaller).
	b.decode = nil
	if b.released {
		b.released = false
		b.img.Restore, b.img.Dropped = nil, nil
		for _, lvl := range b.levels {
			lvl.Restore, lvl.Dropped = nil, nil
		}
	}
	s := scene.NewImage(img)
	if s.W == b.img.W && s.H == b.img.H {
		b.img.Pix = s.Pix
		b.img.Changed()
	} else {
		b.img = s
		b.w, b.h = s.W, s.H
		b.levels = nil
	}
	b.fresh = 0
	for i := range b.fits {
		b.fits[i].fresh = false
	}
}

// Size returns the bitmap's size in pixels, which Image shows as DIPs.
func (b *Bitmap) Size() (w, h int) { return b.w, b.h }

// ReleasePixels drops the CPU pixels of a bitmap DecodeBitmap made,
// those of its picture and of its levels, keeping the copies a GPU
// renderer uploaded: the bitmap draws as before. The pixels are decoded
// again from the data DecodeBitmap took, which must stay as it was, when
// something needs them — a renderer that lost its textures or let one
// go, the CPU renderer, or a level for drawing the bitmap smaller — and a
// GPU renderer's upload drops them again. A bitmap NewBitmap made, a
// canvas's, or one Update changed has nothing else to make them from and
// keeps them. Call it once the bitmap has shown, on the main thread, as
// drawing does.
func (b *Bitmap) ReleasePixels() {
	if b.decode == nil || b.img.Scene != nil {
		return
	}
	b.released = true
	b.armBase()
	b.img.Pix = nil
	for i, lvl := range b.levels {
		lvl.Restore, lvl.Dropped, lvl.Decodes = b.levelPix(i), func() { lvl.Pix = nil }, b.w*b.h
		lvl.Pix = nil
	}
}

// ReleasePixelsOnUpload is ReleasePixels once a GPU renderer uploaded
// the pixels, for a bitmap that has not shown yet: its first upload takes
// the pixels as they are, rather than decoding them again on the main
// thread, and drops them. Until then, or under the CPU renderer, which
// uploads nothing, it keeps them.
func (b *Bitmap) ReleasePixelsOnUpload() {
	if b.decode == nil || b.img.Scene != nil {
		return
	}
	b.released = true
	b.armBase()
	for i, lvl := range b.levels {
		lvl.Restore, lvl.Dropped, lvl.Decodes = b.levelPix(i), func() { lvl.Pix = nil }, b.w*b.h
	}
}

// armBase has the base image decode its pixels again, and drop them
// again once a renderer uploaded them.
func (b *Bitmap) armBase() {
	b.img.Restore = func() []byte {
		s, err := b.decode()
		if err != nil {
			return nil
		}
		return s.Pix
	}
	b.img.Dropped = func() { b.img.Pix = nil }
	b.img.Decodes = b.w * b.h
}

// levelPix re-makes the pixels of levels[i], i+1 halvings of the base,
// decoded again.
func (b *Bitmap) levelPix(i int) func() []byte {
	return func() []byte {
		s, err := b.decode()
		if err != nil {
			return nil
		}
		for j := 0; j <= i; j++ {
			s = halve(s)
		}
		return s.Pix
	}
}

func (b *Bitmap) imageSize() (float32, float32) {
	if b == nil {
		return 0, 0
	}
	return float32(b.w), float32(b.h)
}

// smaller returns the smallest of the bitmap and its levels that is no
// smaller than shrink times smaller, for drawing it at that size: a GPU
// sampling a bitmap far larger than it shows sees only some of its
// pixels, which shimmer, where a level averages them all.
func (b *Bitmap) smaller(shrink float32) *scene.Image {
	if b.img.Scene != nil {
		return b.img // a canvas, whose pixels the GPU keeps
	}
	if shrink < 2 {
		return b.img
	}
	k := int(math.Log2(float64(shrink))) // halvings that stay as large
	img := b.img
	for i := 0; i < k; i++ {
		switch {
		case i == len(b.levels):
			if img.W < 2 && img.H < 2 {
				return img
			}
			lvl := halve(img)
			if b.released {
				lvl.Restore, lvl.Dropped, lvl.Decodes = b.levelPix(i), func() { lvl.Pix = nil }, b.w*b.h
				// The level was made of the previous image's pixels:
				// released, they go again.
				img.Pix = nil
			}
			b.levels = append(b.levels, lvl)
		case i >= b.fresh: // made from an earlier picture
			if lvl := b.levels[i]; lvl.Pix == nil {
				// Released before Update, with no pixels to redo in
				// place: a buffer of its size, which halveInto fills.
				lvl.Pix = make([]byte, 4*lvl.W*lvl.H)
			}
			halveInto(b.levels[i], img)
			b.levels[i].Changed()
		}
		b.fresh = max(b.fresh, i+1)
		img = b.levels[i]
	}
	return img
}

// fitMax is the largest side, in pixels, fitted makes: icons and
// avatars, which it remakes as they change size; larger pictures blur
// less through a level and would cost more to remake.
const fitMax = 160

// fitted returns the bitmap made exactly pw×ph pixels with a Catmull-Rom
// filter, as a browser draws a picture smaller (alma patch): a level
// alone, sampled down again by up to two, blurs a small icon's lines into
// a fuzzy rim and steps its curves. Made from the smallest level at least
// twice as large, so that it costs little, and kept for the next frame
// (for each of the last fitKeep sizes).
// Nil where a level does: a canvas's bitmap, one not shown smaller, or a
// large one.
func (b *Bitmap) fitted(pw, ph int) *scene.Image {
	if b.img.Scene != nil || pw <= 0 || ph <= 0 || pw > fitMax || ph > fitMax || pw >= b.img.W || ph >= b.img.H {
		return nil
	}
	at := -1
	for i, f := range b.fits {
		if f.img.W == pw && f.img.H == ph {
			at = i
			break
		}
	}
	if at > 0 {
		// The latest first.
		f := b.fits[at]
		copy(b.fits[1:at+1], b.fits[:at])
		b.fits[0], at = f, 0
	}
	if at == 0 && b.fits[0].fresh {
		return b.fits[0].img
	}
	src := b.img
	if shrink := min(float32(b.img.W)/float32(pw), float32(b.img.H)/float32(ph)); shrink >= 4 {
		src = b.smaller(shrink / 2)
	}
	pix := src.Pixels()
	if len(pix) < 4*src.W*src.H {
		return nil
	}
	from := &image.RGBA{Pix: pix, Stride: 4 * src.W, Rect: image.Rect(0, 0, src.W, src.H)}
	to := image.NewRGBA(image.Rect(0, 0, pw, ph))
	xdraw.CatmullRom.Scale(to, to.Rect, from, from.Rect, xdraw.Src, nil)
	// Catmull-Rom overshoots at an edge: a color brighter than its alpha
	// is no premultiplied color, and would glow.
	for i := 0; i < len(to.Pix); i += 4 {
		a := to.Pix[i+3]
		to.Pix[i], to.Pix[i+1], to.Pix[i+2] = min(to.Pix[i], a), min(to.Pix[i+1], a), min(to.Pix[i+2], a)
	}
	if at == 0 {
		f := b.fits[0].img
		f.Pix = to.Pix
		f.Changed() // the same texture, its pixels again
	} else {
		if len(b.fits) < fitKeep {
			b.fits = append(b.fits, bitmapFit{})
		}
		copy(b.fits[1:], b.fits)
		b.fits[0].img = scene.NewImageRGBA(pw, ph, to.Pix)
	}
	b.fits[0].fresh = true
	return b.fits[0].img
}

// halve returns img half as large, each pixel the average of the 2×2 it
// covers, of premultiplied colors; an odd last row or column counts twice.
func halve(img *scene.Image) *scene.Image {
	w, h := max(1, (img.W+1)/2), max(1, (img.H+1)/2)
	out := scene.NewImageRGBA(w, h, make([]byte, 4*w*h))
	halveInto(out, img)
	return out
}

// halveInto is halve into dst, an image of halve's size.
func halveInto(dst, img *scene.Image) {
	w, h := dst.W, dst.H
	out := dst.Pix
	src, stride := img.Pixels(), 4*img.W
	if len(src) < stride*img.H || len(out) < 4*w*h {
		return // data that no longer decodes, changed after DecodeBitmap
	}
	for y := range h {
		y0, y1 := 2*y, min(2*y+1, img.H-1)
		r0, r1 := src[y0*stride:], src[y1*stride:]
		o := out[4*w*y:]
		for x := range w {
			x0, x1 := 4*2*x, 4*min(2*x+1, img.W-1)
			for c := range 4 {
				o[4*x+c] = uint8((uint32(r0[x0+c]) + uint32(r0[x1+c]) + uint32(r1[x0+c]) + uint32(r1[x1+c]) + 2) / 4)
			}
		}
	}
}

// exifOrientation returns the orientation of a JPEG's EXIF data, 1 to 8,
// or 0 without one.
func exifOrientation(jpg []byte) int {
	if len(jpg) < 4 || jpg[0] != 0xff || jpg[1] != 0xd8 {
		return 0
	}
	for i := 2; i+4 <= len(jpg); {
		if jpg[i] != 0xff {
			return 0
		}
		marker, size := jpg[i+1], int(binary.BigEndian.Uint16(jpg[i+2:]))
		if marker == 0xda || size < 2 || i+2+size > len(jpg) { // the image data starts
			return 0
		}
		seg := jpg[i+4 : i+2+size]
		if marker == 0xe1 && len(seg) > 14 && string(seg[:6]) == "Exif\x00\x00" {
			return tiffOrientation(seg[6:])
		}
		i += 2 + size
	}
	return 0
}

// tiffOrientation reads the Orientation tag of the first IFD of TIFF data.
func tiffOrientation(t []byte) int {
	var bo binary.ByteOrder
	switch string(t[:2]) {
	case "II":
		bo = binary.LittleEndian
	case "MM":
		bo = binary.BigEndian
	default:
		return 0
	}
	ifd := int(bo.Uint32(t[4:]))
	if ifd < 8 || ifd+2 > len(t) {
		return 0
	}
	n := int(bo.Uint16(t[ifd:]))
	for e := ifd + 2; e+12 <= len(t) && n > 0; e, n = e+12, n-1 {
		if bo.Uint16(t[e:]) == 0x0112 && bo.Uint16(t[e+2:]) == 3 { // Orientation, a SHORT
			if o := int(bo.Uint16(t[e+8:])); o >= 1 && o <= 8 {
				return o
			}
			return 0
		}
	}
	return 0
}

// orient turns and flips img as EXIF orientation o says it is to show.
func orient(img *scene.Image, o int) *scene.Image {
	w, h := img.W, img.H
	dw, dh := w, h
	if o >= 5 {
		dw, dh = h, w
	}
	out := make([]byte, 4*dw*dh)
	for y := range dh {
		for x := range dw {
			var sx, sy int
			switch o {
			case 2:
				sx, sy = w-1-x, y
			case 3:
				sx, sy = w-1-x, h-1-y
			case 4:
				sx, sy = x, h-1-y
			case 5:
				sx, sy = y, x
			case 6:
				sx, sy = y, h-1-x
			case 7:
				sx, sy = w-1-y, h-1-x
			case 8:
				sx, sy = w-1-y, x
			default:
				sx, sy = x, y
			}
			copy(out[4*(y*dw+x):4*(y*dw+x)+4], img.Pix[4*(sy*w+sx):])
		}
	}
	return scene.NewImageRGBA(dw, dh, out)
}
