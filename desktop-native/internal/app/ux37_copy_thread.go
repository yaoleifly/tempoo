package app

// T3Code's thread menu copies the thread's Path, Branch, the Thread
// itself and its ID (threadActionMenu's Copy submenu). Alma's menu copied
// only the ID. Now the menu's Copy opens a submenu:
//
//   - Conversation: the thread as Markdown (its title, then each turn
//     under a "## You" / "## Assistant" heading), from the loaded thread
//     when it is open, else fetched;
//   - Path: the project folder, for a thread in a project;
//   - Thread ID.
//
// The palette's Copy Conversation as Markdown does the first for the
// open thread.

import (
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	luHash = lucide(`<line x1="4" x2="20" y1="9" y2="9"></line><line x1="4" x2="20" y1="15" y2="15"></line><line x1="10" x2="8" y1="3" y2="21"></line><line x1="16" x2="14" y1="3" y2="21"></line>`)
)

// ux37Pending is text to copy, written by the next frame's context
// (copies made off the frame: a fetched conversation, the palette).
var ux37Pending *string

// ux37Clip is the clipboard write (a test swaps it).
var ux37Clip = func(s string) { ux37Pending = &s }

func ux37Flush(c *ui.Context) {
	if ux37Pending != nil {
		c.WriteClipboard(*ux37Pending)
		ux37Pending = nil
	}
}

func init() {
	palHooks["action:copy-conversation"] = func(a *App) { a.ux37CopyConversation(a.current) }
	paletteActions = append(paletteActions,
		paletteActionItem{id: "action:copy-conversation", labelKey: "sidebar.contextMenu.copyConversationMd", label: "Copy Conversation as Markdown",
			keywords: []string{"copy", "markdown", "export", "conversation", "thread", "transcript"}, icon: luCopy, needsThread: true})
}

// ux37Markdown is a conversation as Markdown.
func ux37Markdown(title string, msgs []api.Message) string {
	var b strings.Builder
	if t := strings.TrimSpace(title); t != "" {
		b.WriteString("# " + t + "\n")
	}
	for i := range msgs {
		m := &msgs[i]
		t := strings.TrimSpace(messageText(m))
		if t == "" {
			continue
		}
		who := "Assistant"
		switch m.Role() {
		case "user":
			who = "You"
		case "system":
			continue
		}
		if b.Len() > 0 {
			b.WriteString("\n")
		}
		b.WriteString("## " + who + "\n\n" + t + "\n")
	}
	return b.String()
}

// ux37Copy writes s. A routine copy shows no toast (after T3Code #36527).
func (a *App) ux37Copy(s string) {
	ux37Clip(s)
	if a.win != nil {
		a.win.Invalidate()
	}
}

// ux37CopyConversation copies threadID as Markdown.
func (a *App) ux37CopyConversation(threadID string) {
	t := a.threadByID(threadID)
	if t == nil {
		return
	}
	title := sbTitle(t)
	if ts := a.states[threadID]; ts != nil && ts.data != nil {
		a.ux37Copy(ux37Markdown(title, a.shownMsgs(ts)))
		return
	}
	if a.client == nil {
		return
	}
	cl, ctx := a.client, a.ctx
	go func() {
		tw, err := cl.Thread(ctx, threadID)
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
				return
			}
			a.ux37Copy(ux37Markdown(title, tw.Messages))
		})
	}()
}

// ux37Path is the thread's project folder, "" outside a project.
func (a *App) ux37Path(t *api.Thread) string {
	if t.WorkspaceID == nil {
		return ""
	}
	if w := a.sbWorkspace(*t.WorkspaceID); w != nil {
		return w.Path
	}
	return ""
}

// ux37SubMenu is the thread menu's Copy submenu.
func (a *App) ux37SubMenu(c *ui.Context, p *theme.Palette, t *api.Thread, fs func(ui.Element) ui.Element, close func()) {
	if fs(sbMenuItem(c, p, "cp-conv", luMessageSquare, p.Foreground, i18n.T("sidebar.contextMenu.copyConversation", "Chat as Markdown"), p.Foreground, nil)).Clicked() {
		a.ux37CopyConversation(t.ID)
		close()
	}
	if path := a.ux37Path(t); path != "" {
		if fs(sbMenuItem(c, p, "cp-path", luFolder, p.Foreground, i18n.T("sidebar.contextMenu.copyPath", "Path"), p.Foreground, nil)).Clicked() {
			a.ux37Copy(path)
			close()
		}
	}
	if fs(sbMenuItem(c, p, "cp-id", luHash, p.Foreground, i18n.T("sidebar.contextMenu.copyThreadId", "Thread ID"), p.Foreground, nil)).Clicked() {
		a.ux37Copy(t.ID)
		close()
	}
}
