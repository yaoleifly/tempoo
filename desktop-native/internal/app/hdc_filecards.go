package app

// The files an agent hands over in its reply — the PDF it exported, the
// sheet it filled in — show under the reply as rows that open them, as
// a file `alma send file` sends shows in Alma's own chat. Source files a
// reply cites stay links in its text.

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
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
	var files []string
	for _, abs := range hdcReplyFiles(text, ps.sel.Pane.Cwd, hdcHome()) {
		if !ps.sentFiles[abs] { // else its card is with the call that sent it
			files = append(files, abs)
		}
	}
	if len(files) == 0 {
		return // an empty column would still take a gap
	}
	replyRows(c.Key("hdc-files"), p, len(files), func(i int) {
		a.hdcFileCardFor(c.Key(files[i]), p, nil, files[i], "")
	})
}

// hdcDirName is the parent directory of a POSIX or Windows path.
func hdcDirName(p string) string {
	t := strings.TrimRight(p, `/\`)
	i := strings.LastIndexAny(t, `/\`)
	if i < 0 {
		return "."
	}
	if i == 0 {
		return t[:1]
	}
	if i == 2 && len(t) > 2 && t[1] == ':' {
		return t[:3]
	}
	return t[:i]
}

// hdcFileCardFor is one file's row (reply_rows.go), on sel's computer (nil:
// this one), with what the agent said the file is under its name: a click
// opens it in its app. On a remote pane or hc machine, opening or revealing
// downloads the file via the pane's sent-file route first.
func (a *App) hdcFileCardFor(c *ui.Context, p *theme.Palette, sel *hdcSel, abs, caption string) {
	far := sel != nil && (sel.Remote || sel.Machine != "")
	title := rcBase(abs)
	home := ""
	if !far {
		home = hdcHome()
	}
	place := replyFilePlace(abs, title, home)
	open := func() {
		if webFileUI {
			a.webDownloadPath(a.hdcSide(), abs)
			return
		}
		if mygo.App.IsReady() {
			if far && hdcSentURL(sel, abs) != "" {
				a.hdcSentOpen(sel, abs, false)
				return
			}
			_ = a.sideOpenPath(a.hdcSide(), abs) // a remote pane's file is on its computer
		}
	}
	reveal := func() {
		if mygo.App.IsReady() {
			if far && hdcSentURL(sel, abs) != "" {
				a.hdcSentOpen(sel, abs, true)
				return
			}
			a.sideReveal(a.hdcSide(), abs)
		}
	}
	revealLabel := fileRevealLabel() // hdc_linkmenu.go
	act := &replyAction{icon: luFolder, label: revealLabel, run: reveal}
	if webFileUI {
		act = nil // a click on the row downloads it
	}
	it := replyItem{
		mark:    func() { ui.Image(c, msgFileIcon(msgFileKind(abs))).Size(replyMark, replyMark) },
		title:   title,
		tip:     func(t ui.Element) { t.Tooltip(abs) },
		place:   place,
		caption: caption,
		label:   i18n.T("chat.endResource.openResource", "Open {{filename}}", "filename", title),
		about:   place,
		act:     act,
		menu: func(mn *ui.Menu) {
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
		},
	}
	if !far && !webFileUI {
		it.state = replyFileSize(c, p, abs)
	}
	if replyRowView(c, p, it) {
		open()
	}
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
// the chat draws (hdc_widget.go).
type hdcSent struct {
	path    string
	widget  bool
	caption string // what the agent said the file is; a widget's title
	call    string // the tool call that sent it: a file sent twice is two widgets
}

// A remote pane's path belongs to that host (POSIX or Windows alike);
// a local pane's path must be native-absolute on this computer.
func (s hdcSent) usableIn(sel *hdcSel) bool {
	if hdcWidgetSrcOf(sel, s.path).far {
		return rcIsAbs(s.path)
	}
	return filepath.IsAbs(s.path)
}

// hdcResolveSentPath cleans an absolute sent path from any OS (POSIX `/…`,
// Windows `C:\…` or `C:/…`, UNC `\\…`), returning "" for relative paths or
// bare file names.
func hdcResolveSentPath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if p := hdcResolvePath(raw, "", ""); p != "" {
		return p
	}
	if rcIsAbs(raw) {
		return raw
	}
	return ""
}

// hdcSentCalls is what a finished shell call sent, in order: the lines
// `alma send` printed when it has them, the command line otherwise.
//
// The CLI's own "✅ Sent <path> to the user: …" lines come first: a
// command naming the file through "$F", $(pwd)/…, cd and a relative path,
// or after a heredoc whose page has an apostrophe in it, hid the file from
// the command line, and every widget an agent sent after its first few
// tests said "Sent" and drew nothing (Discord/GitHub: RRR, #936).
//
// The caption is on the line after it; a CLI from before captions printed
// none, and there it is the words the command line has after the path.
func hdcSentCalls(t *herdr.ToolCall) []hdcSent {
	if t == nil || !t.Done {
		return nil
	}
	fromCmd := hdcSentCmd(t)
	if out := hdcSentOutput(t.Result); len(out) > 0 {
		for i := range out {
			out[i].call = t.ID
			for j, c := range fromCmd {
				if c.path == out[i].path && c.widget == out[i].widget {
					if out[i].caption == "" {
						out[i].caption = c.caption
					}
					fromCmd = slices.Delete(fromCmd, j, j+1) // one send, one line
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

// hdcSentLine is the line `alma send` prints in a herdr pane (bin/alma), with
// the caption line right after it.
var hdcSentLine = lazyre.New(`(?m)^✅ Sent (.+) to the user: (their Alma chat draws it as a live widget|it shows in their Alma chat as a file they can open)\.[ \t\r]*$(?:\nCaption: (.*)$)?`)

// hdcSentOutput is what a call's output says `alma send` sent.
func hdcSentOutput(out string) []hdcSent {
	if !strings.Contains(out, "to the user: ") {
		return nil
	}
	var sent []hdcSent
	for _, m := range hdcSentLine.FindAllStringSubmatch(out, -1) {
		// No cwd or home: accept absolute paths only, including a remote
		// pane's POSIX or Windows paths across platforms.
		p := hdcResolveSentPath(m[1])
		if p == "" { // an older CLI's bare file name
			continue
		}
		sent = append(sent, hdcSent{path: p, widget: strings.HasSuffix(m[2], "live widget"), caption: strings.TrimSpace(m[3])})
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
		// As bin/alma reads them: the path, then the caption's words, with
		// flags anywhere among them.
		var pos []string
		flag := ""
		for j := i + 3; j < len(words) && !hdcShellOp(words[j]); j++ {
			switch words[j] {
			case "--caption", "--chat", "--thread", "--text", "--asset", "--desc", "--description", "--id", "--card-id":
				if j+1 < len(words) && !hdcShellOp(words[j+1]) {
					j++
					if words[j-1] == "--caption" {
						flag = words[j]
					}
				}
			default:
				pos = append(pos, words[j])
			}
		}
		if len(pos) == 0 {
			continue
		}
		file := pos[0]
		if strings.HasPrefix(file, "~/") {
			if h := hdcHome(); h != "" {
				file = filepath.Join(h, file[2:])
			}
		}
		p := hdcResolveSentPath(file)
		if p == "" {
			continue
		}
		caption := flag
		if caption == "" {
			caption = strings.Join(pos[1:], " ")
		}
		caption = strings.Join(strings.Fields(caption), " ")
		if hdcSentShellVar.MatchString(caption) {
			caption = "" // "$NOTE" is what the shell was told, not what was said
		}
		out = append(out, hdcSent{path: p, widget: words[i+2] == "widget", caption: caption})
	}
	return out
}

// hdcSentShellVar is a caption the shell still had to fill in.
var hdcSentShellVar = lazyre.New("\\$[A-Za-z_{(]|`")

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

// hdcSentURL is the pane's host URL serving a file its agent sent
// (/api/herdr/sent, or /api/herdr/machine/read for an hc machine's pane).
func hdcSentURL(sel *hdcSel, abs string) string {
	if sel == nil || sel.Backend == nil || abs == "" {
		return ""
	}
	if sel.Machine != "" {
		q := url.Values{"machine": {sel.Machine}, "path": {abs}}
		return sel.Backend.URL("/api/herdr/machine/read?" + q.Encode())
	}
	if sel.Pane.ID == "" {
		return ""
	}
	return sel.Backend.URL("/api/herdr/sent?pane=" + herdr.EncodeURIComponent(sel.Pane.ID) + "&path=" + herdr.EncodeURIComponent(abs))
}

// hdcSentDownload fetches a sent file from sel's host into this computer's
// remote-file cache so the OS can open or reveal it.
func (a *App) hdcSentDownload(sel *hdcSel, abs string) (string, error) {
	u := hdcSentURL(sel, abs)
	if u == "" {
		return "", os.ErrNotExist
	}
	sum := sha256.Sum256([]byte(sel.HostID + "\x00" + sel.Machine + "\x00" + abs))
	dir := filepath.Join(os.TempDir(), "alma-remote", hex.EncodeToString(sum[:8]))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := rcBase(abs)
	if name == "" || name == "." || name == ".." {
		name = "file"
	}
	out := filepath.Join(dir, name)
	req, err := http.NewRequestWithContext(a.ctx, http.MethodGet, u, nil)
	if err != nil {
		return "", err
	}
	var hc http.Client
	if sel.Backend.HTTP != nil {
		hc = *sel.Backend.HTTP
	}
	hc.Timeout = 0
	resp, err := hc.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return "", fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(dir, ".part-*")
	if err != nil {
		return "", err
	}
	tmpPath := tmp.Name()
	_, cpErr := io.Copy(tmp, resp.Body)
	closeErr := tmp.Close()
	if cpErr != nil {
		_ = os.Remove(tmpPath)
		return "", cpErr
	}
	if closeErr != nil {
		_ = os.Remove(tmpPath)
		return "", closeErr
	}
	if err := os.Rename(tmpPath, out); err != nil {
		_ = os.Remove(tmpPath)
		return "", err
	}
	return out, nil
}

// plain reports a file that shows as a row, not drawn in the chat itself.
func (s hdcSent) plain() bool {
	return !s.widget && msgFileKind(s.path) != "image" && !cvIsVideo("", s.path)
}

// hdcSentOpen downloads a remote pane's sent file and opens or reveals it.
func (a *App) hdcSentOpen(sel *hdcSel, abs string, reveal bool) {
	sd := rcSide{remote: true, host: sel.HostID, name: sel.HostName}
	if sel.Machine != "" {
		sd.host = sel.HostID + "/" + sel.Machine
		sd.name = sel.Machine
	}
	go func() {
		local, err := a.hdcSentDownload(sel, abs)
		if err != nil {
			a.update(func() { a.sideFileError(sd, abs, err) })
			return
		}
		a.update(func() {
			if reveal {
				mygo.Shell.ShowItemInFolder(local)
			} else {
				_ = mygo.Shell.OpenPath(local)
			}
		})
	}()
}

// hdcSentVideo plays a video sent via `alma send video|file` inline in the
// herdr chat, proxied through apServer so both local and remote panes seek
// cleanly with Range requests.
func (a *App) hdcSentVideo(c *ui.Context, p *theme.Palette, ps *hdcPaneSt, s hdcSent, idx int) {
	abs := s.path
	u := hdcSentURL(ps.sel, abs)
	if u == "" && !ps.sel.Remote && ps.sel.Machine == "" {
		u = abs
	}
	if u == "" {
		replyRows(c, p, 1, func(int) { a.hdcFileCardFor(c, p, ps.sel, abs, s.caption) })
		return
	}
	maxH := ps.chatH * .6
	if maxH <= 0 {
		maxH = 360
	}
	key := "hdc-vid:" + ps.key + ":" + s.call + ":" + strconv.Itoa(idx) + ":" + abs
	ui.Box(c.Key("vid:" + s.call + ":" + strconv.Itoa(idx) + ":" + abs)).AlignSelf(ui.Start).MaxWidthPercent(100).Children(func() {
		a.cvInlineVideo(c, p, key, u, cvVidMaxW, maxH)
	})
	hdcSentCaption(c, p, s.caption)
}

// hdcSentCaption is what the agent said a sent picture or video is, right
// under it, as wide as a file's card gets.
func hdcSentCaption(c *ui.Context, p *theme.Palette, caption string) {
	if caption == "" {
		return
	}
	ui.Text(c, caption).FontSize(11.5).LineHeight(1.4).TextColor(p.MutedForeground).MaxWidth(440).Margin(chatTight, 0, 0, 0)
}

// hdcSentCards shows, under a group of steps, the files its calls sent:
// widgets drawn inline, pictures as pictures, videos as inline players,
// and other files as rows, those sent one after another on one surface (on
// both local and remote panes).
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
	ui.Column(c.Key("hdc-sent")).Gap(chatStep).FillWidth().Children(func() {
		for i, n := 0, 0; i < len(files); i += n {
			s, abs := files[i], files[i].path
			ps.sentFiles[abs] = true
			n = 1
			if s.widget {
				// Drawn from the pane's own computer, or a note saying why not.
				a.hdcWidget(c, p, ps, s) // hdc_widget.go
				continue
			}
			cell := ui.Column(c.Key(fmt.Sprintf("%d:%s", i, abs))).FillWidth()
			switch {
			case msgFileKind(abs) == "image":
				cell.Children(func() {
					if a.hdcSentImage(c, p, ps, abs, 260) {
						hdcSentCaption(c, p, s.caption)
						return
					}
					// Deleted since, or not readable: its card says so much,
					// where nothing left a blank as tall as the gaps around it.
					replyRows(c.Key("card"), p, 1, func(int) { a.hdcFileCardFor(c, p, ps.sel, abs, s.caption) })
				})
			case cvIsVideo("", abs):
				cell.Children(func() { a.hdcSentVideo(c, p, ps, s, i) })
			default:
				for i+n < len(files) && files[i+n].plain() {
					ps.sentFiles[files[i+n].path] = true
					n++
				}
				cell.Children(func() {
					replyRows(c, p, n, func(k int) {
						f := files[i+k]
						a.hdcFileCardFor(c.Key(fmt.Sprintf("%d:%s", k, f.path)), p, ps.sel, f.path, f.caption)
					})
				})
				continue
			}
			// A caption keeps to its picture, not to what comes next.
			if s.caption != "" && i < len(files)-1 {
				cell.Margin(0, 0, chatTight, 0)
			}
		}
	})
}
