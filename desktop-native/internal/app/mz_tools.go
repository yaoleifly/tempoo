package app

import (
	"encoding/json"
	"fmt"
	"path"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// mzBgAgentsCount is runningBackgroundAgents: the subagent runs of m's
// Task calls still streaming after the reply finished.
func (a *App) mzBgAgentsCount(m *api.Message) int {
	calls := map[string]bool{}
	for i := range m.Message.Parts {
		if pt := &m.Message.Parts[i]; pt.IsTool() && msgToolName(pt) == "Task" {
			calls[pt.ToolCallID] = true
		}
	}
	if len(calls) == 0 {
		return 0
	}
	a.msgSubEnsure(m.ThreadID)
	n := 0
	for _, r := range a.msgTools().subs {
		if r.streaming && (r.parentMessageID == m.ID || calls[r.parentToolCallID]) {
			n++
		}
	}
	return n
}

// mzBgAgents is the footer's first item while background agents run, in
// place of Worked for (ChatMessageCard's toolbar row: flex shrink-0
// items-center gap-1.5 text-xs text-muted-foreground, a size-3.5
// spinning Loader2). It reports whether it drew.
func (a *App) mzBgAgents(c *ui.Context, p *theme.Palette, m *api.Message) bool {
	n := a.mzBgAgentsCount(m)
	if n == 0 {
		return false
	}
	ui.Row(c).Gap(4.875).AlignItems(ui.Center).Shrink(0).Children(func() {
		msgSpin(c, 11.375, p.MutedForeground)
		ui.Text(c, msgPlural("chat.backgroundAgentsRunning", "{{count}} agent still running in the background · continues automatically when it finishes", "{{count}} agents still running in the background · continues automatically when they finish", n)).
			FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
	})
	return true
}

type mzImgEntry struct {
	n  int
	pl *msgToolImagePayload
}

// mzToolImagesOf is msgToolImages for a part, kept while its output holds.
func (a *App) mzToolImagesOf(pt *api.Part) *msgToolImagePayload {
	if len(pt.Output) == 0 || pt.Output[0] != '{' {
		return nil
	}
	s := a.mzS()
	if s.imgs == nil {
		s.imgs = map[string]*mzImgEntry{}
	}
	k := pt.ToolCallID
	if e := s.imgs[k]; e != nil && e.n == len(pt.Output) {
		return e.pl
	}
	e := &mzImgEntry{n: len(pt.Output), pl: msgToolImages(pt.Output)}
	s.imgs[k] = e
	return e.pl
}

type mzSegImg struct {
	key         string
	u           string
	deliverable bool // true for dedicated image-generation tools whose output is the reply's deliverable
}

// mzIsImageGenTool reports whether a tool call is a dedicated image generator
// whose output should remain displayed at full size even when the activity folds.
func mzIsImageGenTool(name string) bool {
	low := strings.ToLower(name)
	return strings.Contains(low, "generate_image") || strings.Contains(low, "image_gen") ||
		strings.Contains(low, "imagegen") || strings.Contains(low, "create_image") ||
		strings.Contains(low, "dall_e") || strings.Contains(low, "nano_banana")
}

// mzSegImgList collects all tool-result images belonging to an activity segment,
// skipping Read calls for images already attached as message file parts.
func (a *App) mzSegImgList(m *api.Message, g *msgGroup) []mzSegImg {
	var sent map[string]bool
	var imgs []mzSegImg
	for _, ph := range g.phases {
		for _, i := range ph.items {
			pt := &m.Message.Parts[i]
			if !pt.IsTool() {
				continue
			}
			pl := a.mzToolImagesOf(pt)
			if pl == nil {
				continue
			}
			if sent == nil {
				sent = map[string]bool{}
				for k := range m.Message.Parts {
					fp := &m.Message.Parts[k]
					if fp.Type == "file" && strings.HasPrefix(fp.MediaType, "image/") && fp.Filename != "" {
						sent[strings.ToLower(fp.Filename)] = true
					}
				}
			}
			var in struct {
				FilePath string `json:"file_path"`
			}
			_ = json.Unmarshal(pt.Input, &in)
			if in.FilePath != "" && sent[strings.ToLower(path.Base(in.FilePath))] {
				continue
			}
			deliv := mzIsImageGenTool(msgToolName(pt))
			for k, im := range pl.images {
				imgs = append(imgs, mzSegImg{key: fmt.Sprint(pt.ToolCallID, ":", k), u: im.url, deliverable: deliv})
			}
		}
	}
	return imgs
}

// mzMiniImageStrip renders folded intermediate tool-result images as a compact
// right-aligned micro-thumbnail strip right on the activity summary header row.
func (a *App) mzMiniImageStrip(c *ui.Context, p *theme.Palette, ts *threadState, imgs []mzSegImg) {
	var compact []mzSegImg
	for _, im := range imgs {
		if !im.deliverable {
			compact = append(compact, im)
		}
	}
	if len(compact) == 0 {
		return
	}
	urls := make([]string, len(compact))
	for i, im := range compact {
		urls[i] = im.u
	}
	tid := ""
	if ts != nil {
		tid = ts.id
	}
	shown := min(len(compact), miniThumbMax)
	ui.Row(c.Key("mz-mini-imgs")).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
		for i := range shown {
			im := compact[i]
			pic := a.msgPic(im.u)
			if pic.failed {
				continue
			}
			btn := ui.ButtonBase(c.Key("mzmt:" + im.key)).Size(miniThumbW, miniThumbH).Radius(4).Clip().
				Background(p.Muted.Alpha(0.45)).Cursor(ui.CursorZoomIn).Shrink(0).Label("Image " + itoa(i+1))
			edge := p.Border.Alpha(0.75)
			if btn.Hovered() {
				edge = p.Foreground.Alpha(0.4)
			}
			btn.Border(1, edge).Transition(colorFade(hoverDuration))
			if pic.src != nil {
				btn.Children(func() {
					ui.Image(c, pic.src).Absolute().Left(0).Top(0).Right(0).Bottom(0).Fit(ui.Cover)
				})
			}
			if btn.Clicked() {
				a.msgLightboxSet(c, msgImgSetOf(urls, i, tid), im.u, msgImageName(im.u, ""), tid, false)
			}
		}
		if extra := len(compact) - shown; extra > 0 {
			more := ui.ButtonBase(c.Key("mzmt-more")).Height(miniThumbH).Padding(0, 6).Radius(4).
				AlignItems(ui.Center).Justify(ui.Center).Shrink(0).
				Background(p.Muted.Alpha(0.65)).Border(1, p.Border.Alpha(0.6)).
				Label("+" + itoa(extra))
			fg := p.MutedForeground
			if more.Hovered() {
				more.Background(p.Muted)
				fg = p.Foreground
			}
			more.Transition(colorFade(hoverDuration))
			more.Children(func() {
				ui.Text(c, "+"+itoa(extra)).FontSize(10.5).FontWeight(500).TextColor(fg)
			})
			if more.Clicked() {
				im := compact[shown]
				a.msgLightboxSet(c, msgImgSetOf(urls, shown, tid), im.u, msgImageName(im.u, ""), tid, false)
			}
		}
	})
}

