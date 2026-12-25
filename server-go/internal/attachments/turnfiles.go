package attachments

// G146: recordTurnAttachments' saving (electron/services/turnAttachments.ts)
// in Go. Every file the user sends in a conversation is copied to
// userData/attachments/<content hash>/<filename> and described with its
// pixel size, so a task handed to herdr can name its path. TurnFileBytes is
// server.ts fileUrlBytes for the URLs Go reads as Node does; PrepareTurnFile
// is saveAttachment (attachmentFiles.ts materializeAttachment) with the size
// image-size 1.1.1 reports. Anything else is Node's (ok false).

import (
	"encoding/base64"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// TurnFileBytes is fileUrlBytes(url): the part's bytes, nil where Node has
// none (the part is skipped); ok is false where Go does not read the URL
// as Node would.
func TurnFileBytes(dataDir, u string) (b []byte, ok bool) {
	if strings.HasPrefix(u, "data:") {
		return dataURLBytes(u)
	}
	if strings.HasPrefix(u, "file://") {
		p, ok := plainFileURLPath(u)
		if !ok {
			return nil, false
		}
		b, err := os.ReadFile(p)
		if err != nil {
			return nil, true
		}
		return b, true
	}
	// inlineLocalFileUrl's first tier: a gallery-cache file on disk.
	if dataDir == "" || !strings.Contains(u, marker) {
		return nil, false // the loopback fetch: Node's
	}
	name := strings.Split(u, marker)[1]
	if i := strings.IndexAny(name, "?#"); i >= 0 {
		name = name[:i]
	}
	if name == "" {
		return nil, false
	}
	decoded, ok := decodeURIComponent(name)
	if !ok {
		return nil, true // decodeURIComponent threw: undefined
	}
	if decoded == "" || decoded == "." || decoded == ".." || strings.ContainsAny(decoded, "/\\\x00") {
		return nil, false // path.join's own walk
	}
	p := filepath.Join(dataDir, "gallery_cache", decoded)
	if _, err := os.Stat(p); err != nil {
		return nil, false // not there: the loopback fetch
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, true
	}
	return b, true
}

// dataURLBytes is fromDataUrl: base64 when the header says so (Go reads
// only canonical base64; Buffer.from forgives more), else the URI-decoded
// text as UTF-8. A body decodeURIComponent throws on is no bytes.
func dataURLBytes(d string) ([]byte, bool) {
	comma := strings.IndexByte(d, ',')
	if comma < 0 {
		return nil, true
	}
	head, body := d[:comma], d[comma+1:]
	if strings.Contains(strings.ToLower(head), ";base64") {
		enc := base64.StdEncoding
		if !strings.Contains(body, "=") && len(body)%4 != 0 {
			enc = base64.RawStdEncoding
		}
		b, err := enc.Strict().DecodeString(body)
		if err != nil {
			return nil, false
		}
		return b, true
	}
	text, ok := decodeURIComponent(body)
	if !ok {
		return nil, true
	}
	return []byte(text), true
}

// plainFileURLPath is fileURLToPath for a file:///absolute/path URL with
// nothing the URL parser or fileURLToPath would rewrite or refuse.
func plainFileURLPath(u string) (string, bool) {
	if runtime.GOOS == "windows" {
		return "", false
	}
	p := strings.TrimPrefix(u, "file://")
	if !strings.HasPrefix(p, "/") || strings.ContainsAny(p, "%?#\\\t\n\r\x00") || strings.Contains(p, "//") {
		return "", false
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "." || seg == ".." {
			return "", false
		}
	}
	for _, r := range p {
		if r <= ' ' || r >= 0x7f {
			return "", false // percent-encoded by the parser
		}
	}
	return p, true
}

// TurnFile is a file saveAttachment is about to write: Desc is the
// SavedAttachment it returns.
type TurnFile struct {
	Path  string
	Desc  *jsonx.Object
	bytes []byte
}

// PrepareTurnFile is saveAttachment(root, b, filename, mediaType) up to the
// write ("" for none); ok is false where Node's name or size could differ.
func PrepareTurnFile(root string, b []byte, filename, mediaType string) (*TurnFile, bool) {
	typ := mediaType
	if typ == "" {
		typ = "application/octet-stream"
	}
	name, ok := safeAttachmentName(filename, typ)
	if !ok {
		return nil, false
	}
	p := filepath.Join(root, hash16(b), name)
	d := jsonx.NewObject()
	if filename != "" {
		d.Set("filename", filename)
	}
	d.Set("path", p)
	d.Set("mediaType", typ)
	d.Set("size", float64(len(b)))
	if strings.HasPrefix(typ, "image/") {
		w, h, known := imageSizeJS(b)
		if !known {
			return nil, false
		}
		if w > 0 && h > 0 {
			d.Set("width", float64(w))
			d.Set("height", float64(h))
		}
	}
	return &TurnFile{Path: p, Desc: d, bytes: b}, true
}

// Write is materializeAttachment's write: a file already there with the
// same size is kept.
func (f *TurnFile) Write() error {
	if st, err := os.Stat(f.Path); err == nil && st.Size() == int64(len(f.bytes)) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(f.Path), 0o777); err != nil {
		return err
	}
	return os.WriteFile(f.Path, f.bytes, 0o666)
}

