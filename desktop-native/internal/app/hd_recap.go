package app

// A herdr chat's recaps (POST/GET /api/herdr/recap): a few lines on where
// the conversation stands, made by the host's Alma for any agent when the
// chat is opened again and the agent is not at work, as Claude Code does
// for its own sessions. Each is anchored after the chat item it sums up
// to, and drawn there with the transcript's own recap card (hdcRecap);
// they are put in the list the chat draws, never in the store or its
// pages, so paging and the ledger never see them. The phone shows the
// same (AgentRecap.swift, AgentRecap.kt).

import (
	"context"
	"net/url"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hdRecap is one recap: its text, what the user first asked of the session
// (empty from an older Alma, or when none was found), when it was made, and
// the id of the chat item it follows.
type hdRecap struct {
	ID    string
	Text  string
	Ask   string
	Time  time.Time
	After string
}

// hdRecapPane is what is known of one chat's recaps.
type hdRecapPane struct {
	session string
	recaps  []hdRecap
	at      time.Time // the last request
	busy    bool
}

// hdRecapEvery: a chat is asked at most once a minute.
const hdRecapEvery = 60 * time.Second

// hdRecapParse reads a response: its session and recaps, oldest first.
// ok is false for anything but a recap response ({"error":…} included).
func hdRecapParse(v any) (session string, recaps []hdRecap, ok bool) {
	m, isMap := v.(map[string]any)
	if !isMap || m["error"] != nil {
		return "", nil, false
	}
	list, isList := m["recaps"].([]any)
	if !isList && m["recaps"] != nil {
		return "", nil, false
	}
	session = hdOgStr(m, "session_id")
	for _, x := range list {
		r, _ := x.(map[string]any)
		if r == nil {
			continue
		}
		text := strings.TrimSpace(hdOgStr(r, "text"))
		after := hdOgStr(r, "after")
		if text == "" || after == "" {
			continue
		}
		t, _ := time.Parse(time.RFC3339Nano, hdOgStr(r, "time"))
		recaps = append(recaps, hdRecap{ID: hdOgStr(r, "id"), Text: text, Ask: strings.TrimSpace(hdOgStr(r, "ask")), Time: t, After: after})
	}
	return session, recaps, true
}

// hdRecapMerge is items with each recap put directly after the item it
// is anchored to. A recap whose item is not loaded is left out, and of
// several after one item only the newest is shown. items is not changed.
func hdRecapMerge(items []herdr.ChatItem, recaps []hdRecap) []herdr.ChatItem {
	if len(recaps) == 0 || len(items) == 0 {
		return items
	}
	newest := map[string]hdRecap{}
	for _, r := range recaps { // oldest first: a later one wins a tie
		if o, ok := newest[r.After]; !ok || !r.Time.Before(o.Time) {
			newest[r.After] = r
		}
	}
	var out []herdr.ChatItem
	for i, it := range items {
		r, ok := newest[it.ID]
		if !ok {
			if out != nil {
				out = append(out, it)
			}
			continue
		}
		if out == nil {
			out = make([]herdr.ChatItem, 0, len(items)+len(newest))
			out = append(out, items[:i]...)
		}
		out = append(out, it)
		id := r.ID
		if id == "" {
			id = r.After
		}
		out = append(out, herdr.ChatItem{ID: "recap:" + id, Kind: herdr.KindRecap, Text: r.Text, Ask: r.Ask, Time: r.Time})
		delete(newest, it.ID) // an item listed twice gets one
	}
	if out == nil {
		return items
	}
	return out
}

func hdRecapKey(host, pane string) string { return host + "\x00" + pane }

// hdRecapsFor is the chat's recaps for its session now; recaps of another
// session are dropped.
func (a *App) hdRecapsFor(sel *hdcSel) []hdRecap {
	r := a.hds.recaps[hdRecapKey(sel.HostID, sel.Pane.ID)]
	if r == nil {
		return nil
	}
	if s := sel.Pane.SessionID; s != "" && r.session != "" && r.session != s {
		r.session, r.recaps = "", nil
		return nil
	}
	return r.recaps
}

// hdRecapEffect asks the host for the chat's recaps when it comes into
// view: picked, shown again, or the window active again. While the agent
// works it only reads those made already (GET); once the agent is not at
// work it asks for a new one (POST), which the host makes only when there
// is something new, at most once a minute a chat. Called each frame by the
// chat view.
func (a *App) hdRecapEffect(c *ui.Context, sel *hdcSel, working bool) {
	if sel == nil || sel.Backend == nil || sel.Pane.ID == "" {
		return
	}
	s := &a.hds
	focused, f := c.WindowFocused(), c.Frame()
	key := hdRecapKey(sel.HostID, sel.Pane.ID)
	if s.recapShown != key || s.recapFrame+1 < f || (focused && !s.recapFocused) {
		s.recapWant, s.recapRead = true, false // came into view
	}
	s.recapShown, s.recapFrame, s.recapFocused = key, f, focused
	if !s.recapWant || s.recapOff[sel.HostID] {
		return
	}
	if s.recaps == nil {
		s.recaps = map[string]*hdRecapPane{}
	}
	r := s.recaps[key]
	if r == nil {
		r = &hdRecapPane{}
		s.recaps[key] = r
	}
	if r.busy {
		return
	}
	post := !working
	switch {
	case working && s.recapRead:
		return // a new one is asked for once the agent stops
	case working:
		s.recapRead = true
	case time.Since(r.at) < hdRecapEvery:
		s.recapWant = false
		return
	default:
		s.recapWant = false
		r.at = time.Now()
	}
	r.busy = true
	be, host, pane, session := sel.Backend, sel.HostID, sel.Pane.ID, sel.Pane.SessionID
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 90*time.Second) // making one takes ~30s
		defer cancel()
		var res herdr.ChatResponse
		var err error
		if post {
			res, err = be.Post(ctx, "/api/herdr/recap", map[string]any{"pane_id": pane})
		} else {
			res, err = be.Get(ctx, "/api/herdr/recap?pane="+url.QueryEscape(pane))
		}
		a.update(func() {
			r.busy = false
			switch {
			case err != nil:
			case res.Status == 404 && hdsNoRoute(herdr.Response{Status: res.Status, JSON: res.JSON}):
				if s.recapOff == nil {
					s.recapOff = map[string]bool{}
				}
				s.recapOff[host] = true // an older Alma
			case res.OK:
				got, list, ok := hdRecapParse(res.JSON)
				if !ok {
					return
				}
				// The chat moved on to another session while it was asked.
				cur := session
				if p := a.hdRecapPaneNow(host, pane); p != nil {
					cur = p.SessionID
				}
				if got != "" && cur != "" && got != cur {
					return
				}
				r.session, r.recaps = got, list
			}
		})
	}()
}

// hdRecapPaneNow is the pane as the chat shows it now, if it is the one.
func (a *App) hdRecapPaneNow(host, pane string) *herdr.ChatPane {
	ps := a.hdcSt().panes[host+":"+pane]
	if ps == nil || ps.sel == nil {
		return nil
	}
	return &ps.sel.Pane
}
