package app

// The files an agent hands over in its reply — the PDF it exported, the
// sheet it filled in — show under the reply as cards that open them, as
// a file `alma send file` sends shows in Alma's own chat. Source files a
// reply cites stay links in its text.

import (
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdcLoosePath is whether s reads as a whole absolute path, whatever its
// name has in it (spaces, Chinese, brackets): the ones hdcCodePathRe, made
// for source paths, leaves out.
func hdcLoosePath(s string) bool {
	if len(s) < 3 || len(s) > 1024 || strings.ContainsAny(s, "\n`<>|*?\"") || strings.Contains(s, "://") {
		return false
	}
	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "~/") {
		return !strings.HasSuffix(s, "/")
	}
	if strings.HasPrefix(s, `~\`) { // the home folder as Windows writes it
		return !strings.HasSuffix(s, `\`)
	}
	return runtime.GOOS == "windows" && len(s) > 3 && s[1] == ':' && (s[2] == '\\' || s[2] == '/')
}

// hdcBarePath is the path a line of a reply is, when it is nothing else
// (perhaps a list item, perhaps ending in a full stop); "" when it is not.
func hdcBarePath(line string) string {
	t := strings.TrimSpace(line)
	for _, pre := range []string{"- ", "* ", "+ "} {
		t = strings.TrimPrefix(t, pre)
	}
	t = strings.TrimRight(t, " 。.,，:：;；")
	if hdcLoosePath(t) {
		return t
	}
	return ""
}

// hdcDeliverable is whether abs is a file handed to the user, not a
// source file the reply cites: a document, sheet, deck, archive, media,
// or a text file outside the agent's folder.
func hdcDeliverable(abs, cwd string) bool {
	switch msgFileKind(abs) {
	case "pdf", "artifactDocument", "spreadsheet", "presentation", "folder", "notebook":
		return true
	case "image":
		return false // shown as a picture already
	case "document", "html", "json", "yaml", "toml":
		_, in := c1ArtRelPath(abs, cwd)
		return !in
	case "file":
		switch msgExt(abs) {
		case "mp4", "mov", "m4v", "webm", "mkv", "mp3", "m4a", "wav", "aac", "flac", "ogg", "opus",
			"dmg", "pkg", "apk", "aab", "ipa", "exe", "msi", "deb", "rpm", "appimage",
			"epub", "key", "pages", "numbers", "odt", "ods", "odp", "sketch", "fig", "psd", "ai", "eps":
			return true
		}
	}
	return false
}

type hdcCardsE struct {
	files []string
	at    time.Time
	finds uint64 // pathLateFinds when it was made
}

type hdcReplyFilesKey struct {
	cwd  string
	home string
	text string
}

var (
	hdcCardsMu   sync.Mutex
	hdcCardsM    = map[hdcReplyFilesKey]hdcCardsE{}
	hdcCardsPrev = map[hdcReplyFilesKey]hdcCardsE{}
)

// hdcReplyFiles is the files a reply in cwd hands over. Kept per reply; a
// reply that names none is read again after a few seconds, as the agent
// may be about to write the file.
func hdcReplyFiles(text, cwd, home string) []string {
	if cwd == "" || !strings.Contains(text, "/") {
		return nil
	}
	key := hdcReplyFilesKey{cwd: cwd, home: home, text: text}
	hdcCardsMu.Lock()
	e, ok := hdcCardsM[key]
	if !ok {
		if e, ok = hdcCardsPrev[key]; ok {
			if len(hdcCardsM) >= 512 {
				hdcCardsPrev = hdcCardsM
				hdcCardsM = make(map[hdcReplyFilesKey]hdcCardsE, 64)
			}
			hdcCardsM[key] = e
		}
	}
	hdcCardsMu.Unlock()
	finds := pathLateFinds.Load()
	if ok && e.finds == finds && (len(e.files) > 0 || time.Since(e.at) < 5*time.Second) {
		return e.files
	}
	var files []string
	for _, abs := range outReplyLinks(text, cwd, home) {
		if hdcDeliverable(abs, cwd) {
			files = append(files, abs)
		}
	}
	hdcCardsMu.Lock()
	if len(hdcCardsM) >= 512 {
		hdcCardsPrev = hdcCardsM
		hdcCardsM = make(map[hdcReplyFilesKey]hdcCardsE, 64)
	}
	hdcCardsM[key] = hdcCardsE{files, time.Now(), finds}
	hdcCardsMu.Unlock()
	return files
}

// hdcFileCards puts the cards of the files a reply hands over under it.
func (a *App) hdcFileCards(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, text string) {
	if ps.sel == nil || ps.sel.Remote {
		return
	}
	files := hdcReplyFiles(text, ps.sel.Pane.Cwd, hdcHome())
	if len(files) == 0 {
		return
	}
	ui.Column(c.Key("hdc-files")).Gap(6.5).FillWidth().MaxWidth(440).Margin(3.25, 0, 0, 0).Children(func() {
		for _, abs := range files {
			if ps.sentFiles[abs] {
				continue // its card is with the call that sent it
			}
			ui.Column(c.Key(abs)).FillWidth().Children(func() { a.hdcFileCard(c, p, abs) })
		}
	})
}

// hdcFileCard is one file's card: a click opens it in its app.
func (a *App) hdcFileCard(c *ui.Context, p *theme.Palette, abs string) {
	title := filepath.Base(abs)
	kind := msgFileKind(abs)
	sub := filepath.Dir(abs)
	if home := hdcHome(); home != "" && strings.HasPrefix(sub, home+string(filepath.Separator)) {
		sub = "~" + sub[len(home):]
	}
	if ext := strings.ToUpper(msgExt(abs)); ext != "" {
		switch kind {
		case "artifactDocument", "document", "pdf":
			sub = i18n.T("chat.endResource.documentFileType", "Document · {{extension}}", "extension", ext)
		case "spreadsheet":
			sub = i18n.T("chat.endResource.spreadsheetFileType", "Spreadsheet · {{extension}}", "extension", ext)
		case "presentation":
			sub = i18n.T("chat.endResource.presentationFileType", "Slides · {{extension}}", "extension", ext)
		case "folder":
			sub = i18n.T("chat.endResource.archiveFileType", "Archive · {{extension}}", "extension", ext)
		}
	}
	open := func() {
		if webFileUI {
			a.webDownloadPath(a.hdcSide(), abs)
			return
		}
		if mygo.App.IsReady() {
			_ = a.sideOpenPath(a.hdcSide(), abs) // a remote pane's file is on its computer
		}
	}
	reveal := func() {
		if mygo.App.IsReady() {
			a.sideReveal(a.hdcSide(), abs)
		}
	}
	revealLabel := fileRevealLabel() // hdc_linkmenu.go
	onArrow := reveal
	arrowLabel := revealLabel
	if webFileUI {
		onArrow = open
		arrowLabel = webDownloadLabel()
	}
	a.w5CardShell(c, p, func() { ui.Image(c, msgFileIcon(kind)).Size(18, 18) }, title, abs, nil, sub,
		i18n.T("chat.endResource.openResource", "Open {{filename}}", "filename", title), open, onArrow, arrowLabel,
		func(mn *ui.Menu) {
			if webFileUI {
				if mn.Item(webDownloadLabel()).Chosen() {
					open()
				}
			} else {
				if mn.Item(i18n.T("chat.endResource.openInApp", "Open in default app")).Chosen() {
					open()
				}
				if mn.Item(revealLabel).Chosen() {
					reveal()
				}
			}
			mn.Separator()
			if mn.Item(i18n.T("chat.endResource.copyPath", "Copy path")).Chosen() {
				c.WriteClipboard(abs)
			}
		})
}

// ---- alma send ----

// hdcSentFiles is the files a finished shell call sent the user with
// `alma send file|photo|widget …` (electron/herdr/send-skill.ts teaches
// agents in herdr panes to): absolute paths, in order.
func hdcSentFiles(t *herdr.ToolCall) []string {
	var out []string
	for _, s := range hdcSentCalls(t) {
		out = append(out, s.path)
	}
	return out
}

// hdcSent is one file an `alma send` gave the user; a widget's is a page
// the chat draws (hdc_widget.go), titled by the words after its path.
type hdcSent struct {
	path   string
	widget bool
	title  string
	call   string // the tool call that sent it: a file sent twice is two widgets
}

// A POSIX path sent to a Windows client belongs to the pane's host.
// Only a widget fetched from that host may use it, never a local file open.
func (s hdcSent) usableIn(sel *hdcSel) bool {
	return filepath.IsAbs(s.path) || (s.widget && strings.HasPrefix(s.path, "/") && hdcWidgetSrcOf(sel, s.path).far)
}

// hdcSentCalls is what a finished shell call sent, in order: the lines
// `alma send` printed when it has them, the command line otherwise.
//
// The CLI's own "✅ Sent <path> to the user: …" lines come first: a
// command naming the file through "$F", $(pwd)/…, cd and a relative path,
// or after a heredoc whose page has an apostrophe in it, hid the file from
// the command line, and every widget an agent sent after its first few
// tests said "Sent" and drew nothing (Discord/GitHub: RRR, #936).
func hdcSentCalls(t *herdr.ToolCall) []hdcSent {
	if t == nil || !t.Done {
		return nil
	}
	fromCmd := hdcSentCmd(t)
	if out := hdcSentOutput(t.Result); len(out) > 0 {
		for i := range out {
			out[i].call = t.ID
			for _, c := range fromCmd {
				if c.path == out[i].path && c.widget == out[i].widget {
					out[i].title = c.title
					break
				}
			}
		}
		return out
	}
	if t.IsError {
		return nil
	}
	for i := range fromCmd {
		fromCmd[i].call = t.ID
	}
	return fromCmd
}

// hdcSentLine is the line `alma send` prints in a herdr pane (bin/alma).
var hdcSentLine = lazyre.New(`(?m)^✅ Sent (.+) to the user: (their Alma chat draws it as a live widget|it shows in their Alma chat as a file they can open)\.\s*$`)

// hdcSentOutput is what a call's output says `alma send` sent.
func hdcSentOutput(out string) []hdcSent {
	if !strings.Contains(out, "to the user: ") {
		return nil
	}
	var sent []hdcSent
	for _, m := range hdcSentLine.FindAllStringSubmatch(out, -1) {
		// No cwd or home: accept absolute paths only, including a remote
		// pane's POSIX paths even when the client runs on Windows.
		p := hdcResolvePath(strings.TrimSpace(m[1]), "", "")
		if p == "" { // an older CLI's bare file name
			continue
		}
		sent = append(sent, hdcSent{path: p, widget: strings.HasSuffix(m[2], "live widget")})
	}
	return sent
}

// hdcSentCmd is what a shell call's command line sends.
func hdcSentCmd(t *herdr.ToolCall) []hdcSent {
	if t.Name != "Bash" {
		return nil
	}
	cmd, _ := t.Input["command"].(string)
	if !strings.Contains(cmd, "send") {
		return nil
	}
	words := hdcShellWords(cmd)
	var out []hdcSent
	for i := 0; i+2 < len(words); i++ {
		w := words[i]
		if (w != "alma" && !strings.HasSuffix(w, "/alma")) || words[i+1] != "send" {
			continue
		}
		if i > 0 { // a command, not a word of another's
			switch words[i-1] {
			case "&&", "||", ";", "|", "&":
			default:
				continue
			}
		}
		switch words[i+2] {
		case "file", "document", "doc", "photo", "image", "audio", "music", "video", "widget":
		default:
			continue
		}
		widget := words[i+2] == "widget"
		for j := i + 3; j < len(words); j++ {
			a := words[j]
			if hdcShellOp(a) {
				break
			}
			if a == "--chat" || a == "--thread" || a == "--text" {
				j++
				continue
			}
			if strings.HasPrefix(a, "~/") {
				if h := hdcHome(); h != "" {
					a = filepath.Join(h, a[2:])
				}
			}
			if p := hdcResolvePath(a, "", ""); p != "" {
				s := hdcSent{path: p, widget: widget}
				if widget {
					var title []string
					for k := j + 1; k < len(words) && !hdcShellOp(words[k]); k++ {
						title = append(title, words[k])
					}
					s.title = strings.Join(title, " ")
				}
				out = append(out, s)
			}
			break
		}
	}
	return out
}

func hdcShellOp(w string) bool {
	return w == "&&" || w == "||" || w == ";" || w == "|" || w == "&"
}

// hdcShellWords splits a command line as a shell would its words: quotes
// and backslashes, with && || ; | & and newlines words of their own, and
// redirections left out.
func hdcShellWords(s string) []string {
	var words []string
	var b strings.Builder
	// quoted: part of the word was quoted, so its digits are no descriptor.
	// target: the next word is where a redirection goes.
	in, quoted, target := false, false, false
	flush := func() {
		if in {
			if !target {
				words = append(words, b.String())
			}
			b.Reset()
			in, quoted, target = false, false, false
		}
	}
	rs := []rune(s)
	for i := 0; i < len(rs); i++ {
		r := rs[i]
		switch {
		case r == '\'':
			in, quoted = true, true
			for i++; i < len(rs) && rs[i] != '\''; i++ {
				b.WriteRune(rs[i])
			}
		case r == '"':
			in, quoted = true, true
			for i++; i < len(rs) && rs[i] != '"'; i++ {
				if rs[i] == '\\' && i+1 < len(rs) && strings.ContainsRune("\"\\$`", rs[i+1]) {
					i++
				}
				b.WriteRune(rs[i])
			}
		case r == '\\' && i+1 < len(rs):
			i++
			if rs[i] != '\n' {
				in, quoted = true, true
				b.WriteRune(rs[i])
			}
		case r == ' ' || r == '\t':
			flush()
		case r == '\n' || r == ';':
			flush()
			target = false
			words = append(words, ";")
		case r == '<' || r == '>':
			// 2>&1, >/dev/null, &>log: the digits right before it are its own.
			if in && !quoted && strings.Trim(b.String(), "0123456789") == "" {
				b.Reset()
				in = false
			}
			flush()
			for i+1 < len(rs) && strings.ContainsRune("<>&|", rs[i+1]) {
				i++
			}
			target = true
		case r == '&' && i+1 < len(rs) && rs[i+1] == '>':
			flush()
		case r == '&' || r == '|':
			flush()
			target = false
			op := string(r)
			if i+1 < len(rs) && rs[i+1] == r {
				op += string(r)
				i++
			}
			words = append(words, op)
		default:
			in = true
			b.WriteRune(r)
		}
	}
	flush()
	return words
}

