package app

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// The notifications Electron's main process raises, which the headless
// alma-server leaves to its client (no notifications manager there):
//
//   - fireBackgroundReplyNotification (server.ts): a reply finished in a
//     conversation the user is not looking at;
//   - notifyNewMail (channels/email-manager.ts): mail arrived in a mailbox
//     left to Alma.
//
// server-patches/notify-events.patch adds what the server alone knows:
// generation_completed carries the model-authored <alma_notification>
// overview (stripped from the stored reply) and channelMapped (Telegram,
// Discord, … threads are answered in that app, so no toast), and
// inbox_mail_batch marks Electron's per-ingest batch boundary. Without the
// patch the first paragraph is used, channel threads are not skipped and
// mails are batched by a 1.5s window.

// qwNtOnEvent sees every /ws/threads frame. Runs on the UI thread.
func (a *App) qwNtOnEvent(ev api.Event) {
	switch ev.Type {
	case "generation_completed":
		var d struct {
			ThreadID           string `json:"threadId"`
			AssistantMessageID string `json:"assistantMessageId"`
			Quiet              bool   `json:"quiet"`
			Overview           string `json:"notificationOverview"`
			ChannelMapped      bool   `json:"channelMapped"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || d.ThreadID == "" || d.AssistantMessageID == "" || d.Quiet || d.ChannelMapped {
			return
		}
		if !a.hdsAlmaOn() || !a.d1ChatNotificationsEnabled() {
			return
		}
		// A snoozed thread is "not now": its reply waits, unread, for the
		// time it comes back, without a notification (after T3Code
		// #27458). A failure or a question still wakes it (ux28OnEvent).
		if t := a.threadByID(d.ThreadID); t != nil && ux28Snoozed(t, time.Now()) {
			return
		}
		if a.leadMutesThread(d.ThreadID, false) { // lead_mute.go: a Lead child's finished round
			return
		}
		if !a.qwNtClaim() {
			return
		}
		a.qwNtHoldReply(d.ThreadID, d.AssistantMessageID, d.Overview)
	case "thread_generating":
		var d struct {
			ID           string `json:"id"`
			IsGenerating bool   `json:"isGenerating"`
		}
		if json.Unmarshal(ev.Data, &d) == nil && d.IsGenerating {
			qwNtDropHeld(d.ID) // the work went on: its end will say so
		}
	case "inbox_item_new":
		var d struct {
			AccountID   string  `json:"accountId"`
			AccountName string  `json:"accountName"`
			Subject     *string `json:"subject"`
			From        *string `json:"from"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || !a.qwNtClaim() || qwNtServerBatches {
			return
		}
		a.qwNtQueueMail(d.AccountID, d.AccountName, qwNtDeref(d.From), qwNtDeref(d.Subject))
	case "inbox_mail_batch":
		a.qwNtMailBatchEvent(ev.Data)
	}
}

// A reply that finishes doesn't notify at once: as T3Code's inbox, a
// thread is only "done" when it has gone quiet. A background task's wake,
// a queued message or a continuation starts the next run moments later,
// and each step notifying would pull the user out of what they are
// thinking about for work the agent carries on by itself. The reply waits
// qwNtSettleGrace; a new run in the thread drops it, and the last run's
// end notifies once, with its own summary. Approvals and questions
// (ux31_approval_notify.go) still notify at once: they do need the user.
var qwNtSettleGrace = 5 * time.Second

// qwNtHeld is a reply waiting out the grace, by thread.
var qwNtHeld = map[string]*time.Timer{}

// qwNtFireReply raises a held reply's notification (a test replaces it).
var qwNtFireReply = (*App).qwNtReplyNotification

func (a *App) qwNtHoldReply(threadID, messageID, overview string) {
	qwNtDropHeld(threadID)
	var tm *time.Timer
	tm = time.AfterFunc(qwNtSettleGrace, func() {
		a.update(func() {
			if qwNtHeld[threadID] != tm {
				return // dropped, or replaced by a newer reply
			}
			delete(qwNtHeld, threadID)
			if a.generating[threadID] {
				return // running again: this run's end notifies
			}
			qwNtFireReply(a, threadID, messageID, overview)
		})
	})
	qwNtHeld[threadID] = tm
}

func qwNtDropHeld(threadID string) {
	if tm := qwNtHeld[threadID]; tm != nil {
		tm.Stop()
		delete(qwNtHeld, threadID)
	}
}

func qwNtDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

var (
	qwNtBlankLine = lazyre.New(`\n\s*\n`)
	qwNtSpaces    = lazyre.New(`\s+`)
)

// qwNtReplyPreview is the first paragraph of the reply's text parts,
// whitespace collapsed, clamped to 110 characters; "" for a tool-only turn.
func qwNtReplyPreview(parts []api.Part) string {
	var texts []string
	for _, p := range parts {
		if p.Type == "text" {
			texts = append(texts, p.Text)
		}
	}
	text := strings.TrimSpace(strings.Join(texts, "\n"))
	if text == "" {
		return ""
	}
	first := qwNtBlankLine.Split(text, 2)[0]
	return qwNtClamp(strings.TrimSpace(qwNtSpaces.ReplaceAllString(first, " ")))
}

// qwNtClamp is fireBackgroundReplyNotification's clamp: 110 characters.
func qwNtClamp(s string) string {
	const maxRunes = 110
	if cut, more := clipChars(s, maxRunes); more {
		s = strings.TrimRight(cut, " \t\n") + "…"
	}
	return s
}

// qwNtReplyBody is a finished reply's notification text: the
// model-authored overview (already a whole-task summary), else the reply's
// first paragraph; "" for nothing to notify. A reply that says only
// "(no output)" is hidden from the list (messages_row.go), so it notifies
// nobody either.
func qwNtReplyBody(msg *api.Message, overview string) string {
	if msg != nil && n4IsSilentReply(msg, false) {
		return ""
	}
	preview := qwNtClamp(strings.TrimSpace(qwNtSpaces.ReplaceAllString(overview, " ")))
	if preview == "" && msg != nil {
		preview = qwNtReplyPreview(msg.Message.Parts)
	}
	if n4IsWholeNoOutputSentinel(preview) {
		return ""
	}
	return preview
}

// qwNtReplyNotification reads the finished reply as the server stored it,
// then raises the toast unless the user is looking at that thread.
func (a *App) qwNtReplyNotification(threadID, messageID, overview string) {
	if a.client == nil {
		return
	}
	go func() {
		th, err := a.client.Thread(a.ctx, threadID)
		if err != nil || th == nil {
			return
		}
		var msg *api.Message
		for i := range th.Messages {
			if m := &th.Messages[i]; m.ID == messageID || m.Message.ID == messageID {
				msg = m
				break
			}
		}
		preview := qwNtReplyBody(msg, overview)
		if preview == "" {
			return
		}
		title := strings.TrimSpace(th.Title)
		if title == "" {
			title = "Alma"
		}
		a.update(func() {
			// focusedWindowShowsThread: the main window, focused, on it.
			if !a.hdsAlmaOn() || !a.d1ChatNotificationsEnabled() || c2FocusedShowsThread(a, threadID) { // c2_pa.go
				return
			}
			a.qwNtNotify(qwNtNotification{
				Title:   title,
				Message: preview,
				CTA:     "Open conversation",
				Route:   threadID,
				OnClick: func() {
					a.nwOpenThread(threadID) // nw_window.go: the window on its project
				},
			})
		})
	}()
}

// New mail: Electron notifies once per ingest batch; the batch boundary is
// not broadcast, so mails of one account arriving within 1.5s are one
// batch.
type qwNtMailBatch struct {
	name  string
	mails [][2]string // from, subject
	timer *time.Timer
}

var qwNtMail = map[string]*qwNtMailBatch{}

func (a *App) qwNtQueueMail(accountID, accountName, from, subject string) {
	b := qwNtMail[accountID]
	if b == nil {
		b = &qwNtMailBatch{}
		qwNtMail[accountID] = b
	}
	b.name = accountName
	b.mails = append(b.mails, [2]string{from, subject})
	if b.timer != nil {
		b.timer.Stop()
	}
	cl := a.client
	b.timer = time.AfterFunc(1500*time.Millisecond, func() {
		notify := szNtMailNotify(cl, accountID) // sz_nt.go: account.notify
		a.update(func() {
			if qwNtMail[accountID] != b {
				return
			}
			delete(qwNtMail, accountID)
			if !notify {
				return
			}
			title, msg, cta := qwNtMailCopy(i18n.Language(), b.name, b.mails)
			a.qwNtNotify(qwNtNotification{
				Title: title, Message: msg, CTA: cta,
				OnClick: func() { a.openSettingsTab("channels", "email") },
			})
		})
	})
}

var qwNtSenderRe = lazyre.New(`^(.*?)\s*<[^>]+>$`)

// qwNtSenderName is senderName: `Name <addr>` → `Name`.
func qwNtSenderName(from string) string {
	if from == "" {
		return ""
	}
	name := from
	if m := qwNtSenderRe.FindStringSubmatch(from); m != nil && m[1] != "" {
		name = m[1]
	}
	name = strings.TrimSuffix(strings.TrimPrefix(name, `"`), `"`)
	return strings.TrimSpace(name)
}

// qwNtMailCopy is newMailNotificationCopy.
func qwNtMailCopy(locale, accountName string, mails [][2]string) (title, message, cta string) {
	lang := "en"
	switch l := strings.ToLower(locale); {
	case strings.HasPrefix(l, "zh"):
		lang = "zh"
	case strings.HasPrefix(l, "ja"):
		lang = "ja"
	}
	cta = map[string]string{"zh": "在设置中查看", "ja": "設定で表示", "en": "View in Settings"}[lang]
	if len(mails) == 1 {
		noSubject := map[string]string{"zh": "(无主题)", "ja": "(件名なし)", "en": "(no subject)"}[lang]
		subj := mails[0][1]
		if subj == "" {
			subj = noSubject
		}
		if from := qwNtSenderName(mails[0][0]); from != "" {
			return accountName, from + ": " + subj, cta
		}
		return accountName, subj, cta
	}
	latest := qwNtSenderName(mails[len(mails)-1][0])
	n := len(mails)
	switch lang {
	case "zh":
		message = fmt.Sprintf("%d 封新邮件", n)
		if latest != "" {
			message += "，最新来自 " + latest
		}
	case "ja":
		message = fmt.Sprintf("新着メール %d 件", n)
		if latest != "" {
			message += "(最新: " + latest + ")"
		}
	default:
		message = fmt.Sprintf("%d new emails", n)
		if latest != "" {
			message += ", latest from " + latest
		}
	}
	return accountName, message, cta
}
