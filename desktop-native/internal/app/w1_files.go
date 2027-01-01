package app

// w1_files.go: FilePreview parity — header labels (artifactsUi.* keys,
// the platform's Word Wrap shortcut), the Reveal button's visibility, the
// truncated / large notices with the file's real size, and the markdown
// preview's links, math, images, Mermaid and code block Download.

import (
	"context"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// w1State is this worker's per-App state.
type w1State struct {
	mdDir map[*artState]string // the markdown options' image directory

	// the explorer's filter expansion (filterExpanded / filterCollapsed),
	// reset for each query
	filterExp   map[*artState]map[string]bool
	filterQuery map[*artState]string

	// mentions snippet rename / delete dialogs
	snip w1SnipState
}

var (
	w1StatesMu sync.Mutex
	w1States   = map[*App]*w1State{}
)

func (a *App) w1() *w1State {
	w1StatesMu.Lock()
	defer w1StatesMu.Unlock()
	st := w1States[a]
	if st == nil {
		st = &w1State{
			mdDir:       map[*artState]string{},
			filterExp:   map[*artState]map[string]bool{},
			filterQuery: map[*artState]string{},
		}
		w1States[a] = st
	}
	return st
}

// w1FormatBytes is FilePreview's formatBytes ("5 MB", "12.4 MB").
func w1FormatBytes(n int64) string {
	if n < 1024 {
		return fmt.Sprintf("%d B", n)
	}
	units := []string{"KB", "MB", "GB", "TB"}
	v := float64(n) / 1024
	u := 0
	for v >= 1024 && u < len(units)-1 {
		v /= 1024
		u++
	}
	if v >= 100 || v == float64(int64(v)) {
		return fmt.Sprintf("%.0f %s", v, units[u])
	}
	return fmt.Sprintf("%.1f %s", v, units[u])
}

// w1TruncatedNotice is the amber notice over a file of which only the
// first 5 MB loaded: of its total size when the server gave one.
func w1TruncatedNotice(total int64) string {
	shown := w1FormatBytes(5 * 1024 * 1024)
	if total > 0 {
		return i18n.T("artifactsUi.truncatedNoticeOfTotal", "Large file — showing the first {{shown}} of {{total}}.",
			"shown", shown, "total", w1FormatBytes(total))
	}
	return i18n.T("artifactsUi.truncatedNotice", "Large file — showing the first {{shown}}.", "shown", shown)
}

// w1LargeTitle is LargeFileWarning's title, with the size when known.
func w1LargeTitle(size int64) string {
	t := i18n.T("artifactsUi.fileIsLarge", "This file is large")
	if size > 0 {
		t += " (" + w1FormatBytes(size) + ")"
	}
	return t
}

// w1WrapLabel is the Word Wrap button's title: ⌥Z on macOS, Alt+Z elsewhere.
func w1WrapLabel() string {
	k := "Alt+Z"
	if runtime.GOOS == "darwin" {
		k = "⌥Z"
	}
	return i18n.T("settings.ui.wordWrap", "Word wrap") + " (" + k + ")"
}

// w1ShowReveal is FilePreview's `revealTarget && !isEditing &&
// !selectedFileMissing`: an external file reveals itself, a project file
// needs the workspace's path.
func w1ShowReveal(s *artState, v *artFileView, editing bool) bool {
	if editing || v.missing || v.path == "" {
		return false
	}
	return c1ArtIsAbs(v.path) || s.wsPath != ""
}

// ---- markdown preview ----

// w1MdDir is the directory the open markdown file's relative images
// resolve against.
func w1MdDir(s *artState) string {
	pth := s.files.view.path
	if c1ArtIsAbs(pth) {
		return filepath.Dir(pth)
	}
	if s.wsPath == "" {
		return ""
	}
	return filepath.Join(s.wsPath, filepath.FromSlash(path.Dir(pth)))
}

// w1MdFresh reports whether artMdOptions' cached options still serve the
// open file (their image cache is per directory).
func (a *App) w1MdFresh(s *artState) bool {
	return a.w1().mdDir[s] == w1MdDir(s)
}

// w1ArtMdExtras completes the preview's options as Streamdown with
// documentRemarkPlugins and ExternalLink: http(s) links open in the
// browser, $…$ and $$…$$ are math, images load (data:, web, files beside
// the document) and ```mermaid blocks draw.
func (a *App) w1ArtMdExtras(p *theme.Palette, s *artState, o *markdown.Options) {
	dir := w1MdDir(s)
	a.w1().mdDir[s] = dir
	o.Extensions = parser.Default | parser.ExtDollarMath // remarkMath singleDollarTextMath
	o.OnLink = func(u string) {
		if strings.HasPrefix(u, "http://") || strings.HasPrefix(u, "https://") {
			openExternal(u)
		}
	}
	client, ctx := s.cl(a), a.ctx // a remote herdr pane's images are on its computer
	o.LoadImage = func(u string) (ui.ImageSource, error) {
		b, err := msgFetchImage(ctx, client, u, dir)
		if err != nil {
			return nil, err
		}
		src, err := ui.DecodeImage(b)
		if err == nil {
			releaseBitmapPixels(src)
		}
		return src, err
	}
	fg, muted := p.Foreground, p.MutedForeground
	o.Math = func(c *ui.Context, tex string) { msgMathBlock(c, tex, textBody, fg, muted, theme.FontMono) }
	o.InlineMath = msgInlineMath(fg)
	o.Code = map[string]func(c *ui.Context, b *markdown.CodeBlockView){"mermaid": a.msgMermaidBlock(p.Dark)}
}

// w1CodeExt is Streamdown's languageExtensionMap (the common entries).
var w1CodeExt = map[string]string{
	"javascript": "js", "js": "js", "typescript": "ts", "ts": "ts", "jsx": "jsx", "tsx": "tsx",
	"python": "py", "py": "py", "ruby": "rb", "go": "go", "rust": "rs", "java": "java", "kotlin": "kt",
	"swift": "swift", "c": "c", "cpp": "cpp", "c++": "cpp", "csharp": "cs", "cs": "cs", "php": "php",
	"html": "html", "css": "css", "scss": "scss", "json": "json", "yaml": "yaml", "yml": "yaml",
	"toml": "toml", "xml": "xml", "sql": "sql", "bash": "sh", "sh": "sh", "shell": "sh", "zsh": "sh",
	"markdown": "md", "md": "md", "lua": "lua", "r": "r", "dart": "dart", "vue": "vue", "svelte": "svelte",
	"dockerfile": "dockerfile", "graphql": "graphql", "mermaid": "mmd", "powershell": "ps1",
}

// w1SaveAsk asks where to save (tests replace it).
var w1SaveAsk = func(a *App, def string) (string, error) {
	if a.win == nil {
		return "", os.ErrInvalid
	}
	return mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: a.win, DefaultPath: def})
}