// hdcSentCards shows, under a group of steps, the files its calls sent:
// pictures as pictures, other files as cards.
func (a *App) hdcSentCards(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, g []herdr.ChatItem) {
	var files []hdcSent
	for i := range g {
		if g[i].Kind == herdr.KindTool {
			for _, s := range hdcSentCalls(g[i].Tool) {
				if s.usableIn(ps.sel) {
					files = append(files, s)
				}
			}
		}
	}
	if len(files) == 0 || ps.sel == nil {
		return
	}
	if ps.sentFiles == nil {
		ps.sentFiles = map[string]bool{}
	}
	ui.Column(c.Key("hdc-sent")).Gap(6.5).FillWidth().Children(func() {
		for _, s := range files {
			abs := s.path
			ps.sentFiles[abs] = true
			if s.widget {
				// Drawn from the pane's own computer, or a note saying why not.
				a.hdcWidget(c, p, ps, s) // hdc_widget.go
				continue
			}
			if msgFileKind(abs) == "image" {
				a.hdcImageCol(c, p, ps, abs, 260)
				continue
			}
			if ps.sel.Remote {
				continue // on the other computer: not here to open
			}
			ui.Column(c.Key(abs)).FillWidth().MaxWidth(440).Children(func() { a.hdcFileCard(c, p, abs) })
		}
	})
}
