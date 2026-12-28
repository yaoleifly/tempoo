// Package chatpic makes the copy of a picture a phone draws in a chat. A
// screenshot of 2,880 × 1,800 is a megabyte or more, and a chat shows it
// 1,248 pixels wide at the most; over the relay the rest is waited for, and
// paid for, without ever being seen (#707, postmortem 740). The picture as
// it was sent is what the full-screen viewer, saving and sharing ask for.
package chatpic

import (
	"bytes"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"net/http"
	"os"
	"strconv"

	"golang.org/x/image/webp"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/upright"
)

const (
	// Query names how many pixels tall the asking phone draws a picture. A
	// computer that doesn't know it answers with the picture as it is.
	Query = "preview"
	// Header says the answer is the small copy; without it the answer is
	// the picture itself, and the phone keeps it as that.
	Header = "X-Alma-Preview"
	// HeaderSmall is Header's only value.
	HeaderSmall = "small"

	// least is the longest side a copy has at least, so that the viewer has
	// something to show while the picture itself is on its way.
	least = 1200
	// widest is where a wide picture stops: an iPad's longer side.
	widest = 2800
	// longest is where a narrow, long one stops (a scrolled page).
	longest = 4096
	// narrowest is the width to height below which a phone shows a
	// picture's top only (ImageCache.narrowest on both phones).
	narrowest = 0.4

	// fewBytes is what goes as it is: there is nothing to gain below.
	fewBytes = 100 << 10
	// manyBytes is the largest file, and room the most memory its pixels
	// may take, that is opened here.
	manyBytes = 64 << 20
	room      = 128 << 20

	quality = 85
)

// Serve answers a request for file with the copy it asks for and reports
// whether it did. It doesn't when no copy is asked for, and when the picture
// itself is as good: the caller then sends that.
//
// Nothing is kept here. A phone keeps what it got, so it asks for a picture
// once, and no second copy of somebody's picture outlives the first.
func Serve(w http.ResponseWriter, r *http.Request, file, cacheControl string) bool {
	tall := asked(r)
	if tall == 0 {
		return false
	}
	body, kind := small(file, tall)
	if body == nil {
		return false
	}
	h := w.Header()
	httpx.Common(h)
	if cacheControl != "" {
		h.Set("Cache-Control", cacheControl)
	}
	h.Set(Header, HeaderSmall)
	h.Set("Content-Type", kind)
	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)
	w.Write(body) //nolint:errcheck
	return true
}

// asked is the number a request's Query carries; 0 for none, or for one
// that wants a part of the file or to know whether its own is still good.
func asked(r *http.Request) int {
	if r.Method != http.MethodGet || r.URL == nil || r.URL.RawQuery == "" ||
		r.Header.Get("Range") != "" || r.Header.Get("If-None-Match") != "" || r.Header.Get("If-Modified-Since") != "" {
		return 0
	}
	n, err := strconv.Atoi(r.URL.Query().Get(Query))
	if err != nil || n < 100 || n > 4000 {
		return 0
	}
	return n
}

// making lets two copies be made at once: a chat full of screenshots asks
// for all of them together, and each takes the memory of a whole picture.
var making = make(chan struct{}, 2)

func small(file string, tall int) ([]byte, string) {
	f, err := os.Open(file)
	if err != nil {
		return nil, ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Size() < fewBytes || st.Size() > manyBytes {
		return nil, ""
	}
	making <- struct{}{}
	defer func() { <-making }()
	head := make([]byte, 32)
	if _, err := io.ReadFull(f, head); err != nil || kindOf(head) == 0 {
		return nil, ""
	}
	raw := make([]byte, st.Size())
	if _, err := io.ReadFull(io.NewSectionReader(f, 0, st.Size()), raw); err != nil {
		return nil, ""
	}
	return Make(raw, tall)
}

const (
	kindJPEG = "image/jpeg"
	kindPNG  = "image/png"
)

// Make is raw, a picture's file, as a phone needs it to draw it tall pixels
// high, and its type; nil when raw is as good as anything made from it (it
// is small already, moves, or is of a kind that isn't opened here).
func Make(raw []byte, tall int) ([]byte, string) {
	kind, icc, each := look(raw)
	if each == 0 {
		return nil, ""
	}
	var cfg image.Config
	var err error
	switch kind {
	case isPNG:
		cfg, err = png.DecodeConfig(bytes.NewReader(raw))
	case isJPEG:
		cfg, err = jpeg.DecodeConfig(bytes.NewReader(raw))
	case isWebP:
		cfg, err = webp.DecodeConfig(bytes.NewReader(raw))
	}
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > room/each/cfg.Height {
		return nil, ""
	}
	w, h, turned := cfg.Width, cfg.Height, 1
	if kind == isJPEG {
		if o := upright.Orientation(raw); o > 1 && o <= 8 {
			turned = o
		}
	}
	if turned >= 5 {
		w, h = h, w
	}
	long := Long(w, h, tall)
	if long >= max(w, h) {
		return nil, ""
	}
	ratio := float64(long) / float64(max(w, h))
	dw, dh := max(1, int(float64(cfg.Width)*ratio+0.5)), max(1, int(float64(cfg.Height)*ratio+0.5))

	var img image.Image
	switch kind {
	case isPNG:
		img, err = png.Decode(bytes.NewReader(raw))
	case isJPEG:
		img, err = jpeg.Decode(bytes.NewReader(raw))
	case isWebP:
		img, err = webp.Decode(bytes.NewReader(raw))
	}
	if err != nil || img.Bounds().Dx() != cfg.Width || img.Bounds().Dy() != cfg.Height {
		return nil, ""
	}
	little := shrink(img, dw, dh)
	img = nil
	if turned > 1 {
		little = upright.Turn(little, turned)
	}
	var out bytes.Buffer
	made := kindJPEG
	if little.Opaque() {
		if jpeg.Encode(&out, little, &jpeg.Options{Quality: quality}) != nil {
			return nil, ""
		}
	} else {
		made = kindPNG
		if png.Encode(&out, little) != nil {
			return nil, ""
		}
	}
	body := withProfile(out.Bytes(), made, icc)
	if len(body)*3 > len(raw)*2 { // not worth a second trip for the rest
		return nil, ""
	}
	return body, made
}

// Long is the longest side a w × h picture needs in a chat that draws it
// tall pixels high: what ImageCache.chatPixels says on both phones.
func Long(w, h, tall int) int {
	drawn := tall
	switch {
	case w > h:
		drawn = min(widest, int(int64(tall)*int64(w)/int64(h)))
	case float64(w) < float64(h)*narrowest:
		drawn = min(longest, int(float64(tall)*narrowest*float64(h)/float64(w)))
	}
	return max(least, drawn)
}
