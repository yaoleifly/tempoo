package app

import (
	"encoding/base64"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/asdaemon"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The composer side of Appshots: the pending-appshot effect of Chat.tsx /
// Main.tsx (attach the shot as an image chip, stash its hidden context),
// appshotHiddenContextsAtom (keyed by imagePath), the chip's source-app
// badge (prompt-input.tsx) and serialiseAppshotContexts at submit.

// asCtx is HiddenAppshotContext.
type asCtx struct {
	requestID   string
	axText      string
	appName     string
	bundleID    string
	windowTitle string
	icon        *ui.Bitmap // iconDataUrl, decoded
}

var asUnsafeName = lazyre.New(`[^A-Za-z0-9_-]+`)

// asDecodeIcon decodes a data:image/...;base64 icon.
func asDecodeIcon(dataURL string) *ui.Bitmap {
	i := strings.Index(dataURL, ";base64,")
	if !strings.HasPrefix(dataURL, "data:") || i < 0 {
		return nil
	}
	raw, err := base64.StdEncoding.DecodeString(dataURL[i+len(";base64,"):])
	if err != nil {
		return nil
	}
	bm, err := ui.DecodeBitmap(raw)
	if err != nil {
		return nil
	}
	return bm
}

// asAttach lands a capture in the open composer: upload the raw JPEG to
// the attachment cache (a data URL if that fails), a chip named
// appshot-<app>-<requestId>.jpg with filePath = imagePath, the context
// stashed, the textarea focused. Off the UI thread.
func (a *App) asAttach(res asdaemon.Capture, requestID string, img []byte, icon *ui.Bitmap) {
	if len(img) == 0 {
		return
	}
	app := res.App.Name
	if app == "" {
		app = "app"
	}
	name := "appshot-" + asUnsafeName.ReplaceAllString(app, "_") + "-" + requestID + ".jpg"
	url := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(img)
	if cl := a.client; cl != nil {
		if up, err := cl.CmpUploadImage(a.ctx, img, "image/jpeg"); err == nil && up.URL != "" {
			url = up.URL
		}
	}
	var thumb ui.ImageSource
	if _, t, err := cmpCompress(img); err == nil && t != nil {
		thumb = ui.NewBitmap(t)
	}
	ctx := &asCtx{
		requestID: requestID, axText: res.AXText, appName: res.App.Name,
		bundleID: res.App.BundleIdentifier, windowTitle: res.App.WindowTitle, icon: icon,
	}
	a.update(func() {
		key := a.current
		a.cmpAppend(key, &cmpAtt{name: name, mediaType: "image/jpeg", size: int64(len(img)), dataURL: url, filePath: res.ImagePath, thumb: thumb})
		s := a.asSvc()
		if s.ctxs == nil {
			s.ctxs = map[string]*asCtx{}
		}
		s.ctxs[res.ImagePath] = ctx
		s.focus = true
	})
}

// asContextUpdate is onContextUpdate: late AX text fills a context that
// still exists and has none yet. UI thread.
func (a *App) asContextUpdate(imagePath, axText string) {
	if strings.TrimSpace(axText) == "" {
		return
	}
	c := a.asSvc().ctxs[imagePath]
	if c == nil || c.axText != "" {
		return
	}
	c.axText = axText
}

// asTakeFocus reports (once) that a shot just landed and the textarea
// should take focus (composer.go).
func (a *App) asTakeFocus() bool {
	s := a.asSvc()
	if !s.focus {
		return false
	}
	s.focus = false
	return true
}

// asForget drops the context of a removed chip (handleRemoveFile).
func (a *App) asForget(at *cmpAtt) {
	if at == nil || at.filePath == "" || a.as == nil {
		return
	}
	delete(a.as.ctxs, at.filePath)
}

// asSerialise is serialiseAppshotContexts over the attachments' paths.
func asSerialise(ctxs map[string]*asCtx, atts []*cmpAtt) string {
	var blocks []string
	for _, at := range atts {
		if at.filePath == "" {
			continue
		}
		c := ctxs[at.filePath]
		if c == nil || strings.TrimSpace(c.axText) == "" {
			continue
		}
		const max = 4000
		trimmed := c.axText
		if u := []rune(trimmed); len(u) > max {
			trimmed = string(u[:max]) + "\n…(truncated)"
		}
		header := "Appshot of " + c.appName
		if c.windowTitle != "" {
			header += " · " + c.windowTitle
		}
		blocks = append(blocks, `<appshot app="`+c.bundleID+`" name="`+c.appName+"\">\n# "+header+"\n\n"+trimmed+"\n</appshot>")
	}
	return strings.Join(blocks, "\n\n")
}

// asInject prepends the hidden <appshot> blocks of the attachments being
// sent to text, then clears every context (clearComposerAfterSubmit).
func (a *App) asInject(text string, atts []*cmpAtt) string {
	if a.as == nil || len(a.as.ctxs) == 0 {
		return text
	}
	xml := asSerialise(a.as.ctxs, atts)
	a.as.ctxs = nil
	if xml == "" {
		return text
	}
	if strings.TrimSpace(text) != "" {
		return xml + "\n\n" + text
	}
	return xml
}

// asChipBadge is the chip's source-app icon: absolute -bottom-1 -right-1
// size-5 rounded-full ring-2 ring-background bg-background shadow-sm,
// over the thumbnail.
func (a *App) asChipBadge(c *ui.Context, p *theme.Palette, at *cmpAtt) {
	if a.as == nil || at.filePath == "" {
		return
	}
	ctx := a.as.ctxs[at.filePath]
	if ctx == nil || ctx.icon == nil {
		return
	}
	const side, ring = 16.25, 2
	ui.Box(c).Absolute().Right(-3.25-ring).Bottom(-3.25-ring).Size(side+2*ring, side+2*ring).Radius(side/2+ring).
		Background(p.Background).Shadow(0, 1, 3, 0, ui.RGBA(0, 0, 0, 0.1)).Padding(ring).Children(func() {
		img := ui.Image(c, ctx.icon).Size(side, side).Radius(side / 2)
		if ctx.appName != "" {
			img.Tooltip(ctx.appName)
		}
	})
}
