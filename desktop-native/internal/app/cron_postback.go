package app

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A routine writes each run in a conversation of its own and posts the result
// in the one it belongs to. What is asked and answered in the run after that
// stays there; this button sends one of those replies on, cards and all, when
// the person wants it over there too.

// cronPostBackButton is Send to "…" among the actions of a reply in a
// routine's run.
func (a *App) cronPostBackButton(c *ui.Context, p *theme.Palette, ts *threadState, m *api.Message, g ghostIcon) {
	if ts == nil || ts.data == nil || m.Role() != "assistant" {
		return
	}
	target := a.cronPostBackTarget(ts)
	if target == "" {
		return
	}
	if ms := ts.data.Messages; a.generating[ts.id] && len(ms) > 0 && ms[len(ms)-1].ID == m.ID {
		return // still being written
	}
	g.disabled = a.cronPosting[m.ID]
	if g.build(c.Key("cron-post-back"), p, luSend, a.cronPostBackLabel("send", target)).Clicked() && !g.disabled {
		a.cronPostBack(m.ID, target)
	}
}

// cronPostBackTarget is the conversation the routine whose run ts is belongs
// to, or "" for any other conversation.
func (a *App) cronPostBackTarget(ts *threadState) string {
	id := sbThreadMeta(&ts.data.Thread).CronFor
	if id == "" {
		id = sbThreadMeta(a.threadByID(ts.id)).CronFor
	}
	if id == ts.id {
		return ""
	}
	return id
}

// cronPostBackLabel is "Send to …" (which "send") or "Sent to …" ("sent"),
// naming the conversation as its title bar does; without its name when it is
// not in the list.
func (a *App) cronPostBackLabel(which, target string) string {
	name := ""
	if b := a.botTitled(target); b != nil {
		name = b.Name
	} else if t := a.threadByID(target); t != nil {
		name = sbTitle(t)
	}
	if name == "" {
		if which == "sent" {
			return i18n.T("chat.postBack.sentPlain", "Sent to its conversation")
		}
		return i18n.T("chat.postBack.sendPlain", "Send to its conversation")
	}
	if r := []rune(name); len(r) > 40 {
		name = string(r[:39]) + "…"
	}
	if which == "sent" {
		return i18n.T("chat.postBack.sent", "Sent to “{{title}}”", "title", name)
	}
	return i18n.T("chat.postBack.send", "Send to “{{title}}”", "title", name)
}

func (a *App) cronPostBack(messageID, target string) {
	if a.client == nil || a.cronPosting[messageID] {
		return
	}
	if a.cronPosting == nil {
		a.cronPosting = map[string]bool{}
	}
	a.cronPosting[messageID] = true
	client := a.client
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		r, err := client.CronPostBack(ctx, messageID)
		a.update(func() {
			delete(a.cronPosting, messageID)
			if err != nil {
				a.pushToast(toastError, cronPostBackError(err), "")
				return
			}
			it := a.pushToast(toastSuccess, a.cronPostBackLabel("sent", r.ThreadID), "")
			it.action = i18n.T("remoteHandoff.open", "Open")
			it.onAction = func() { a.navigate(r.ThreadID) }
		})
	}()
}

func cronPostBackError(err error) string {
	var e *api.Error
	if errors.As(err, &e) {
		switch e.Status {
		case http.StatusConflict:
			return i18n.T("chat.postBack.busy", "The conversation is busy, try again in a moment")
		case http.StatusNotFound:
			return i18n.T("chat.postBack.gone", "The conversation was deleted")
		}
	}
	return i18n.T("chat.postBack.failed", "Couldn’t send the reply")
}