// Materialize is materializeAttachment(root, b, filename, mediaType): the
// content-addressed path, written unless a file of that size is there. ok
// is false where Node's name could differ (nothing is written).
func Materialize(root string, b []byte, filename, mediaType string) (path string, ok bool, err error) {
	name, ok := safeAttachmentName(filename, mediaType)
	if !ok {
		return "", false, nil
	}
	f := &TurnFile{Path: filepath.Join(root, hash16(b), name), bytes: b}
	return f.Path, true, f.Write()
}

var unsafeOnDisk = lazyre.New(`[/\\:*?"<>|]`)
var notAlnum = lazyre.New(`[^a-zA-Z0-9]`)

// safeAttachmentName is safeAttachmentFilename(filename, mediaType).
func safeAttachmentName(filename, mediaType string) (string, bool) {
	if !utf8.ValidString(filename) {
		return "", false
	}
	base, ok := jsBasename(filename)
	if !ok {
		return "", false
	}
	cleaned := unsafeOnDisk.ReplaceAllString(base, "_")
	cleaned = strings.Map(func(r rune) rune {
		if unicode.Is(unicode.Cc, r) {
			return '_'
		}
		return r
	}, cleaned)
	cleaned = jsonx.TrimJS(strings.TrimLeft(cleaned, "."))
	// .slice(0, 180) in UTF-16 units; a pair cut in two is Node's.
	units := 0
	for i, r := range cleaned {
		n := utf16Len(r)
		if units+n > 180 {
			if units < 180 {
				return "", false
			}
			cleaned = cleaned[:i]
			break
		}
		units += n
	}
	if cleaned != "" {
		return cleaned, true
	}
	sub := ""
	if parts := strings.Split(mediaType, "/"); len(parts) > 1 {
		sub = notAlnum.ReplaceAllString(parts[1], "")
		if len(sub) > 8 {
			sub = sub[:8]
		}
	}
	if sub == "" {
		sub = "bin"
	}
	return "attachment." + sub, true
}

func utf16Len(r rune) int {
	if r >= 0x10000 {
		return 2
	}
	return 1
}

// imageSizeJS is imageDimensions' imageSize(bytes) for PNG, JPEG and GIF
// (w and h 0 where it throws or reads no size); known is false for bytes
// image-size would look up among its other types.
func imageSizeJS(b []byte) (w, h int, known bool) {
	if len(b) == 0 {
		return 0, 0, false
	}
	switch b[0] {
	case 0x89:
		if string(b[1:min(8, len(b))]) != "PNG\r\n\x1a\n" {
			return 0, 0, false
		}
		w, h = pngSizeJS(b)
		return w, h, true
	case 0xff:
		if len(b) < 2 || b[1] != 0xd8 {
			return 0, 0, false
		}
		w, h = jpegSizeJS(b)
		return w, h, true
	case 0x47:
		if len(b) < 6 || (string(b[:6]) != "GIF87a" && string(b[:6]) != "GIF89a") {
			return 0, 0, false
		}
		gw, okW := rdU16(b, 6, false)
		gh, okH := rdU16(b, 8, false)
		if !okW || !okH {
			return 0, 0, true
		}
		return gw, gh, true
	}
	return 0, 0, false
}

