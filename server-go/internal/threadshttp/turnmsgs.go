package threadshttp

// G7c (PLAN.md "G7"): the messages a main turn sends, built in Go — what
// prepareTurn and prepareTurnRequest make of the thread before the history
// conversion (electron/server.ts at 4c5050908):
//
//	getThreadWithMessages(threadId)          (the active path)
//	sliceBeforeRetriedMessage(…, retryOf)    (retryResume.ts)
//	buildEffectiveMessages(…)                (compaction-view.ts)
//	the legacy channel-context strip         (telegram, discord, feishu)
//	the ephemeral context on the last user message
//	noticesForModel(…)                       (threadNotice.ts)
//
// as UIMessage objects in the key order Node's spreads leave, so a message
// marshals to the bytes Node's JSON.stringify writes. QuickChat's screen
// snippet is Node's (it reads the frontmost window): such a turn is not
// built, unless Go rendered the snippet (the idle driver, G27 slice 4).

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// TurnHistoryInput is what of the turn's options the messages read.
type TurnHistoryInput struct {
	RetryOf   string // opts.retryOfMessageId
	Source    string // opts.source
	Ephemeral string // opts.ephemeralContext
	QuickChat bool   // opts.fromQuickChat
	// Snippet is a QuickChat turn's Hummingbird context as Go rendered it
	// (G27 slice 4, the idle driver's; "" none). nil: Node's, not built.
	Snippet *string
	// HostZone is formatSentAtLocal's default zone ("" when unknown: a
	// user row without its own zone is then not built).
	HostZone string
	// TrimUnfinishedTail applies retryResume.ts withoutUnfinishedReplyTail
	// when building a retry attempt's prompt: trims trailing unfinished
	// text/reasoning (and any incomplete input-streaming tool args) from a
	// failed attempt's assistant reply not in RetryKnownIDs.
	TrimUnfinishedTail bool
	RetryKnownIDs      map[string]bool
	// PerspectiveBotID projects peer bots' assistant rows into attributed user
	// turns (`[Name (@slug)]: ...` without tool parts) and drops hidden PASS /
	// duplicate rows for multi-bot rooms and group chats.
	PerspectiveBotID string
	OwnerName        string
	TagUserSpeaker   bool
}

// TurnMessagesResult is the built list and the thread row it was read with.
type TurnMessagesResult struct {
	Messages []any // *jsonx.Object UIMessages
	Thread   *jsonx.Object
	// Prompt (G7 part 6c(b)): the messages as Node's turn.messages holds
	// them at the turn_prompt frame (turnRefsGoBody's input): before
	// noticesForModel, which prepareTurn runs after the frame.
	Prompt []*jsonx.Object
	// RawPrompt is Prompt before ephemeralContext / QuickChat screen snippet
	// injection, matching Node's turn.analysisMessages for pre-turn tool,
	// memory, and skill analysis.
	RawPrompt []*jsonx.Object
}

// ErrTurnMessagesNode wraps why a turn's messages stay Node's.
var ErrTurnMessagesNode = errors.New("not built")

func notBuilt(why string) error { return &notBuiltErr{why} }

type notBuiltErr struct{ why string }

func (e *notBuiltErr) Error() string        { return e.why }
func (e *notBuiltErr) Is(target error) bool { return target == ErrTurnMessagesNode }

