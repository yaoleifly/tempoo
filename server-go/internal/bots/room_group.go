package bots

// Group-chat rules for Bot Rooms, after Cumora's multi-agent rooms
// (server/src/agents/glance-protocol.ts, triage-core.ts): what a member
// reads, how its prompt asks it to behave, and the checks that keep a room
// of bots from talking past each other. room_lanes.go runs the members.

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
	"unicode"

	"github.com/yetone/alma/server-go/internal/cronops"
)

// RoomLine is one visible message in a room, oldest first in RoomLog.
type RoomLine struct {
	ID    string
	Kind  string // human | bot | system
	BotID string
	Name  string
	Slug  string
	Text  string
	// Quotes is what the message replies to or quotes, in the order picked.
	Quotes []RoomQuote
	// FileParts are the message's file parts, pictures included.
	FileParts []any
	// Seq orders the room's messages (the row's insertion order); a bot's
	// seen cursor is a Seq.
	Seq int64
	At  time.Time
}

const (
	// roomLogWindow is how far back the gate and the HOLD check read.
	roomLogWindow = 60
	// roomHardLoopCap bounds bot messages since the human's last word even
	// while a goal is in flight (Cumora HARD_LOOP_CAP).
	roomHardLoopCap = 20
)

var (
	roomTriageTimeout = 8 * time.Second
	// roomPreemptWait bounds how long a stopped bot's run waits for its
	// lane's generation_stopped frame.
	roomPreemptWait = 5 * time.Second
)

// GroupRoomTitle names a room from its members when the title is left
// blank: "A & B", "A, B & C", then "A, B & 2 more".
func GroupRoomTitle(names []string) string {
	var xs []string
	for _, n := range names {
		if n = strings.TrimSpace(n); n != "" {
			xs = append(xs, n)
		}
	}
	switch len(xs) {
	case 0:
		return ""
	case 1:
		return xs[0]
	case 2:
		return xs[0] + " & " + xs[1]
	case 3:
		return xs[0] + ", " + xs[1] + " & " + xs[2]
	}
	return fmt.Sprintf("%s, %s & %d more", xs[0], xs[1], len(xs)-2)
}

// roomTriage is the small model's verdict on one woken bot: a pure gate.
type roomTriage struct {
	Actionable bool   `json:"actionable"`
	Reason     string `json:"reason"`
	PromptNote string `json:"promptNote"`
}

func parseRoomTriage(raw string) *roomTriage {
	m := jsonObjRE.FindString(strings.TrimSpace(raw))
	if m == "" {
		return nil
	}
	var t roomTriage
	var probe map[string]any
	if json.Unmarshal([]byte(m), &probe) != nil {
		return nil
	}
	if _, ok := probe["actionable"].(bool); !ok {
		return nil
	}
	if json.Unmarshal([]byte(m), &t) != nil {
		return nil
	}
	t.PromptNote = strings.TrimSpace(t.PromptNote)
	if r := []rune(t.PromptNote); len(r) > 240 {
		t.PromptNote = string(r[:240])
	}
	return &t
}

// lastHumanIndex is the index of the newest human line, or -1.
func lastHumanIndex(log []RoomLine) int {
	for i := len(log) - 1; i >= 0; i-- {
		if log[i].Kind == "human" {
			return i
		}
	}
	return -1
}

// roomLoopState counts bot messages since the human's last word and the
// distinct bots that sent them.
func roomLoopState(log []RoomLine) (sinceHuman, distinct int) {
	seen := map[string]bool{}
	for _, l := range log[lastHumanIndex(log)+1:] {
		if l.Kind != "bot" {
			continue
		}
		sinceHuman++
		if !seen[l.BotID] {
			seen[l.BotID] = true
			distinct++
		}
	}
	return sinceHuman, distinct
}

func roomLineLabel(l RoomLine) string {
	switch l.Kind {
	case "human":
		return "Owner (User)"
	case "system":
		return "Room"
	}
	if l.Slug != "" {
		return fmt.Sprintf("%s (@%s)", l.Name, l.Slug)
	}
	if l.Name != "" {
		return l.Name
	}
	return "Bot"
}

