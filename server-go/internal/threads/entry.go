package threads

// G7 4.3 step 1 (PLAN.md "G7", 4.3 plan): the turn entry's claim. A
// claimed generate_response that none of the fallbacks below sends back to
// Node is one Go may enter itself. Steps 2–4 (the user row and the
// registry from Go's entry, turn_run from Go's own build, Node's side
// without a BridgedTurn) are not built, so even a turn Go would take is
// still forwarded: this step decides and logs, and the wide set counts the
// decisions per reason before anything acts on them.
//
// On by default since G7 part 4 (claim runs over the turn and threads
// subsets and the full suite with no disagreement): ALMA_GO_TURN_ENTRY_CLAIM=0
// turns the decision off, and the G6 kill switches (TurnEntryInGo:
// ALMA_NODE_GEN_TURN_ENTRY, OWNER, REGISTRY) keep it off whatever that says.
//
// The fallbacks the frame shows (each logged `[GoTurn] entry stays in Node
// (<why>)`); the ones only a build shows (QuickChat's tail, compaction
// past the token limit, history with the activity recorder: turnprep's
// `not built in Go` reasons) are step 3's, checked after Go's build.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/attachments"
	"github.com/yetone/alma/server-go/internal/genreg"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/recovery"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/tzcanon"
)

// EntryClaimEnabled: the claim decision runs (4.3 step 1; on unless
// ALMA_GO_TURN_ENTRY_CLAIM=0 or a G6 kill switch).
func EntryClaimEnabled() bool {
	return os.Getenv("ALMA_GO_TURN_ENTRY_CLAIM") != "0" && TurnEntryInGo()
}

type entryFrame struct {
	Type string `json:"type"`
	Data struct {
		ThreadID           string          `json:"threadId"`
		Model              string          `json:"model"`
		UserMessage        json.RawMessage `json:"userMessage"`
		RetryOfMessageID   json.RawMessage `json:"retryOfMessageId"`
		ReplaceMessageID   json.RawMessage `json:"replaceMessageId"`
		Regenerate         json.RawMessage `json:"regenerate"`
		Source             json.RawMessage `json:"source"`
		FromQuickChat      json.RawMessage `json:"fromQuickChat"`
		HummingbirdContext json.RawMessage `json:"hummingbirdContext"`
		NoTools            json.RawMessage `json:"noTools"`
		EphemeralModel     json.RawMessage `json:"ephemeralModel"`
		EphemeralContext   json.RawMessage `json:"ephemeralContext"`
		// Node normalizes a reply target and a voice note in the metadata
		// (withNormalizedReplyTo / withNormalizedVoice) and reads its time
		// zone through Intl; Go enters only what the composers send on a
		// plain message (entryMetadataWhy).
		UserMessageMetadata json.RawMessage `json:"userMessageMetadata"`
	} `json:"data"`
}

// entryInputs is what the decision reads besides the frame: the claim's
// decision, the plugin gate's answer (nil: none), whether Node holds the
// thread's stops (G6a), and the model's provider row type ("" with found
// false: no row).
type entryInputs struct {
	decision string
	plugins  *bool
	held     bool
	live     bool // a Go turn of the thread is still in the runner (step 2)
	provider func(id string) (typ string, found bool, err error)
	// branches (G26, the idle driver only): a retry, an edit or a
	// regenerate may be entered too (sendBranch).
	branches bool
}

