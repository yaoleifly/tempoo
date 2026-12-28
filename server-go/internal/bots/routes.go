package bots

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the router kill-switch group name.
const Group = "bots"

// RoutesDeps wires HTTP handlers to Orchestrator, DM creation, consultation,
// group target discovery, and async delegation.
type RoutesDeps struct {
	Orchestrator   *Orchestrator
	EnsureDMThread func(ctx context.Context, bot *BotProfile) (string, error)
	// MainThreadID is Alma's main conversation: the default bot's chat.
	MainThreadID func(ctx context.Context) string
	// NewDMThread puts a fresh chat in the place of the bot's current one,
	// which is archived (prev); created is false when that one is still
	// empty and stays.
	NewDMThread func(ctx context.Context, bot *BotProfile) (threadID, prev string, created bool, err error)
	// PastDMThreads is the bot's chats before the current one, newest
	// first, each {threadId, until, title}.
	PastDMThreads    func(ctx context.Context, bot *BotProfile) ([]any, error)
	ConsultBot       func(ctx context.Context, target *BotProfile, question, callerLabel string) (string, error)
	ListGroupTargets func(ctx context.Context) []GroupTargetView
	AskBot           func(ctx context.Context, req AskBotRequest) (*DispatchedRunInfo, error)
	// ThreadBot is the bot a thread's turn speaks for ("" = Alma) and
	// whether the thread is a room; ok false when there is no such thread.
	ThreadBot func(ctx context.Context, threadID string) (botID string, room, ok bool)
	// ListRoutines is a bot's routines: the cron jobs whose payload.botId
	// is the bot (no botId for the default bot).
	ListRoutines func(ctx context.Context, bot *BotProfile) ([]any, error)
	// SearchMemories searches the semantic memories a bot's own
	// conversations left (source "memory" hits).
	SearchMemories func(ctx context.Context, bot *BotProfile, q string, limit int) []MemoryHit
	// SearchChats searches the messages of the bot's own chats (its DM,
	// routine runs, rooms): source "chat" hits, best match first.
	SearchChats func(ctx context.Context, bot *BotProfile, q string, limit int) []MemoryHit
	// OnBotDeleted runs after a bot is deleted (its routines go with it).
	OnBotDeleted func(ctx context.Context, bot *BotProfile)

	// OnBotEdited runs after a person changed a bot's settings.
	OnBotEdited func(ctx context.Context, before, after *BotProfile)
}

// AskBotRequest delegates an async background task to a target bot.
type AskBotRequest struct {
	Target         *BotProfile
	CallerLabel    string
	Title          string
	Task           string
	SourceThreadID string
	SourceMsgID    string
	RoomThreadID   string
	ReportThreadID string
	Model          string
}

func (d *RoutesDeps) readTurnAuth(r *http.Request, body map[string]any) (isToolCall bool, id *TurnTokenIdentity) {
	tok := r.Header.Get("X-Alma-Turn-Token")
	if tok == "" {
		if s, ok := body["turnToken"].(string); ok {
			tok = s
		}
	}
	toolCall := r.Header.Get("X-Alma-Tool-Call-Id")
	if tok != "" {
		if v, ok := d.Orchestrator.Tokens.Verify(tok); ok {
			id = &v
		}
	}
	isToolCall = toolCall != "" || tok != ""
	return isToolCall, id
}

func (d *RoutesDeps) requireUserAction(r *http.Request, body map[string]any) error {
	if isTool, _ := d.readTurnAuth(r, body); isTool {
		return berr(403, "Only the user can perform this action (bots can propose a new bot via `alma bot propose`).")
	}
	return nil
}

func (d *RoutesDeps) resolveCallerBotID(r *http.Request, body map[string]any) (string, error) {
	isTool, id := d.readTurnAuth(r, body)
	if id != nil {
		return id.BotID, nil
	}
	if isTool {
		if d.plainChatCall(r, body) {
			return DefaultBotID, nil
		}
		return "", berr(401, "Missing or invalid turn token for bot tool call")
	}
	if s, ok := body["fromBotId"].(string); ok && strings.TrimSpace(s) != "" {
		return strings.TrimSpace(s), nil
	}
	return DefaultBotID, nil
}

// plainChatCall is a tool call with no turn token at all from Alma's own
// plain chat (X-Alma-Thread-Id, from ALMA_THREAD_ID): a shell Node runs
// for the turn carries no token, so `alma bot propose` in a project chat
// was refused with 401 (Discord: jujuxia). It speaks only as Alma, and only
// from a thread that exists and is neither a room nor another bot's; a
// wrong token is still refused.
func (d *RoutesDeps) plainChatCall(r *http.Request, body map[string]any) bool {
	if d.ThreadBot == nil || r.Header.Get("X-Alma-Turn-Token") != "" {
		return false
	}
	if s, _ := body["turnToken"].(string); s != "" {
		return false
	}
	thread := strings.TrimSpace(r.Header.Get("X-Alma-Thread-Id"))
	if thread == "" {
		return false
	}
	bot, room, ok := d.ThreadBot(r.Context(), thread)
	return ok && !room && (bot == "" || bot == DefaultBotID)
}

