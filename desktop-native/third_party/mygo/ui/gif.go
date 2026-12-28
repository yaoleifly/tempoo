package ui

import (
	"bytes"
	"errors"
	"image"
	"image/gif"
	"io"
	"time"
)

// gifDecoder decodes an animated GIF's frames, each drawn over what the
// ones before it left, as their disposal says, into one picture.
type gifDecoder struct {
	g    *gifFile
	next int
	pic  *image.RGBA
	// saved is the picture before the last frame drew, for a frame that
	// disposes to the previous one; nil for one that does not.
	saved []byte
	// palette is the frame's colors, premultiplied.
	palette [256][4]byte
}

// NewGIFDecoder returns a decoder of an animated GIF's frames, for
// NewVideoPlayer, as browsers show them: a frame of 10 ms or less shows
// for 100 ms. The GIF stays packed in memory, and each frame is unpacked
// as it plays, so a long one takes no more than its file and a few
// pictures. The player's SetLoop, not the GIF's loop count, says whether
// it plays again.
func NewGIFDecoder(data []byte) (VideoDecoder, error) {
	g, err := readGIF(data)
	if err != nil {
		return nil, err
	}
	return &gifDecoder{g: g, pic: image.NewRGBA(image.Rect(0, 0, g.w, g.h))}, nil
}

// GIFFrames returns how many frames data has when it is a GIF, and 0
// when it is not: one of more than one moves.
func GIFFrames(data []byte) int {
	g, err := readGIF(data)
	if err != nil {
		return 0
	}
	return len(g.frames)
}

// gifFile is a GIF read as far as where its frames are.
type gifFile struct {
	// head is the header, the logical screen and the global colors, which
	// every frame is unpacked with.
	head   []byte
	w, h   int
	frames []gifFrame
}

type gifFrame struct {
	// ctrl is the graphic control extension before the frame, nil without
	// one; data is its descriptor, colors and pixels.
	ctrl, data []byte
	rect       image.Rectangle
	delay      int // in 10 ms
	disposal   byte
}

var errGIF = errors.New("ui: not a GIF")

// readGIF finds data's frames. A GIF cut short has those before the cut.
func readGIF(data []byte) (*gifFile, error) {
	if len(data) < 13 || string(data[:4]) != "GIF8" {
		return nil, errGIF
	}
	colors := func(flags byte) int {
		if flags&0x80 == 0 {
			return 0
		}
		return 3 << (flags&7 + 1)
	}
	at := 13 + colors(data[10])
	if at > len(data) {
		return nil, errGIF
	}
	g := &gifFile{head: data[:at:at], w: gifUint16(data[6:]), h: gifUint16(data[8:])}
	// blocks returns where the sub-blocks from i end, and false for ones
	// cut short.
	blocks := func(i int) (int, bool) {
		for i < len(data) {
			n := int(data[i])
			i += 1 + n
			if n == 0 {
				return i, true
			}
		}
		return 0, false
	}
	var ctrl []byte
read:
	for at < len(data) {
		from := at
		switch data[at] {
		case 0x21: // an extension
			end, ok := blocks(at + 2)
			if !ok {
				break read
			}
			if data[at+1] == 0xf9 && end-from == 8 {
				ctrl = data[from:end:end]
			}
			at = end
		case 0x2c: // a frame
			if at+10 > len(data) {
				break read
			}
			x, y := gifUint16(data[at+1:]), gifUint16(data[at+3:])
			w, h := gifUint16(data[at+5:]), gifUint16(data[at+7:])
			end, ok := blocks(at + 10 + colors(data[at+9]) + 1)
			if !ok {
				break read
			}
			f := gifFrame{ctrl: ctrl, data: data[from:end:end], rect: image.Rect(x, y, x+w, y+h)}
			if ctrl != nil {
				f.disposal = ctrl[3] >> 2 & 7
				f.delay = gifUint16(ctrl[4:])
			}
			g.frames = append(g.frames, f)
			ctrl, at = nil, end
		default: // the trailer, or what no reader knows
			break read
		}
	}
	if len(g.frames) == 0 {
		return nil, errors.New("ui: a GIF of no frames")
	}
	if g.w == 0 || g.h == 0 {
		// No logical screen: the frames' bounds are the picture's.
		var r image.Rectangle
		for _, f := range g.frames {
			r = r.Union(f.rect)
		}
		g.w, g.h = r.Max.X, r.Max.Y
		g.head = bytes.Clone(g.head) // which every frame is checked against
		g.head[6], g.head[7], g.head[8], g.head[9] = byte(g.w), byte(g.w>>8), byte(g.h), byte(g.h>>8)
	}
	return g, nil
}

