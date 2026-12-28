package app

// w4_userlinks.go: the user bubble's inline extras origin's TextPart adds
// to its markdown: <skill> tokens named in metadata.slashSelectedSkills
// as Wand2 badges (segmentUserText), and absolute file paths the user
// typed as links that open the sidebar preview (remarkUserFilePaths).

import (
	"net/url"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const (
	w4SkillScheme = "w4-skill:"
	w4PathScheme  = "w4-path:"
	w4CodeScheme  = "w4-pathc:" // a backticked path: the code keeps text-foreground
)

var (
	// ABSOLUTE_PATH_RE without its lookbehinds, which w4SplitPaths checks.
	w4DrivePathRe = lazyre.New("^[A-Za-z]:[\\\\/][^\\\\/\\s<>\"'|?*`，。；！？）】」』、][^\\s<>\"'|?*`，。；！？）】」』、]*")
	w4PosixPathRe = lazyre.New("^/[^\\s<>\"'`，。；！？）】」』、]+")
	w4TrailPunct  = lazyre.New(`[.,;:!?)\]}，。；：！？）】」』、]+$`)
	w4PathDirRe   = lazyre.New(`[\\/][^\\/]+[\\/]`)
	// Spans the transform leaves alone: inline code and links.
	w4MdSkipRe = lazyre.New("`[^`\n]*`|\\[[^\\]\n]*\\]\\([^)\n]*\\)")
	w4MdEscape = strings.NewReplacer(`\`, `\\`, "[", `\[`, "]", `\]`, "*", `\*`, "_", `\_`, "`", "\\`", "<", `\<`, "~", `\~`)
)

func w4IsWord(b byte) bool {
	return b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' || b == '_'
}

func w4LooksLikePath(p string) bool {
	if tsLooksLikeFilePath(p) {
		return true
	}
	clean := tsLineSuffix.ReplaceAllString(fileLinkClean(p), "")
	cand := strings.ReplaceAll(clean, `\`, "/")
	if strings.HasPrefix(strings.TrimPrefix(cand, "~"), "//") {
		return false
	}
	if fileLinkHomeRel(cand) {
		cand = "/h" + strings.TrimPrefix(cand, "~")
	}
	return tsAbsolute.MatchString(cand) && tsLooksLikeAbsoluteFilePath(cand)
}

func w4CodeFilePath(c string) string {
	if rs := w4SplitPaths(c); len(rs) == 1 && (rs[0] == [2]int{0, len(c)} || len(c) >= 3 && c[0] == '"' && c[len(c)-1] == '"' && rs[0] == [2]int{1, len(c) - 1}) {
		return c[rs[0][0]:rs[0][1]]
	}
	inner := fileLinkUnquote(c)
	if inner != "" && fileLinkRooted(inner) && w4PathDirRe.MatchString(inner) && w4LooksLikePath(inner) {
		return inner
	}
	return ""
}

// w4SplitPaths is splitAbsoluteFilePaths: the [start,end) byte ranges of
// the absolute file paths in t (a directory part and an extension),
// including quoted paths with spaces such as macOS Application Support paths.
func w4SplitPaths(t string) [][2]int {
	var out [][2]int
	for i := 0; i < len(t); i++ {
		c := t[i]
		if c == '"' {
			end := strings.IndexAny(t[i+1:], "\"\n")
			if end > 0 && t[i+1+end] == '"' {
				inner := t[i+1 : i+1+end]
				if fileLinkRooted(inner) && !strings.HasPrefix(strings.TrimPrefix(inner, "~"), "//") &&
					w4PathDirRe.MatchString(inner) && w4LooksLikePath(inner) {
					out = append(out, [2]int{i + 1, i + 1 + end})
					i += end + 1
					continue
				}
			}
			continue
		}
		var m []int
		switch {
		case c == '/':
			if i > 0 {
				if b := t[i-1]; w4IsWord(b) || b == '/' || b == '.' || b == ':' || b == '\\' {
					continue
				}
			}
			m = w4PosixPathRe.FindStringIndex(t[i:])
		case (c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z') && i+1 < len(t) && t[i+1] == ':':
			if i > 0 {
				if b := t[i-1]; b >= 'a' && b <= 'z' || b >= 'A' && b <= 'Z' || b >= '0' && b <= '9' {
					continue
				}
			}
			m = w4DrivePathRe.FindStringIndex(t[i:])
		}
		if m == nil {
			continue
		}
		p := w4TrailPunct.ReplaceAllString(t[i:i+m[1]], "")
		if !w4PathDirRe.MatchString(p) || !tsLooksLikeFilePath(p) {
			// JS's regex would resume right after its whole match.
			i += m[1] - 1
			continue
		}
		out = append(out, [2]int{i, i + len(p)})
		i += len(p) - 1
	}
	return out
}

// w4Skills is the set of metadata.slashSelectedSkills names.
func w4Skills(m *api.Message) map[string]bool {
	var sk []struct {
		Name string `json:"name"`
	}
	if !msgMeta(m, "slashSelectedSkills", &sk) || len(sk) == 0 {
		return nil
	}
	set := map[string]bool{}
	for _, s := range sk {
		if s.Name != "" {
			set[s.Name] = true
		}
	}
	return set
}

// w4UserLinks rewrites the bubble's markdown source (mzUserSource's
// output): skill tokens become w4-skill links, absolute paths w4-path
// links. Fenced code, inline code and links stay as they are.
func (a *App) w4UserLinks(m *api.Message, src string) string {
	skills := w4Skills(m)
	if len(skills) == 0 && !strings.ContainsAny(src, `/\`) {
		return src
	}
	lines := strings.Split(src, "\n")
	fence := ""
	for i, l := range lines {
		if fence != "" {
			if mdFenceCloses(l, fence) {
				fence = ""
			}
			continue
		}
		if fence = mdFenceOpen(l); fence != "" { // md_fence.go
			continue
		}
		var b strings.Builder
		last := 0
		for _, sk := range w4MdSkipRe.FindAllStringIndex(l, -1) {
			b.WriteString(w4LinkRun(l[last:sk[0]], skills))
			b.WriteString(l[sk[0]:sk[1]])
			last = sk[1]
		}
		b.WriteString(w4LinkRun(l[last:], skills))
		lines[i] = b.String()
	}
	return strings.Join(lines, "\n")
}

// w4LinkRun rewrites one run of plain markdown text.
func w4LinkRun(t string, skills map[string]bool) string {
	if t == "" {
		return t
	}
	if len(skills) > 0 && strings.Contains(t, "<") {
		var b strings.Builder
		last, prev := 0, -1
		for _, m := range cmpSkillToken.FindAllStringIndex(t, -1) {
			name := t[m[0]+1 : m[1]-1]
			if !skills[name] {
				continue
			}
			touch := srcChipTouch(t, m[0], m[1]) // src_chipgap.go
			if m[0] == prev {
				touch = strings.TrimPrefix(touch, srcTouchLeft)
			}
			if touch != "" {
				touch = "#" + touch
			}
			b.WriteString(t[last:m[0]])
			b.WriteString("[" + w4MdEscape.Replace(name) + "](" + w4SkillScheme + url.PathEscape(name) + touch + ")")
			last, prev = m[1], m[1]
		}
		b.WriteString(t[last:])
		t = b.String()
	}
	rs := w4SplitPaths(t)
	if len(rs) == 0 {
		return t
	}
	var b strings.Builder
	last := 0
	for _, r := range rs {
		// A path inside a skill link just made stays its label.
		if strings.HasSuffix(t[:r[0]], "("+w4SkillScheme) {
			continue
		}
		p := t[r[0]:r[1]]
		b.WriteString(t[last:r[0]])
		b.WriteString("[" + w4MdEscape.Replace(p) + "](" + w4PathScheme + url.PathEscape(p) + ")")
		last = r[1]
	}
	b.WriteString(t[last:])
	return b.String()
}

// w4UserLinkPath is the path a w4-path destination names.
func w4UserLinkPath(dest string) (string, bool) {
	raw, ok := strings.CutPrefix(dest, w4PathScheme)
	if !ok {
		if raw, ok = strings.CutPrefix(dest, w4CodeScheme); !ok {
			return "", false
		}
	}
	p, err := url.PathUnescape(raw)
	if err != nil {
		return raw, true
	}
	return p, true
}

// w4UserLinkOptions wraps the bubble's markdown options (mzUserOptions)
// for the two link kinds: a backticked path is a CodeLink, the click
// opens the sidebar preview, a skill shows as its badge.
func (a *App) w4UserLinkOptions(p *theme.Palette, o *markdown.Options) {
	fg := p.ChatUserFg
	prevCode := o.CodeLink
	o.CodeLink = func(code string) (string, string) {
		c := strings.TrimSpace(code)
		if p := w4CodeFilePath(c); p != "" {
			return w4CodeScheme + url.PathEscape(p), ""
		}
		if prevCode != nil {
			return prevCode(code)
		}
		return "", ""
	}
	prevClick := o.OnLinkClick
	o.OnLinkClick = func(dest string, mods ui.Modifiers) bool {
		if path, ok := w4UserLinkPath(dest); ok {
			a.tsOpenFileRef(path)
			return true
		}
		if strings.HasPrefix(dest, w4SkillScheme) {
			return true
		}
		if prevClick != nil {
			return prevClick(dest, mods)
		}
		return false
	}
	prevObj := o.LinkObject
	o.LinkObject = func(dest, text string, size float32) (markdown.InlineObject, bool) {
		if strings.HasPrefix(dest, w4SkillScheme) {
			_, touch, _ := strings.Cut(dest, "#")
			return srcChipRoom(a.w4SkillBadge(text), touch), true
		}
		if prevObj != nil {
			return prevObj(dest, text, size)
		}
		return markdown.InlineObject{}, false
	}
	prevEl := o.LinkElement
	o.LinkElement = func(dest string, l ui.Element) {
		if _, ok := w4UserLinkPath(dest); ok {
			// cursor-pointer underline decoration-current/50
			// hover:decoration-current, titled "Preview in sidebar".
			d := fg.Alpha(.5)
			if l.Hovered() {
				d = fg
			}
			l.Cursor(ui.CursorPointer).Underline().DecorationColor(d)
			l.Tooltip(i18n.T("chat.endResource.reviewInSidebar", "Preview in sidebar"))
			if strings.HasPrefix(dest, w4CodeScheme) {
				l.TextColor(p.Foreground) // <code className="… text-foreground">
			}
			return
		}
		if strings.HasPrefix(dest, w4SkillScheme) {
			return
		}
		if prevEl != nil {
			prevEl(dest, l)
		}
	}
}

// w4SkillBadge is the skill segment: inline-flex items-baseline gap-0.5
// rounded border border-current/30 bg-current/10 px-1 py-px text-xs
// font-medium, a size-3 Wand2 first; on the text's baseline.
func (a *App) w4SkillBadge(name string) markdown.InlineObject {
	const lh = 13 // text-xs leading-4
	f := float32(textXs)
	w, hn := a.srcMeasure(name, f, 500)
	ascent := 2 + (lh-hn)/2 + (hn-1.19*f)/2 + .95*f
	h := float32(lh + 4)
	width := 2 + 3.25*2 + 9.75 + 1.625 + w
	return markdown.InlineObject{Width: width, Height: ascent, Depth: h - ascent, Draw: func(pa *ui.Painter, r ui.Rect) {
		pal := a.srcS().pal
		if pal == nil {
			return
		}
		cur := pal.ChatUserFg
		pa.Fill(r, cur.Alpha(.1), 3.25)
		pa.Stroke(r, cur.Alpha(.3), 3.25, 1)
		x := r.X + 1 + 3.25
		pa.Icon(cmpWand2, ui.Rect{X: x, Y: r.Y + (r.H-9.75)/2, W: 9.75, H: 9.75}, cur)
		x += 9.75 + 1.625
		pa.RichText(x, r.Y+(r.H-hn)/2, 0, ui.Span{Text: name, Size: f, Weight: 500, Color: cur})
	}}
}