// roomClaimed reports whether the room has goal work in flight, which lets
// bots keep talking past one lap (up to roomHardLoopCap).
func (o *Orchestrator) roomClaimed(ctx context.Context, threadID string) bool {
	g, _ := o.Goals.GetActiveGoal(ctx, threadID)
	if g == nil {
		return false
	}
	switch g.Status {
	case "planning", "awaiting_plan_ok", "executing":
		return true
	}
	return false
}

// roomRepeats returns the id of a peer message since the human's last word
// that the reply only restates.
func roomRepeats(log []RoomLine, botID, replyID, text string) string {
	norm := func(s string) string { return strings.Join(strings.Fields(strings.ToLower(s)), " ") }
	want := norm(text)
	if want == "" {
		return ""
	}
	for _, l := range log[lastHumanIndex(log)+1:] {
		if l.Kind != "bot" || l.ID == replyID || l.BotID == botID {
			continue
		}
		if norm(l.Text) == want {
			return l.ID
		}
		if dup, _ := cronops.IsNearDuplicateReply(l.Text, text); dup {
			return l.ID
		}
		if roomRestates(l.Text, text) {
			return l.ID
		}
	}
	return ""
}

// roomRestates reports whether reply carries a peer's message over: a run of
// at least roomRestateRun letters shared with it covers most of the shorter
// of the two, once spaces, punctuation and emoji are gone. "别、逗、你…——这样
// 对吗？" restates "别 逗 你… 还真按顺序来了".
func roomRestates(peer, reply string) bool {
	a, b := roomLetters(peer), roomLetters(reply)
	short := min(len(a), len(b))
	if short < roomRestateRun {
		return false
	}
	run := longestCommonRun(a, b)
	return run >= roomRestateRun && float64(run) >= roomRestateShare*float64(short)
}

const (
	roomRestateRun   = 6
	roomRestateShare = 0.6
)

func roomLetters(s string) []rune {
	var out []rune
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			out = append(out, r)
		}
	}
	return out
}

func longestCommonRun(a, b []rune) int {
	a, b = a[:min(len(a), 4000)], b[:min(len(b), 4000)]
	best := 0
	prev := make([]int, len(b)+1)
	cur := make([]int, len(b)+1)
	for i := 1; i <= len(a); i++ {
		for j := 1; j <= len(b); j++ {
			if a[i-1] == b[j-1] {
				cur[j] = prev[j-1] + 1
				best = max(best, cur[j])
			} else {
				cur[j] = 0
			}
		}
		prev, cur = cur, prev
	}
	return best
}