// idleSources (G27) are the sources of a send the idle driver prepares in
// Go: an automated turn whose prepare differs from a plain send's only in
// what the turn's source names (the row's origin and participation, the
// history section's source, the personal context, the native tools' and
// the finish's), none of a channel's (its legacy context, its section, its
// effort). thread-send (G27 slice 5) is alma thread send's turn
// (server/threadsend.go), its note an ephemeral context; background-resume
// (G28b) is flushBgResume's (server/g28_bgresume.go); heartbeat (G36) is
// the heartbeat tick's (heartbeat/g36_tick.go); scheduled-send (G49) is
// tickScheduledSends' (server/g49_schedsend.go); loop (G50) is tickLoops'
// (server/g50_loops.go); dispatch, routed, webhook and personal-followup
// (G179) are the personal agent's (server/g179_personalstart.go);
// lead-report (G180) is a lead's report turn (server/g159_leadgo.go).
// system-commitment-followup (G330) is the Telegram bridge's nudge to do
// what a reply promised (telegrambridge/reply.go): not a channel's source
// (turn-channel.ts leaves it out), so its prepare is a plain one's.
var idleSources = map[string]bool{"cron": true, "goal": true, "steering-followup": true, "thread-send": true, "background-resume": true, "heartbeat": true, "scheduled-send": true, "loop": true, "recovery": true,
	"dispatch": true, "routed": true, "webhook": true, "personal-followup": true, "lead-report": true,
	"system-commitment-followup": true, "bot-room": true, "team-bot": true}

// idleSource is the send's source when it is one of idleSources, else "".
func idleSource(raw json.RawMessage) string {
	var v string
	if json.Unmarshal(raw, &v) != nil || !idleSources[v] {
		return ""
	}
	return v
}

// sourcedEntryInGo (G213): Go's entry takes a plain send of an
// idleSources source with Node up (kill switch
// ALMA_NODE_GEN_SOURCED_ENTRY=1: only the idle driver enters one).
func sourcedEntryInGo() bool { return os.Getenv("ALMA_NODE_GEN_SOURCED_ENTRY") != "1" }

// editEntryInGo (G217): with Node up, Go's entry writes an edit's user row
// too (user_save already replaces the slot in one transaction: P0 rule 9);
// Node's prepare takes the entered row as for a plain send. A retry, a
// regenerate or a follow-up saves no row and stays Node's.
// Kill switch ALMA_NODE_GEN_EDIT_ENTRY=1.
func editEntryInGo() bool { return os.Getenv("ALMA_NODE_GEN_EDIT_ENTRY") != "1" }

// channelIdleSources (G220) are the chat channels' sources (turn-channel.ts
// CHANNEL_SOURCES: the Go bridges' Telegram, Discord and WeChat turns),
// whose plain send the idle driver prepares too: their prompt section is
// turnprompt.Channel, their effort the channel's (channelReasoningEffort),
// the legacy context strip TurnMessages'. With Node up the send stays
// Node's (the WS handler fills the effort).
//
// G224: Feishu and Lark too (the Go bridge's feishubridge turns). Node's
// turn has no channel section for them (CHANNEL_SOURCES leaves them out)
// and their effort is the channel's (CHANNEL_SECTION_BY_SOURCE), so their
// prepare differs from Telegram's only in that missing section.
//
// G284: Raft too (raftbridge's turns), like Feishu: no channel section,
// the effort the channel's. Kill switch ALMA_NODE_IDLE_RAFT=1.
//
// DingTalk too (yetone/alma-releases#960): a Go-only bridge, like Raft.
var channelIdleSources = map[string]bool{"telegram": true, "telegram-group": true, "discord": true, "weixin": true, "feishu": true, "lark": true, "raft": true, "dingtalk": true}

// feishuIdleEnabled: G224's kill switch, ALMA_NODE_IDLE_FEISHU=1.
func feishuIdleEnabled() bool { return os.Getenv("ALMA_NODE_IDLE_FEISHU") != "1" }

// channelIdleEnabled: G220's kill switch, ALMA_NODE_IDLE_CHANNEL=1.
func channelIdleEnabled() bool { return os.Getenv("ALMA_NODE_IDLE_CHANNEL") != "1" }

