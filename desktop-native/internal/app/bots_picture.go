package app

import (
	"bytes"
	"context"
	"image"
	"image/draw"
	"image/jpeg"
	"image/png"
	"log"
	"math"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A bot's own picture (Discord: kazu, aike888): its avatar is a face token
// with the picture's id after it, "f:cloud:happy:<id>". The face is what an
// app from before pictures draws, and what stands in when the picture can't
// be had. An id names a picture's content (server-go bots/picture.go), so
// one store serves every window and every computer.

const (
	botPicSize  = 320
	botPicLimit = 4 << 20
	botPicAgain = time.Minute // a picture that didn't come is asked for again
)

var botPicID = regexp.MustCompile(`^[0-9a-f]{32}$`)

var botPics struct {
	sync.Mutex
	img     map[string]ui.ImageSource
	loading map[string]int
}

// botPicture is picture id, and whether it is on its way.
func botPicture(id string) (img ui.ImageSource, coming bool) {
	botPics.Lock()
	defer botPics.Unlock()
	return botPics.img[id], botPics.loading[id] > 0
}

func botPictureKeep(id string, img ui.ImageSource) {
	botPics.Lock()
	defer botPics.Unlock()
	if botPics.img == nil {
		botPics.img = map[string]ui.ImageSource{}
	}
	botPics.img[id] = img
}

func botPictureLoading(id string, by int) {
	botPics.Lock()
	defer botPics.Unlock()
	if botPics.loading == nil {
		botPics.loading = map[string]int{}
	}
	botPics.loading[id] += by
}

// botPicNeed gets the picture of each avatar that has one and isn't here.
func (a *App) botPicNeed(avatars ...*string) {
	for _, av := range avatars {
		if av == nil {
			continue
		}
		id := botAvatarPicture(*av)
		if id == "" || a.client == nil {
			continue
		}
		if img, _ := botPicture(id); img != nil {
			continue
		}
		if at, ok := a.bots.picAsked[id]; ok && time.Since(at) < botPicAgain {
			continue
		}
		if a.bots.picAsked == nil {
			a.bots.picAsked = map[string]time.Time{}
		}
		a.bots.picAsked[id] = time.Now()
		botPictureLoading(id, 1)
		client := a.client
		go func() {
			ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
			defer cancel()
			raw, err := client.ArtFetchBytes(ctx, client.BotPictureURL(id), botPicLimit)
			var img ui.ImageSource
			if err == nil {
				img, err = ui.DecodeImage(raw)
			}
			if err != nil {
				log.Printf("bot picture: %v", err)
			}
			a.update(func() {
				botPictureLoading(id, -1)
				if img != nil {
					botPictureKeep(id, img)
				}
			})
		}()
	}
}

func (a *App) botPicNeedAll(list []api.BotProfile) {
	for i := range list {
		a.botPicNeed(list[i].Avatar)
	}
}

// botAvatarPicture is the picture id in an avatar; "" without one.
func botAvatarPicture(raw string) string {
	s := strings.TrimSpace(raw)
	if !strings.HasPrefix(s, "f:") {
		return ""
	}
	if parts := strings.Split(s[2:], ":"); len(parts) >= 3 && botPicID.MatchString(parts[2]) {
		return parts[2]
	}
	return ""
}

// botPictureView draws spec's picture; false when the face is to stand in.
// A picture has no face to show a mood with, so a dot on its rim does.
func botPictureView(c *ui.Context, p *theme.Palette, spec botAvatarSpec, size float32, mood botMood) (ui.Element, bool) {
	if spec.picture == "" {
		return ui.Element{}, false
	}
	img, coming := botPicture(spec.picture)
	switch {
	case img != nil:
		if mood == botMoodIdle {
			return ui.Image(c, img).Size(size, size).Shrink(0).Radius(size / 2).Fit(ui.Cover), true
		}
		return ui.Box(c).Size(size, size).Shrink(0).PassThrough().Children(func() {
			pic := ui.Image(c.Key("pic"), img).Absolute().Top(0).Left(0).Size(size, size).Radius(size / 2).Fit(ui.Cover)
			if mood == botMoodSleep {
				pic.Opacity(0.55)
				return
			}
			botPictureDot(c.Key("dot"), p, size, mood)
		}), true
	case coming: // no face for the blink it takes to come
		return ui.Box(c).Size(size, size).Shrink(0).Radius(size / 2).Background(p.Foreground.Alpha(0.06)), true
	}
	return ui.Element{}, false
}

// botPictureDot is the mood's dot at the top right, where a face has its
// badge: blue for something new, red for a failure, and ink that breathes
// while the bot is at work.
func botPictureDot(c *ui.Context, p *theme.Palette, size float32, mood botMood) {
	still := c.Preferences().ReduceMotion || w3On()
	ink, edge := p.Foreground, p.Background
	switch mood {
	case botMoodNotify:
		ink = botBadgeColor
	case botMoodError:
		ink = p.Destructive
	}
	ui.Box(c).Absolute().Top(0).Left(0).Size(size, size).PassThrough().Draw(func(pt *ui.Painter, r ui.Rect) {
		rad := max(2.5, size*0.14)
		x, y := r.X+size*0.86, r.Y+size*0.14
		alpha := float32(1)
		if mood == botMoodThinking && !still {
			alpha = 0.65 + 0.35*float32(math.Sin(float64(pt.Now().UnixMilli()%1600)/1600*2*math.Pi))
			pt.AnimationFrameRate(30)
		}
		pt.FillCircle(x, y, rad+max(1, size*0.05), edge)
		pt.FillCircle(x, y, rad, ink.Alpha(alpha))
	})
}

// botPicPickHook stands in for the file picker in tests.
var botPicPickHook func() string

var botPicExtensions = []string{"png", "jpg", "jpeg", "webp", "gif"}

// botPicPick has the user pick a picture for a bot; got gets its id on the
// UI thread once the server keeps it.
func (a *App) botPicPick(got func(id string)) {
	client := a.client
	if client == nil {
		return
	}
	win := a.win
	hook := botPicPickHook
	go func() {
		path := ""
		if hook != nil {
			path = hook()
		} else {
			paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Filters: []mygo.FileFilter{{Name: "Images", Extensions: botPicExtensions}}})
			if err != nil {
				a.update(func() { a.showError(d6ErrText(err)) })
				return
			}
			if len(paths) > 0 {
				path = paths[0]
			}
		}
		if path == "" {
			return
		}
		raw, err := os.ReadFile(path)
		var small []byte
		var img ui.ImageSource
		if err == nil {
			small, err = botPicSquare(raw)
		}
		if err == nil {
			img, err = ui.DecodeImage(small)
		}
		if err != nil {
			log.Printf("bot picture: %v", err)
			a.update(func() {
				a.showError(i18n.T("settings.bots.pictureUnreadable", "This picture can't be read. Use a PNG, JPEG, WebP or GIF."))
			})
			return
		}
		ctx, cancel := context.WithTimeout(a.ctx, time.Minute)
		defer cancel()
		id, err := client.SaveBotPicture(ctx, small)
		a.update(func() {
			if err != nil {
				a.showError(d6ErrText(err))
				return
			}
			botPictureKeep(id, img)
			got(id)
		})
	}()
}

// botPicSquare is raw's middle square, no larger than an avatar needs.
func botPicSquare(raw []byte) ([]byte, error) {
	src, _, err := ui.DecodeUpright(raw)
	if err != nil {
		return nil, err
	}
	b := src.Bounds()
	n := min(b.Dx(), b.Dy())
	if n <= 0 {
		return nil, image.ErrFormat
	}
	sq := image.NewRGBA(image.Rect(0, 0, n, n))
	draw.Draw(sq, sq.Rect, src, image.Pt(b.Min.X+(b.Dx()-n)/2, b.Min.Y+(b.Dy()-n)/2), draw.Src)
	out := cmpScale(sq, min(n, botPicSize), min(n, botPicSize))
	var buf bytes.Buffer
	if out.Opaque() {
		err = jpeg.Encode(&buf, out, &jpeg.Options{Quality: 92})
	} else {
		err = png.Encode(&buf, out)
	}
	return buf.Bytes(), err
}
