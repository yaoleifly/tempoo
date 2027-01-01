package app

// A message body of megabytes (a pasted log, a dumped file) is laid out
// as one paragraph after another by the text system, every line of it,
// and a long paragraph's line breaking grows faster than its length:
// 4.5 MB took the first frame minutes and every frame after it a third of
// a second (GitHub #392). The chat shows such a body's first msgRenderCap
// bytes, with a note under it and the whole text a click away: Open full
// text shows it in a dialog, a virtual list of its blocks, so only those in
// view are laid out (msgFullDialog). It used to write the text to a file
// and open that in the system's Markdown app, a jump out of Alma for what
// is only reading (Discord: Taichi94); that stays a button in the dialog.

import (
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/transfer"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// msgRenderCap is the most of one text the chat lays out.
const msgRenderCap = 64 << 10

// msgCapText returns the start of s the chat lays out, and whether that is
// less than s: s itself up to msgRenderCap bytes, else its first
// msgRenderCap bytes cut after a line when one ends in the second half of
// them, and never inside a character.
func msgCapText(s string) (string, bool) {
	if len(s) <= msgRenderCap {
		return s, false
	}
	cut := msgRenderCap
	if i := strings.LastIndexByte(s[:cut], '\n'); i >= cut/2 {
		cut = i + 1
	}
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut], true
}

// msgHugeNote is the line under a cut text: how much of it shows, and
// Open full text, which shows all of it in a dialog.
func (a *App) msgHugeNote(c *ui.Context, p *theme.Palette, fg ui.Color, key, shown, full string) {
	ui.Row(c.Key("huge:"+key)).Margin(chatBlock, 0, 0, 0).Gap(9.75).AlignItems(ui.Center).Wrap().Children(func() {
		ui.Text(c, i18n.T("chat.longMessage", "This message is long; showing the first {{shown}} of {{total}}.",
			"shown", w1FormatBytes(int64(len(shown))), "total", w1FormatBytes(int64(len(full))))).
			FontSize(textXs).LineHeight(lhXs).TextColor(fg)
		b := ui.Text(c, i18n.T("chat.openFullText", "Open full text")).FontSize(textXs).LineHeight(lhXs).
			FontWeight(500).TextColor(p.Primary).Underline().Cursor(ui.CursorPointer)
		// In the link colour, underlined: muted like the note beside it,
		// it read as more of the note and went unfound (Discord: Taichi94).
		if b.Hovered() {
			b.TextColor(p.Primary.Alpha(.8))
		}
		if b.Clicked() {
			a.msgOpenFull(key, full)
		}
	})
}

// msgFullUI is the full-text dialog: the text, cut into the blocks its
// list lays out one by one.
type msgFullUI struct {
	open   bool
	pres   presence
	key    string
	text   string
	blocks []string
	list   ui.ListState
	copied time.Time
}

func (a *App) msgOpenFull(key, text string) {
	f := &a.msgState().full
	if f.key != key || f.text != text {
		f.key, f.text, f.blocks, f.list = key, text, msgFullBlocks(text, msgFullBlock), ui.ListState{}
	}
	f.open = true
}

// msgFullBlock is about the most of the text one row of the dialog lays out.
const msgFullBlock = 4 << 10

// msgFullBlocks cuts s into pieces of about max bytes that render alone as
// they would in the whole: at a blank line outside a code fence when there
// is one, else at a line's end (a fence then closed and reopened in the
// next piece), and a line longer than max at a character. Text outside
// code fences joins back to s.
func msgFullBlocks(s string, max int) []string {
	var out []string
	var cur strings.Builder
	fence, opener := "", "" // the open fence, and the line that opened it
	flush := func() {
		if cur.Len() > 0 {
			out = append(out, cur.String())
			cur.Reset()
		}
	}
	for len(s) > 0 {
		line := s
		if i := strings.IndexByte(s, '\n'); i >= 0 {
			line = s[:i+1]
		}
		s = s[len(line):]
		t := strings.TrimLeft(line, " ")
		if f := msgFenceMark(t); f != "" {
			if fence == "" {
				fence, opener = f, strings.TrimRight(t, "\r\n")
			} else if strings.HasPrefix(t, fence) && strings.TrimSpace(strings.TrimLeft(t, fence[:1])) == "" {
				fence = ""
			}
		}
		inFence := fence != "" && msgFenceMark(t) == ""
		if len(line) > max && inFence && cur.Len() > 0 { // close the fence before the long line
			out = append(out, msgCloseFence(cur.String(), fence))
			cur.Reset()
		}
		for len(line) > max { // one line longer than a block: cut at a character
			flush()
			cut := max
			for cut > 0 && !utf8.RuneStart(line[cut]) {
				cut--
			}
			if inFence { // each piece a code block of its own
				out = append(out, opener+"\n"+line[:cut]+"\n"+fence+"\n")
			} else {
				out = append(out, line[:cut])
			}
			line = line[cut:]
			if len(line) <= max && inFence {
				cur.WriteString(opener + "\n")
			}
		}
		cur.WriteString(line)
		if cur.Len() >= max && fence == "" && strings.TrimSpace(line) == "" {
			flush()
		} else if cur.Len() >= 2*max && fence == "" {
			flush()
		} else if cur.Len() >= 4*max { // a fence too long to keep whole: close and reopen it
			out = append(out, msgCloseFence(cur.String(), fence))
			cur.Reset()
			cur.WriteString(opener + "\n")
		}
	}
	flush()
	return out
}