// idleChannel is the send's source when it is a channel's the idle driver
// prepares, else "".
func idleChannel(raw json.RawMessage) string {
	var v string
	if !channelIdleEnabled() || json.Unmarshal(raw, &v) != nil || !channelIdleSources[v] {
		return ""
	}
	if (v == "feishu" || v == "lark") && !feishuIdleEnabled() {
		return ""
	}
	if v == "raft" && os.Getenv("ALMA_NODE_IDLE_RAFT") == "1" {
		return ""
	}
	return v
}

// IdleSource is idleSource for the server's idle builder, a channel's
// source too (G220).
func IdleSource(raw json.RawMessage) string {
	if v := idleSource(raw); v != "" {
		return v
	}
	return idleChannel(raw)
}

// sendBranch is the kind of send a generate_response's fields make, as
// Node's prepareTurn on an idle thread reads them: "plain" (a user message,
// no retry or edit), "edit" (a user message replacing replaceMessageId's
// slot), "retry" (no user message: a new reply in retryOfMessageId's
// slot), "regenerate" (no user message, regenerate true: a new reply at the
// end), "followup" (no user message, no retry, edit or regenerate: a turn
// from the thread's history as it is, settleTurnEnd's
// generateChatResponse(threadId, model, null, {source: 'steering-followup'})).
// "" for any other mix (a user message with a retry, a replace without
// one, a non-string id): Node's.
func sendBranch(user, retryOf, replace, regenerate json.RawMessage) string {
	isStr := func(r json.RawMessage) bool {
		var s string
		return json.Unmarshal(r, &s) == nil && s != ""
	}
	regen := string(regenerate) == "true"
	switch {
	case truthy(user) && !truthy(retryOf) && !truthy(replace):
		return "plain"
	case truthy(user) && !truthy(retryOf) && isStr(replace):
		return "edit"
	case truthy(user) || truthy(replace):
		return ""
	case isStr(retryOf):
		return "retry"
	case !truthy(retryOf) && regen:
		return "regenerate"
	case !truthy(retryOf) && !regen:
		return "followup"
	}
	return ""
}

// entryFallback is why a claimed send stays in Node; "" = Go may enter it.
func entryFallback(msg []byte, in entryInputs) string {
	var f entryFrame
	if json.Unmarshal(msg, &f) != nil || f.Type != "generate_response" || f.Data.ThreadID == "" {
		return "not a generate_response"
	}
	d := f.Data
	branch := ""
	switch {
	case in.branches:
		branch = sendBranch(d.UserMessage, d.RetryOfMessageID, d.ReplaceMessageID, d.Regenerate)
	case editEntryInGo():
		if b := sendBranch(d.UserMessage, d.RetryOfMessageID, d.ReplaceMessageID, d.Regenerate); b == "edit" {
			branch = b // G217: the one branch Node up takes besides a plain send
		}
	}
	// G27 slice 3: a follow-up as the steering follow-up or multi-bot room/team turn Go starts.
	src := idleSource(d.Source)
	noUserOK := branch == "retry" || branch == "regenerate" || branch == "followup" && (src == "steering-followup" || src == "bot-room" || src == "team-bot")
	switch {
	case branch == "" && (truthy(d.RetryOfMessageID) || truthy(d.ReplaceMessageID) || string(d.Regenerate) == "true"):
		return "retry fold"
	case in.decision == genreg.DecisionFold:
		return "steer" // 4.3 step 5
	case in.decision != genreg.DecisionTurn:
		return "decision " + in.decision
	case !truthy(d.UserMessage) && !noUserOK:
		return "no user message"
	case truthy(d.Source) && !((in.branches && (branch == "plain" || branch == "followup") || !in.branches && branch == "" && sourcedEntryInGo()) && idleSource(d.Source) != "") &&
		!(in.branches && branch == "plain" && idleChannel(d.Source) != ""):
		// G27: the idle driver enters a plain send of an automated source
		// whose prepare it builds (idleSources). G213: with Node up, Go's
		// entry writes such a send's user row too (a retry or a send with
		// no user message stayed Node's above); Node prepares the turn.
		// G220: the idle driver enters a channel's plain send too.
		return "source"
	case (truthy(d.FromQuickChat) || truthy(d.HummingbirdContext)) && !in.branches:
		// G27 slice 4: the idle driver renders the Hummingbird context.
		return "QuickChat"
	case truthy(d.NoTools) || truthy(d.EphemeralModel) || truthy(d.EphemeralContext) && !(in.branches && jsonString(d.EphemeralContext)):
		// G27 slice 5: the idle driver folds a string context in
		// (goEphemeral).
		return "ephemeral turn"
	case truthy(d.UserMessageMetadata) && entryMetadataWhy(d.UserMessageMetadata) != "":
		return "message metadata: " + entryMetadataWhy(d.UserMessageMetadata)
	case d.Model == "":
		return "no model"
	case in.plugins == nil:
		return "no plugin gate"
	case *in.plugins:
		return "plugins may take part"
	case in.held:
		return "Node-held thread"
	case in.live:
		// Node's handler and prepareTurn wait on the stop gate of a Go turn
		// still finishing (its finalize window) before the user row; Go's
		// entry writes the row first, so it takes only a thread with none.
		return "Go turn still live"
	}
	providerID, _, ok := strings.Cut(d.Model, ":")
	if !ok || providerID == "" {
		return "no provider in model"
	}
	if in.provider == nil {
		return "no provider row"
	}
	typ, found, err := in.provider(providerID)
	switch {
	case err != nil:
		return "provider row unread"
	case !found:
		return "no provider row"
	case typ == "acp" && os.Getenv("ALMA_NODE_ACP_PREPARE") == "1":
		// G279c-2b: Go prepares an ACP turn too (its agent config, level,
		// Fast); the switch keeps it Node's.
		return "ACP provider"
	}
	return ""
}

