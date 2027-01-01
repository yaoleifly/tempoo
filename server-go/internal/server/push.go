package server

// G37b: the phone pushes in Go. The relay socket is Go's (B17); with this
// the notifications that go through it are built and sent here while the
// lazy Node child is idle (a finished reply, a question or approval card),
// the relay's `pushed` answers prune dead tokens here, and a phone's
// registration reads the push status without asking Node. With Node up,
// Node's MobilePushService still sends what Node raises (its pushes travel
// the same socket, and their answers are handled here). Kill switch
// ALMA_NODE_MOBILE_PUSH=1: everything back to Node, as before.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"os"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mobilepush"
	"github.com/yetone/alma/server-go/internal/mobilerelay"
	"github.com/yetone/alma/server-go/internal/nooutput"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/xmas"
)

const mobilePushKill = "ALMA_NODE_MOBILE_PUSH"

// goPushOn: the Go server owns the relay socket and the push is not
// handed back to Node.
func goPushOn(r *router.Registry) bool {
	return r.Enabled(mobilerelay.Group) && os.Getenv(mobilePushKill) != "1"
}

func (s *Server) newPushSender() *mobilepush.Sender {
	return &mobilepush.Sender{
		DB:   s.DB,
		Send: func(f *jsonx.Object) bool { return s.Relay != nil && s.Relay.Push(f) },
		// mobilePairingKey(readMobileRelaySettings().connectCode)
		PairingKey: func() string {
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			st, err := s.Settings.Stored(ctx)
			if err != nil {
				return ""
			}
			return mobilepush.PairingKey(mobilerelay.ConnectCode(st))
		},
		Mute: s.leadChildPushMuted,
	}
}

// pushedFrame is the relay's answer to a push frame (Go's or Node's).
func (s *Server) pushedFrame(frame *jsonx.Object) {
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		s.Push.HandleResult(ctx, frame)
	}()
}

// pushStatus is go-bridge(mobile-push)'s status: Node always has its
// push service; a push can travel while the relay socket is connected.
func (s *Server) pushStatus(ctx context.Context) (mobilepush.Status, error) {
	if s.Push != nil && s.Relay != nil {
		st := mobilepush.Status{Ready: true, PushCapable: s.Relay.Status().State == "connected"}
		if st.PushCapable {
			// A self-hosted relay without push keys carries the phone and
			// drops its notifications.
			if can, known := s.Relay.CanPush(ctx); known && !can {
				st.PushCapable, st.Blocked = false, "relay"
			}
		}
		return st, nil
	}
	ready, capable, err := s.Bridge.MobilePushStatus(ctx)
	return mobilepush.Status{Ready: ready, PushCapable: capable}, err
}

// goPushes: this push is Go's to build (Node is idle and would have to be
// woken for it).
func (s *Server) goPushes() bool { return s.Push != nil && s.nodeIdle() }

// atDesk is userIsAtDesk().
func (s *Server) atDesk() bool {
	// Dev/test hook: deliver to the phone even while someone is typing here.
	if os.Getenv("ALMA_MOBILE_PUSH_IGNORE_IDLE") == "1" {
		return false
	}
	return s.NativePower == nil || s.NativePower.AtDesk()
}

// threadTitle is `getThreadById(id)?.title?.trim() || 'Alma'`.
func threadTitle(ctx context.Context, db *sql.DB, threadID string) (string, error) {
	var title sql.NullString
	err := db.QueryRowContext(ctx, `SELECT title FROM chat_threads WHERE id = ?`, threadID).Scan(&title)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if t := jsonx.TrimJS(title.String); t != "" {
		return t, nil
	}
	return "Alma", nil
}

// notificationTitle names a phone notification: whoever answers in the
// personal agent's main conversation (Alma, or the name she was given), the
// conversation's own title everywhere else (X: @T_t__biu). Node's
// notificationTitle.
func (s *Server) notificationTitle(ctx context.Context, db *sql.DB, threadID string) (string, error) {
	if main := s.mainThreadForBots(ctx); main == "" || main != threadID {
		return threadTitle(ctx, db, threadID)
	}
	var name sql.NullString
	err := db.QueryRowContext(ctx, `SELECT name FROM bots WHERE is_default = 1 LIMIT 1`).Scan(&name)
	if n := jsonx.TrimJS(name.String); err == nil && n != "" {
		return n, nil
	}
	return "Alma", nil
}

