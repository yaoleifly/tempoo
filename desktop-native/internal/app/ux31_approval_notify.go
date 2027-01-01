package app

// T3Code announces a background thread that starts waiting on an approval
// (BackgroundThreadAnnouncer). In Alma a turn held for approval in a
// thread the user is not looking at stopped without a word: the agent sat
// blocked until someone happened to open it. ux31ApprovalShown raises a
// notification for it instead, with Allow and Deny on the card, so the
// call can be decided without switching threads; a click opens the
// thread. The card goes away when the approval is decided anywhere.
//
//   - only "show" frames notify: the list fetched on connect is a silent
//     baseline, so reconnecting does not replay every waiting call;
//   - nothing is raised for the thread the focused window shows, where
//     the card is already on screen.

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// ux31Cards maps a request id to the notification raised for it.
var ux31Cards = map[string]string{}

// ux31ApprovalShown sees a "show" frame before msgHandoffApply adds it.
func (a *App) ux31ApprovalShown(s *msgPendState, r api.ApprovalRequest) {
	if r.RequestID == "" || r.ThreadID == "" || ux31Cards[r.RequestID] != "" {
		return
	}
	for _, have := range s.approvals {
		if have.RequestID == r.RequestID {
			return
		}
	}
	if !a.qwNtClaim() || c2FocusedShowsThread(a, r.ThreadID) || a.leadMutesThread(r.ThreadID, true) {
		return
	}
	threadID := r.ThreadID
	req := r
	id := a.qwNtNotify(qwNtNotification{
		Title:    a.ux31ThreadTitle(threadID),
		Subtitle: i18n.T("activity.needsApproval", "Needs your OK"),
		Message:  a.ux31What(r),
		Sticky:   true,
		Route:    threadID,
		Actions: []qwNtAction{
			{ID: "allow", Label: i18n.T("chat.toolPermission.allow", "Allow")},
			{ID: "deny", Label: i18n.T("chat.toolPermission.deny", "Deny"), Destructive: true},
		},
		OnClick: func() {
			a.nwOpenThread(threadID) // nw_window.go: the window on its project
		},
		OnAction: func(act string) {
			resp := api.ApprovalResponse{Action: "deny"}
			if act == "allow" {
				resp.Action = "allow_once"
			}
			a.msgRespondApproval(&req, resp)
		},
		OnDismiss: func() { delete(ux31Cards, req.RequestID) },
	})
	if id != "" {
		ux31Cards[r.RequestID] = id
	}
}

// ux31QuestionShown is ux31ApprovalShown for a question the agent asks:
// the card says what it asks and opens the thread to answer.
func (a *App) ux31QuestionShown(s *msgPendState, q api.QuestionRequest) {
	if q.RequestID == "" || q.ThreadID == "" || ux31Cards[q.RequestID] != "" || len(q.Questions) == 0 {
		return
	}
	for _, have := range s.questions {
		if have.RequestID == q.RequestID {
			return
		}
	}
	if !a.qwNtClaim() || c2FocusedShowsThread(a, q.ThreadID) || a.leadMutesThread(q.ThreadID, true) {
		return
	}
	threadID, rid := q.ThreadID, q.RequestID
	id := a.qwNtNotify(qwNtNotification{
		Title:    a.ux31ThreadTitle(threadID),
		Subtitle: i18n.T("sidebar.card.question", "Waiting for your answer"),
		Message:  qwNtClamp(strings.TrimSpace(qwNtSpaces.ReplaceAllString(q.Questions[0].Question, " "))),
		CTA:      i18n.T("notifications.openConversation", "Open conversation"),
		Sticky:   true,
		Route:    threadID,
		OnClick: func() {
			a.nwOpenThread(threadID) // nw_window.go: the window on its project
		},
		OnDismiss: func() { delete(ux31Cards, rid) },
	})
	if id != "" {
		ux31Cards[rid] = id
	}
}

// ux31Settle drops the cards of approvals and questions no longer
// pending.
func (a *App) ux31Settle(s *msgPendState) {
	if len(ux31Cards) == 0 {
		return
	}
	live := map[string]bool{}
	for _, r := range s.approvals {
		live[r.RequestID] = true
	}
	for _, q := range s.questions {
		live[q.RequestID] = true
	}
	for rid, id := range ux31Cards {
		if !live[rid] {
			delete(ux31Cards, rid)
			a.qwNtDismissID(id)
		}
	}
}

// qwNtDismissID swipes out the card with that id, or drops it from the
// queue.
func (a *App) qwNtDismissID(id string) {
	m := &qwNt
	for _, it := range m.visible {
		if it.id == id {
			a.qwNtDismiss(it, it.x)
			return
		}
	}
	for i, it := range m.queue {
		if it.id == id {
			m.queue = append(m.queue[:i:i], m.queue[i+1:]...)
			if it.n.OnDismiss != nil {
				it.n.OnDismiss()
			}
			return
		}
	}
}

func (a *App) ux31ThreadTitle(threadID string) string {
	if who := a.persMainName(threadID); who != "" {
		return who
	}
	for i := range a.threads {
		if a.threads[i].ID == threadID {
			if t := strings.TrimSpace(a.threads[i].Title); t != "" {
				return t
			}
		}
	}
	return "Tempoo"
}

// ux31What is the held call as its row reads ("Run Clean the build
// output"), else the request's own title.
func (a *App) ux31What(r api.ApprovalRequest) string {
	if ts := a.states[r.ThreadID]; ts != nil && ts.data != nil && r.ToolCallID() != "" {
		for i := len(ts.data.Messages) - 1; i >= 0; i-- {
			parts := ts.data.Messages[i].Message.Parts
			for j := range parts {
				if pt := &parts[j]; pt.ToolCallID == r.ToolCallID() {
					if row := msgRowHeld(pt, true); row.object != "" {
						return qwNtClamp(row.verb + " " + row.object)
					}
				}
			}
		}
	}
	if t := strings.TrimSpace(r.Title); t != "" {
		return qwNtClamp(t)
	}
	return qwNtClamp(strings.TrimSpace(qwNtSpaces.ReplaceAllString(r.Message, " ")))
}