// enteredRow is the user row Go's entry wrote for a claimed send (4.3 step
// 2), on the forwarded envelope as `entered`: Node's prepareTurn takes it as
// its S4a user_save answer instead of asking (goUserSave), so nothing else
// of the turn changes. TimeClues: Go reads the row's time clues after the
// envelope (S4b's time_clues_read), as it does after a user_saved.
type enteredRow struct {
	ID        string `json:"id"`
	Broadcast bool   `json:"broadcast"`
	TimeClues bool   `json:"timeClues,omitempty"`
	// HoldMs (contract tests only, ALMA_CT_ROW_HOLD_MS): the test hold of a
	// row Go's entry wrote, which Node's prepare sleeps when it takes the
	// row. Go's entry runs on the client's read goroutine, so a hold there
	// would also hold the client's next frames (a stop sent inside the
	// window would reach Node only after the send, racing its prepare to
	// the generation's create); in Node's prepare it sits where S4a's hold
	// does, between the frame and the turn's registration.
	HoldMs int64 `json:"holdMs,omitempty"`
	// TurnStartedAtMs (G7 part 6, nodebridge.TurnBeginInGo): the turn's
	// clock as Go stamped it at the entry, which Node's first prepare of
	// the send adopts instead of its own Date.now().
	TurnStartedAtMs int64 `json:"turnStartedAtMs,omitempty"`
}

// label names the row in a log line ("" ID: a retry or a regenerate the
// idle driver entered, which saves no user row).
func (r *enteredRow) label() string {
	if r.ID == "" {
		return "no user row"
	}
	return "user row " + r.ID
}

// entryRowInGo: step 2 runs for the sends the claim gives Go (kill switch
// ALMA_NODE_GEN_TURN_ENTRY_ROW=1: the claim only decides, as in step 1).
func entryRowInGo() bool {
	return os.Getenv("ALMA_NODE_GEN_TURN_ENTRY_ROW") != "1"
}

// threadLiveness is the runner's view of a thread's Go turns (turns.Runner).
type threadLiveness interface{ ThreadLive(threadID string) bool }