// w1SaveCodeBlock is the code block's Download: the Save dialog for
// file.<ext>, then the block's text written there.
func (a *App) w1SaveCodeBlock(lang, code string) {
	ext := w1CodeExt[strings.ToLower(lang)]
	if ext == "" {
		ext = "txt"
	}
	go func() {
		dir, _ := os.UserHomeDir()
		path, err := w1SaveAsk(a, filepath.Join(dir, "Downloads", "file."+ext))
		if err != nil || path == "" {
			return
		}
		if err := os.WriteFile(path, []byte(code), 0o644); err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

// w1Ctx is a short context for a dock request.
func (a *App) w1Ctx(d time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(artCtx(a), d)
}

// w1AnnotateImage is ImagePreview's openAnnotate: the previewed image goes
// to the lightbox in annotate mode for the dock's thread.
func (a *App) w1AnnotateImage(c *ui.Context, s *artState) {
	v := &s.files.view
	cl := s.cl(a)
	if c1ArtIsAbs(v.path) {
		cl = s.extCl(a)
	}
	if s.threadID == "" || cl == nil || v.path == "" {
		return
	}
	u := cl.ArtBinaryURL(s.wsID, v.path)
	if c1ArtIsAbs(v.path) {
		u = cl.ArtExternalBinaryURL(v.path)
	}
	name := path.Base(filepath.ToSlash(v.path))
	if name == "" || name == "." || name == "/" {
		name = "image"
	}
	a.msgLightbox(c, u, name, s.threadID, true)
}
