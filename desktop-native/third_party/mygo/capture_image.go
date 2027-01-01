package mygo

import (
	"bytes"
	"errors"
	"image"
	"image/png"

	"github.com/egoist/mygo/internal/platform"
)

// CapturePageImage is CapturePageScaled (CapturePage for scale <= 0) as
// pixels: where the backend hands them over directly (macOS) there is no
// PNG to encode and decode, which a page streamed many times a second
// pays for on every frame. Elsewhere it decodes the PNG.
func (w *Window) CapturePageImage(scale float64) (image.Image, error) {
	if w.content == nil {
		type result struct {
			img *image.RGBA
			err error
		}
		ch := make(chan result, 1)
		raw := false
		w.do(func(n platform.Window) {
			if c, ok := n.(platform.RawCapturer); ok {
				raw = true
				c.CapturePageRaw(scale, func(img *image.RGBA, err error) { deliver(ch, result{img, err}) })
			} else {
				deliver(ch, result{})
			}
		})
		if w.IsDestroyed() {
			return nil, errDestroyed
		}
		if r := await(ch); raw && r.err == nil && r.img != nil {
			return r.img, nil
		}
	}
	var b []byte
	var err error
	if scale > 0 {
		b, err = w.CapturePageScaled(scale)
	} else {
		b, err = w.CapturePage()
	}
	if err != nil {
		return nil, err
	}
	return png.Decode(bytes.NewReader(b))
}

// CapturePageImage is Window.CapturePageImage for the web view's page.
func (v *WebView) CapturePageImage(scale float64) (image.Image, error) {
	return v.w.CapturePageImage(scale)
}

var errNoRaw = errors.New("mygo: no pixel capture here")

func (n *webViewNative) CapturePageRaw(scale float64, cb func(*image.RGBA, error)) {
	if c, ok := n.web.(platform.RawCapturer); ok {
		c.CapturePageRaw(scale, cb)
		return
	}
	cb(nil, errNoRaw)
}

// CapturePageWithin is CapturePageImage(0) for a page shown px pixels
// wide: where the backend can (macOS), the page is rendered at that size,
// so a mirror a few hundred pixels wide doesn't copy the whole page's
// pixels for each frame. Elsewhere it comes as it is shown. (alma patch)
func (v *WebView) CapturePageWithin(px int) (image.Image, error) {
	type result struct {
		img *image.RGBA
		err error
	}
	ch := make(chan result, 1)
	within := false
	v.w.do(func(n platform.Window) {
		if c, ok := n.(platform.WithinCapturer); ok {
			within = true
			c.CapturePageWithin(px, func(img *image.RGBA, err error) { deliver(ch, result{img, err}) })
		} else {
			deliver(ch, result{})
		}
	})
	if v.w.IsDestroyed() {
		return nil, errDestroyed
	}
	if r := await(ch); within && r.err == nil && r.img != nil {
		return r.img, nil
	}
	return v.CapturePageImage(0)
}

func (n *webViewNative) CapturePageWithin(px int, cb func(*image.RGBA, error)) {
	if c, ok := n.web.(platform.WithinCapturer); ok {
		c.CapturePageWithin(px, cb)
		return
	}
	cb(nil, errNoRaw)
}
