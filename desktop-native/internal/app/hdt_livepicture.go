package app

import (
	"reflect"

	"github.com/egoist/mygo/ui"
)

// hdtPicture is a picture that keeps coming, as another computer's screen,
// a phone's or a browser's page: up to sixty a second. A new one is painted
// where the last was, and the window is built anew only when something else
// changed (postmortem 650).
type hdtPicture struct {
	services ui.Services
	// said is what the view was last built with but for the picture, nil
	// while it shows none.
	said any
}

// hdtSomeStill stands for the bytes of a still in what is said.
var hdtSomeStill = []byte{}

// built is the view built, with a picture or none, and what it was built
// with: the live state with its still taken out.
func (k *hdtPicture) built(c *ui.Context, img ui.ImageSource, said any) {
	if img == nil {
		*k = hdtPicture{}
		return
	}
	*k = hdtPicture{services: c.Services(), said: said}
}

// hdtPictureCame is what a live view calls when it has a new picture or
// something else in its state changed. said is that state now.
func (a *App) hdtPictureCame(k *hdtPicture, said func() any) {
	if a.win == nil {
		a.hdtRedraw()
		return
	}
	a.win.Post(func() {
		if k.said == nil || !k.paintNew(said()) {
			a.hdtRedraw()
		}
	})
}

// paintNew has the new picture painted in the view as it was last built,
// and says whether it could.
func (k *hdtPicture) paintNew(said any) bool {
	if !reflect.DeepEqual(k.said, said) {
		return false
	}
	k.services.Repaint()
	return true
}

// hdtPaintPicture draws *img in r. take takes the newest picture into it as
// it is painted, so one no frame came for is never decoded, and says
// whether the view has to be built with it: its size is another.
func (a *App) hdtPaintPicture(pt *ui.Painter, r ui.Rect, radius float32, img *ui.ImageSource, take func(pt *ui.Painter) bool) {
	pt.Live()
	if take(pt) {
		a.hdtRedraw()
	}
	if *img != nil {
		pt.Clip(r, radius, func() { pt.Image(*img, r, ui.FillBox) })
	}
}