// TurnMessages builds the turn's messages from the database.
func TurnMessages(ctx context.Context, db *sql.DB, threadID string, in TurnHistoryInput) (*TurnMessagesResult, error) {
	if in.QuickChat && in.Snippet == nil {
		return nil, notBuilt("quick chat (the screen snippet is Node's)")
	}
	var t *jsonx.Object
	var inner error
	err := readTx(ctx, db, func(tx dbtx) error {
		t, inner = readThread(tx, threadID, true)
		return inner
	})
	if err != nil {
		if inner != nil {
			err = inner // readTx's errDefer says only that it failed
		}
		return nil, notBuilt("read: " + err.Error())
	}
	if t == nil {
		return nil, notBuilt("no thread")
	}
	rows, _ := t.Val("messages").([]any)
	if in.RetryOf != "" {
		for i, v := range rows {
			if o, ok := v.(*jsonx.Object); ok && o.Val("id") == in.RetryOf {
				if i > 0 {
					rows = rows[:i]
				}
				break
			}
		}
	}
	eff, err := effRows(rows)
	if err != nil {
		return nil, notBuilt("rows: " + err.Error())
	}
	built, err := buildEffective(eff, in.HostZone)
	if err != nil {
		return nil, notBuilt("effective: " + err.Error())
	}
	msgs := make([]*jsonx.Object, len(built))
	for i, m := range built {
		if msgs[i], err = uiMessage(m); err != nil {
			return nil, err
		}
	}
	if channelSources[in.Source] {
		if msgs, err = stripChannelContext(msgs); err != nil {
			return nil, err
		}
	}
	if in.PerspectiveBotID != "" {
		// Who wrote a room message (botAuthor) and whether it was hidden as a
		// repeat (personalDuplicateOf) live on the row's metadata column, not
		// in the message JSON.
		rowMeta := make(map[string]*jsonx.Object, len(eff))
		for _, r := range eff {
			if id, ok := r.msgID.(string); ok && id != "" && r.meta != nil {
				rowMeta[id] = r.meta
			}
		}
		msgs = projectBotPerspective(msgs, rowMeta, in.PerspectiveBotID, in.OwnerName, in.TagUserSpeaker)
	}
	// Snapshot before ephemeralContext / QuickChat injection so pre-turn
	// tool/memory/skill analysis sees the user's actual message.
	rawPrompt := append([]*jsonx.Object(nil), msgs...)
	if in.Ephemeral != "" {
		if in.PerspectiveBotID != "" {
			// A bot's room turn: the room's context is the turn's own trailing
			// user message, after the newest posts.
			//   - Where the bot spoke last, its own reply would end the
			//     history, and a model in thinking mode takes a request ending
			//     on an assistant message as one to continue — DeepSeek refuses
			//     it with "The reasoning_text in the thinking mode must be
			//     passed back" (Discord: wembyfmvp).
			//   - Prepended to the last message, the long room block buried a
			//     teammate's newest post at its tail: in a relay the next bot
			//     read "[Alma (@alma)]: 别" as unposted and said 别 again
			//     (yetone, room "all").
			msgs = append(msgs, BotTurnCue(in.Ephemeral))
		} else if msgs, err = prependEphemeral(msgs, in.Ephemeral); err != nil {
			return nil, err
		}
	}
	// prepareTurn's QuickChat injection, after the ephemeral context's: the
	// snippet goes before the same text part.
	if in.QuickChat && *in.Snippet != "" {
		if msgs, err = prependEphemeral(msgs, *in.Snippet); err != nil {
			return nil, err
		}
	}
	if in.TrimUnfinishedTail {
		msgs = WithoutUnfinishedReplyTail(msgs, in.RetryKnownIDs)
	}
	out, err := noticesForModel(msgs)
	if err != nil {
		return nil, err
	}
	return &TurnMessagesResult{Messages: out, Thread: t, Prompt: msgs, RawPrompt: rawPrompt}, nil
}

func isSettledOrRunningToolPart(part any) bool {
	o, ok := jsonx.AsObject(part)
	if !ok || o == nil {
		return false
	}
	t, _ := o.Val("type").(string)
	if t != "dynamic-tool" && !strings.HasPrefix(t, "tool-") {
		return false
	}
	state, _ := o.Val("state").(string)
	return state != "input-streaming"
}

// WithoutUnfinishedReplyTail is electron/retryResume.ts withoutUnfinishedReplyTail:
// cuts a failed retry attempt's trailing unfinished prose/reasoning (and any
// incomplete input-streaming tool args) back to its last executed/finished tool
// step, or drops a text-only failed attempt row completely. Earlier messages
// present before the send (known) and compaction summaries/notices are left untouched.
func WithoutUnfinishedReplyTail(msgs []*jsonx.Object, known map[string]bool) []*jsonx.Object {
	if len(msgs) == 0 {
		return msgs
	}
	last := msgs[len(msgs)-1]
	if last == nil || last.Val("role") != "assistant" {
		return msgs
	}
	if id, _ := last.Val("id").(string); id != "" && known[id] {
		return msgs
	}
	if meta, ok := jsonx.AsObject(last.Val("metadata")); ok && meta != nil {
		if meta.Val("isCompactionSummary") == true || meta.Val("threadNotice") == true {
			return msgs
		}
	}
	parts, _ := last.Val("parts").([]any)
	end := len(parts)
	for end > 0 && !isSettledOrRunningToolPart(parts[end-1]) {
		end--
	}
	if end == len(parts) {
		return msgs
	}
	if end == 0 {
		return msgs[:len(msgs)-1]
	}
	trimmed := last.Clone()
	trimmed.Set("parts", append([]any(nil), parts[:end]...))
	out := make([]*jsonx.Object, len(msgs))
	copy(out, msgs)
	out[len(out)-1] = trimmed
	return out
}