type threadIdleWaiter interface {
	WaitThreadIdle(threadID string, d time.Duration) bool
}

// entryClaim decides a forwarded send's entry (4.3 step 1) and, for one Go
// takes, writes its user row (step 2) before the frame goes to Node: the
// row's message_added goes out on the bridge socket first, where Node's
// own save put it (prepareTurn's first write and first broadcast of a send
// on an idle thread). nil: Node writes or asks for the row as before.
func (s *Service) entryClaim(msg []byte, cl claimRef, plugins *bool) *enteredRow {
	return s.entryClaimAs(msg, cl, plugins, false)
}

// entryClaimAs is entryClaim; idle (the idle driver's, G26): a retry, an
// edit or a regenerate is entered too. A retry or a regenerate saves no
// user row: its enteredRow has no ID (Broadcast true: nothing to wait on).
func (s *Service) entryClaimAs(msg []byte, cl claimRef, plugins *bool, idle bool) *enteredRow {
	row, _ := s.entryClaimWhy(msg, cl, plugins, idle)
	return row
}

// entryClaimWhy is entryClaimAs with why a nil row stays in Node (G452).
func (s *Service) entryClaimWhy(msg []byte, cl claimRef, plugins *bool, idle bool) (*enteredRow, string) {
	if cl.ID == "" || s.ctl == nil || !EntryClaimEnabled() {
		return nil, "entry off"
	}
	if cl.Repeat {
		log.Printf("[GoTurn] send %s on thread %s: entry stays in Node (a repeat send)", cl.ID, cl.ThreadID)
		return nil, "a repeat send"
	}
	in := entryInputs{decision: cl.Decision, plugins: plugins, branches: idle}
	// Node's held threads (G6a) are unknown until it reports them; with
	// Node never up (the idle driver, localhub.go) it holds none.
	local := s.local()
	s.holdMu.Lock()
	in.held = !local && (!s.holdsKnown || s.holds[cl.ThreadID])
	s.holdMu.Unlock()
	if tl, ok := s.Turns.(threadLiveness); ok && tl != nil {
		in.live = tl.ThreadLive(cl.ThreadID)
		// The claim found the thread idle: a turn still in the runner has
		// written its end and is finishing. Node's send awaits it
		// (goTurnBridge.stopGate); so does Go's entry, then takes the send.
		if w, ok := tl.(threadIdleWaiter); ok && in.live && cl.Decision == genreg.DecisionTurn {
			start := time.Now()
			if w.WaitThreadIdle(cl.ThreadID, writeWait) {
				in.live = false
				log.Printf("[GoTurn] send %s on thread %s: waited %v for the last Go turn's finish", cl.ID, cl.ThreadID, time.Since(start).Round(time.Millisecond))
			}
		}
	}
	if s.ctl.DB != nil {
		if db := s.ctl.DB(); db != nil {
			in.provider = func(id string) (string, bool, error) {
				ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
				defer cancel()
				var typ string
				err := db.QueryRowContext(ctx, `SELECT type FROM providers WHERE id = ?`, id).Scan(&typ)
				if errors.Is(err, sql.ErrNoRows) {
					return "", false, nil
				}
				return typ, err == nil, err
			}
		}
	}
	if why := entryFallback(msg, in); why != "" {
		log.Printf("[GoTurn] send %s on thread %s: entry stays in Node (%s)", cl.ID, cl.ThreadID, why)
		return nil, why
	}
	if !entryRowInGo() || s.UserSave == nil {
		log.Printf("[GoTurn] send %s on thread %s: entry would be Go's (forwarded: steps 2-4 not built)", cl.ID, cl.ThreadID)
		return nil, "row step off"
	}
	if idle {
		var f clientFrame
		if json.Unmarshal(msg, &f) == nil {
			if b := sendBranch(f.Data.UserMessage, f.Data.RetryOfMessageID, f.Data.ReplaceMessageID, f.Data.Regenerate); b == "retry" || b == "regenerate" || b == "followup" {
				log.Printf("[GoTurn] send %s on thread %s: entry is Go's (a %s: no user row)", cl.ID, cl.ThreadID, b)
				return &enteredRow{Broadcast: true}, ""
			}
		}
	}
	row, why := s.entryUserRow(msg, cl)
	if row == nil {
		log.Printf("[GoTurn] send %s on thread %s: entry stays in Node (user row: %s)", cl.ID, cl.ThreadID, why)
		return nil, "user row"
	}
	log.Printf("[GoTurn] send %s on thread %s: entry is Go's (user row %s)", cl.ID, cl.ThreadID, row.ID)
	return row, ""
}

