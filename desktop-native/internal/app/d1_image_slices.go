package app

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"
	"math"
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"
)

// Long images (ecab774a, src/components/ai-elements/image-slices.ts).
//
// A normal image fits in 2000×2000. A long one (a scrolling screenshot, a
// chat log) squeezed into that box came out a few dozen pixels wide, and no
// model could read it. A long image is sent as a run of ordinary-shaped
// slices instead, each at a readable width, overlapping a little so no line
// of text is cut in half.

// d1ImageSlice is one slice: a source rectangle and the size it is drawn at.
type d1ImageSlice struct {
	SX, SY, SW, SH float64
	Width, Height  int
}

const (
	// d1ImageBox is the most a whole image keeps, each way: what every
	// provider takes in a request with many images (Claude refuses one over
	// 2000 there). It was 1024, so a photo lost most of its pixels before a
	// model saw it, and an edit of it came back as small (Discord: midou).
	d1ImageBox    = 2000
	d1SliceBox    = 1024 // a slice's drawn short side
	d1SliceAspect = 2.5  // longer than this (long/short), an image is sliced
	d1SliceLong   = 1536 // a slice's drawn long side
	d1SliceOver   = 64   // drawn pixels each slice repeats from the one before
	d1SliceMax    = 8
	// d1SliceWhole: an image no longer than this goes whole. Its slices
	// would be two 1536s overlapping by most of their length: the same
	// picture twice (Discord: humorce, a screenshot of the composer sent as
	// two).
	d1SliceWhole = 2048
	// d1SliceWide is the same for an image wider than it is tall: whole, it
	// still keeps half its size, and a Retina screenshot as wide as the
	// screen reads well at half. Cut, a strip of a window went out as its
	// left and its right, two pictures of half a sentence each (Discord:
	// xiaoyumuxi).
	d1SliceWide = 2 * d1ImageBox
	// d1ImageBytes is the most one part weighs: Claude takes 5 MB of base64.
	d1ImageBytes = 3_700_000
)

// jsRound is Math.round.
func d1JSRound(v float64) int { return int(math.Floor(v + 0.5)) }

// d1PlanImageSlices is planImageSlices.
func d1PlanImageSlices(width, height int) []d1ImageSlice {
	w, h := float64(width), float64(height)
	long, short := math.Max(w, h), math.Min(w, h)
	if short <= 0 {
		return nil
	}
	vertical := h >= w
	whole := func(scale float64) []d1ImageSlice {
		return []d1ImageSlice{{SW: w, SH: h, Width: d1JSRound(w * scale), Height: d1JSRound(h * scale)}}
	}
	most := float64(d1SliceWhole)
	if !vertical {
		most = d1SliceWide
	}
	if fit := math.Min(1, d1ImageBox/long); long/short <= d1SliceAspect || long <= most {
		return whole(fit)
	}
	step := float64(d1SliceLong - d1SliceOver)
	scale := math.Min(1, d1SliceBox/short)
	if most := d1SliceLong + step*(d1SliceMax-1); long*scale > most {
		scale = most / long
	}
	drawnLong := long * scale
	if drawnLong <= d1SliceLong {
		return whole(scale)
	}
	count := int(math.Ceil((drawnLong - d1SliceOver) / step))
	drawnShort := d1JSRound(short * scale)
	out := make([]d1ImageSlice, 0, count)
	for i := 0; i < count; i++ {
		// Spread evenly, so every seam overlaps the same (at least the overlap).
		start := float64(i) * (drawnLong - d1SliceLong) / float64(count-1)
		from, span := start/scale, d1SliceLong/scale
		if vertical {
			out = append(out, d1ImageSlice{SY: from, SW: w, SH: span, Width: drawnShort, Height: d1SliceLong})
		} else {
			out = append(out, d1ImageSlice{SX: from, SW: span, SH: h, Width: d1SliceLong, Height: drawnShort})
		}
	}
	return out
}

// d1ImagePart is one compressed slice, ready to upload: JPEG, or PNG when
// it has transparent pixels.
type d1ImagePart struct {
	Data      []byte
	MediaType string
	Thumb     image.Image
}

// d1CompressSlices is compressAndUploadImage's canvas half: the image cut
// as planned, each part drawn at its size and encoded JPEG q90, with a
// 80px object-cover thumbnail for its chip.
func d1CompressSlices(data []byte) ([]d1ImagePart, error) {
	src, _, err := ui.DecodeUpright(data)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	slices := d1PlanImageSlices(b.Dx(), b.Dy())
	if len(slices) == 0 {
		return nil, fmt.Errorf("image has no size")
	}
	out := make([]d1ImagePart, 0, len(slices))
	for _, s := range slices {
		x0, y0 := b.Min.X+d1JSRound(s.SX), b.Min.Y+d1JSRound(s.SY)
		r := image.Rect(x0, y0, min(b.Max.X, x0+max(1, d1JSRound(s.SW))), min(b.Max.Y, y0+max(1, d1JSRound(s.SH))))
		var part image.Image = src
		if r != b {
			if si, ok := src.(interface {
				SubImage(image.Rectangle) image.Image
			}); ok {
				part = si.SubImage(r)
			}
		}
		nw, nh := max(1, s.Width), max(1, s.Height)
		scaled := cmpScale(part, nw, nh)
		enc, mt, err := d1EncodePart(scaled)
		for err == nil && len(enc) > d1ImageBytes && min(nw, nh) > 1 {
			// A transparent photo is a PNG of many megabytes: smaller, until
			// a provider takes it.
			nw, nh = max(1, nw*3/4), max(1, nh*3/4)
			scaled = cmpScale(part, nw, nh)
			enc, mt, err = d1EncodePart(scaled)
		}
		if err != nil {
			return nil, err
		}
		side := min(nw, nh)
		tx, ty := (nw-side)/2, (nh-side)/2
		thumb := cmpScale(scaled.SubImage(image.Rect(tx, ty, tx+side, ty+side)), min(80, side), min(80, side))
		out = append(out, d1ImagePart{Data: enc, MediaType: mt, Thumb: thumb})
	}
	return out, nil
}

// d1EncodePart is a drawn part as it is uploaded. JPEG has no alpha: a
// transparent PNG (a logo, a stamp, a sticker) came out black where it was
// clear (Discord: Percy), so it stays a PNG.
func d1EncodePart(img *image.RGBA) ([]byte, string, error) {
	var buf bytes.Buffer
	if d1HasAlpha(img) {
		err := (&png.Encoder{CompressionLevel: png.BestCompression}).Encode(&buf, img)
		return buf.Bytes(), "image/png", err
	}
	err := jpeg.Encode(&buf, img, &jpeg.Options{Quality: 90})
	return buf.Bytes(), "image/jpeg", err
}

// d1SliceName is a long image's part name: "<base> (i of n).jpg", .png
// for a PNG part.
func d1SliceName(name string, i, n int, mediaType string) string {
	base := strings.TrimSuffix(name, filepath.Ext(name))
	if base == "" {
		base = "image"
	}
	ext := "jpg"
	if mediaType == "image/png" {
		ext = "png"
	}
	return fmt.Sprintf("%s (%d of %d).%s", base, i+1, n, ext)
}

// d1HasAlpha: some pixel is not fully opaque.
func d1HasAlpha(img *image.RGBA) bool {
	for i := 3; i < len(img.Pix); i += 4 {
		if img.Pix[i] != 0xff {
			return true
		}
	}
	return false
}