// HostZone is the zone Node's Intl reads: TZ, else /etc/localtime's link
// ("" when neither names one).
func HostZone() string {
	if tz := os.Getenv("TZ"); tz != "" {
		return strings.TrimPrefix(tz, ":")
	}
	link, err := os.Readlink("/etc/localtime")
	if err != nil {
		return ""
	}
	if i := strings.Index(link, "zoneinfo/"); i >= 0 {
		return link[i+len("zoneinfo/"):]
	}
	return ""
}

// spreadMeta is {...v} for a message's metadata (undefined/null → {}).
func spreadMeta(v any, has bool) (*jsonx.Object, error) {
	if !has || v == nil {
		return jsonx.NewObject(), nil
	}
	switch x := v.(type) {
	case *jsonx.Object:
		return x.Clone(), nil
	case bool, float64:
		return jsonx.NewObject(), nil
	}
	return nil, notBuilt("metadata is not an object") // a string or array spreads its indexes
}

// uiMessage is the object buildEffectiveMessages pushes for m.
func uiMessage(m *effMsg) (*jsonx.Object, error) {
	if m.src == nil {
		return nil, notBuilt("no message")
	}
	if m.summary {
		o := jsonx.NewObject()
		if id, ok := m.src.Get("id"); ok {
			o.Set("id", id)
		}
		o.Set("role", "user")
		o.Set("parts", m.parts)
		meta := jsonx.NewObject()
		meta.Set("isCompactionSummary", true)
		o.Set("metadata", meta)
		return o, nil
	}
	o := m.src.Clone()
	srcMeta, hasMeta := m.src.Get("metadata")
	if m.before > 0 { // {...row.message, parts: tail, metadata: {...metadata, compactedPartsBefore}}
		meta, err := spreadMeta(srcMeta, hasMeta)
		if err != nil {
			return nil, err
		}
		meta.Set("compactedPartsBefore", m.before)
		o.Set("parts", m.parts) // replaced below for a user row
		o.Set("metadata", meta)
		srcMeta, hasMeta = meta, true
	}
	meta, err := spreadMeta(srcMeta, hasMeta)
	if err != nil {
		return nil, err
	}
	meta.Set("sentAt", m.sentAt)
	if m.zone != "" {
		meta.Set("sentAtTimeZone", m.zone)
	}
	if m.role == "user" && m.notes {
		// The notes' spread ({...rawMessage, parts}) comes first: a message
		// without parts gets them before a metadata it also lacked.
		o.Set("parts", m.parts)
	}
	o.Set("metadata", meta)
	if m.role == "user" || m.cleared {
		o.Set("parts", m.parts)
	}
	// Another row's parts: message.parts as it was (undefined stays out).
	return o, nil
}

var channelSources = map[string]bool{"telegram": true, "telegram-group": true, "discord": true, "feishu": true}

var (
	fromLine      = lazyre.New(`\n\n\[From:` + jsSpaceClass)
	channelBlocks = []*lazyre.Regexp{
		lazyre.New(`(?s)⚠️ RECENT GROUP CHAT HISTORY.*?---END HISTORY---` + jsSpaceClass + `*`),
		lazyre.New(`(?s)RECENT CHAT HISTORY.*?---END HISTORY---` + jsSpaceClass + `*`),
		lazyre.New(`(?s)📋 GROUP-SPECIFIC RULES.*?---END RULES---` + jsSpaceClass + `*`),
		lazyre.New(`(?s)⚠️ RECENT GROUP INTERACTIONS.*?---END CROSS-GROUP CONTEXT---` + jsSpaceClass + `*`),
		lazyre.New(`(?s)\[SENDER PROFILE —.*?\[/SENDER PROFILE\]` + jsSpaceClass + `*`),
		lazyre.New(`(?s)PEOPLE PROFILES —.*?to look up profiles on demand\.` + jsSpaceClass + `*`),
	}
)

// firstTextPart is parts.findIndex(p => p.type === 'text') (a part that is
// not an object would throw).
func firstTextPart(parts []any) (int, error) {
	for i, p := range parts {
		o, ok := p.(*jsonx.Object)
		if !ok {
			return 0, notBuilt("a part is not an object")
		}
		if o.Val("type") == "text" {
			return i, nil
		}
	}
	return -1, nil
}

func withPart(m *jsonx.Object, parts []any, i int, text string) *jsonx.Object {
	np := append([]any(nil), parts...)
	np[i] = textPart(text)
	o := m.Clone()
	o.Set("parts", np)
	return o
}