// buildRoomPromptContext is a member's standing room prompt: who is here,
// how the room works, and Cumora's glance-and-yield rules.
func (o *Orchestrator) buildRoomPromptContext(ctx context.Context, room *BotRoomSummary, bot *BotProfile, note string, roomLog []RoomLine) string {
	allBots, _ := o.Registry.ListBots(ctx, true)
	byID := make(map[string]BotProfile, len(allBots))
	for _, b := range allBots {
		byID[b.ID] = b
	}
	var members []string
	for _, m := range room.Members {
		if b, ok := byID[m.BotID]; !m.Enabled || (ok && !b.Enabled) {
			continue // away: the others cover for it
		}
		me := ""
		if m.BotID == bot.ID {
			me = " — you"
		}
		members = append(members, fmt.Sprintf("- %s (@%s)%s: %s", m.Name, m.Slug, me, m.Description))
	}
	goalBlock := o.Goals.FormatPromptBlock(ctx, room.ThreadID, byID)
	lines := []string{
		fmt.Sprintf(`<bot_room threadId="%s">`, room.ThreadID),
		fmt.Sprintf("You are %s (@%s), a first-class member of the group chat %q, with your own voice. The owner (a human) is here with these teammates:", bot.Name, bot.Slug, room.Title),
		strings.Join(members, "\n"),
		"",
		"It works like a human group chat: every message reaches everyone, nobody hands out turns, and each member decides for themselves whether to speak. When the owner addresses the whole group, you and every teammate likely woke at the same instant — post the real next item from what has ACTUALLY been posted, optimistically; the room HOLDs your reply and shows you the newer messages if a teammate moved the room while you were writing.",
		"",
		"How this chat reaches you: the room's new messages arrive as your user message — `[Owner (User)]: ...` is the owner, `[Name (@slug)]: ...` a teammate, and lines marked \"— you\" are yours. `[Owner (User), replying to Name (@slug)]:` is a reply to THAT teammate's message, quoted on the `> ` line under it; \"replying to … — you\" is a reply to yours. Your reply is what the room sees: write only the message itself. Reply exactly \"(no output)\" to stay silent — nothing is posted. Do not also post it with `alma room post`.",
		"",
		"  - A HUMAN CAN ADDRESS ONE NAMED TEAMMATE WITHOUT @-ING THEM — read WHO they named, not just that a human spoke. When the owner's message is aimed at a SPECIFIC person by name or role (\"产品你看下这个\", \"Bram, thoughts?\"), or scoped to them (\"只和产品聊这个\", \"only need X on this\"), treat it as a soft 1:1 address: if you ARE that person, answer; if not, stay out (\"(no output)\"). \"The owner asked the group, so someone should answer\" applies ONLY to a message addressed to the group as a whole.",
		"  - A REPLY TO ONE TEAMMATE'S MESSAGE IS ADDRESSED TO THAT TEAMMATE, unless its words turn to the group (\"你们\", \"大家\", \"everyone\") or name someone else. If the quoted message is yours, answer about THAT message: a short \"啥\", \"why?\" or \"这个\" means the quoted words, not the newest thing in the chat. If it is a teammate's, leave the answer to them (\"(no output)\").",
		"  - REPLY FROM THE REAL, POSTED STATE — never from a position in line or a guess about what teammates will do. Read the latest messages, then reply. For a task that advances one item at a time (counting, a relay/chain, \"each pick a different X\", an ordered list), post the REAL next item after the HIGHEST one ACTUALLY POSTED: if you see 1, 2, 3 you post 4; if nothing is posted yet you post the first item (1). NEVER reason \"teammates ahead of me will take the low ones, so I take a higher one\" — that invents a slot that has no predecessor. A fresh task from the owner defines its own start: \"count from 1\" means 1, even if stale numbers from a PRIOR round still sit in the chat — honor the owner's starting point, don't continue the old tally.",
		"  - POST OPTIMISTICALLY; the room is your safety net. Decide from what you've read and reply — do not re-read the history before every reply. If a teammate posted the same item, or moved the sequence, while you were writing, your reply comes back HELD with the newer messages: read them, recompute your item, and reply again. Optimistic-post-then-fix-on-HELD IS the coordination — there is no claim-and-yield step to run first.",
		"  - DON'T REPEAT A TEAMMATE, and STOP WHEN DONE. If someone already posted what you were going to, stay silent — don't restate it. Completion is measured by the TASK's items, not the head count: if items remain and fewer teammates are active (someone is away or silent), whoever is here takes the next item, even a second turn; but once all the task's items are posted, stop. \"Everyone went once so we're done\" is wrong while items remain, and \"I already went\" is not a reason to leave the task unfinished.",
		"  - WHEN THE TASK IS DONE, THE ROOM GOES QUIET. The moment the last item of the owner's task is posted (a relay's last character, the final number, every pick asked for), the task is OVER and your reply is \"(no output)\". No wrap-up or summary, no celebration, no \"done\" / \"收工\" / \"齐了\", no recount or check of what was posted, no critique or correction of the result, no apology, no agreeing with or adding to someone else's wrap-up. Never restart, redo, extend or start another round of a task on your own — only the owner can; when a teammate proposes one, stay silent. The owner is reading the room: the last item IS the finish, and silence after it is what a good team sounds like.",
		"  - DO NOT CLAIM A CHAT TURN OR A GAME SLOT — ever. Games, counting, chat replies, taking \"your\" number: you never reserve a position and wait for it, never write \"over to @x\", \"my turn\" or protocol markers; you read the latest posts and send the real next item, and the HELD gate settles any collision. Claiming exists ONLY for genuine shared work a teammate could duplicate — the Goal Blackboard below.",
		"",
		"Write short, the way a person types in a group chat; stay in your own identity and specialty and never speak for a teammate. @mention a teammate only when you need something specific from them. After your work is complete and your reply is written, end the turn. Do NOT restate it, summarise it, or narrate what you just did.",
		"",
		"- For multi-step work use the Goal Blackboard (`alma room goal set`, `alma room task add`, `alma room goal start`, `alma room decision add`).",
		"- If a decision needs the owner, run `alma room pause \"<question>\"`.",
		fmt.Sprintf("- What is in front of you may be only the recent part of this chat; the room keeps all of it. Look further back only when a reply depends on something that is not in front of you — who said something earlier, a decision or number agreed before, what was settled last week: `alma room history %s --grep \"<words>\"` searches the whole room, `alma room history %s --limit 30 --before <messageId>` pages back. Do not read the history otherwise.", room.ThreadID, room.ThreadID),
	}
	if goalBlock != "" {
		lines = append(lines, "", goalBlock)
	}
	if since := roomSinceOwner(roomLog, bot.ID); since != "" {
		lines = append(lines, "", since)
	}
	if note = strings.TrimSpace(note); note != "" {
		lines = append(lines, "", "Why you were woken: "+note)
	}
	lines = append(lines, "</bot_room>")
	return strings.Join(lines, "\n")
}

