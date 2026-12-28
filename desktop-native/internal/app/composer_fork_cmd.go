package app

import (
	"strings"
	"unicode"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Two commands typed the way other agent harnesses take them (Discord:
// KazeM):
//
//   - "/fork" copies the chat up to its latest message into a new chat and
//     opens it, as the message menu's Create Branch does for one message;
//   - "/name …" (or "/skills:name …") for an enabled skill picks the skill
//     for this message, as choosing it in the slash picker does. Typed out
//     with a space after it, the picker had closed and the text went to the
//     model as it was, the skill not loaded.
//
// An ACP agent or a plugin that has a command of that name keeps it.

// cmpCmdOwned: the thread's agent or a plugin has its own command name.
func (a *App) cmpCmdOwned(key, name string) bool {
	if l := a.tkACPList(key); l != nil {
		for _, cmd := range l.cmds {
			if strings.EqualFold(cmd.Name, name) {
				return true
			}
		}
	}
	for _, cmd := range a.tk.plugins {
		if strings.EqualFold(cmd.ID, name) {
			return true
		}
	}
	return false
}

func cmpForkCommand(text string) bool {
	return strings.EqualFold(strings.TrimSpace(text), "/fork")
}

// cmpFork branches key from its latest message.
func (a *App) cmpFork(key string) {
	ts := a.states[key]
	if ts == nil || ts.data == nil {
		a.showToast(i18n.T("chat.branchFailed", "Couldn't create the branch"))
		return
	}
	msgs := ts.data.Messages
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].ID != "" {
			if !a.msgBranching {
				a.branchFrom(key, msgs[i].ID) // msgmenu.go
			}
			return
		}
	}
	a.showToast(i18n.T("chat.sideChat.needsMessage", "Send a first message to open a side chat."))
}

// cmpSkillCommand turns "/name rest" into "<name> rest", with the
// selection that picks the skill (changed: it was not picked yet), when
// name is an enabled skill's.
func (a *App) cmpSkillCommand(key, text string) (out string, sel cmpSel, changed, ok bool) {
	trim := strings.TrimLeftFunc(text, unicode.IsSpace)
	if !strings.HasPrefix(trim, "/") {
		return text, sel, false, false
	}
	end := strings.IndexFunc(trim, unicode.IsSpace)
	if end < 0 {
		end = len(trim)
	}
	name := trim[1:end]
	if n, ok := strings.CutPrefix(strings.ToLower(name), "skills:"); ok {
		name = name[len(name)-len(n):]
	}
	if name == "" || a.cmpCmdOwned(key, name) {
		return text, sel, false, false
	}
	for _, sk := range a.cmp.skillList {
		if !sk.Enabled || !strings.EqualFold(sk.Name, name) {
			continue
		}
		cur := a.cmpSkills(key)
		sel = cmpSel{ids: []string{sk.ID}}
		if !cur.auto {
			sel.ids = append([]string{}, cur.ids...)
			if !cmpHasID(sel.ids, sk.ID) {
				sel.ids = append(sel.ids, sk.ID)
			}
		}
		changed = cur.auto || !cmpHasID(cur.ids, sk.ID)
		rest := strings.TrimSpace(trim[end:])
		tok := "<" + sk.Name + ">"
		switch {
		case rest == "":
			out = tok
		case cmpHasToken(rest, tok):
			out = rest
		default:
			out = tok + " " + rest
		}
		return out, sel, changed, true
	}
	return text, sel, false, false
}

// cmpSkillCommandSend picks the skill and sends the message once the
// thread holds the pick: the server reads a thread's skills when the turn
// starts, so a send that went ahead of the save would run without it.
func (a *App) cmpSkillCommandSend(key, text string, sel cmpSel) {
	a.cmp.skills[key] = &sel
	cl := a.client
	go func() {
		_, err := cl.UpdateThread(a.ctx, key, map[string]any{"skillIds": cmpSkillSelJSON(sel)})
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
			}
			a.cmpSubmit(key, text)
		})
	}()
}