// mzSegImages renders the full-size images of an activity segment below the
// segment: while live or expanded all images appear; once folded, intermediate
// screenshots live as micro-thumbnails on the summary row (mzMiniImageStrip)
// and only dedicated image-generation deliverables stay full-size below.
func (a *App) mzSegImages(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, g *msgGroup, folded bool) {
	all := a.mzSegImgList(m, g)
	if len(all) == 0 {
		return
	}
	var imgs []mzSegImg
	if folded {
		for _, im := range all {
			if im.deliverable {
				imgs = append(imgs, im)
			}
		}
	} else {
		imgs = all
	}
	if len(imgs) == 0 {
		return
	}
	_, wh := c.Size()
	ui.Column(c).Gap(chatStep).AlignItems(ui.Start).MaxWidthPercent(100).Children(func() {
		urls := make([]string, len(imgs))
		for i, im := range imgs {
			urls[i] = im.u
		}
		tid := ""
		if ts != nil {
			tid = ts.id
		}
		for i, im := range imgs {
			ui.Column(c.Key("mzimg:" + im.key)).AlignItems(ui.Start).MaxWidthPercent(100).Children(func() {
				a.msgImage(c, p, ts, im.u, "", wh*.6, 8.125, true, msgImgSetOf(urls, i, tid))
			})
		}
	})
}

// mzToolImagesCaption is ToolOutput with suppressImages: the images are
// under the segment, so the open row keeps only the caption.
func (a *App) mzToolImagesCaption(c *ui.Context, p *theme.Palette, img *msgToolImagePayload) {
	if img.caption == "" {
		return
	}
	msgToolSection(c).Children(func() {
		a.msgSectionTitle(c, p, "toolBlock.result", "Result")
		msgToolBox(c, p).Padding(chatBoxY, chatBoxX).Children(func() {
			ui.Text(c, img.caption).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Selectable()
		})
	})
}