// roomSinceOwnerMax bounds the posts roomSinceOwner lists.
const roomSinceOwnerMax = 24

// roomSinceOwner lists what was posted after the owner's newest message,
// in order, so a task given again is played from that message on. In a
// room that had run the same relay before, Designer counted an earlier
// round's 逗 as already posted and said 你, skipping 逗 (yetone, room
// "all", 0.4.2887). "" when the window has no owner message.
func roomSinceOwner(log []RoomLine, botID string) string {
	posts, ok := roomPostedSinceOwner(log, botID, 160, roomSinceOwnerMax)
	if !ok {
		return ""
	}
	out := []string{"Posted since the owner's newest message, in order (hidden and passed replies left out):"}
	if len(posts) == 0 {
		out = append(out, "- nothing yet")
	} else {
		out = append(out, posts...)
	}
	out = append(out, "When that message gives a task (again), only these posts count toward it: steps said before it belong to an earlier round, even when they look the same. Once the task's last item is in this list, the task is over.")
	return strings.Join(out, "\n")
}

// roomPostedSinceOwner numbers the bot posts after the owner's newest
// message ("1. Name (@slug): text", botID's marked "— you"), each cut to
// width runes and the newest limit kept. ok is false when the window has
// no owner message.
func roomPostedSinceOwner(log []RoomLine, botID string, width, limit int) (posts []string, ok bool) {
	last := lastHumanIndex(log)
	if last < 0 {
		return nil, false
	}
	for _, l := range log[last+1:] {
		if l.Kind != "bot" {
			continue
		}
		text := strings.Join(strings.Fields(l.Text), " ")
		if r := []rune(text); len(r) > width {
			text = string(r[:width]) + "…"
		}
		who := fmt.Sprintf("%s (@%s)", l.Name, l.Slug)
		if botID != "" && l.BotID == botID {
			who += " — you"
		}
		posts = append(posts, fmt.Sprintf("%d. %s: %s", len(posts)+1, who, text))
	}
	if n := len(posts); n > limit {
		posts = append([]string{fmt.Sprintf("(%d earlier posts not shown)", n-limit)}, posts[n-limit:]...)
	}
	return posts, true
}