func writeErr(w http.ResponseWriter, r *http.Request, err error) error {
	var be *Error
	if errors.As(err, &be) {
		httpx.JSON(w, r, be.Status, map[string]any{"error": be.Msg})
		return nil
	}
	httpx.JSON(w, r, http.StatusInternalServerError, map[string]any{"error": err.Error()})
	return nil
}

func parseMap(body []byte) map[string]any {
	out := map[string]any{}
	if len(body) > 0 {
		_ = json.Unmarshal(body, &out)
	}
	return out
}

func strField(m map[string]any, key string) string {
	s, _ := m[key].(string)
	return s
}

func strSliceField(m map[string]any, key string) []string {
	raw, ok := m[key].([]any)
	if !ok {
		return nil
	}
	out := make([]string, 0, len(raw))
	for _, x := range raw {
		if s, ok := x.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// Register mounts every /api/bots*, /api/groups/{bots,targets}, and /api/rooms* route.
func Register(reg *router.Registry, deps RoutesDeps) {
	o := deps.Orchestrator
	bots := o.Registry
	registerMemoryRoutes(reg, deps)
	bots.registerPictures(reg, deps)

	// ── Bots ────────────────────────────────────────────────────────────

	reg.Handle("GET", "/api/bots", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		q := r.URL.Query()
		includeDisabled := q.Get("all") == "1" || q.Get("includeDisabled") == "true"
		if deps.MainThreadID != nil {
			if id := deps.MainThreadID(r.Context()); id != "" {
				_, _ = bots.EnsureDefaultBot(r.Context(), id)
			}
		}
		list, err := bots.ListBots(r.Context(), includeDisabled)
		if err != nil {
			return writeErr(w, r, err)
		}
		mems, _ := bots.ListAllGroupMemberships(r.Context(), "", "", "")
		byBot := map[string][]BotGroupMembership{}
		for _, m := range mems {
			byBot[m.BotID] = append(byBot[m.BotID], m)
		}
		for i := range list {
			if gs := byBot[list[i].ID]; gs != nil {
				list[i].Groups = gs
			} else {
				list[i].Groups = []BotGroupMembership{}
			}
		}
		arranged, err := bots.Arranged(r.Context())
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{
			"bots":      list,
			"proposals": bots.ListProposals(true),
			// Whether the bots are in an order the person gave them. A
			// client that finds no such field talks to an Alma that can't
			// keep one.
			"arranged": arranged,
		})
		return nil
	})

	reg.Handle("GET", "/api/bots/templates", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		httpx.JSON(w, r, http.StatusOK, map[string]any{"templates": bots.ListTemplates()})
		return nil
	})

	reg.Handle("GET", "/api/bots/proposals", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		onlyPending := r.URL.Query().Get("all") != "1"
		httpx.JSON(w, r, http.StatusOK, map[string]any{"proposals": bots.ListProposals(onlyPending)})
		return nil
	})

	reg.Handle("POST", "/api/bots/proposals", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		callerID, err := deps.resolveCallerBotID(r, m)
		if err != nil {
			return writeErr(w, r, err)
		}
		var in CreateBotInput
		_ = json.Unmarshal(body, &in)
		prop, err := bots.ProposeBot(callerID, in, strField(m, "reason"), strField(m, "sourceThreadId"))
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, prop)
		return nil
	})

	reg.Handle("POST", "/api/bots/proposals/:id", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		if err := deps.requireUserAction(r, m); err != nil {
			return writeErr(w, r, err)
		}
		dec := strField(m, "decision")
		if dec != "approve" && dec != "deny" {
			return writeErr(w, r, berr(400, `decision must be "approve" or "deny"`))
		}
		prop, created, err := bots.DecideProposal(r.Context(), router.Param(r, "id"), dec == "approve")
		if err != nil {
			return writeErr(w, r, err)
		}
		out := map[string]any{"proposal": prop}
		if created != nil {
			out["bot"] = created
		}
		httpx.JSON(w, r, http.StatusOK, out)
		return nil
	})

	reg.Handle("POST", "/api/bots", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		if err := deps.requireUserAction(r, m); err != nil {
			return writeErr(w, r, err)
		}
		var in CreateBotInput
		_ = json.Unmarshal(body, &in)
		bot, err := bots.CreateBot(r.Context(), in)
		if err != nil {
			return writeErr(w, r, err)
		}
		if m["createDm"] != false && deps.EnsureDMThread != nil {
			if tid, err := deps.EnsureDMThread(r.Context(), bot); err == nil && tid != "" {
				bot.DmThreadID = &tid
			}
		}
		httpx.JSON(w, r, http.StatusOK, botDetailPayload(bots, r.Context(), bot))
		return nil
	})

	reg.Handle("POST", "/api/bots/from-template", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		if err := deps.requireUserAction(r, m); err != nil {
			return writeErr(w, r, err)
		}
		tplID := strField(m, "templateId")
		if tplID == "" {
			return writeErr(w, r, berr(400, "templateId is required"))
		}
		var ov CreateBotInput
		if rawOv, ok := m["overrides"]; ok {
			if b, err := json.Marshal(rawOv); err == nil {
				_ = json.Unmarshal(b, &ov)
			}
		} else {
			_ = json.Unmarshal(body, &ov)
		}
		bot, err := bots.CreateBotFromTemplate(r.Context(), tplID, ov)
		if err != nil {
			return writeErr(w, r, err)
		}
		if m["createDm"] != false && deps.EnsureDMThread != nil {
			if tid, err := deps.EnsureDMThread(r.Context(), bot); err == nil && tid != "" {
				bot.DmThreadID = &tid
			}
		}
		httpx.JSON(w, r, http.StatusOK, botDetailPayload(bots, r.Context(), bot))
		return nil
	})

	reg.Handle("GET", "/api/bots/:id", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		bot, err := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if bot == nil {
			return writeErr(w, r, berr(404, "Bot not found"))
		}
		httpx.JSON(w, r, http.StatusOK, botDetailPayload(bots, r.Context(), bot))
		return nil
	})

	// The order the bots are listed in, for every client of this computer.
	reg.Handle("PUT", "/api/bots/order", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		if err := deps.requireUserAction(r, m); err != nil {
			return writeErr(w, r, err)
		}
		if _, ok := m["ids"].([]any); !ok {
			return writeErr(w, r, berr(400, "ids must be a list of bot ids"))
		}
		if err := bots.OrderBots(r.Context(), strSliceField(m, "ids")); err != nil {
			return writeErr(w, r, err)
		}
		o.emitBotsChanged(r.Context())
		httpx.JSON(w, r, http.StatusOK, map[string]any{"success": true})
		return nil
	})

	reg.Handle("PUT", "/api/bots/:id", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		if err := deps.requireUserAction(r, m); err != nil {
			return writeErr(w, r, err)
		}
		patch := parseUpdateBot(m)
		before, _ := bots.GetBot(r.Context(), router.Param(r, "id"))
		bot, err := bots.UpdateBot(r.Context(), router.Param(r, "id"), patch)
		if err != nil {
			return writeErr(w, r, err)
		}
		if before != nil && bot != nil && deps.OnBotEdited != nil {
			deps.OnBotEdited(r.Context(), before, bot)
		}
		httpx.JSON(w, r, http.StatusOK, botDetailPayload(bots, r.Context(), bot))
		return nil
	})

	reg.Handle("DELETE", "/api/bots/:id", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		if err := deps.requireUserAction(r, nil); err != nil {
			return writeErr(w, r, err)
		}
		gone, _ := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err := bots.DeleteBot(r.Context(), router.Param(r, "id")); err != nil {
			return writeErr(w, r, err)
		}
		if gone != nil && deps.OnBotDeleted != nil {
			deps.OnBotDeleted(r.Context(), gone)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"ok": true})
		return nil
	})

	reg.Handle("GET", "/api/bots/:id/soul", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		bot, err := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if bot == nil {
			return writeErr(w, r, berr(404, "Bot not found"))
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{
			"botId":    bot.ID,
			"soulPath": bot.SoulPath,
			"content":  bots.ReadSoul(bot),
		})
		return nil
	})

	reg.Handle("PUT", "/api/bots/:id/soul", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		bot, err := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if bot == nil {
			return writeErr(w, r, berr(404, "Bot not found"))
		}
		isTool, id := deps.readTurnAuth(r, m)
		if isTool && (id == nil || id.BotID != bot.ID) {
			return writeErr(w, r, berr(403, "A bot may only update its own SOUL.md"))
		}
		content, ok := m["content"].(string)
		if !ok {
			return writeErr(w, r, berr(400, "content is required"))
		}
		if err := bots.WriteSoul(bot, content); err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{
			"botId":    bot.ID,
			"soulPath": bot.SoulPath,
			"content":  content,
		})
		return nil
	})

	// A bot's own USER.md: who it talks with, when that isn't the owner.
	// Saved blank, it reads the shared one again.
	reg.Handle("PUT", "/api/bots/:id/user", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		if err := deps.requireUserAction(r, m); err != nil {
			return writeErr(w, r, err)
		}
		bot, err := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if bot == nil {
			return writeErr(w, r, berr(404, "Bot not found"))
		}
		content, ok := m["content"].(string)
		if !ok {
			return writeErr(w, r, berr(400, "content is required"))
		}
		if err := bots.WriteUser(bot, content); err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"botId": bot.ID, "content": bots.ReadUser(bot)})
		return nil
	})

	reg.Handle("POST", "/api/bots/:id/dm", Group, true, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		bot, err := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if bot == nil {
			return writeErr(w, r, berr(404, "Bot not found"))
		}
		if deps.EnsureDMThread == nil {
			return writeErr(w, r, berr(503, "DM thread creation unavailable"))
		}
		tid, err := deps.EnsureDMThread(r.Context(), bot)
		if err != nil {
			return writeErr(w, r, err)
		}
		fresh, _ := bots.GetBot(r.Context(), bot.ID)
		if fresh != nil {
			bot = fresh
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"bot": bot, "threadId": tid})
		return nil
	})

	reg.Handle("POST", "/api/bots/:id/dm/new", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		if err := deps.requireUserAction(r, parseMap(body)); err != nil {
			return writeErr(w, r, err)
		}
		bot, err := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if bot == nil {
			return writeErr(w, r, berr(404, "Bot not found"))
		}
		if deps.NewDMThread == nil {
			return writeErr(w, r, berr(503, "DM thread creation unavailable"))
		}
		tid, prev, created, err := deps.NewDMThread(r.Context(), bot)
		if err != nil {
			return writeErr(w, r, err)
		}
		if fresh, _ := bots.GetBot(r.Context(), bot.ID); fresh != nil {
			bot = fresh
		}
		out := map[string]any{"bot": bot, "threadId": tid, "created": created}
		if prev != "" {
			out["previousThreadId"] = prev
		}
		httpx.JSON(w, r, http.StatusOK, out)
		return nil
	})

	reg.Handle("GET", "/api/bots/:id/dm/past", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		bot, err := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if bot == nil {
			return writeErr(w, r, berr(404, "Bot not found"))
		}
		past := []any{}
		if deps.PastDMThreads != nil {
			if past, err = deps.PastDMThreads(r.Context(), bot); err != nil {
				return writeErr(w, r, err)
			}
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"threads": past})
		return nil
	})

	reg.Handle("POST", "/api/bots/:id/ask", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		target, err := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if target == nil {
			return writeErr(w, r, berr(404, "Unknown bot: "+router.Param(r, "id")))
		}
		if !target.Enabled {
			return writeErr(w, r, berr(400, `Bot "`+target.Name+`" is disabled`))
		}
		_, tokID := deps.readTurnAuth(r, m)
		callerID, err := deps.resolveCallerBotID(r, m)
		if err != nil {
			return writeErr(w, r, err)
		}
		rawTask := strings.TrimSpace(strField(m, "task"))
		if rawTask == "" {
			return writeErr(w, r, berr(400, "task is required"))
		}
		if deps.AskBot == nil {
			return writeErr(w, r, berr(503, "Personal agent is not ready"))
		}
		caller, _ := bots.GetBot(r.Context(), callerID)
		callerTag := "User"
		if caller != nil {
			callerTag = caller.Name + " (@" + caller.Slug + ")"
		}
		srcTh := strField(m, "sourceThreadId")
		srcMsg := strField(m, "sourceMessageId")
		roomTh := strField(m, "roomThreadId")
		if tokID != nil {
			if tokID.ThreadID != "" {
				srcTh = tokID.ThreadID
			}
			if tokID.MessageID != "" {
				srcMsg = tokID.MessageID
			}
			if tokID.RoomThreadID != "" {
				roomTh = tokID.RoomThreadID
			}
		}
		repTh := strField(m, "reportThreadId")
		if repTh == "" {
			repTh = srcTh
		}
		if roomTh != "" {
			repTh = ""
		}
		title := strings.TrimSpace(strField(m, "title"))
		if title == "" {
			short := rawTask
			if len(short) > 50 {
				short = short[:50]
			}
			title = target.Name + ": " + short
		}
		info, err := deps.AskBot(r.Context(), AskBotRequest{
			Target:         target,
			CallerLabel:    callerTag,
			Title:          title,
			Task:           "[Delegated from " + callerTag + "]\n\n" + rawTask,
			SourceThreadID: srcTh,
			SourceMsgID:    srcMsg,
			RoomThreadID:   roomTh,
			ReportThreadID: repTh,
			Model:          strField(m, "model"),
		})
		if err != nil {
			return writeErr(w, r, err)
		}
		runPayload := any(map[string]any{"id": info.ID, "threadId": info.ThreadID, "status": info.Status})
		if info.Raw != nil {
			runPayload = info.Raw
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{
			"run":       runPayload,
			"targetBot": bots.AuthorOf(target),
		})
		return nil
	})

	reg.Handle("POST", "/api/bots/:id/consult", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		target, err := bots.GetBot(r.Context(), router.Param(r, "id"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if target == nil {
			return writeErr(w, r, berr(404, "Unknown bot: "+router.Param(r, "id")))
		}
		if !target.Enabled {
			return writeErr(w, r, berr(400, `Bot "`+target.Name+`" is disabled`))
		}
		callerID, err := deps.resolveCallerBotID(r, m)
		if err != nil {
			return writeErr(w, r, err)
		}
		q := strings.TrimSpace(strField(m, "question"))
		if q == "" {
			return writeErr(w, r, berr(400, "question is required"))
		}
		if deps.ConsultBot == nil {
			return writeErr(w, r, berr(503, "Bot consultation unavailable"))
		}
		caller, _ := bots.GetBot(r.Context(), callerID)
		callerLabel := "User"
		if caller != nil {
			callerLabel = caller.Name + " (@" + caller.Slug + ")"
		}
		reply, err := deps.ConsultBot(r.Context(), target, q, callerLabel)
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{
			"bot":   bots.AuthorOf(target),
			"reply": reply,
		})
		return nil
	})

	// ── Group Chat Memberships ──────────────────────────────────────────

	reg.Handle("GET", "/api/groups/bots", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		q := r.URL.Query()
		if bid := q.Get("botId"); bid != "" {
			list, err := bots.ListGroupsForBot(r.Context(), bid)
			if err != nil {
				return writeErr(w, r, err)
			}
			httpx.JSON(w, r, http.StatusOK, map[string]any{"memberships": list})
			return nil
		}
		list, err := bots.ListAllGroupMemberships(r.Context(), q.Get("targetKind"), q.Get("platform"), q.Get("targetId"))
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"memberships": list})
		return nil
	})

	reg.Handle("GET", "/api/groups/targets", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		targets := []GroupTargetView{}
		if deps.ListGroupTargets != nil {
			if t := deps.ListGroupTargets(r.Context()); t != nil {
				targets = t
			}
		}
		mems, _ := bots.ListAllGroupMemberships(r.Context(), "", "", "")
		if mems == nil {
			mems = []BotGroupMembership{}
		}
		binds, _ := bots.ListChannelBindings(r.Context())
		if binds == nil {
			binds = []ChannelBinding{}
		}
		// A bound chat's mapping points at the bot's DM thread: name it by
		// the binding, not by that thread's title.
		named := map[string]string{}
		for _, b := range binds {
			if b.Name != "" {
				named[b.Platform+":"+b.ChatID] = b.Name
			}
		}
		for i, t := range targets {
			if n := named[t.Platform+":"+t.TargetID]; n != "" {
				targets[i].TargetName = n
			}
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{
			"targets":     targets,
			"memberships": mems,
			"bindings":    binds,
		})
		return nil
	})

	// ── Channel bindings: a chat that belongs to a bot ─────────────────
	// Its messages go to the bot's DM thread, one conversation across the
	// app and every channel.

	reg.Handle("POST", "/api/bots/:id/channels", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		if err := deps.requireUserAction(r, m); err != nil {
			return writeErr(w, r, err)
		}
		bot, err := bots.BindChannel(r.Context(), router.Param(r, "id"), strField(m, "platform"), strField(m, "chatId"), strField(m, "name"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if deps.EnsureDMThread != nil {
			if tid, err := deps.EnsureDMThread(r.Context(), bot); err == nil && tid != "" {
				bot.DmThreadID = &tid
			}
		}
		httpx.JSON(w, r, http.StatusOK, botDetailPayload(bots, r.Context(), bot))
		return nil
	})

	reg.Handle("DELETE", "/api/bots/:id/channels", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		if err := deps.requireUserAction(r, nil); err != nil {
			return writeErr(w, r, err)
		}
		q := r.URL.Query()
		bot, _, err := bots.UnbindChannel(r.Context(), router.Param(r, "id"), q.Get("platform"), q.Get("chatId"))
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, botDetailPayload(bots, r.Context(), bot))
		return nil
	})

	reg.Handle("POST", "/api/bots/:id/groups", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		if err := deps.requireUserAction(r, m); err != nil {
			return writeErr(w, r, err)
		}
		var in JoinGroupInput
		_ = json.Unmarshal(body, &in)
		mem, err := bots.JoinGroup(r.Context(), router.Param(r, "id"), in)
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, mem)
		return nil
	})

	reg.Handle("DELETE", "/api/bots/:id/groups/:targetOrMembershipId", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		if err := deps.requireUserAction(r, nil); err != nil {
			return writeErr(w, r, err)
		}
		ok, err := bots.LeaveGroup(r.Context(), router.Param(r, "id"), router.Param(r, "targetOrMembershipId"))
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"ok": ok})
		return nil
	})

	// ── Collaborative Bot Rooms ─────────────────────────────────────────

	reg.Handle("GET", "/api/rooms", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		list, err := o.ListRooms(r.Context())
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"rooms": list})
		return nil
	})

	reg.Handle("POST", "/api/rooms", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		in := CreateRoomInput{
			Title:          strField(m, "title"),
			Description:    strField(m, "description"),
			Mode:           strField(m, "mode"),
			MemberBotIDs:   strSliceField(m, "memberBotIds"),
			LeadBotID:      strField(m, "leadBotId"),
			ReviewerBotIDs: strSliceField(m, "reviewerBotIds"),
			WorkspaceID:    strField(m, "workspaceId"),
		}
		if len(in.MemberBotIDs) == 0 {
			in.MemberBotIDs = strSliceField(m, "memberIds")
		}
		if v, ok := m["maxConsecutiveTurns"].(float64); ok {
			in.MaxConsecutiveTurns = int(v)
		}
		if v, ok := m["budgetUsd"].(float64); ok {
			in.BudgetUsd = &v
		}
		room, err := o.CreateRoom(r.Context(), in)
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, room)
		return nil
	})

	reg.Handle("GET", "/api/rooms/:threadId", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		room, err := o.GetRoom(r.Context(), router.Param(r, "threadId"))
		if err != nil {
			return writeErr(w, r, err)
		}
		if room == nil {
			return writeErr(w, r, berr(404, "Bot room not found"))
		}
		httpx.JSON(w, r, http.StatusOK, room)
		return nil
	})

	reg.Handle("PUT", "/api/rooms/:threadId", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		isTool, id := deps.readTurnAuth(r, m)
		if isTool {
			if _, hasB := m["budgetUsd"]; hasB {
				return writeErr(w, r, berr(403, "Only the user can change room budget or turn limits"))
			}
			if _, hasT := m["maxConsecutiveTurns"]; hasT {
				return writeErr(w, r, berr(403, "Only the user can change room budget or turn limits"))
			}
		}
		tid := router.Param(r, "threadId")
		in := parseUpdateRoom(m)
		if in.Paused != nil && *in.Paused {
			in.KeepBotID = o.pauseCallerBotID(tid, id)
		}
		room, err := o.UpdateRoom(r.Context(), tid, in)
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, room)
		return nil
	})

	reg.Handle("DELETE", "/api/rooms/:threadId", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		if err := deps.requireUserAction(r, m); err != nil {
			return writeErr(w, r, err)
		}
		delThread := r.URL.Query().Get("deleteThread") == "1" || m["deleteThread"] == true
		if err := o.DeleteRoom(r.Context(), router.Param(r, "threadId"), delThread); err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"ok": true})
		return nil
	})

	reg.Handle("POST", "/api/rooms/:threadId/members", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		bid := strField(m, "botId")
		if bid == "" {
			return writeErr(w, r, berr(400, "botId is required"))
		}
		role := strField(m, "role")
		if role == "" {
			role = "member"
		}
		room, err := o.AddMember(r.Context(), router.Param(r, "threadId"), bid, role)
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, room)
		return nil
	})

	reg.Handle("DELETE", "/api/rooms/:threadId/members/:botId", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		room, err := o.RemoveMember(r.Context(), router.Param(r, "threadId"), router.Param(r, "botId"))
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, room)
		return nil
	})

	reg.Handle("POST", "/api/rooms/:threadId/pause", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		_, id := deps.readTurnAuth(r, m)
		tid := router.Param(r, "threadId")
		room, err := o.pauseRoom(r.Context(), tid, strField(m, "reason"), o.pauseCallerBotID(tid, id))
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, room)
		return nil
	})

	reg.Handle("POST", "/api/rooms/:threadId/resume", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		room, err := o.ResumeRoom(r.Context(), router.Param(r, "threadId"), strField(m, "nextBotId"))
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, room)
		return nil
	})

	reg.Handle("POST", "/api/rooms/:threadId/post", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		callerID, err := deps.resolveCallerBotID(r, m)
		if err != nil {
			return writeErr(w, r, err)
		}
		msgID, err := o.OnBotPost(r.Context(), router.Param(r, "threadId"), callerID, strField(m, "text"), nil)
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"ok": true, "messageId": msgID})
		return nil
	})

	// ── Room Goal Blackboard ────────────────────────────────────────────

	reg.Handle("PUT", "/api/rooms/:threadId/goal", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		_, hasCrit := m["acceptanceCriteria"]
		in := UpsertGoalInput{
			Title:              strField(m, "title"),
			Objective:          strField(m, "objective"),
			AcceptanceCriteria: strSliceField(m, "acceptanceCriteria"),
			HasCriteria:        hasCrit,
			Status:             strField(m, "status"),
			LeadBotID:          strField(m, "leadBotId"),
			RequireApproval:    m["requireApproval"] == true,
		}
		goal, err := o.Goals.UpsertGoal(r.Context(), router.Param(r, "threadId"), in)
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, goal)
		return nil
	})

	reg.Handle("POST", "/api/rooms/:threadId/goal/start", Group, true, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		goal, dispatched, err := o.ApproveAndStartGoal(r.Context(), router.Param(r, "threadId"))
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"goal": goal, "dispatched": dispatched})
		return nil
	})

	reg.Handle("POST", "/api/rooms/:threadId/goal/status", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		tid := router.Param(r, "threadId")
		status := strField(m, "status")
		goal, err := o.Goals.SetGoalStatus(r.Context(), tid, status)
		if err != nil {
			return writeErr(w, r, err)
		}
		if status == "executing" {
			o.DispatchReadyGoalTasks(r.Context(), tid)
			if fresh, _ := o.Goals.GetGoalByID(r.Context(), goal.ID); fresh != nil {
				goal = fresh
			}
		}
		httpx.JSON(w, r, http.StatusOK, goal)
		return nil
	})

	reg.Handle("POST", "/api/rooms/:threadId/goal/decisions", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		callerID, err := deps.resolveCallerBotID(r, m)
		if err != nil {
			return writeErr(w, r, err)
		}
		goal, err := o.Goals.AddDecision(r.Context(), router.Param(r, "threadId"), strField(m, "text"), callerID)
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, goal)
		return nil
	})

	reg.Handle("POST", "/api/rooms/:threadId/goal/tasks", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		tid := router.Param(r, "threadId")
		task, err := o.Goals.AddTask(r.Context(), tid, AddGoalTaskInput{
			Title:       strField(m, "title"),
			Description: strField(m, "description"),
			OwnerBotID:  strField(m, "ownerBotId"),
			DependsOn:   strSliceField(m, "dependsOn"),
		})
		if err != nil {
			return writeErr(w, r, err)
		}
		o.DispatchReadyGoalTasks(r.Context(), tid)
		if fresh, _ := o.Goals.GetTaskByID(r.Context(), task.ID); fresh != nil {
			task = fresh
		}
		httpx.JSON(w, r, http.StatusOK, task)
		return nil
	})

	reg.Handle("PUT", "/api/rooms/:threadId/goal/tasks/:taskId", Group, true, func(w http.ResponseWriter, r *http.Request, body []byte, _ bool) error {
		m := parseMap(body)
		tid := router.Param(r, "threadId")
		task, err := o.Goals.UpdateTask(r.Context(), router.Param(r, "taskId"), parseUpdateTask(m))
		if err != nil {
			return writeErr(w, r, err)
		}
		if strField(m, "status") == "done" {
			o.DispatchReadyGoalTasks(r.Context(), tid)
		}
		httpx.JSON(w, r, http.StatusOK, task)
		return nil
	})

	reg.Handle("DELETE", "/api/rooms/:threadId/goal/tasks/:taskId", Group, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		ok, err := o.Goals.DeleteTask(r.Context(), router.Param(r, "taskId"))
		if err != nil {
			return writeErr(w, r, err)
		}
		httpx.JSON(w, r, http.StatusOK, map[string]any{"ok": ok})
		return nil
	})
}

