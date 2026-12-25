package app

// The thread menu's Export saves a conversation to a file (Discord:
// flydreamu2: Share as image… was the only way out, and a conversation of
// a hundred turns can't be archived or moved to notes that way):
//
//   - Markdown: the words only, as Copy › Conversation copies them;
//   - Markdown with thinking and tools: each turn's reasoning and tool
//     calls too (input and output), for going over how a task was done;
//   - JSON: the thread and its messages as the server keeps them.
//
// The whole active path is fetched, never the open view's window of it.

import (
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// What Export writes.
const (
	exMarkdown = iota
	exMarkdownFull
	exJSON
)

// exToolOutputMax caps one tool output in the full Markdown: a file read
// or a long command's output would bury the conversation.
const exToolOutputMax = 8000

// exSubMenu is the thread menu's Export submenu.
func (a *App) exSubMenu(c *ui.Context, p *theme.Palette, t *api.Thread, fs func(ui.Element) ui.Element, close func()) {
	items := []struct {
		key   string
		icon  *ui.SVG
		label string
		kind  int
	}{
		{"ex-md", luMessageSquare, i18n.T("sidebar.contextMenu.exportMarkdown", "Markdown"), exMarkdown},
		{"ex-md-full", artFIScrollText, i18n.T("sidebar.contextMenu.exportMarkdownFull", "Markdown with thinking and tools"), exMarkdownFull},
		{"ex-json", artFIFileJson, i18n.T("sidebar.contextMenu.exportJson", "JSON"), exJSON},
	}
	for _, it := range items {
		if fs(sbMenuItem(c, p, it.key, it.icon, p.Foreground, it.label+"…", p.Foreground, nil)).Clicked() {
			a.exExport(t.ID, sbTitle(t), it.kind)
			close()
		}
	}
}

// exSaveHook stands in for the save dialog and the write (tests).
var exSaveHook func(name string, data []byte) error

// exExport fetches threadID and saves it as kind.
func (a *App) exExport(threadID, title string, kind int) {
	if a.client == nil {
		return
	}
	cl, ctx, win := a.client, a.ctx, a.win
	go func() {
		tw, err := cl.Thread(ctx, threadID)
		var data []byte
		if err == nil {
			data, err = exRender(tw, title, kind)
		}
		if err == nil {
			name := exFileName(title, kind)
			if exSaveHook != nil {
				err = exSaveHook(name, data)
			} else {
				err = exSave(win, name, kind, data)
			}
		}
		if err != nil {
			a.update(func() { a.showError(err.Error()) })
		}
	}()
}

func exSave(win *mygo.Window, name string, kind int, data []byte) error {
	filter := mygo.FileFilter{Name: "Markdown", Extensions: []string{"md"}}
	if kind == exJSON {
		filter = mygo.FileFilter{Name: "JSON", Extensions: []string{"json"}}
	}
	path, err := mygo.Dialog.Save(mygo.SaveDialogOptions{Parent: win, DefaultPath: name, Filters: []mygo.FileFilter{filter}})
	if err != nil || path == "" {
		return err
	}
	return os.WriteFile(path, data, 0o644)
}

// exRender is the file's contents.
func exRender(tw *api.ThreadWithMessages, title string, kind int) ([]byte, error) {
	switch kind {
	case exJSON:
		b, err := json.MarshalIndent(tw, "", "  ")
		if err != nil {
			return nil, err
		}
		return append(b, '\n'), nil
	case exMarkdownFull:
		return []byte(exMarkdownAll(title, tw.Messages)), nil
	}
	return []byte(ux37Markdown(title, tw.Messages)), nil
}

var exUnsafeName = lazyre.New(`[\\/:*?"<>|\x00-\x1f]+`)

// exFileName is the suggested name: the title, made safe for a file.
func exFileName(title string, kind int) string {
	name := strings.TrimSpace(exUnsafeName.ReplaceAllString(title, " "))
	name = strings.Join(strings.Fields(name), " ")
	if r := []rune(name); len(r) > 80 {
		name = strings.TrimSpace(string(r[:80]))
	}
	name = strings.TrimLeft(name, ".")
	if name == "" {
		name = "Conversation"
	}
	if kind == exJSON {
		return name + ".json"
	}
	return name + ".md"
}

// exMarkdownAll is a conversation as Markdown with every part of each
// turn: its words, its thinking (folded), its tool calls with their input
// and output, and its files by name.
func exMarkdownAll(title string, msgs []api.Message) string {
	var b strings.Builder
	if t := strings.TrimSpace(title); t != "" {
		b.WriteString("# " + t + "\n")
	}
	for i := range msgs {
		m := &msgs[i]
		who := "Assistant"
		switch m.Role() {
		case "user":
			who = "You"
		case "system":
			continue
		}
		var body []string
		for _, pt := range m.Message.Parts {
			if s := exPart(pt); s != "" {
				body = append(body, s)
			}
		}
		if len(body) == 0 {
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## " + who + "\n\n" + strings.Join(body, "\n\n") + "\n")
	}
	return b.String()
}

// exPart is one part of a turn in the full Markdown, "" for one that says
// nothing (a step marker, an empty thought).
func exPart(pt api.Part) string {
	switch {
	case pt.Type == "text":
		return strings.TrimSpace(pt.Text)
	case pt.Type == "reasoning":
		t := strings.TrimSpace(pt.Text)
		if t == "" {
			return ""
		}
		return "<details>\n<summary>Thinking</summary>\n\n" + t + "\n\n</details>"
	case pt.Type == "file":
		name := pt.Filename
		if name == "" {
			name = pt.MediaType
		}
		if strings.HasPrefix(pt.URL, "http://") || strings.HasPrefix(pt.URL, "https://") {
			return fmt.Sprintf("[%s](%s)", name, pt.URL)
		}
		return "File: " + name // a data: URL is the file itself
	case pt.Type == "dynamic-tool" || strings.HasPrefix(pt.Type, "tool-"):
		name := pt.ToolName
		if name == "" {
			name = strings.TrimPrefix(pt.Type, "tool-")
		}
		var b strings.Builder
		b.WriteString("**Tool: " + name + "**")
		if in := exJSONText(pt.Input); in != "" {
			b.WriteString("\n\n" + exFence(in, "json"))
		}
		out := exJSONText(pt.Output)
		if pt.ErrorText != "" {
			out = pt.ErrorText
		}
		if out != "" {
			if r := []rune(out); len(r) > exToolOutputMax {
				out = string(r[:exToolOutputMax]) + "\n… (" + fmt.Sprint(len(r)-exToolOutputMax) + " more characters)"
			}
			label := "Output"
			if pt.ErrorText != "" {
				label = "Error"
			}
			b.WriteString("\n\n" + label + ":\n\n" + exFence(out, ""))
		}
		return b.String()
	}
	return ""
}

// exJSONText is a tool's input or output as text: a string as it is,
// anything else indented.
func exJSONText(raw json.RawMessage) string {
	if len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	return strings.TrimSpace(prettyJSON(raw))
}

// exFence fences s in backticks longer than any run inside it.
func exFence(s, lang string) string {
	n, run := 3, 0
	for _, r := range s {
		if r == '`' {
			run++
			if run >= n {
				n = run + 1
			}
		} else {
			run = 0
		}
	}
	f := strings.Repeat("`", n)
	return f + lang + "\n" + s + "\n" + f
}
