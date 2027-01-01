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
	qwNtThinkTags = [][2]string{{"<thinking>", "</thinking>"}, {"<think>", "</think>"}, {"<thought>", "</thought>"}}
)

func qwNtHasASCIIFoldPrefixAt(s string, idx int, lowerPrefix string) bool {
	if idx+len(lowerPrefix) > len(s) {
		return false
	}
	for k := 0; k < len(lowerPrefix); k++ {
		c := s[idx+k]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if c != lowerPrefix[k] {
			return false
		}
	}
	return true
}

func qwNtIndexOfASCIIFold(s, lowerNeedle string, from int) int {
	limit := len(s) - len(lowerNeedle)
	if limit < from {
		return -1
	}
	first := lowerNeedle[0]
	for i := from; i <= limit; i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if c == first && qwNtHasASCIIFoldPrefixAt(s, i, lowerNeedle) {
			return i
		}
	}
	return -1
}

func qwNtMatchFenceOpen(line string) (byte, int) {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || (line[i] != '`' && line[i] != '~') {
		return 0, 0
	}
	ch := line[i]
	j := i
	for j < len(line) && line[j] == ch {
		j++
	}
	n := j - i
	if n < 3 || (ch == '`' && strings.IndexByte(line[j:], '`') >= 0) {
		return 0, 0
	}
	return ch, n
}

func qwNtMatchFenceClose(line string, fenceChar byte, fenceLen int) bool {
	i := 0
	for i < len(line) && i < 3 && line[i] == ' ' {
		i++
	}
	if i >= len(line) || line[i] != fenceChar {
		return false
	}
	j := i
	for j < len(line) && line[j] == fenceChar {
		j++
	}
	if j-i < fenceLen {
		return false
	}
	for k := j; k < len(line); k++ {
		if line[k] != ' ' && line[k] != '\t' {
			return false
		}
	}
	return true
}

func qwNtStripInlineThinkTags(s string) string {
	if s == "" {
		return ""
	}
	if qwNtIndexOfASCIIFold(s, "<think", 0) < 0 && qwNtIndexOfASCIIFold(s, "<thought", 0) < 0 {
		return s
	}
	var out strings.Builder
	i, n := 0, len(s)
	var fenceChar byte
	fenceLen := 0
	for i < n {
		nl := strings.IndexByte(s[i:], '\n')
		lineEnd, lineNoNlEnd := n, n
		if nl >= 0 {
			lineEnd, lineNoNlEnd = i+nl+1, i+nl
		}
		if lineNoNlEnd > i && s[lineNoNlEnd-1] == '\r' {
			lineNoNlEnd--
		}
		lineNoNl := s[i:lineNoNlEnd]
		if fenceChar == 0 {
			if ch, fl := qwNtMatchFenceOpen(lineNoNl); ch != 0 {
				fenceChar, fenceLen = ch, fl
				out.WriteString(s[i:lineEnd])
				i = lineEnd
				continue
			}
		} else {
			if qwNtMatchFenceClose(lineNoNl, fenceChar, fenceLen) {
				fenceChar, fenceLen = 0, 0
			}
			out.WriteString(s[i:lineEnd])
			i = lineEnd
			continue
		}
		p := i
		for p < lineNoNlEnd && (s[p] == ' ' || s[p] == '\t') {
			p++
		}
		matched := false
		for _, pair := range qwNtThinkTags {
			if !qwNtHasASCIIFoldPrefixAt(s, p, pair[0]) {
				continue
			}
			matched = true
			closeIdx := qwNtIndexOfASCIIFold(s, pair[1], p+len(pair[0]))
			if closeIdx < 0 {
				return out.String()
			}
			after := closeIdx + len(pair[1])
			ws := after
			for ws < n && (s[ws] == ' ' || s[ws] == '\t') {
				ws++
			}
			if ws < n && (s[ws] == '\r' || s[ws] == '\n') {
				after = ws
				for after < n && (s[after] == '\r' || s[after] == '\n') {
					after++
				}
			}
			i = after
			break
		}
		if matched {
			continue
		}
		out.WriteString(s[i:lineEnd])
		i = lineEnd
	}
	return out.String()
}

func qwNtCleanReplySegment(raw string) string {
	if strings.Contains(raw, "hristmas") || strings.Contains(raw, "HRISTMAS") {
		raw = cvXmasMarkerRe.ReplaceAllString(raw, "")
	}
	return qwNtStripInlineThinkTags(raw)
}

func qwNtAttemptCompletionResult(p api.Part) string {
	for _, raw := range []json.RawMessage{p.Output, p.Input} {
		if len(raw) == 0 {
			continue
		}
		var body struct {
			Result string `json:"result"`
		}
		if json.Unmarshal(raw, &body) == nil && strings.TrimSpace(body.Result) != "" {
			return body.Result
		}
	}
	return ""
}

// qwNtReplyPreview is the first paragraph of the final reply phase (after the
// last tool call, or the tool-AttemptCompletion result), whitespace collapsed,
// clamped to 110 characters. A turn that ends on a tool call (a card drawn, a
// file sent) gives the last text before it; one without text gives "".
func qwNtReplyPreview(parts []api.Part) string {
	var texts, last []string
	next := func(t []string) {
		if len(texts) > 0 {
			last = texts
		}
		texts = t
	}
	for _, p := range parts {
		switch {
		case p.Type == "text":
			if cleaned := qwNtCleanReplySegment(p.Text); strings.TrimSpace(cleaned) != "" {
				texts = append(texts, cleaned)
			}
		case p.Type == "tool-AttemptCompletion":
			if res := qwNtAttemptCompletionResult(p); res != "" {
				if cleaned := qwNtCleanReplySegment(res); strings.TrimSpace(cleaned) != "" {
					next([]string{cleaned})
					continue
				}
			}
			next(nil)
		case p.Type == "dynamic-tool" || strings.HasPrefix(p.Type, "tool-"):
			next(nil)
		}
	}
	if len(texts) == 0 {
		texts = last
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
			if who := a.persMainName(threadID); who != "" {
				title = who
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
			title, msg, cta := qwNtMailCopy(i18n.Catalog(), b.name, b.mails)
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
	case i18n.Traditional(l):
		lang = "zh-TW"
	case strings.HasPrefix(l, "zh"):
		lang = "zh"
	case strings.HasPrefix(l, "ja"):
		lang = "ja"
	case strings.HasPrefix(l, "ko"):
		lang = "ko"
	}
	cta = map[string]string{"zh": "在设置中查看", "zh-TW": "在設定中檢視", "ja": "設定で表示", "ko": "설정에서 보기", "en": "View in Settings"}[lang]
	if len(mails) == 1 {
		noSubject := map[string]string{"zh": "(无主题)", "zh-TW": "（無主旨）", "ja": "(件名なし)", "ko": "(제목 없음)", "en": "(no subject)"}[lang]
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
	case "zh-TW":
		message = fmt.Sprintf("%d 封新郵件", n)
		if latest != "" {
			message += "，最新來自 " + latest
		}
	case "ja":
		message = fmt.Sprintf("新着メール %d 件", n)
		if latest != "" {
			message += "(最新: " + latest + ")"
		}
	case "ko":
		message = fmt.Sprintf("새 메일 %d개", n)
		if latest != "" {
			message += ", 최근 발신자: " + latest
		}
	default:
		message = fmt.Sprintf("%d new emails", n)
		if latest != "" {
			message += ", latest from " + latest
		}
	}
	return accountName, message, cta
}