// stripChannelContext is prepareTurn's legacy embedded-context strip on
// every user message but the last.
func stripChannelContext(msgs []*jsonx.Object) ([]*jsonx.Object, error) {
	last := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Val("role") == "user" {
			last = i
			break
		}
	}
	for i, m := range msgs {
		if m.Val("role") != "user" || i == last {
			continue
		}
		pv := m.Val("parts")
		if !jsonx.Truthy(pv) {
			continue
		}
		parts, ok := pv.([]any)
		if !ok {
			return nil, notBuilt("parts are not an array")
		}
		ti, err := firstTextPart(parts)
		if err != nil {
			return nil, err
		}
		if ti < 0 {
			continue
		}
		text, ok := parts[ti].(*jsonx.Object).Val("text").(string)
		if !ok {
			return nil, notBuilt("a text part's text is not a string")
		}
		cleaned := text
		if strings.HasPrefix(cleaned, "[System:") {
			if loc := fromLine.FindStringIndex(cleaned); loc != nil {
				cleaned = cleaned[loc[0]+2:]
			} else if k := strings.LastIndex(cleaned, "\n\n"); k > 0 {
				after := cleaned[k+2:]
				if after != "" && !strings.HasPrefix(after, "[System:") && !strings.HasPrefix(after, "⚠️") &&
					!strings.HasPrefix(after, "PEOPLE") && !strings.HasPrefix(after, "📋") {
					cleaned = after
				}
			}
		}
		for _, re := range channelBlocks {
			cleaned = re.ReplaceAllLiteralString(cleaned, "")
		}
		if cleaned != text {
			msgs[i] = withPart(m, parts, ti, jsonx.TrimJS(cleaned))
		}
	}
	return msgs, nil
}

// prependEphemeral puts the ephemeral context before the last user
// message's first text part.
func prependEphemeral(msgs []*jsonx.Object, ctx string) ([]*jsonx.Object, error) {
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		if m.Val("role") != "user" || !jsonx.Truthy(m.Val("parts")) {
			continue
		}
		parts, ok := m.Val("parts").([]any)
		if !ok {
			return nil, notBuilt("parts are not an array")
		}
		ti, err := firstTextPart(parts)
		if err != nil {
			return nil, err
		}
		if ti >= 0 {
			text, ok := parts[ti].(*jsonx.Object).Val("text").(string)
			if !ok {
				return nil, notBuilt("a text part's text is not a string")
			}
			msgs[i] = withPart(m, parts, ti, ctx+"\n\n"+text)
		}
		break
	}
	return msgs, nil
}

// BotTurnCueID is the id of the request-only user message a bot's room turn
// ends on (bot-perspective.ts BOT_TURN_CUE_ID).
const BotTurnCueID = "bot-turn-cue"

// BotTurnCue is bot-perspective.ts botTurnCue: the room context as the
// turn's trailing user message, never stored.
func BotTurnCue(text string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("id", BotTurnCueID)
	o.Set("role", "user")
	o.Set("parts", []any{textPart(text)})
	return o
}

func endsOnUser(msgs []*jsonx.Object) bool {
	return len(msgs) > 0 && msgs[len(msgs)-1].Val("role") == "user"
}

// ThreadNoticePrefix is THREAD_NOTICE_MODEL_PREFIX.
const ThreadNoticePrefix = "[Thread notice — posted by an outside process with `alma thread notify`, not typed by the user]"

// noticesForModel is threadNotice.ts noticesForModel.
func noticesForModel(msgs []*jsonx.Object) ([]any, error) {
	out := make([]any, 0, len(msgs))
	for _, m := range msgs {
		meta, ok := jsonx.AsObject(m.Val("metadata"))
		if m.Val("role") != "assistant" || !ok || m.Val("metadata") == nil || meta.Val("threadNotice") != true {
			out = append(out, m)
			continue
		}
		if meta.Val("noContext") == true {
			continue
		}
		var texts []string
		if pv := m.Val("parts"); pv != nil {
			parts, ok := pv.([]any)
			if !ok {
				return nil, notBuilt("notice parts are not an array")
			}
			for _, p := range parts {
				po, _ := jsonx.AsObject(p)
				if po == nil || po.Val("type") != "text" {
					continue
				}
				if s, ok := po.Val("text").(string); ok && s != "" {
					texts = append(texts, s)
				}
			}
		}
		if len(texts) == 0 {
			continue
		}
		o := jsonx.NewObject()
		if id, ok := m.Get("id"); ok {
			o.Set("id", id)
		}
		o.Set("role", "user")
		o.Set("parts", []any{textPart(ThreadNoticePrefix + "\n\n" + strings.Join(texts, "\n\n"))})
		out = append(out, o)
	}
	return out, nil
}