// phoneQuestion is firePhoneQuestionNotification: Node's while Node is up.
func (s *Server) phoneQuestion(ctx context.Context, threadID, requestID, header, question string) error {
	if !s.goPushes() {
		return s.Bridge.MobileQuestion(ctx, threadID, requestID, header, question)
	}
	db := s.DB()
	if db == nil {
		return nil
	}
	if has, err := mobilepush.HasDevices(ctx, db); err != nil || !has {
		return err
	}
	if s.atDesk() {
		return nil
	}
	title, err := s.notificationTitle(ctx, db, threadID)
	if err != nil {
		return err
	}
	var parts []string
	for _, p := range []string{jsonx.TrimJS(header), jsonx.TrimJS(question)} {
		if p != "" {
			parts = append(parts, p)
		}
	}
	body := strings.Join(parts, " — ")
	if body == "" {
		body = "Alma has a question for you"
	}
	frame, err := s.Push.Notify(ctx, mobilepush.Content{ThreadID: threadID, Title: title, Body: body, Kind: "question", Data: [][2]string{{"requestId", requestID}}})
	if frame != nil {
		log.Printf("[QuestionNotification] phone push queued { threadId: %s, requestId: %s }", threadID, requestID)
	}
	return err
}

// errReplyNotifyNode: a reply notification Go does not build as Node would.
var errReplyNotifyNode = errors.New("reply notification is Node's")

// collapseJS is `.replace(/\s+/g, ' ').trim()`.
func collapseJS(s string) string {
	return jsonx.TrimJS(strings.Join(strings.FieldsFunc(s, jsonx.IsJSSpace), " "))
}

// firstParagraph is `text.split(/\n\s*\n/, 1)[0]`.
func firstParagraph(text string) string {
	for i := 0; i < len(text); i++ {
		if text[i] != '\n' {
			continue
		}
		for _, r := range text[i+1:] {
			if r == '\n' {
				return text[:i]
			}
			if !jsonx.IsJSSpace(r) {
				break
			}
		}
	}
	return text
}

// previewClamp is fireBackgroundReplyNotification's clamp: 110 UTF-16
// units, trimEnd, then '…' (a lone first half of a pair dropped).
func previewClamp(s string) string {
	u := utf16.Encode([]rune(s))
	if len(u) <= 110 {
		return s
	}
	c := u[:110]
	if last := c[len(c)-1]; last >= 0xd800 && last < 0xdc00 {
		c = c[:len(c)-1]
	}
	return strings.TrimRightFunc(string(utf16.Decode(c)), jsonx.IsJSSpace) + "…"
}

var inlineThinkTags = [][2]string{
	{"<thinking>", "</thinking>"},
	{"<think>", "</think>"},
	{"<thought>", "</thought>"},
}

func hasASCIIFoldPrefixAt(s string, idx int, lowerPrefix string) bool {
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

func indexOfASCIIFold(s, lowerNeedle string, from int) int {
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
		if c == first && hasASCIIFoldPrefixAt(s, i, lowerNeedle) {
			return i
		}
	}
	return -1
}

func matchFenceOpen(line string) (byte, int) {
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
	if n < 3 {
		return 0, 0
	}
	if ch == '`' && strings.IndexByte(line[j:], '`') >= 0 {
		return 0, 0
	}
	return ch, n
}