func gifUint16(b []byte) int { return int(b[0]) | int(b[1])<<8 }

// frame unpacks frame i: as a GIF of that frame alone.
func (g *gifFile) frame(i int) (*image.Paletted, error) {
	f := g.frames[i]
	m, err := gif.Decode(io.MultiReader(bytes.NewReader(g.head), bytes.NewReader(f.ctrl),
		bytes.NewReader(f.data), bytes.NewReader([]byte{0x3b})))
	if err != nil {
		return nil, err
	}
	p, ok := m.(*image.Paletted)
	if !ok {
		return nil, errGIF
	}
	return p, nil
}

func (d *gifDecoder) Next() (VideoFrame, error) {
	g := d.g
	i := d.next
	if i >= len(g.frames) {
		return VideoFrame{}, io.EOF
	}
	f, err := g.frame(i)
	if err != nil {
		return VideoFrame{}, err
	}
	if i > 0 {
		d.dispose(i - 1)
	}
	if g.frames[i].disposal == gif.DisposalPrevious {
		d.saved = append(d.saved[:0], d.pic.Pix...)
	}
	d.draw(f)
	d.next++
	delay := 100 * time.Millisecond
	if n := g.frames[i].delay; n > 1 {
		delay = time.Duration(n) * 10 * time.Millisecond
	}
	return VideoFrame{Image: d.pic, Duration: delay}, nil
}

func (d *gifDecoder) Rewind() error {
	d.next = 0
	clear(d.pic.Pix)
	return nil
}

// dispose undoes frame i as its disposal says, before the next draws: it
// clears its bounds (DisposalBackground; browsers clear them to
// transparent rather than the background color), restores what was under
// it (DisposalPrevious), or leaves it.
func (d *gifDecoder) dispose(i int) {
	switch d.g.frames[i].disposal {
	case gif.DisposalBackground:
		r := d.g.frames[i].rect.Intersect(d.pic.Rect)
		for y := r.Min.Y; y < r.Max.Y; y++ {
			clear(d.pic.Pix[d.pic.PixOffset(r.Min.X, y):d.pic.PixOffset(r.Max.X, y)])
		}
	case gif.DisposalPrevious:
		if d.saved != nil {
			copy(d.pic.Pix, d.saved)
		}
	}
}

// draw draws a frame over the picture: its transparent pixels leave what
// is under them.
func (d *gifDecoder) draw(f *image.Paletted) {
	for i, c := range f.Palette {
		r, g, b, a := c.RGBA()
		d.palette[i] = [4]byte{byte(r >> 8), byte(g >> 8), byte(b >> 8), byte(a >> 8)}
	}
	for i := len(f.Palette); i < len(d.palette); i++ {
		d.palette[i] = [4]byte{} // out of the palette: transparent
	}
	r := f.Rect.Intersect(d.pic.Rect)
	for y := r.Min.Y; y < r.Max.Y; y++ {
		src := f.Pix[f.PixOffset(r.Min.X, y):f.PixOffset(r.Max.X, y)]
		dst := d.pic.Pix[d.pic.PixOffset(r.Min.X, y):]
		for x, idx := range src {
			c := d.palette[idx]
			if c[3] == 0 {
				continue
			}
			copy(dst[4*x:4*x+4], c[:])
		}
	}
}