func pngSizeJS(b []byte) (int, int) {
	chunk := func(at int) string { return string(b[min(at, len(b)):min(at+4, len(b))]) }
	name := chunk(12)
	if name == "CgBI" {
		name = chunk(28)
	}
	if name != "IHDR" {
		return 0, 0 // 'Invalid PNG'
	}
	wAt, hAt := 16, 20
	if chunk(12) == "CgBI" {
		wAt, hAt = 32, 36
	}
	w, okW := rdU32(b, wAt, true)
	h, okH := rdU32(b, hAt, true)
	if !okW || !okH {
		return 0, 0
	}
	return w, h
}

// jpegSizeJS is image-size's JPG.calculate: the first baseline or
// progressive frame's size, turned a quarter for EXIF orientations 5-8.
func jpegSizeJS(b []byte) (int, int) {
	in := b[min(4, len(b)):]
	orientation, hasOrientation := 0, false
	for len(in) > 0 {
		i, ok := rdU16(in, 0, true)
		if !ok || i >= len(in) || in[i] != 0xff {
			in = in[1:]
			continue
		}
		if len(in) >= 6 && string(in[2:6]) == "Exif" {
			orientation, hasOrientation = exifOrientationJS(in, i)
		}
		if i+1 < len(in) && (in[i+1] == 0xc0 || in[i+1] == 0xc1 || in[i+1] == 0xc2) {
			h, okH := rdU16(in, i+5, true)
			w, okW := rdU16(in, i+7, true)
			if !okW || !okH || w == 0 || h == 0 {
				return 0, 0
			}
			if hasOrientation && orientation >= 5 {
				return h, w
			}
			return w, h
		}
		in = in[min(i+2, len(in)):]
	}
	return 0, 0 // 'Invalid JPG, no size found'
}

// exifOrientationJS is validateExifBlock(input, index): the orientation
// tag of the APP1 block, ok false for none (or one read as NaN).
func exifOrientationJS(in []byte, i int) (int, bool) {
	var block []byte
	if i > 2 {
		block = in[2:i]
	}
	if len(block) < 8 {
		return 0, false
	}
	var be bool
	switch string(block[6:8]) {
	case "MM":
		be = true
	case "II":
	default:
		return 0, false
	}
	n, ok := rdU16(block, 14, be)
	if !ok {
		return 0, false
	}
	for k := 0; k < n; k++ {
		start := 16 + k*12
		if start > len(block) {
			return 0, false
		}
		entry := block[start:min(start+12, len(block))]
		if tag, ok := rdU16(entry, 0, be); !ok || tag != 274 {
			continue
		}
		if f, ok := rdU16(entry, 2, be); !ok || f != 3 {
			return 0, false
		}
		if c, ok := rdU32(entry, 4, be); !ok || c != 1 {
			return 0, false
		}
		return rdU16(entry, 8, be)
	}
	return 0, false
}

// rdU16 and rdU32 are image-size's readers; ok is false where JS reads NaN.
func rdU16(b []byte, at int, be bool) (int, bool) {
	if at < 0 || at+2 > len(b) {
		return 0, false
	}
	if be {
		return int(b[at])<<8 | int(b[at+1]), true
	}
	return int(b[at]) | int(b[at+1])<<8, true
}

func rdU32(b []byte, at int, be bool) (int, bool) {
	if at < 0 || at+4 > len(b) {
		return 0, false
	}
	if be {
		return int(b[at])<<24 | int(b[at+1])<<16 | int(b[at+2])<<8 | int(b[at+3]), true
	}
	return int(b[at]) | int(b[at+1])<<8 | int(b[at+2])<<16 | int(b[at+3])<<24, true
}