// entryMetadataWhy is why a send's userMessageMetadata stays in Node; ""
// for what the desktop, iOS and Android composers send on a plain message:
// an object with sentAtTimeZone (a zone Intl resolves to itself, or one
// validMessageTimeZone drops: not a string, over 100 units) and a string
// optimisticId; a reply target (withNormalizedReplyTo, Go's port; an
// excerpt replyExcerpt would change is Node's), a voice note
// (withNormalizedVoice), and cite / slashSelectedSkills (stored as sent).
// Any other key is Node's.
func entryMetadataWhy(raw json.RawMessage) string {
	if entrySurrogate.Match(raw) {
		return "an escaped surrogate"
	}
	v, err := jsonx.Parse(raw)
	md, ok := jsonx.AsObject(v)
	if err != nil || !ok || md == nil {
		return "not an object"
	}
	for _, k := range md.Keys() {
		switch k {
		case "optimisticId":
			if _, ok := md.Val(k).(string); !ok {
				return "optimisticId not a string"
			}
		case "sentAtTimeZone":
			if z, ok := md.Val(k).(string); ok && utf16Len(z) <= 100 && !tzcanon.Canonical(z) {
				return "time zone Intl renames or rejects"
			}
		case "replyTo":
			// withNormalizedReplyTo: kept normalized or dropped.
			if _, why := threadshttp.NormalizeReplyTo(md.Val(k)); why != "" {
				return why
			}
		case "voice":
			// withNormalizedVoice: kept normalized or dropped. The personal
			// voice reply that reads it follows the turn's events (Node's
			// personal agent; it is not running while Node is idle).
			if _, why := attachments.NormalizeVoiceRaw(md.Val(k)); why != "" {
				return why
			}
		case "cronRunId", "cronAttemptId":
			// G27: a cron run's ids (CronService's generate), stored as
			// sent; the stop of the run's turn names them.
		case "almaGoalTurn", "goalCondition":
			// G27 slice 2: a goal turn's marks (startGoalTurn /
			// continueGoal), stored as sent.
		case "source":
			// G28b: flushBgResume's mark; G51: startup recovery's. Stored
			// as sent.
			if v := md.Val(k); v != "background-resume" && v != "recovery" {
				return "source not background-resume or recovery"
			}
		case "isRecoveryInjected":
			// G51: startup recovery's mark, stored as sent (clients draw
			// a chip for the turn, never its text).
			if md.Val(k) != true {
				return "isRecoveryInjected not true"
			}
		case "automated":
			// G27 slice 5: alma thread send's mark, stored as sent
			// (isUserParticipation reads it).
			if md.Val(k) != true {
				return "automated not true"
			}
		case "fromThreadId":
			if _, ok := md.Val(k).(string); !ok {
				return "fromThreadId not a string"
			}
		case "almaScheduledSend":
			// G49: tickScheduledSends' mark, stored as sent.
			if md.Val(k) != true {
				return "almaScheduledSend not true"
			}
		case "almaLoopTurn":
			// G50: tickLoops' mark, stored as sent.
			if md.Val(k) != true {
				return "almaLoopTurn not true"
			}
		case "personalRunId", "personalApprovalId", "webhook", "webhookDelivery":
			// G179: the personal agent's marks (its run, the approved
			// request, the webhook that started it), stored as sent.
			if _, ok := md.Val(k).(string); !ok {
				return k + " not a string"
			}
		case "personalNudge":
			// G179: the follow-up nudge's mark, stored as sent.
			if md.Val(k) != true {
				return "personalNudge not true"
			}
		case "leadReport":
			// G180: a lead's report turn's mark (leadTurn), stored as sent.
			if md.Val(k) != true {
				return "leadReport not true"
			}
		case "cite", "slashSelectedSkills":
			// Stored as sent, read by clients: the passage a Quote picked;
			// the skills a slash command picked (inline badges).
		default:
			return k
		}
	}
	return ""
}