func botDetailPayload(reg *Registry, ctx context.Context, bot *BotProfile) map[string]any {
	groups, _ := reg.ListGroupsForBot(ctx, bot.ID)
	if groups == nil {
		groups = []BotGroupMembership{}
	}
	b, _ := json.Marshal(bot)
	out := map[string]any{}
	_ = json.Unmarshal(b, &out)
	out["soul"] = reg.ReadSoul(bot)
	if !bot.IsDefault {
		out["user"] = reg.ReadUser(bot) // absent: nothing to edit
	}
	out["groups"] = groups
	return out
}

func parseUpdateBot(m map[string]any) UpdateBotInput {
	var in UpdateBotInput
	if v, ok := m["slug"].(string); ok {
		in.Slug = &v
	}
	if v, ok := m["name"].(string); ok {
		in.Name = &v
	}
	if raw, exists := m["avatar"]; exists {
		if raw == nil {
			in.ClearAvatar = true
		} else if s, ok := raw.(string); ok {
			in.Avatar = &s
		}
	}
	if v, ok := m["color"].(string); ok {
		in.Color = &v
	}
	if v, ok := m["description"].(string); ok {
		in.Description = &v
	}
	if v, ok := m["soul"].(string); ok {
		in.Soul = &v
	}
	if raw, exists := m["dmThreadId"]; exists {
		if raw == nil {
			in.ClearDmThreadID = true
		} else if s, ok := raw.(string); ok {
			in.DmThreadID = &s
		}
	}
	if raw, exists := m["model"]; exists {
		if raw == nil {
			in.ClearModel = true
		} else if s, ok := raw.(string); ok {
			in.Model = &s
		}
	}
	if raw, exists := m["reasoningEffort"]; exists {
		if raw == nil {
			in.ClearEffort = true
		} else if s, ok := raw.(string); ok {
			in.ReasoningEffort = &s
		}
	}
	if raw, exists := m["workspaceId"]; exists {
		if raw == nil {
			in.ClearWorkspaceID = true
		} else if s, ok := raw.(string); ok {
			in.WorkspaceID = &s
		}
	}
	if raw, exists := m["permissions"]; exists {
		if raw == nil {
			in.ClearPermissions = true
		} else if pm, ok := raw.(map[string]any); ok {
			cp := map[string]string{}
			for k, v := range pm {
				if s, ok := v.(string); ok {
					cp[k] = s
				}
			}
			in.Permissions = cp
		}
	}
	if raw, exists := m["dailyBudgetUsd"]; exists {
		if raw == nil {
			in.ClearDailyBudget = true
		} else if f, ok := raw.(float64); ok {
			in.DailyBudgetUsd = &f
		}
	}
	if v, ok := m["proactive"].(bool); ok {
		in.Proactive = &v
	}
	if v, ok := m["enabled"].(bool); ok {
		in.Enabled = &v
	}
	return in
}