func matchFenceClose(line string, fenceChar byte, fenceLen int) bool {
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

func matchInlineThinkOpen(s string, idx int) (open, close string, ok bool) {
	for _, pair := range inlineThinkTags {
		if hasASCIIFoldPrefixAt(s, idx, pair[0]) {
			return pair[0], pair[1], true
		}
	}
	return "", "", false
}

// stripInlineThinkTags strips line-leading <think>, <thinking>, and <thought>
// blocks (case-insensitive) outside Markdown fenced code blocks, matching
// electron/reply-notification-preview.ts.
func stripInlineThinkTags(s string) string {
	if s == "" {
		return ""
	}
	if indexOfASCIIFold(s, "<think", 0) < 0 && indexOfASCIIFold(s, "<thought", 0) < 0 {
		return s
	}
	var out strings.Builder
	i, n := 0, len(s)
	var fenceChar byte
	fenceLen := 0
	for i < n {
		nl := strings.IndexByte(s[i:], '\n')
		lineEnd := n
		lineNoNlEnd := n
		if nl >= 0 {
			lineEnd = i + nl + 1
			lineNoNlEnd = i + nl
		}
		if lineNoNlEnd > i && s[lineNoNlEnd-1] == '\r' {
			lineNoNlEnd--
		}
		lineNoNl := s[i:lineNoNlEnd]
		if fenceChar == 0 {
			if ch, fl := matchFenceOpen(lineNoNl); ch != 0 {
				fenceChar, fenceLen = ch, fl
				out.WriteString(s[i:lineEnd])
				i = lineEnd
				continue
			}
		} else {
			if matchFenceClose(lineNoNl, fenceChar, fenceLen) {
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
		if open, closeTag, ok := matchInlineThinkOpen(s, p); ok {
			closeIdx := indexOfASCIIFold(s, closeTag, p+len(open))
			if closeIdx < 0 {
				break
			}
			after := closeIdx + len(closeTag)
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
			continue
		}
		out.WriteString(s[i:lineEnd])
		i = lineEnd
	}
	return out.String()
}

func attemptCompletionResult(po *jsonx.Object) string {
	for _, key := range []string{"output", "input"} {
		if holder, ok := jsonx.AsObject(po.Val(key)); ok {
			if res, ok := holder.Val("result").(string); ok && jsonx.TrimJS(res) != "" {
				return res
			}
		}
	}
	return ""
}

func cleanReplySegment(raw string) string {
	return stripInlineThinkTags(xmas.Strip(raw))
}

// replyFinalTextFromParts extracts the text from the final reply phase (after
// the last tool call, or the tool-AttemptCompletion result), stripping inline
// think blocks and Christmas markers. A turn that ends on a tool call (a card
// drawn, a file sent) gives the last text before it; one without text gives "".
func replyFinalTextFromParts(parts []any) string {
	var texts, last []string
	next := func(t []string) {
		if len(texts) > 0 {
			last = texts
		}
		texts = t
	}
	for _, p := range parts {
		po, ok := jsonx.AsObject(p)
		if !ok {
			continue
		}
		typ, ok := po.Val("type").(string)
		if !ok {
			continue
		}
		switch {
		case typ == "text":
			if t, ok := po.Val("text").(string); ok {
				if cleaned := cleanReplySegment(t); jsonx.TrimJS(cleaned) != "" {
					texts = append(texts, cleaned)
				}
			}
		case typ == "tool-AttemptCompletion":
			if res := attemptCompletionResult(po); res != "" {
				if cleaned := cleanReplySegment(res); jsonx.TrimJS(cleaned) != "" {
					next([]string{cleaned})
					continue
				}
			}
			next(nil)
		case typ == "dynamic-tool" || strings.HasPrefix(typ, "tool-"):
			next(nil)
		}
	}
	if len(texts) == 0 {
		texts = last
	}
	return jsonx.TrimJS(strings.Join(texts, "\n"))
}

// replyText is the reply's final-phase text parts joined by '\n' and trimmed.
func replyText(ctx context.Context, db *sql.DB, messageID string) (string, error) {
	var msg sql.NullString
	err := db.QueryRowContext(ctx, `SELECT message FROM chat_messages WHERE id = ?`, messageID).Scan(&msg)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !msg.Valid {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	v, err := jsonx.Parse([]byte(msg.String))
	if err != nil {
		return "", errReplyNotifyNode // drizzle throws on a column that is not JSON
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return "", nil
	}
	parts, ok := o.Val("parts").([]any)
	if !ok {
		return "", nil
	}
	return replyFinalTextFromParts(parts), nil
}

// silentReply reports whether the stored reply is nooutput.IsSilentReply.
func silentReply(ctx context.Context, db *sql.DB, messageID string) (bool, error) {
	var msg, meta sql.NullString
	err := db.QueryRowContext(ctx, `SELECT message, metadata FROM chat_messages WHERE id = ?`, messageID).Scan(&msg, &meta)
	if errors.Is(err, sql.ErrNoRows) || err == nil && !msg.Valid {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	m, err := jsonx.Parse([]byte(msg.String))
	if err != nil {
		return false, errReplyNotifyNode // drizzle throws on a column that is not JSON
	}
	var md any
	if meta.Valid && meta.String != "" {
		if md, err = jsonx.Parse([]byte(meta.String)); err != nil {
			md = nil
		}
	}
	return nooutput.IsSilentReply(m, md), nil
}

// isLeadChildThread reports whether threadID is a Lead child Alma session
// (via live leads.json or persisted chat_threads.metadata.leadParentId).
func (s *Server) isLeadChildThread(ctx context.Context, db *sql.DB, threadID string) bool {
	if threadID == "" {
		return false
	}
	if s.leads != nil && s.leads.IsAlmaChild(threadID) {
		return true
	}
	if db == nil {
		return false
	}
	var raw sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT metadata FROM chat_threads WHERE id = ?`, threadID).Scan(&raw); err != nil || !raw.Valid || raw.String == "" {
		return false
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return false
	}
	meta, ok := jsonx.AsObject(v)
	if !ok {
		return false
	}
	lp, _ := meta.Val("leadParentId").(string)
	lp = strings.TrimSpace(lp)
	return lp != "" && lp != threadID
}

// replyNotifyGo is fireBackgroundReplyNotification's phone push, built
// here while Node is idle. errReplyNotifyNode: Node's to send.
func (s *Server) replyNotifyGo(ctx context.Context, db *sql.DB, threadID, messageID, overview string) error {
	// G38a: the agent Go attached answers ownsNotification here.
	skip, personalMain, err := s.personalReplyNotify(ctx, threadID)
	if err != nil || skip {
		return err
	}
	// Channel-driven threads deliver the reply inside that app (a desktop
	// thread a chat follows by /continue is still the app's).
	var one int
	err = db.QueryRowContext(ctx, `SELECT 1 FROM channel_mappings WHERE thread_id = ? AND COALESCE(attached, 0) = 0 LIMIT 1`, threadID).Scan(&one)
	if err == nil {
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return errReplyNotifyNode
	}
	// A Lead child's finished reply is muted by Settings → Notifications
	// (ui.muteLeadChildNotifications, on by default): s.Push.Mute,
	// leadChildPushMuted.
	// A reply that says only "(no output)": every client hides it
	// (isSilentReply), so it notifies nobody either.
	if silent, err := silentReply(ctx, db, messageID); err != nil || silent {
		return err
	}
	preview := collapseJS(overview)
	if preview != "" {
		preview = previewClamp(preview)
	} else {
		text, err := replyText(ctx, db, messageID)
		if err != nil {
			return errReplyNotifyNode
		}
		if text == "" {
			return nil // tool-calls-only turn
		}
		preview = previewClamp(collapseJS(firstParagraph(text)))
	}
	if preview == "" || nooutput.IsWholeSentinel(preview) {
		return nil
	}
	// Alma restating the reply she just sent (personal main chat): the
	// clients hide it, so nobody is buzzed for it either.
	if personalMain {
		if of, err := s.personalRepeatOf(ctx, threadID, messageID); err != nil || of != "" {
			return err
		}
	}
	title, err := s.notificationTitle(ctx, db, threadID)
	if err != nil {
		return errReplyNotifyNode
	}
	// firePhoneReplyNotification
	if has, err := mobilepush.HasDevices(ctx, db); err != nil || !has {
		return err
	}
	if s.atDesk() {
		return nil
	}
	frame, err := s.Push.Notify(ctx, mobilepush.Content{ThreadID: threadID, Title: title, Body: preview, Kind: "reply"})
	if frame != nil {
		n, _ := frame.Val("notifications").([]any)
		log.Printf("[ReplyNotification] phone push queued { threadId: %s, devices: %d }", threadID, len(n))
	}
	return err
}