// roomMeta is m's metadata with the room keys its row carries filled in.
func roomMeta(m *jsonx.Object, rowMeta map[string]*jsonx.Object) *jsonx.Object {
	meta, _ := jsonx.AsObject(m.Val("metadata"))
	id, _ := m.Val("id").(string)
	row := rowMeta[id]
	if row == nil {
		return meta
	}
	var out *jsonx.Object
	for _, k := range []string{"botAuthor", "personalDuplicateOf", "threadNotice"} {
		v, ok := row.Get(k)
		if !ok || v == nil {
			continue
		}
		if meta != nil {
			if cur, has := meta.Get(k); has && cur != nil {
				continue
			}
		}
		if out == nil {
			if meta != nil {
				out = meta.Clone()
			} else {
				out = jsonx.NewObject()
			}
		}
		out.Set(k, v)
	}
	if out == nil {
		return meta
	}
	return out
}

// projectBotPerspective rewrites a shared room/group thread's history from
// perspectiveBotID's point of view:
//   - Drops assistant messages marked hidden via metadata.personalDuplicateOf.
//   - Keeps perspectiveBotID's own assistant turns intact (including tool parts).
//   - Projects other bots' assistant turns into role:"user" messages prefixed
//     with `[Name (@slug)]: ` containing text parts only (tool parts stripped).
//   - Optionally prefixes human user messages with `[OwnerName (User)]: `.
//
// rowMeta is each message's row metadata (chat_messages.metadata) by message
// id; its botAuthor / personalDuplicateOf / threadNotice count where the
// message's own metadata lacks them. Without it every room message read as
// Alma's, so a bot took its teammates' steps for its own and a hidden repeat
// still showed (yetone, room "all": PM saw "my replies '别' twice").
func projectBotPerspective(msgs []*jsonx.Object, rowMeta map[string]*jsonx.Object, botID, ownerName string, tagUser bool) []*jsonx.Object {
	out := make([]*jsonx.Object, 0, len(msgs))
	owner := strings.TrimSpace(ownerName)
	if owner == "" {
		owner = "Owner"
	}
	for _, m := range msgs {
		if m == nil {
			continue
		}
		meta := roomMeta(m, rowMeta)
		if meta != nil && jsonx.Truthy(meta.Val("personalDuplicateOf")) {
			continue
		}
		role, _ := m.Val("role").(string)
		if role == "assistant" {
			if meta != nil && meta.Val("threadNotice") == true {
				out = append(out, m)
				continue
			}
			authorID, authorName, authorSlug := "alma", "Alma", "alma"
			if meta != nil {
				if ba, ok := jsonx.AsObject(meta.Val("botAuthor")); ok && ba != nil {
					if v, ok := ba.Val("botId").(string); ok && v != "" {
						authorID = v
					}
					if v, ok := ba.Val("name").(string); ok && v != "" {
						authorName = v
					}
					if v, ok := ba.Val("slug").(string); ok && v != "" {
						authorSlug = v
					}
				}
			}
			if authorID == botID {
				out = append(out, m)
				continue
			}
			var texts []string
			if parts, ok := m.Val("parts").([]any); ok {
				for _, p := range parts {
					po, _ := jsonx.AsObject(p)
					if po == nil || po.Val("type") != "text" {
						continue
					}
					if s, ok := po.Val("text").(string); ok && strings.TrimSpace(s) != "" {
						texts = append(texts, s)
					}
				}
			}
			if len(texts) == 0 {
				continue
			}
			o := jsonx.NewObject()
			if id, ok := m.Get("id"); ok {
				o.Set("id", id)
			}
			o.Set("role", "user")
			o.Set("parts", []any{textPart("[" + authorName + " (@" + authorSlug + ")]: " + strings.Join(texts, "\n"))})
			out = append(out, o)
			continue
		}
		if role == "user" && tagUser {
			if meta != nil && meta.Val("isCompactionSummary") == true {
				out = append(out, m)
				continue
			}
			if parts, ok := m.Val("parts").([]any); ok {
				ti, err := firstTextPart(parts)
				if err == nil && ti >= 0 {
					if text, ok := parts[ti].(*jsonx.Object).Val("text").(string); ok && text != "" && !strings.HasPrefix(text, "[") {
						m = withPart(m, parts, ti, "["+owner+" (User)]: "+text)
					}
				}
			}
		}
		out = append(out, m)
	}
	return out
}
