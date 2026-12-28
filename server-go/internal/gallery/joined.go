package gallery

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"image"
	"image/color"
	"image/draw"
	"image/jpeg"
	"image/png"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/upright"
)

// A long picture is uploaded as overlapping parts, so that a model can
// read it (desktop-native's d1_image_slices.go). For a person it is one
// picture: /api/gallery/cache/joined/<part 1>,<part 2>,… answers it put
// together again. Parts that don't fit are a missing file, which is also
// what a server from before this answers; a client then shows each part.

const (
	joinMost    = 8    // d1SliceMax
	joinLong    = 1536 // d1SliceLong: a part's long side
	joinOver    = 64   // d1SliceOver: the least two parts share
	joinShort   = 2000 // no part is wider than this across
	joinSamples = 96   // points compared on a line across the picture
	joinBand    = 16   // lines apart, two lines of a text differ
)

var errNotParts = errors.New("not the parts of one picture")

// joinedNames are the parts a path below the cache asks for in one; nil
// when it is any other path.
func joinedNames(rel string) []string {
	list, ok := strings.CutPrefix(rel, "joined/")
	if !ok {
		return nil
	}
	names := strings.Split(list, ",")
	if len(names) < 2 || len(names) > joinMost {
		return nil
	}
	for _, n := range names {
		if n == "" || n[0] == '.' || strings.ContainsFunc(n, func(r rune) bool {
			return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '.' || r == '-' || r == '_')
		}) {
			return nil
		}
	}
	return names
}

// Joined is the path below root of the picture rel ("joined/<parts>") asks
// for, put together if it isn't yet; "" when rel asks for none or it can't be.
func Joined(root, rel string) string {
	names := joinedNames(rel)
	if names == nil || root == "" {
		return ""
	}
	whole, err := joinedFile(root, names)
	if err != nil {
		return ""
	}
	return whole
}

// joinedFile puts the parts of root together once and keeps the picture
// there, below joined/; it answers its path below root.
func joinedFile(root string, names []string) (string, error) {
	sum := sha256.Sum256([]byte(strings.Join(names, ",")))
	ext := ".jpg"
	if strings.EqualFold(filepath.Ext(names[0]), ".png") {
		ext = ".png"
	}
	rel := "joined/" + hex.EncodeToString(sum[:8]) + ext
	path := filepath.Join(root, filepath.FromSlash(rel))
	if _, err := os.Stat(path); err == nil {
		return rel, nil
	}
	parts := make([]image.Image, len(names))
	for i, n := range names {
		data, err := os.ReadFile(filepath.Join(root, n))
		if err != nil {
			return "", err
		}
		if parts[i], _, err = upright.Decode(data); err != nil {
			return "", err
		}
	}
	img, err := joinParts(parts)
	if err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return "", err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".joined-*")
	if err != nil {
		return "", err
	}
	defer os.Remove(f.Name()) // gone already once renamed
	if ext == ".png" {
		err = (&png.Encoder{CompressionLevel: png.BestSpeed}).Encode(f, img)
	} else {
		err = jpeg.Encode(f, img, &jpeg.Options{Quality: 90})
	}
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return "", err
	}
	return rel, os.Rename(f.Name(), path)
}

// joinParts lays the parts over each other by what they share. They were
// cut evenly, so every two neighbours share the same length; how long that
// is was never written down, and is read from the pictures.
func joinParts(parts []image.Image) (image.Image, error) {
	if len(parts) < 2 {
		return nil, errNotParts
	}
	size := parts[0].Bounds().Size()
	down := size.Y == joinLong && size.X <= joinShort
	if !down && (size.X != joinLong || size.Y > joinShort) {
		return nil, errNotParts
	}
	lines := make([][][joinSamples]uint8, len(parts))
	for i, p := range parts {
		if p.Bounds().Size() != size {
			return nil, errNotParts
		}
		lines[i] = joinLines(p, down)
	}
	over := joinOverlap(lines)
	n, step := len(parts), joinLong-over
	all := image.Rect(0, 0, size.X, step*(n-1)+joinLong)
	if !down {
		all = image.Rect(0, 0, step*(n-1)+joinLong, size.Y)
	}
	out := image.NewRGBA(all)
	for i, p := range parts {
		// Each part starts in the middle of what it shares: its own edge was
		// scaled with nothing beyond it.
		skip := 0
		if i > 0 {
			skip = over / 2
		}
		at, from := image.Pt(0, i*step+skip), image.Pt(0, skip)
		if !down {
			at, from = image.Pt(i*step+skip, 0), image.Pt(skip, 0)
		}
		draw.Draw(out, image.Rectangle{Min: at, Max: all.Max}, p, p.Bounds().Min.Add(from), draw.Src)
	}
	return out, nil
}

// joinLines is each line across the picture (a row of a tall one, a
// column of a wide one) as joinSamples greys, each the mean of its stretch.
func joinLines(p image.Image, down bool) [][joinSamples]uint8 {
	b := p.Bounds()
	short := b.Dx()
	if !down {
		short = b.Dy()
	}
	grey := func(x, y int) uint32 { return uint32(color.GrayModel.Convert(p.At(x, y)).(color.Gray).Y) }
	if y, ok := p.(*image.YCbCr); ok {
		grey = func(px, py int) uint32 { return uint32(y.Y[y.YOffset(px, py)]) }
	}
	out := make([][joinSamples]uint8, joinLong)
	for l := range out {
		for s := range joinSamples {
			lo, hi := s*short/joinSamples, max((s+1)*short/joinSamples, s*short/joinSamples+1)
			var sum, n uint32
			for k := lo; k < min(hi, short); k += 2 {
				if down {
					sum += grey(b.Min.X+k, b.Min.Y+l)
				} else {
					sum += grey(b.Min.X+l, b.Min.Y+k)
				}
				n++
			}
			if n > 0 {
				out[l][s] = uint8(sum / n)
			}
		}
	}
	return out
}

// joinOverlap is how many lines two neighbours share: where the end of
// each part and the start of the next show the most of the same thing.
// Every line that has something on it counts for what is on it, and four
// times what differs counts against it; an empty line says nothing.
func joinOverlap(lines [][][joinSamples]uint8) int {
	n := len(lines)
	// The plan makes no more parts than it needs, which bounds what they share.
	most := joinLong - 1
	if n > 2 {
		most = min(most, (joinOver*n+joinLong)/(n-1))
	}
	apart := func(a, b *[joinSamples]uint8) int {
		sum := 0
		for s := range joinSamples {
			d := int(a[s]) - int(b[s])
			sum += max(d, -d)
		}
		return sum
	}
	// What is on each line: how it differs from the one joinBand before it.
	on := make([][]int, n)
	for i := range lines {
		on[i] = make([]int, joinLong)
		for l := joinBand; l < joinLong; l++ {
			on[i][l] = apart(&lines[i][l], &lines[i][l-joinBand])
		}
	}
	best, found := 0, joinOver
	for over := joinOver; over <= most; over++ {
		score := 0
		for i := 1; i < n; i++ {
			for l := 0; l < over; l += 2 {
				at := joinLong - over + l
				score += on[i-1][at] - 4*apart(&lines[i-1][at], &lines[i][l])
			}
		}
		if score > best {
			best, found = score, over
		}
	}
	return found
}
