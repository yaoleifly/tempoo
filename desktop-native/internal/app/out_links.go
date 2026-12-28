package app

// What the Outputs panel adds to the files the tools wrote: the files a
// reply hands over by linking them (a path in code, a Markdown link),
// made by a command or anything else the tool calls don't show, and each
// file's type as an icon.

import (
	"path/filepath"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/fileicon"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// outMdLinkRe is a Markdown link's or picture's target.
var outMdLinkRe = lazyre.New(`\]\(\s*(?:<([^<>\n]+)>|([^()<>\s]+))(?:\s+"[^"]*")?\s*\)`)

// outReplyLinks is the files on this computer a reply links, in the order
// they come; code blocks are left out, as in the reply's own file links
// (hdcLinkFilePaths).
func outReplyLinks(text, cwd, home string) []string {
	if !strings.Contains(text, "`") && !strings.Contains(text, "](") && !strings.Contains(text, "/") {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	take := func(abs string) {
		if abs != "" && !seen[abs] && hdcIsFile(abs) {
			seen[abs] = true
			out = append(out, abs)
		}
	}
	fence := ""
	var block []string // the fenced block's lines
	for _, line := range strings.Split(text, "\n") {
		t := strings.TrimLeft(line, " ")
		if fence != "" {
			if mdFenceCloses(t, fence) {
				fence = ""
				// A block that is one path hands that file over.
				if len(block) == 1 && hdcLoosePath(block[0]) {
					take(hdcResolvePath(block[0], cwd, home))
				}
			} else if b := strings.TrimSpace(line); b != "" {
				block = append(block, b)
			}
			continue
		}
		if open := mdFenceOpen(t); open != "" { // md_fence.go
			fence, block = open, nil
			continue
		}
		// So does a line that is one path.
		if bare := hdcBarePath(t); bare != "" {
			take(hdcResolvePath(bare, cwd, home))
			continue
		}
		type hit struct {
			at  int
			abs string
		}
		var hits []hit
		if strings.Contains(line, "`") {
			for _, m := range hdcInlineCodeRe.FindAllStringSubmatchIndex(line, -1) {
				code := line[m[2]:m[3]]
				if !hdcCodePathRe.MatchString(code) && !hdcLoosePath(code) {
					continue
				}
				p, _, _ := hdcSplitLoc(code)
				hits = append(hits, hit{m[0], hdcResolvePath(p, cwd, home)})
			}
		}
		if strings.Contains(line, "](") {
			for _, m := range outMdLinkRe.FindAllStringSubmatchIndex(line, -1) {
				target := ""
				if m[2] >= 0 {
					target = line[m[2]:m[3]] // <a path with spaces>
				} else {
					target = line[m[4]:m[5]]
				}
				if abs, _, _ := hdcFileLinkPath(target, cwd, home); abs != "" {
					hits = append(hits, hit{m[0], abs})
				}
			}
		}
		if len(hits) > 1 {
			for i := 1; i < len(hits); i++ {
				for j := i; j > 0 && hits[j].at < hits[j-1].at; j-- {
					hits[j], hits[j-1] = hits[j-1], hits[j]
				}
			}
		}
		for _, h := range hits {
			take(h.abs)
		}
	}
	return out
}

// outLinkMemo keeps each reply's links, so a streaming reply is read once
// per change and the others not at all.
type outLinkMemo struct {
	m    map[string]outLinkE
	seen map[string]bool
}

type outLinkE struct {
	n     int
	finds uint64 // pathLateFinds when it was made
	links []string
}

func (o *outLinkMemo) links(key, text, cwd, home string) []string {
	if o.m == nil {
		o.m, o.seen = map[string]outLinkE{}, map[string]bool{}
	}
	o.seen[key] = true
	finds := pathLateFinds.Load()
	if e, ok := o.m[key]; ok && e.n == len(text) && e.finds == finds {
		return e.links
	}
	l := outReplyLinks(text, cwd, home)
	o.m[key] = outLinkE{len(text), finds, l}
	return l
}

func (o *outLinkMemo) sweep() {
	for k := range o.m {
		if !o.seen[k] {
			delete(o.m, k)
		}
	}
	clear(o.seen)
}

// ---- icons ----

// outIcon is f's icon at size: a picture's own thumbnail, else its file
// type's icon from the Material Icon Theme set (fileicon), the one VS Code
// shows. Not the system's: it knows only the types some app here claimed,
// and draws every other file as the same blank page.
func (a *App) outIcon(c *ui.Context, p *theme.Palette, f outFile, size float32) {
	name := filepath.Base(f.path)
	if _, kind := outKind(name); kind == 1 && f.abs != "" && !strings.HasSuffix(strings.ToLower(name), ".svg") {
		if img := a.outImage(f.abs); img != nil {
			ui.Box(c.Key("thumb")).Size(size, size).Shrink(0).Radius(6).Clip().Background(p.Muted.Alpha(.5)).Children(func() {
				ui.Image(c.Key(f.abs), img).Size(size, size).Fit(ui.Cover)
			})
			return
		}
	}
	svg := fileicon.For(name)
	if svg == nil {
		outBadge(c, p, name, size)
		return
	}
	// The set's glyphs leave a margin of their own; drawn at the whole
	// size they read a touch large beside the row's text.
	g := size * .86
	ui.Box(c.Key("icon")).Size(size, size).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
		ui.Image(c.Key("glyph"), svg).Size(g, g).Fit(ui.Contain)
	})
}