func parseUpdateRoom(m map[string]any) UpdateRoomInput {
	var in UpdateRoomInput
	if v, ok := m["title"].(string); ok {
		in.Title = &v
	}
	if v, ok := m["description"].(string); ok {
		in.Description = &v
	}
	if v, ok := m["mode"].(string); ok {
		in.Mode = &v
	}
	if raw, exists := m["leadBotId"]; exists {
		if raw == nil {
			in.ClearLead = true
		} else if s, ok := raw.(string); ok {
			in.LeadBotID = &s
		}
	}
	if v, ok := m["maxConsecutiveTurns"].(float64); ok {
		n := int(v)
		in.MaxConsecutiveTurns = &n
	}
	if raw, exists := m["budgetUsd"]; exists {
		if raw == nil {
			in.ClearBudget = true
		} else if f, ok := raw.(float64); ok {
			in.BudgetUsd = &f
		}
	}
	if v, ok := m["paused"].(bool); ok {
		in.Paused = &v
	}
	if raw, exists := m["pauseReason"]; exists {
		if raw == nil {
			in.ClearPauseReason = true
		} else if s, ok := raw.(string); ok {
			in.PauseReason = &s
		}
	}
	return in
}

func parseUpdateTask(m map[string]any) UpdateGoalTaskInput {
	var in UpdateGoalTaskInput
	if v, ok := m["title"].(string); ok {
		in.Title = &v
	}
	if v, ok := m["description"].(string); ok {
		in.Description = &v
	}
	if v, ok := m["ownerBotId"].(string); ok {
		in.OwnerBotID = &v
	}
	if _, exists := m["dependsOn"]; exists {
		in.HasDependsOn = true
		in.DependsOn = strSliceField(m, "dependsOn")
	}
	if v, ok := m["status"].(string); ok {
		in.Status = &v
	}
	if raw, exists := m["resultSummary"]; exists {
		if raw == nil {
			in.ClearSummary = true
		} else if s, ok := raw.(string); ok {
			in.ResultSummary = &s
		}
	}
	if raw, exists := m["herdrPaneId"]; exists {
		if raw == nil {
			in.ClearHerdr = true
		} else if s, ok := raw.(string); ok {
			in.HerdrPaneID = &s
		}
	}
	if raw, exists := m["artifacts"]; exists {
		if b, err := json.Marshal(raw); err == nil {
			var arts []BotGoalArtifact
			if json.Unmarshal(b, &arts) == nil {
				in.HasArtifacts = true
				in.Artifacts = arts
			}
		}
	}
	if raw, ok := m["addArtifact"].(map[string]any); ok {
		art := BotGoalArtifact{Label: strField(raw, "label"), URI: strField(raw, "uri")}
		in.AddArtifact = &art
	}
	return in
}
