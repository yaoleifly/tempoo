package app

// ConversationTimeline's dense rail and its card's file chips:
//   - once the turns no longer fit, the marker column scrolls: the wheel
//     over the rail moves it by half the wheel's distance (a line is
//     16px), the offset holds while the rail is hovered, and otherwise it
//     recentres only when the current turn comes within three markers of
//     an edge;
//   - the scrolled ends fade over 16px (mask-image), each only while
//     there is more beyond it;
//   - the card lists the files the turn wrote or edited (tool-Write,
//     tool-Edit done), deduplicated: chips of icon and basename, at most
//     six, then "+N".

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	w5TlFadeH    = 16
	w5TlMaxChips = 6
)

type w5TlState struct {
	thread string
	scroll float32
	// track is the rail's box at the last frame.
	track ui.Rect
	// files caches each assistant message's written files by id and
	// signature.
	files map[string]w5TlFiles
}

type w5TlFiles struct {
	sig   string
	paths []string
}

// w5TlScroll is the marker column's offset this frame: 0 when it all
// fits, kept while hovered, else recentred on cur when cur nears an edge.
func (a *App) w5TlScroll(id string, cur int, spacing, total, maxScroll float32) float32 {
	st := &a.w5().tl
	if st.thread != id {
		st.thread, st.scroll = id, -1
	}
	if maxScroll <= 0 {
		st.scroll = 0
		return 0
	}
	if st.scroll < 0 {
		st.scroll = float32(cur)*spacing - total/2
	} else if !a.cv.tl.hovered {
		y, edge := float32(cur)*spacing, spacing*3
		if y < st.scroll+edge || y > st.scroll+total-edge {
			st.scroll = y - total/2
		}
	}
	st.scroll = max(0, min(maxScroll, st.scroll))
	return st.scroll
}

// w5TlWheel has the wheel over the rail scroll its markers.
func (a *App) w5TlWheel(track ui.Element, maxScroll float32) {
	a.w5().tl.track = track.Bounds()
	if maxScroll <= 0 {
		return
	}
	track.HandleInput(func(ev ui.InputEvent) bool {
		if ev.Kind != ui.InputScroll || ev.DY == 0 {
			return false
		}
		a.z5ActAnchorStop() // z5_actwheel.go: the wheel ends a segment's anchor
		step := ev.DY
		if !ev.Precise {
			step *= 16 // deltaMode 1: lines
		}
		st := &a.w5().tl
		st.scroll = max(0, min(maxScroll, st.scroll+step*0.5))
		return true
	})
}

// w5TlFade is the marker at y's opacity under the rail's edge masks.
func w5TlFade(y, trackH, scroll, maxScroll float32) float32 {
	if maxScroll <= 0 {
		return 1
	}
	f := float32(1)
	if scroll > 0 && y < w5TlFadeH {
		f = min(f, max(0, y/w5TlFadeH))
	}
	if scroll < maxScroll && y > trackH-w5TlFadeH {
		f = min(f, max(0, (trackH-y)/w5TlFadeH))
	}
	return f
}

// w5TlTurnFiles is the files turn i wrote or edited, in order, once each.
func (a *App) w5TlTurnFiles(ts *threadState, turns []cvTurn, i int) []string {
	msgs := a.shownMsgs(ts)
	end := len(msgs)
	if i+1 < len(turns) {
		end = turns[i+1].msg
	}
	start := turns[i].msg
	if start < 0 {
		// A prompt not held yet: its replies are held only when it is the
		// last of those, ending where the first held prompt starts.
		if end < 0 {
			return nil
		}
		start = 0
	}
	st := &a.w5().tl
	if st.files == nil {
		st.files = map[string]w5TlFiles{}
	}
	var out []string
	seen := map[string]bool{}
	for j := start; j < end && j < len(msgs); j++ {
		m := &msgs[j]
		if m.Role() != "assistant" {
			continue
		}
		for _, p := range st.messageFiles(m) {
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	return out
}

func (st *w5TlState) messageFiles(m *api.Message) []string {
	parts := m.Message.Parts
	sig := fmt.Sprint(len(parts))
	if n := len(parts); n > 0 {
		sig += parts[n-1].State
	}
	if f, ok := st.files[m.ID]; ok && f.sig == sig {
		return f.paths
	}
	var paths []string
	for k := range parts {
		pt := &parts[k]
		if (pt.Type != "tool-Write" && pt.Type != "tool-Edit") || (pt.State != "done" && pt.State != "output-available") {
			continue
		}
		var in, out struct {
			FilePath string `json:"file_path"`
		}
		_ = json.Unmarshal(pt.Input, &in)
		_ = json.Unmarshal(pt.Output, &out)
		if p := out.FilePath; p != "" {
			paths = append(paths, p)
		} else if in.FilePath != "" {
			paths = append(paths, in.FilePath)
		}
	}
	st.files[m.ID] = w5TlFiles{sig: sig, paths: paths}
	return paths
}

// w5TlChips is the card's file chips: mt-2.5 flex-wrap gap-1.5.
func (a *App) w5TlChips(c *ui.Context, p *theme.Palette, ts *threadState, turns []cvTurn, i int) {
	files := a.w5TlTurnFiles(ts, turns, i)
	if len(files) == 0 {
		return
	}
	ui.Row(c).Wrap().Gap(4.875).AlignItems(ui.Center).Margin(8.125, 0, 0, 0).Children(func() {
		for k, path := range files {
			if k == w5TlMaxChips {
				break
			}
			// inline-flex max-w-[9rem] gap-1 rounded-md border-border/60
			// bg-foreground/[0.04] px-1.5 py-0.5 text-[11px] font-medium
			ui.Row(c.Key(path)).MaxWidth(117).Gap(3.25).AlignItems(ui.Center).Padding(1.625, 4.875).Radius(radiusMd).
				Border(1, p.Border.Alpha(.6)).Background(p.Foreground.Alpha(.04)).Children(func() {
				ui.Icon(c, msgFileIcon(msgFileKind(path))).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
				ui.Text(c, w5TlBase(path)).FontSize(11).LineHeight(1).FontWeight(500).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Shrink(1)
			})
		}
		if n := len(files) - w5TlMaxChips; n > 0 {
			ui.Text(c, fmt.Sprintf("+%d", n)).FontSize(11).LineHeight(1).FontWeight(500).TextColor(p.MutedForeground.Alpha(.7))
		}
	})
}

// w5TlBase is fileBasename: the last segment of either separator.
func w5TlBase(path string) string {
	if i := strings.LastIndexAny(path, `/\`); i >= 0 {
		return path[i+1:]
	}
	return path
}
