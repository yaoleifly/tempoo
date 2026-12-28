package app

import (
	"encoding/json"
	"maps"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The window picked on the gauge's card is the open chat's alone (Discord:
// tangcuyu), over the one set on the model: it is kept in the thread's
// metadata, {"<providerId>:<modelId>": tokens}, 0 for Auto. "Use for all
// chats" puts it on the model instead, where every chat follows it.

// cvChatWindowsKey is the metadata key (server-go providers.ChatWindowsKey).
const cvChatWindowsKey = "contextWindows"

// cvChatRows are the app's copies of thread id: the list's and the open chat's.
func (a *App) cvChatRows(id string) []*api.Thread {
	if id == "" {
		return nil
	}
	var out []*api.Thread
	if t := a.threadByID(id); t != nil {
		out = append(out, t)
	}
	if ts := a.states[id]; ts != nil && ts.data != nil {
		out = append(out, &ts.data.Thread)
	}
	return out
}

// cvChatWindow is the window set for thread id on the model key; ok is false
// when the chat follows the model.
func (a *App) cvChatWindow(id, key string) (n int, ok bool) {
	rows := a.cvChatRows(id)
	if len(rows) == 0 {
		return 0, false
	}
	f, ok := sbThreadMeta(rows[0]).chatWindows[key].(float64)
	if !ok || f < 0 || f != float64(int(f)) {
		return 0, false
	}
	return int(f), true
}

// cvWindows is the card's window for the open chat: picked is what the chat
// runs with, own is true when that is the chat's and not the model's.
func (a *App) cvWindows() (picked int, own bool) {
	w := &a.cv.win
	if n, ok := a.cvChatWindow(a.current, w.key); ok {
		return n, n != w.override
	}
	return w.override, false
}

// cvWinPick sets the open chat's window: one equal to the model's follows the
// model again. A window picked with no chat open is the model's.
func (a *App) cvWinPick(n int) {
	w := &a.cv.win
	if len(a.cvChatRows(a.current)) == 0 {
		a.cvWinSave(n)
		return
	}
	if w.busy || a.client == nil {
		return
	}
	a.cvChatWindowPut(a.current, w.key, n, n != w.override)
}

// cvWinForAll puts the open chat's window on the model; the chat follows it
// from then on.
func (a *App) cvWinForAll() {
	if n, own := a.cvWindows(); own {
		a.cvWinSave(n)
	}
}

// cvChatWindowPut stores n (or, unless set, nothing) as thread id's window on
// key, here at once and on the server, then refetches the gauge.
func (a *App) cvChatWindowPut(id, key string, n int, set bool) {
	w := &a.cv.win
	prev, had := a.cvChatWindow(id, key)
	windows := a.cvChatWindowKeep(id, key, n, set)
	w.busy = true
	w.seq++
	seq, cl, update := w.seq, a.client, a.cvUpdate()
	go func() {
		_, err := cl.UpdateThread(a.ctx, id, map[string]any{"metadata": map[string]any{cvChatWindowsKey: windows}, "skipUpdatedAt": true})
		update(func() {
			if a.cv.win.seq == seq {
				a.cv.win.busy = false
				a.cv.win.stale = true // a read this write overtook is asked for again
			}
			if err != nil {
				a.cvChatWindowKeep(id, key, prev, had)
				if a.current == id {
					a.cv.gaugeErr, a.cv.gaugeNotice = i18n.T("settings.providersUi.saveOptionsFailed", "Failed to save model options"), false
				}
				return
			}
			a.fetchContextUsage(id, key)
		})
	}()
}

// cvChatWindowKeep changes the app's copies of thread id and returns every
// window the chat has: the server replaces them together.
func (a *App) cvChatWindowKeep(id, key string, n int, set bool) map[string]any {
	windows := map[string]any{}
	rows := a.cvChatRows(id)
	if len(rows) > 0 {
		maps.Copy(windows, sbThreadMeta(rows[0]).chatWindows)
	}
	if set {
		windows[key] = float64(n)
	} else {
		delete(windows, key)
	}
	for _, t := range rows {
		m := map[string]json.RawMessage{}
		if len(t.Metadata) > 0 && json.Unmarshal(t.Metadata, &m) != nil {
			continue
		}
		if m == nil { // "metadata": null
			m = map[string]json.RawMessage{}
		}
		m[cvChatWindowsKey], _ = json.Marshal(windows)
		t.Metadata, _ = json.Marshal(m)
	}
	return windows
}
