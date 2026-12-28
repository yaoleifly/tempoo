package chatpic

import (
	"image"
	"image/draw"
)

// shrink is src at w × h, never larger than it: each pixel is the mean of
// what it covers, as text needs it to stay readable. It reads src a row at a
// time, so nothing the size of the picture is held beside it. (CatmullRom of
// x/image keeps 32 bytes for each of w × the picture's height.)
func shrink(src image.Image, w, h int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	w, h = min(w, sw), min(h, sh)
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	line := image.NewRGBA(image.Rect(0, 0, sw, 1))
	across := make([]float32, w*4) // a row of src, w wide
	sum := make([]float32, w*4)    // of the rows a row of dst covers
	spans := spansOf(sw, w)
	perRow := float32(h) / float32(sh)

	row, left := 0, float64(sh)/float64(h) // dst's row, and what it still covers
	each := left
	for y := range sh {
		draw.Draw(line, line.Rect, src, image.Pt(b.Min.X, b.Min.Y+y), draw.Src)
		narrow(across, line.Pix, spans)
		part := 1.0
		if left < 1 && row < h-1 { // the row is shared with the next one
			add(sum, across, float32(left)*perRow)
			store(dst.Pix[row*dst.Stride:][:w*4], sum)
			row, part, left = row+1, 1-left, each
		}
		add(sum, across, float32(part)*perRow)
		left -= part
		if left <= 1e-6 && row < h-1 {
			store(dst.Pix[row*dst.Stride:][:w*4], sum)
			row, left = row+1, each
		}
	}
	store(dst.Pix[row*dst.Stride:][:w*4], sum)
	return dst
}

// span is the pixels one pixel of a narrower row covers: from first, the
// share of the first and of the last, and the whole ones between.
type span struct {
	first, last int
	head, tail  float32
	per         float32
}

func spansOf(from, to int) []span {
	out := make([]span, to)
	each := float64(from) / float64(to)
	for i := range out {
		a, z := float64(i)*each, float64(i+1)*each
		s := span{first: int(a), last: min(int(z), from-1), per: float32(1 / each)}
		s.head = float32(float64(s.first+1) - a)
		s.tail = float32(z - float64(s.last))
		if s.last == s.first {
			s.head, s.tail = float32(z-a), 0
		}
		out[i] = s
	}
	return out
}

func narrow(to []float32, pix []uint8, spans []span) {
	for i, s := range spans {
		var r, g, b, a uint32
		if s.last > s.first+1 {
			mid := pix[(s.first+1)*4 : s.last*4]
			for ; len(mid) >= 4; mid = mid[4:] {
				r += uint32(mid[0])
				g += uint32(mid[1])
				b += uint32(mid[2])
				a += uint32(mid[3])
			}
		}
		p, q, t := pix[s.first*4:][:4], pix[s.last*4:][:4], to[i*4:][:4]
		t[0] = (float32(r) + float32(p[0])*s.head + float32(q[0])*s.tail) * s.per
		t[1] = (float32(g) + float32(p[1])*s.head + float32(q[1])*s.tail) * s.per
		t[2] = (float32(b) + float32(p[2])*s.head + float32(q[2])*s.tail) * s.per
		t[3] = (float32(a) + float32(p[3])*s.head + float32(q[3])*s.tail) * s.per
	}
}

func add(sum, row []float32, share float32) {
	row = row[:len(sum)]
	for i := range sum {
		sum[i] += row[i] * share
	}
}

// store rounds sum into pix and clears it for the next row.
func store(pix []uint8, sum []float32) {
	pix = pix[:len(sum)]
	for i, v := range sum {
		pix[i] = uint8(min(v+0.5, 255))
		sum[i] = 0
	}
}