// msgCloseFence ends a piece cut inside a code block with its fence.
func msgCloseFence(head, fence string) string {
	if !strings.HasSuffix(head, "\n") {
		head += "\n"
	}
	return head + fence + "\n"
}

// msgFenceMark is the fence a line opens or closes (``` or ~~~, as long as
// it is), or "".
func msgFenceMark(t string) string {
	for _, ch := range []byte{'`', '~'} {
		n := 0
		for n < len(t) && t[n] == ch {
			n++
		}
		if n >= 3 {
			return t[:n]
		}
	}
	return ""
}

// msgFullDialog is the full text of a long message: its size and the
// actions on top (Copy, Open in default app), the text below as the chat
// shows prose.
func (a *App) msgFullDialog(c *ui.Context, p *theme.Palette) {
	s := a.msgState()
	f := &s.full
	_, wh := c.Size()
	msgDialog(c, p, "msg-full-dlg", &f.pres, f.open, func() { f.open = false }, msgFullDlgW, func() {
		ui.Row(c).Padding(13, 13, 9.75, 22.75).Gap(4.875).AlignItems(ui.Center).Children(func() {
			ui.Text(c, i18n.T("chat.openFullText", "Open full text")).FontSize(14.625).FontWeight(600).LineHeight(1.25).
				TextColor(p.Foreground).Shrink(0)
			ui.Text(c, w1FormatBytes(int64(len(f.text)))).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
				Grow(1).Margin(0, 0, 0, 4.875)
			copied := time.Since(f.copied) < 1500*time.Millisecond
			icon, label := luCopy, i18n.T("common.copy", "Copy")
			if copied {
				icon, label = luCheck, i18n.T("common.copied", "Copied")
				c.After(1500*time.Millisecond - time.Since(f.copied))
			}
			if apGhostBtn(c.Key("copy"), p, icon, 26, 14, label, false) {
				if err := mygo.Clipboard.Write(transfer.TextData(f.text)); err != nil {
					a.showError(err.Error())
				} else {
					f.copied = time.Now()
				}
			}
			if webFileUI {
				if apGhostBtn(c.Key("ext"), p, apIDownload, 26, 14, webDownloadLabel(), false) {
					key, text := f.key, f.text
					go func() {
						name := strings.Map(func(r rune) rune {
							if r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
								return r
							}
							return '-'
						}, key)
						if name == "" {
							name = "message"
						}
						path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: a.win, DefaultPath: name + ".md"})
						if err != nil || path == "" {
							return
						}
						if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
							a.update(func() { a.showError(err.Error()) })
						}
					}()
				}
			} else if apGhostBtn(c.Key("ext"), p, artGIExternalLink, 26, 14, i18n.T("chat.endResource.openInApp", "Open in default app"), false) {
				key, text := f.key, f.text
				go func() {
					path, err := msgWriteFullText(key, text)
					a.update(func() {
						if err != nil {
							a.showError(err.Error())
							return
						}
						_ = mygo.Shell.OpenPath(path)
					})
				}()
			}
			if apGhostBtn(c.Key("close"), p, luX, 26, 14, i18n.T("common.close", "Close"), false) {
				f.open = false
			}
		})
		blocks := f.blocks
		ui.List(c.Key("msg-full-list"), &f.list, len(blocks), func(i int) {
			ui.Column(c.Key(i)).Padding(0, 22.75).Children(func() {
				markdown.View(c, blocks[i], &s.prose)
			})
		}).Height(wh*0.78).FillWidth().Padding(0, 0, 13, 0)
	})
}

// msgFullDlgW is max-w-4xl: room for prose at its reading width.
const msgFullDlgW = 832

// msgWriteFullText writes text to a file of its own under the temporary
// directory, named for key, and returns its path.
func msgWriteFullText(key, text string) (string, error) {
	dir := filepath.Join(os.TempDir(), "alma-messages")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	name := strings.Map(func(r rune) rune {
		if r == '-' || r == '_' || (r >= '0' && r <= '9') || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') {
			return r
		}
		return '-'
	}, key)
	path := filepath.Join(dir, name+".md")
	return path, os.WriteFile(path, []byte(text), 0o600)
}