// entrySurrogate matches a JSON surrogate escape: Go's decoding replaces a
// lone one, where Node keeps it.
var entrySurrogate = lazyre.New(`\\u[dD][89a-fA-F]`)

// jsonString: raw is a JSON string.
func jsonString(raw json.RawMessage) bool {
	var v string
	return json.Unmarshal(raw, &v) == nil
}

// utf16Len is a string's JS length.
func utf16Len(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// entryUserSave builds the user_save frame prepareTurn would send for msg:
// rawUserMessage {id: `user-${Date.now()}`, role, parts}, the origin
// metadata (messageOriginMetadata(userMessageMetadata, 'app')),
// and isUserParticipation of the row. nil: the frame cannot be built.
func entryUserSave(msg []byte, cl claimRef, nowMs int64) (*jsonx.Object, string) {
	v, err := jsonx.Parse(msg)
	f, ok := jsonx.AsObject(v)
	if err != nil || !ok {
		return nil, "frame"
	}
	d, _ := jsonx.AsObject(f.Val("data"))
	um, _ := jsonx.AsObject(d.Val("userMessage"))
	if um == nil {
		return nil, "frame"
	}
	role, _ := um.Val("role").(string)
	if role != "user" {
		return nil, "role"
	}
	parts, hasParts := um.Get("parts")
	if !hasParts || parts == nil {
		return nil, "parts"
	}
	m := jsonx.NewObject()
	m.Set("id", "user-"+strconv.FormatInt(nowMs, 10))
	m.Set("role", role)
	m.Set("parts", parts)
	// messageOriginMetadata(userMessageMetadata, 'app'): {...metadata,
	// source, sentAtTimeZone}, the client's keys first in its order.
	meta := jsonx.NewObject()
	if md, ok := jsonx.AsObject(d.Val("userMessageMetadata")); ok && md != nil {
		if entryMetadataWhy(jsonx.Marshal(md)) != "" {
			return nil, "metadata"
		}
		meta = md.Clone()
		// withNormalizedReplyTo: {...rest, replyTo: normalized}, the
		// replyTo last, or rest alone.
		if meta.Has("replyTo") {
			norm, _ := threadshttp.NormalizeReplyTo(meta.Val("replyTo"))
			meta.Delete("replyTo")
			if norm != nil {
				meta.Set("replyTo", norm)
			}
		}
		// withNormalizedVoice, after it: the note last, or dropped.
		if meta.Has("voice") {
			norm, _ := attachments.NormalizeVoiceRaw(meta.Val("voice"))
			meta.Delete("voice")
			if norm != nil {
				meta.Set("voice", norm)
			}
		}
	} else if jsonx.Truthy(d.Val("userMessageMetadata")) {
		return nil, "metadata"
	}
	zone := "unknown"
	if z, ok := meta.Val("sentAtTimeZone").(string); ok && utf16Len(z) <= 100 {
		zone = z // entryMetadataWhy: Intl resolves it to itself
	}
	// opts?.source || 'app' (G27: the idle driver's sourced send).
	source := "app"
	if v, ok := d.Val("source").(string); ok && v != "" {
		source = v
	}
	meta.Set("source", source)
	meta.Set("sentAtTimeZone", zone)
	// isUserParticipation: a user row with no automated source (nor
	// metadata.automated) counts unless its first text part is a cron
	// job's or startup recovery's envelope.
	participation := !recovery.AutomatedSource(source) && !jsonx.Truthy(meta.Val("automated"))
	if list, ok := parts.([]any); ok {
		for _, p := range list {
			po, _ := jsonx.AsObject(p)
			if po == nil || po.Val("type") != "text" {
				continue
			}
			if t, ok := po.Val("text").(string); ok && recovery.EnvelopeText(t) {
				participation = false
			}
			break
		}
	}
	in := jsonx.NewObject()
	in.Set("type", "__alma_go")
	in.Set("op", "user_save")
	in.Set("reqId", "e"+cl.ID)
	in.Set("threadId", cl.ThreadID)
	in.Set("message", string(jsonx.Marshal(m)))
	in.Set("metadata", string(jsonx.Marshal(meta)))
	in.Set("userParticipation", participation)
	// G26, an edit the idle driver entered: the row goes in the target's
	// slot (prepareTurn's userInsertOptions for opts.replaceMessageId).
	if r, ok := d.Val("replaceMessageId").(string); ok && r != "" {
		in.Set("replaceMessageId", r)
	}
	return in, ""
}

// entryUserRow writes the claimed send's user row through S4a's save.
func (s *Service) entryUserRow(msg []byte, cl claimRef) (*enteredRow, string) {
	now := time.Now().UnixMilli()
	in, why := entryUserSave(msg, cl, now)
	if in == nil {
		return nil, why
	}
	// G7 part 6: Go's turn clock, on the save's frame for the server's
	// record (savedUsers) and on the envelope for Node's prepare. It is
	// earlier than Node's stamp (after the row, inside prepare): no row of
	// another turn can land between (a live or Node-held thread is not
	// claimed), so the floor names the same compaction rows.
	var started int64
	if nodebridge.TurnBeginInGo() {
		started = now
		in.Set("turnStartedAtMs", started)
	}
	ctx, cancel := context.WithTimeout(context.Background(), rowInsertTimeout)
	defer cancel()
	var holdMs int64
	out := s.UserSave(ctx, in, func(ctx context.Context, typ string, data any) error {
		return s.Broadcast(ctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
	}, func(threadID, rowID, message string) { holdMs = entryHold(threadID, rowID, message) })
	if out == nil {
		return nil, "save"
	}
	id, _ := out.Val("id").(string)
	if out.Val("ok") != true || id == "" {
		fb, _ := out.Val("fallback").(string)
		return nil, "save " + fb
	}
	b, _ := out.Val("broadcast").(bool)
	participation, _ := in.Val("userParticipation").(bool)
	return &enteredRow{ID: id, Broadcast: b, TimeClues: s.ReadTimeClues != nil && participation, HoldMs: holdMs, TurnStartedAtMs: started}, ""
}

// entryHold is ctHoldUserText for a row Go's entry wrote: it logs the hold
// and hands its length to Node's prepare (enteredRow.HoldMs) instead of
// sleeping on the client's read goroutine. 0: no hold.
func entryHold(threadID, rowID, message string) int64 {
	if ctRowHold == 0 || !strings.Contains(message, ctHoldMarker) {
		return 0
	}
	log.Printf("[msgtree] thread %s: test hold %v on user row %s (in Node's prepare)", threadID, ctRowHold, rowID)
	return ctRowHold.Milliseconds()
}

// entryWakeWhy is an entry why as a wake reason's fixed phrase: a metadata
// why can name the client's key (G452).
func entryWakeWhy(why string) string {
	switch {
	case why == "":
		return "entry"
	case strings.HasPrefix(why, "message metadata"):
		return "entry: message metadata"
	}
	return "entry: " + why
}
