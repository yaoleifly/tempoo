package server

// Multi-bot personal agents, collaborative Bot Rooms, Goal Blackboards, and
// Group Chat Bot Memberships wired natively into server-go.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/chanbind"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/cronops"
	"github.com/yetone/alma/server-go/internal/dbrow"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/msgtree"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/personal"
	"github.com/yetone/alma/server-go/internal/store"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/toolgen"
	"github.com/yetone/alma/server-go/internal/trash"
	"github.com/yetone/alma/server-go/internal/turnprep"
	"github.com/yetone/alma/server-go/internal/xmas"
)

type activeTurnBot struct {
	BotID        string
	RoomThreadID string
	Model        string // "provider:model" the turn runs on ("": not known yet)
}

type turnBotMap struct {
	mu sync.Mutex
	m  map[string]activeTurnBot
}

func (t *turnBotMap) set(threadID, botID, roomThreadID, model string) {
	if threadID == "" {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if botID == "" && roomThreadID == "" {
		delete(t.m, threadID)
		return
	}
	if t.m == nil {
		t.m = map[string]activeTurnBot{}
	}
	t.m[threadID] = activeTurnBot{BotID: botID, RoomThreadID: roomThreadID, Model: model}
}

func (t *turnBotMap) get(threadID string) (activeTurnBot, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	v, ok := t.m[threadID]
	return v, ok
}

func (t *turnBotMap) clear(threadID string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.m, threadID)
}

func (s *Server) initBots(ths *threadshttp.Service, gen *toolgen.Service) {
	s.botThreads = ths
	reg := bots.NewRegistry(s.DB, userConfigDir(""))
	reg.Trash = trash.Item
	orch := bots.NewOrchestrator(reg)
	host := &serverBotHost{s: s, ths: ths, gen: gen}
	orch.Attach(host)
	s.Bots = orch

	// Bots created from a template are instantiated in Settings → General →
	// Language, so "+ 设计师" on a Chinese UI makes a 设计师 bot, not "Designer".
	if s.Personal != nil && s.Personal.Node != nil {
		reg.SetUILanguage(s.Personal.Node.UILanguage)
	}

	if s.Personal != nil {
		onFinished := func(ctx context.Context, run *jsonx.Object) {
			if run == nil || s.Bots == nil {
				return
			}
			roomThreadID, _ := run.Val("roomThreadId").(string)
			goalTaskID, _ := run.Val("goalTaskId").(string)
			if roomThreadID == "" || goalTaskID == "" {
				return
			}
			runID, _ := run.Val("id").(string)
			runThreadID, _ := run.Val("threadId").(string)
			status, _ := run.Val("status").(string)
			summary, _ := run.Val("summary").(string)
			errText, _ := run.Val("error").(string)
			s.Bots.OnBackgroundRunFinished(ctx, roomThreadID, goalTaskID, runID, runThreadID, status, summary, errText)
		}
		s.Personal.OnRunFinished = onFinished
		if cur := s.Personal.Current(); cur != nil {
			cur.OnRunFinished = onFinished
		}
	}

	bots.Register(s.Registry, bots.RoutesDeps{
		Orchestrator: orch,
		EnsureDMThread: func(ctx context.Context, bot *bots.BotProfile) (string, error) {
			return s.ensureBotDMThread(ctx, bot)
		},
		MainThreadID:  s.mainThreadForBots,
		NewDMThread:   s.newBotChat,
		PastDMThreads: s.pastBotChats,
		ConsultBot: func(ctx context.Context, target *bots.BotProfile, question, callerLabel string) (string, error) {
			return s.consultBot(ctx, gen, target, question, callerLabel)
		},
		ListGroupTargets: func(ctx context.Context) []bots.GroupTargetView {
			return s.listBotGroupTargets(ctx)
		},
		ThreadBot: s.threadBot,
		AskBot: func(ctx context.Context, req bots.AskBotRequest) (*bots.DispatchedRunInfo, error) {
			return s.askBotDispatch(ctx, req)
		},
		ListRoutines: func(ctx context.Context, bot *bots.BotProfile) ([]any, error) {
			if s.Cron == nil {
				return []any{}, nil
			}
			id := bot.ID
			if bot.IsDefault {
				id = ""
			}
			return s.Cron.BotRoutines(id), nil
		},
		SearchMemories: s.searchBotMemories,
		SearchChats:    s.searchBotChats,
		OnBotEdited:    s.botModelToChat,
		OnBotDeleted: func(ctx context.Context, bot *bots.BotProfile) {
			if s.Cron != nil {
				if n := s.Cron.RemoveBotRoutines(bot.ID); n > 0 {
					log.Printf("[bots] removed %d routine(s) of deleted bot %s", n, bot.ID)
				}
			}
		},
	})
}

// routineBot is cron.Service.Bot: the bot a routine's payload.botId names
// (an id or a slug), with its DM thread, made on first use.
func (s *Server) routineBot(ctx context.Context, idOrSlug string) (cron.RoutineBot, bool) {
	if s.Bots == nil {
		return cron.RoutineBot{}, false
	}
	b, _ := s.Bots.Registry.GetBot(ctx, idOrSlug)
	if b == nil {
		return cron.RoutineBot{}, false
	}
	out := cron.RoutineBot{ID: b.ID}
	if b.Model != nil {
		out.Model = *b.Model
	}
	if b.ReasoningEffort != nil {
		out.ReasoningEffort = *b.ReasoningEffort
	}
	if b.WorkspaceID != nil {
		out.WorkspaceID = *b.WorkspaceID
	}
	if dm, err := s.ensureBotDMThread(ctx, b); err == nil {
		out.DMThreadID = dm
	} else {
		log.Printf("[bots] routine for %s: no DM thread: %v", b.ID, err)
	}
	return out, true
}

// routineThreadBot is cron.Service.ThreadBot: the (non-room) bot a thread
// speaks for.
func (s *Server) routineThreadBot(ctx context.Context, threadID string) string {
	id, room, ok := s.threadBot(ctx, threadID)
	if !ok || room {
		return ""
	}
	return id
}

// mainThreadForBots is Alma's main conversation, "" when there is none.
func (s *Server) mainThreadForBots(ctx context.Context) string {
	if s.Personal == nil {
		return ""
	}
	return s.Personal.MainThreadID(ctx)
}

// attachPersonalBotsHook wires personal.Agent.OnRunFinished to cascade Bot Room
// Goal Blackboard task DAGs whenever a dispatched goal task finishes.
func (s *Server) attachPersonalBotsHook(a *personal.Agent) {
	if a == nil || s.Bots == nil {
		return
	}
	a.OnRunFinished = func(ctx context.Context, run *jsonx.Object) {
		if run == nil || s.Bots == nil {
			return
		}
		roomThreadID, _ := run.Val("roomThreadId").(string)
		goalTaskID, _ := run.Val("goalTaskId").(string)
		if roomThreadID == "" || goalTaskID == "" {
			return
		}
		runID, _ := run.Val("id").(string)
		runThreadID, _ := run.Val("threadId").(string)
		status, _ := run.Val("status").(string)
		summary, _ := run.Val("summary").(string)
		errText, _ := run.Val("error").(string)
		s.Bots.OnBackgroundRunFinished(ctx, roomThreadID, goalTaskID, runID, runThreadID, status, summary, errText)
	}
}

func (s *Server) ensurePersonalAgentForBots() *personal.Agent {
	if s.Personal == nil {
		return nil
	}
	if a := s.Personal.Current(); a != nil {
		s.attachPersonalBotsHook(a)
		return a
	}
	if s.Personal.Node != nil {
		a := s.Personal.AttachIdle(context.Background(), userConfigDir("personal"))
		s.attachPersonalBotsHook(a)
		return a
	}
	return nil
}

func (s *Server) ensureBotDMThread(ctx context.Context, bot *bots.BotProfile) (string, error) {
	if bot == nil {
		return "", fmt.Errorf("bot is nil")
	}
	s.openDB()
	db := s.DB()
	if db == nil {
		return "", fmt.Errorf("database unavailable")
	}
	if bot.IsDefault {
		// Alma's bot is Alma: its chat is her main conversation, also after
		// that moved on to another (New chat on her card), when the one
		// kept here was left behind.
		if mainID := s.mainThreadForBots(ctx); mainID != "" && (bot.DmThreadID == nil || *bot.DmThreadID != mainID) {
			if b, err := s.Bots.Registry.EnsureDefaultBot(ctx, mainID); err == nil && b != nil {
				bot = b
			}
		}
	}
	if bot.DmThreadID != nil && *bot.DmThreadID != "" {
		var one int
		if err := db.QueryRowContext(ctx, `SELECT 1 FROM "chat_threads" WHERE "id" = ?`, *bot.DmThreadID).Scan(&one); err == nil {
			s.reviveBotDM(ctx, *bot.DmThreadID)
			return *bot.DmThreadID, nil
		}
	}
	if bot.IsDefault {
		if a := s.ensurePersonalAgentForBots(); a != nil {
			if mainID := a.MainThreadID(ctx); mainID != "" {
				_, _ = s.Bots.Registry.UpdateBot(ctx, bot.ID, bots.UpdateBotInput{DmThreadID: &mainID})
				s.reviveBotDM(ctx, mainID)
				return mainID, nil
			}
		}
	}
	model := ""
	if bot.Model != nil && *bot.Model != "" {
		model = *bot.Model
	} else {
		model = s.defaultModelForBots(ctx)
	}
	meta := jsonx.NewObject()
	meta.Set("botDm", map[string]any{"botId": bot.ID, "slug": bot.Slug})
	if bot.WorkspaceID != nil && *bot.WorkspaceID != "" {
		meta.Set("projectId", *bot.WorkspaceID)
	}
	tid, err := s.createThreadForBots(ctx, bot.Name, model, meta)
	if err != nil {
		return "", err
	}
	_, _ = s.Bots.Registry.UpdateBot(ctx, bot.ID, bots.UpdateBotInput{DmThreadID: &tid})
	return tid, nil
}

// reviveBotDM brings a bot's own chat back from Archived when it is
// opened: the sweep once archived these, and the sidebar's Bots group
// then opened an archived chat (Discord: cheng).
func (s *Server) reviveBotDM(ctx context.Context, id string) {
	db := s.DB()
	if s.botThreads == nil || db == nil {
		return
	}
	var st sql.NullString
	if db.QueryRowContext(ctx, `SELECT json_extract("metadata", '$.gtdStatus') FROM "chat_threads" WHERE "id" = ? AND json_valid("metadata")`, id).Scan(&st) == nil && st.String == "archived" {
		s.botThreads.ReviveOnSend(ctx, id, false)
	}
}

func (s *Server) createThreadForBots(ctx context.Context, title, model string, meta *jsonx.Object) (string, error) {
	if id, ok, err := s.createThreadGo(ctx, title, model, meta); err == nil && ok && id != "" {
		return id, nil
	}
	s.openDB()
	db := s.DB()
	if db == nil {
		return "", fmt.Errorf("database unavailable")
	}
	dir := s.cfg.DataDir
	if dir == "" {
		dir = store.DataDir()
	}
	ws := ""
	if meta != nil {
		if pid, ok := meta.Val("projectId").(string); ok && pid != "" {
			var one int
			if db.QueryRowContext(ctx, `SELECT 1 FROM "workspaces" WHERE "id" = ?`, pid).Scan(&one) == nil {
				ws = pid
			}
		}
	}
	if ws == "" {
		ws, _ = chanops.DefaultWorkspace(ctx, db, dir)
	}
	var m any
	if model != "" {
		m = model
	}
	var id string
	var row *jsonx.Object
	err := threadshttp.WriteTx(ctx, db, func(tx *sql.Tx) error {
		var err error
		if id, err = chanops.CreateThreadTx(ctx, tx, title, m, ws, nil); err != nil {
			return err
		}
		if meta != nil {
			md := jsonx.NewObject()
			for _, k := range meta.Keys() {
				if k != "projectId" {
					md.Set(k, meta.Val(k))
				}
			}
			up := jsonx.NewObject()
			up.Set("metadata", md)
			if row, err = threadshttp.UpdateThread(tx, id, up, false); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if meta != nil && meta.Val("botLane") != nil {
		s.lanes.Add(id)
	}
	if row != nil && s.Threads != nil {
		_ = s.Threads.Broadcast(ctx, "thread_created", json.RawMessage(jsonx.Marshal(row)), nil)
	}
	return id, nil
}

func (s *Server) defaultModelForBots(ctx context.Context) string {
	s.openDB()
	if s.Settings != nil {
		if st, err := s.Settings.Stored(ctx); err == nil && st != nil {
			if chat, ok := jsonx.AsObject(st.Val("chat")); ok {
				if m, ok := chat.Val("defaultModel").(string); ok && m != "" {
					return m
				}
			}
			if m, ok := st.Val("defaultModel").(string); ok && m != "" {
				return m
			}
		}
	}
	if s.Personal != nil && s.Personal.Node != nil {
		if m := s.Personal.Node.DefaultModel(ctx); m != "" {
			return m
		}
	}
	if db := s.DB(); db != nil {
		if m, why := s.automatedTurnModel(ctx, db, "", "Bots", "", nil); why == "" && m != "" {
			return m
		}
	}
	return ""
}

func (s *Server) consultBot(ctx context.Context, gen *toolgen.Service, target *bots.BotProfile, question, callerLabel string) (string, error) {
	if target == nil {
		return "", fmt.Errorf("bot not found")
	}
	soul := strings.TrimSpace(s.Bots.Registry.ReadSoul(target))
	sysLines := []string{
		fmt.Sprintf("You are %s (@%s), a specialist personal agent inside Alma.", target.Name, target.Slug),
	}
	if target.Description != "" {
		sysLines = append(sysLines, "Role: "+target.Description)
	}
	if soul != "" {
		sysLines = append(sysLines, "\n--- SOUL.md ---\n"+soul)
	}
	sysLines = append(sysLines, "\nAnswer concisely, directly, and in character. Match the question's language.")
	model := ""
	if target.Model != nil {
		model = *target.Model
	}
	prompt := fmt.Sprintf("Question from %s:\n%s", callerLabel, question)
	text, ok, _ := genSmallText(ctx, gen, s.DB, strings.Join(sysLines, "\n"), prompt, model, "[Bots] consult model failed")
	if !ok || strings.TrimSpace(text) == "" {
		return "", fmt.Errorf("bot consultation failed (no configured model or empty response)")
	}
	return strings.TrimSpace(text), nil
}

func (s *Server) askBotDispatch(ctx context.Context, req bots.AskBotRequest) (*bots.DispatchedRunInfo, error) {
	a := s.ensurePersonalAgentForBots()
	if a == nil {
		return nil, fmt.Errorf("personal agent unavailable")
	}
	model := req.Model
	if model == "" && req.Target != nil && req.Target.Model != nil {
		model = *req.Target.Model
	}
	effort := ""
	if req.Target != nil && req.Target.ReasoningEffort != nil {
		effort = *req.Target.ReasoningEffort
	}
	wsID := ""
	if req.Target != nil && req.Target.WorkspaceID != nil {
		wsID = *req.Target.WorkspaceID
	}
	run, err := a.Dispatch(ctx, personal.DispatchInput{
		Title:           req.Title,
		Task:            req.Task,
		Model:           model,
		ReasoningEffort: effort,
		ProjectID:       wsID,
		SourceThreadID:  req.SourceThreadID,
		SourceMessageID: req.SourceMsgID,
		BotID:           req.Target.ID,
		RoomThreadID:    req.RoomThreadID,
		ReportThreadID:  req.ReportThreadID,
		Note:            fmt.Sprintf("Delegated by %s to %s (@%s).", req.CallerLabel, req.Target.Name, req.Target.Slug),
	})
	if err != nil {
		return nil, err
	}
	id, _ := run.Val("id").(string)
	tid, _ := run.Val("threadId").(string)
	st, _ := run.Val("status").(string)
	var raw any
	_ = json.Unmarshal(jsonx.Marshal(run), &raw)
	return &bots.DispatchedRunInfo{ID: id, ThreadID: tid, Status: st, Raw: raw}, nil
}

func (s *Server) listBotGroupTargets(ctx context.Context) []bots.GroupTargetView {
	s.openDB()
	db := s.DB()
	out := []bots.GroupTargetView{}
	if db == nil {
		return out
	}
	// 1. Alma Team channels.
	if rows, err := db.QueryContext(ctx, `
		SELECT c.thread_id, COALESCE(t.title, c.thread_id)
		FROM team_channels c
		LEFT JOIN chat_threads t ON t.id = c.thread_id
		ORDER BY c.created_at DESC LIMIT 100`); err == nil {
		for rows.Next() {
			var tid, title string
			if rows.Scan(&tid, &title) == nil && tid != "" {
				out = append(out, bots.GroupTargetView{
					TargetKind: "team_channel",
					Platform:   "team",
					TargetID:   tid,
					TargetName: title,
				})
			}
		}
		rows.Close()
	}
	// 2. External channel group mappings (Telegram / Discord / Feishu / Lark / Weixin).
	if rows, err := db.QueryContext(ctx, `
		SELECT platform, external_chat_id, COALESCE(t.title, external_chat_id), COALESCE(thread_id, '')
		FROM channel_mappings m
		LEFT JOIN chat_threads t ON t.id = m.thread_id
		WHERE m.is_active = 1 AND m.platform IN ('telegram', 'discord', 'feishu', 'lark', 'weixin')
		ORDER BY m.updated_at DESC LIMIT 200`); err == nil {
		seen := map[string]bool{}
		for rows.Next() {
			var plat, chatID, title, tid string
			if rows.Scan(&plat, &chatID, &title, &tid) == nil && plat != "" && chatID != "" {
				key := plat + ":" + chatID
				if seen[key] {
					continue
				}
				seen[key] = true
				out = append(out, bots.GroupTargetView{
					TargetKind: "external_group",
					Platform:   plat,
					TargetID:   chatID,
					TargetName: title,
					ThreadID:   tid,
				})
			}
		}
		rows.Close()
	}
	return out
}

// ── Turn-pipeline integration helpers ───────────────────────────────────

// resolveTurnBot determines which bot profile owns the active turn on threadID.
func (s *Server) resolveTurnBot(ctx context.Context, threadID, explicitBotID, explicitRoomID string) (*bots.BotProfile, string) {
	if s.Bots == nil {
		return nil, explicitRoomID
	}
	roomID := explicitRoomID
	// A room member's hidden lane: the bot is thinking about that room.
	if bid, rid := s.Bots.LaneOf(threadID); bid != "" {
		if roomID == "" {
			roomID = rid
		}
		if b, _ := s.Bots.Registry.GetBot(ctx, bid); b != nil {
			return b, roomID
		}
	}
	if roomID == "" && s.Bots.IsRoom(ctx, threadID) {
		roomID = threadID
	}
	if explicitBotID != "" {
		if b, _ := s.Bots.Registry.GetBot(ctx, explicitBotID); b != nil {
			return b, roomID
		}
	}
	if sp := s.Bots.SpeakingBotID(threadID); sp != "" {
		if b, _ := s.Bots.Registry.GetBot(ctx, sp); b != nil {
			return b, roomID
		}
	}
	if cur, ok := s.turnBots.get(threadID); ok && cur.BotID != "" {
		if b, _ := s.Bots.Registry.GetBot(ctx, cur.BotID); b != nil {
			if roomID == "" {
				roomID = cur.RoomThreadID
			}
			return b, roomID
		}
	}
	if db := s.DB(); db != nil {
		var mdRaw sql.NullString
		if db.QueryRowContext(ctx, `SELECT "metadata" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&mdRaw) == nil && mdRaw.Valid && mdRaw.String != "" {
			if v, err := jsonx.Parse([]byte(mdRaw.String)); err == nil {
				if md, ok := jsonx.AsObject(v); ok && md != nil {
					if ln, ok := jsonx.AsObject(md.Val("botLane")); ok && ln != nil {
						if rid, _ := ln.Val("roomThreadId").(string); rid != "" && roomID == "" {
							roomID = rid
						}
						if bid, _ := ln.Val("botId").(string); bid != "" {
							if b, _ := s.Bots.Registry.GetBot(ctx, bid); b != nil {
								return b, roomID
							}
						}
					}
					if pr, ok := jsonx.AsObject(md.Val("personalRun")); ok && pr != nil {
						if bid, _ := pr.Val("botId").(string); bid != "" {
							if rid, _ := pr.Val("roomThreadId").(string); rid != "" && roomID == "" {
								roomID = rid
							}
							if b, _ := s.Bots.Registry.GetBot(ctx, bid); b != nil {
								return b, roomID
							}
						}
					}
					// botDm: the bot's DM; botRoutine: a run of one of the
					// bot's routines (cron), which speaks as that bot; botChat:
					// a chat branched from either.
					for _, key := range []string{"botDm", "botRoutine", "botChat"} {
						if dm, ok := jsonx.AsObject(md.Val(key)); ok && dm != nil {
							if bid, _ := dm.Val("botId").(string); bid != "" {
								if b, _ := s.Bots.Registry.GetBot(ctx, bid); b != nil {
									return b, roomID
								}
							}
						}
					}
				}
			}
		}
	}
	if dmBot, _ := s.Bots.Registry.GetBotByDMThread(ctx, threadID); dmBot != nil {
		return dmBot, roomID
	}
	return nil, roomID
}

// botAuthorByID returns the botAuthor JSON object for an explicit botID
// (nil for unknown or default Alma). Used when a Bot Room or Bot DM notice
// speaks as a specific bot.
func (s *Server) botAuthorByID(ctx context.Context, botID string) *jsonx.Object {
	if s.Bots == nil || botID == "" || botID == bots.DefaultBotID {
		return nil
	}
	bot, _ := s.Bots.Registry.GetBot(ctx, botID)
	if bot == nil || bot.IsDefault {
		return nil
	}
	a := s.Bots.Registry.AuthorOf(bot)
	o := jsonx.NewObject()
	o.Set("botId", a.BotID)
	o.Set("slug", a.Slug)
	o.Set("name", a.Name)
	if a.Avatar != nil && *a.Avatar != "" {
		o.Set("avatar", *a.Avatar)
	}
	o.Set("color", a.Color)
	return o
}

// botAuthorForThread returns the botAuthor JSON object to stamp on assistant
// messages and thread_generating broadcasts (nil for plain default-Alma turns).
func (s *Server) botAuthorForThread(ctx context.Context, threadID string) *jsonx.Object {
	if s.Bots == nil {
		return nil
	}
	bot, roomID := s.resolveTurnBot(ctx, threadID, "", "")
	if bot == nil {
		return nil
	}
	if bot.IsDefault && roomID == "" {
		return nil
	}
	a := s.Bots.Registry.AuthorOf(bot)
	o := jsonx.NewObject()
	o.Set("botId", a.BotID)
	o.Set("slug", a.Slug)
	o.Set("name", a.Name)
	if a.Avatar != nil && *a.Avatar != "" {
		o.Set("avatar", *a.Avatar)
	}
	o.Set("color", a.Color)
	if cur, ok := s.turnBots.get(threadID); ok && cur.BotID == bot.ID {
		stampBotRan(ctx, s.DB(), o, cur.Model)
	}
	return o
}

// botAuthorMapForGenerating returns a map for thread_generating broadcasts.
func (s *Server) botAuthorMapForGenerating(ctx context.Context, threadID string) map[string]any {
	if s.Bots == nil {
		return nil
	}
	bot, roomID := s.resolveTurnBot(ctx, threadID, "", "")
	if bot == nil || (bot.IsDefault && roomID == "") {
		return nil
	}
	a := s.Bots.Registry.AuthorOf(bot)
	m := map[string]any{
		"botId": a.BotID,
		"slug":  a.Slug,
		"name":  a.Name,
		"color": a.Color,
	}
	if a.Avatar != nil && *a.Avatar != "" {
		m["avatar"] = *a.Avatar
	}
	return m
}

// botPrompt is what a bot's turn changes in the prompt section.
type botPrompt struct {
	SoulPath         string
	MemoryDir        string // the bot's own file memory ("" = the default agent's)
	IdentityPrompt   string
	PerspectiveBotID string
	OwnerName        string
	TagUser          bool
}

// botPromptOverrides supplies SOUL.md path, the bot's own memory folder,
// bot identity/memory guidance, and perspective-projection flags for
// buildPromptBodies.
func (s *Server) botPromptOverrides(ctx context.Context, threadID string, e turnprep.EnteredSend) botPrompt {
	var out botPrompt
	if s.Bots == nil {
		return out
	}
	bot, roomID := s.resolveTurnBot(ctx, threadID, e.BotID, e.RoomThreadID)
	if bot != nil {
		model := e.Model
		if e.Retry != nil && e.Retry.Model != "" {
			model = e.Retry.Model // a backup model's attempt
		}
		s.turnBots.set(threadID, bot.ID, roomID, model)
	}
	if bot != nil && !bot.IsDefault {
		out.SoulPath = bot.SoulPath
		out.MemoryDir = s.Bots.Registry.MemoryDir(bot)
		out.IdentityPrompt = botIdentityPrompt(bot, out.MemoryDir)
	}
	src := e.Source()
	if roomID != "" || src == "bot-room" || src == "team-bot" {
		if bot != nil {
			out.PerspectiveBotID = bot.ID
		} else {
			out.PerspectiveBotID = bots.DefaultBotID
		}
		out.TagUser = true
		out.OwnerName = "Owner"
	}
	return out
}

// threadBotPrompt is the thread's own bot's SOUL.md, memory folder and
// identity prompt for a prompt Node builds (turnprompt.Bridge.Bot); all ""
// for the default Alma agent.
func (s *Server) threadBotPrompt(ctx context.Context, threadID string) (string, string, string) {
	if s.Bots == nil {
		return "", "", ""
	}
	bot, _ := s.resolveTurnBot(ctx, threadID, "", "")
	if bot == nil || bot.IsDefault {
		return "", "", ""
	}
	mem := s.Bots.Registry.MemoryDir(bot)
	return bot.SoulPath, mem, botIdentityPrompt(bot, mem)
}

// botIdentityPrompt tells a bot who it is and where its own memory and
// routines are: they are its alone, never the default Alma agent's.
func botIdentityPrompt(bot *bots.BotProfile, memDir string) string {
	lines := []string{
		fmt.Sprintf("ACTIVE BOT IDENTITY — You are %s (@%s, botId=%s), a dedicated personal agent running inside Alma alongside the default Alma agent.", bot.Name, bot.Slug, bot.ID),
		"- Stay in your own identity and specialty as defined by your SOUL.md (" + bot.SoulPath + "). Do NOT introduce yourself as default Alma. Refine it with `alma bot soul-set " + bot.Slug + " ...`.",
		"- YOUR OWN MEMORY lives in " + memDir + "/: MEMORY.md (long-term), memory/YYYY-MM-DD.md (daily notes), people/<name>.md (people you know, same frontmatter format). Read and write your memory there. ~/.config/alma/MEMORY.md, ~/.config/alma/memory/ and ~/.config/alma/people/ belong to the default Alma agent: do not write to them.",
		"- Search your memory with `alma bot memory " + bot.Slug + " search \"<query>\"` (your files, the memories your conversations left, and the best matches from your own chats); `alma people` reads and writes your own people profiles.",
		"- Chat history: when the answer depends on something said before and not in front of you — a past decision, who said what, a number or name agreed earlier, old context for a task — search it by keyword instead of guessing: `alma messages search \"<words>\" --bot " + bot.Slug + "` (your own chats; drop --bot to search every chat), `--sort time` for the newest first (default: best match), `--since 7d` / `--until 2026-12-01` for a time range, then `alma thread messages <threadId>` to read around a hit. Not for things already in this conversation.",
		"- YOUR OWN ROUTINES: `alma bot routines " + bot.Slug + "` lists them. To schedule work for yourself, run `alma cron add <name> <at|every|cron> <schedule> --prompt \"...\" --bot " + bot.Slug + "`; each run wakes you and its result is posted in your DM (add `--deliver-to <chatId> --delivery-platform <platform>` to post it in one of your bound channels instead).",
		"- CODING TASKS IN HERDR: When you hand coding work to herdr (`alma herdr new` / `alma herdr send`), Alma automatically follows that herdr chat for you and wakes you when it stops so you can drive it to completion. If the coding agent hits a long usage limit, gets logged out, or is banned, Alma automatically hands it off to an available backup account/agent (or you can trigger it with `alma herdr handoff --pane <pane>`). Whenever your reply mentions a herdr chat, make sure its card is printed in that same turn (`alma herdr card --pane <pane>` if `new`/`send`/`handoff` didn't already print it).",
	}
	if bot.Description != "" {
		lines = append(lines, "- Specialty: "+bot.Description)
	}
	return strings.Join(lines, "\n")
}

// threadBot is the bot thread id's turns speak for ("" = Alma), whether it
// is a room, and whether the thread exists (bots.RoutesDeps.ThreadBot).
func (s *Server) threadBot(ctx context.Context, threadID string) (string, bool, bool) {
	db := s.DB()
	if db == nil {
		return "", false, false
	}
	var one int
	if db.QueryRowContext(ctx, `SELECT 1 FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&one) != nil {
		return "", false, false
	}
	b, room := s.resolveTurnBot(ctx, threadID, "", "")
	id := ""
	if b != nil {
		id = b.ID
	}
	return id, room != "", true
}

// injectBotBashEnv puts botBashEnv into a Bash block's env.
func (s *Server) injectBotBashEnv(ctx context.Context, threadID string, b *nodebridge.TurnNativeBash) {
	if s.Bots == nil || b == nil {
		return
	}
	if b.Env == nil {
		b.Env = map[string]string{}
	}
	delete(b.Env, "ALMA_ROOM_ID")
	maps.Copy(b.Env, s.botBashEnv(ctx, threadID))
}

// botBashEnv mints a turn-scoped anti-spoofing token and gives the
// ALMA_BOT_ID, ALMA_TURN_TOKEN and (in a room) ALMA_ROOM_ID that carry it.
func (s *Server) botBashEnv(ctx context.Context, threadID string) map[string]string {
	if s.Bots == nil {
		return nil
	}
	bot, roomID := s.resolveTurnBot(ctx, threadID, "", "")
	botID := bots.DefaultBotID
	if bot != nil {
		botID = bot.ID
	}
	tok := s.Bots.Tokens.Issue(bots.TurnTokenIdentity{
		BotID:        botID,
		ThreadID:     threadID,
		RoomThreadID: roomID,
	})
	env := map[string]string{"ALMA_BOT_ID": botID, "ALMA_TURN_TOKEN": tok}
	if roomID != "" {
		env["ALMA_ROOM_ID"] = roomID
	}
	return env
}

// handleBotRoomSend intercepts a human user's generate_response on a Bot Room
// thread: persists the user message via SaveTurnUser (preserving P0 optimistic
// id identity & message_added broadcast) and hands floor scheduling to
// s.Bots.OnUserMessage (preempting any active bot).
func (s *Server) handleBotRoomSend(msg []byte) bool {
	if s.Bots == nil || s.Threads == nil || s.Threads.UserSave == nil {
		return false
	}
	var f struct {
		Type string `json:"type"`
		Data struct {
			ThreadID            string          `json:"threadId"`
			Model               string          `json:"model"`
			UserMessage         json.RawMessage `json:"userMessage"`
			UserMessageMetadata json.RawMessage `json:"userMessageMetadata"`
			Source              json.RawMessage `json:"source"`
			RetryOfMessageID    json.RawMessage `json:"retryOfMessageId"`
			ReplaceMessageID    json.RawMessage `json:"replaceMessageId"`
			Regenerate          json.RawMessage `json:"regenerate"`
		} `json:"data"`
	}
	if json.Unmarshal(msg, &f) != nil || f.Data.ThreadID == "" {
		return false
	}
	if f.Type == "stop_generation" {
		// Stop in a room stops every member thinking in its lane; the frame
		// still goes on, for a turn on the room thread itself and the reset.
		if s.Bots.IsRoom(context.Background(), f.Data.ThreadID) {
			if n := s.Bots.StopRoom(f.Data.ThreadID); n > 0 {
				log.Printf("[Room] stop in %s: stopped %d thinking bot(s)", f.Data.ThreadID, n)
			}
		}
		return false
	}
	// A client that sees the room generating sends as a steer: in a room
	// there is no one turn to steer, so it is a new message like any other.
	if f.Type != "generate_response" && f.Type != "steer_generation" {
		return false
	}
	// Only intercept plain human sends (not bot-room/team-bot/retry/edit/regen).
	if len(f.Data.Source) > 0 && string(f.Data.Source) != "null" && string(f.Data.Source) != `""` {
		return false
	}
	if len(f.Data.RetryOfMessageID) > 0 && string(f.Data.RetryOfMessageID) != "null" && string(f.Data.RetryOfMessageID) != `""` {
		return false
	}
	if len(f.Data.ReplaceMessageID) > 0 && string(f.Data.ReplaceMessageID) != "null" && string(f.Data.ReplaceMessageID) != `""` {
		return false
	}
	if string(f.Data.Regenerate) == "true" {
		return false
	}
	if len(f.Data.UserMessage) == 0 || string(f.Data.UserMessage) == "null" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if !s.Bots.IsRoom(ctx, f.Data.ThreadID) {
		return false
	}
	// Persist the composer's selected model onto the room thread so bots without
	// a per-bot override don't get silently skipped when chat.defaultModel is
	// unset (Discord: Lifesign).
	if model := strings.TrimSpace(f.Data.Model); model != "" {
		if !strings.Contains(model, ":") {
			if filled, ok := s.sendModelFill(ctx, f.Data.ThreadID, model); ok && filled != "" {
				model = filled
			}
		}
		if db := s.DB(); db != nil {
			_, _ = db.ExecContext(ctx, `UPDATE "chat_threads" SET "model" = ? WHERE "id" = ? AND COALESCE("model", '') != ?`, model, f.Data.ThreadID, model)
		}
	}

	// Build SaveTurnUser payload preserving the client's exact optimistic message ID
	// (minting one if the caller omitted it).
	userMsgStr := string(f.Data.UserMessage)
	if v, err := jsonx.Parse(f.Data.UserMessage); err == nil {
		if uo, ok := jsonx.AsObject(v); ok && uo != nil {
			if id, _ := uo.Val("id").(string); id == "" {
				uo.Set("id", dbrow.NewID())
			}
			if role, _ := uo.Val("role").(string); role == "" {
				uo.Set("role", "user")
			}
			userMsgStr = jsonx.MarshalString(uo)
		}
	}
	in := jsonx.NewObject()
	in.Set("threadId", f.Data.ThreadID)
	in.Set("message", userMsgStr)
	if len(f.Data.UserMessageMetadata) > 0 && string(f.Data.UserMessageMetadata) != "null" {
		in.Set("metadata", string(f.Data.UserMessageMetadata))
	} else {
		in.Set("metadata", "{}")
	}
	in.Set("userParticipation", true)
	push := func(pctx context.Context, typ string, data any) error {
		return s.Threads.Broadcast(pctx, typ, json.RawMessage(jsonx.Marshal(data)), nil)
	}
	out := s.Threads.UserSave(ctx, in, push, nil)
	if out == nil || out.Val("ok") != true {
		log.Printf("[Bots] room %s: UserSave failed, falling back", f.Data.ThreadID)
		return false
	}
	userText := idleMessageText(msg)
	rowID, _ := out.Val("id").(string)
	go func() {
		bgCtx, bgCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer bgCancel()
		if err := s.Bots.OnUserMessage(bgCtx, f.Data.ThreadID, rowID, userText); err != nil {
			log.Printf("[Bots] room %s: OnUserMessage: %v", f.Data.ThreadID, err)
		}
	}()
	return true
}

// isRoomLane reports whether threadID is a room member's hidden lane.
func (s *Server) isRoomLane(ctx context.Context, threadID string) bool {
	if s.Bots == nil || threadID == "" {
		return false
	}
	if bid, _ := s.Bots.LaneOf(threadID); bid != "" {
		return true
	}
	db := s.DB()
	if db == nil {
		return false
	}
	var one int
	return db.QueryRowContext(ctx, `SELECT 1 FROM "chat_threads" WHERE "id" = ? AND json_valid("metadata") AND json_extract("metadata", '$.botLane.roomThreadId') IS NOT NULL`, threadID).Scan(&one) == nil
}

// shownThread is the thread a card raised in threadID belongs to on screen:
// a lane's question or approval is its room's, which the user can open.
func (s *Server) shownThread(threadID string) string {
	if !s.lanes.Has(threadID) {
		return threadID
	}
	db := s.DB()
	if db == nil {
		return threadID
	}
	var room sql.NullString
	if db.QueryRow(`SELECT json_extract("metadata", '$.botLane.roomThreadId') FROM "chat_threads" WHERE "id" = ? AND json_valid("metadata")`, threadID).Scan(&room) != nil || room.String == "" {
		return threadID
	}
	return room.String
}

// ── serverBotHost: bots.RoomHost implementation ─────────────────────────

type serverBotHost struct {
	s   *Server
	ths *threadshttp.Service
	gen *toolgen.Service
}

func (h *serverBotHost) CreateRoomThread(ctx context.Context, title, model, workspaceID string) (string, error) {
	meta := jsonx.NewObject()
	meta.Set("botRoom", true)
	if workspaceID != "" {
		meta.Set("projectId", workspaceID)
	}
	return h.s.createThreadForBots(ctx, title, model, meta)
}

func (h *serverBotHost) RenameThread(ctx context.Context, threadID, title string) error {
	h.s.openDB()
	db := h.s.DB()
	if db == nil {
		return errors.New("Database not initialized")
	}
	now := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	if _, err := db.ExecContext(ctx, `UPDATE "chat_threads" SET "title" = ?, "updated_at" = ? WHERE "id" = ?`, title, now, threadID); err != nil {
		return err
	}
	if h.s.Threads != nil {
		_ = h.s.Threads.Broadcast(ctx, "thread_updated", map[string]any{"id": threadID, "title": title}, nil)
	}
	return nil
}

// DeleteThread deletes a room's or a lane's thread with its messages. The
// clients hear of it only once it is gone: told so when it is not, they drop
// a chat that comes back at the next start.
func (h *serverBotHost) DeleteThread(ctx context.Context, threadID string) error {
	h.s.openDB()
	db := h.s.DB()
	if db == nil {
		return errors.New("Database not initialized")
	}
	if err := threadshttp.DeleteThreadForGood(ctx, db, threadID); err != nil {
		return err
	}
	if h.s.Threads != nil {
		_ = h.s.Threads.Broadcast(ctx, "thread_deleted", map[string]any{"id": threadID}, nil)
	}
	return nil
}

func (h *serverBotHost) ThreadModel(ctx context.Context, threadID string) string {
	h.s.openDB()
	db := h.s.DB()
	if db == nil {
		return ""
	}
	var m sql.NullString
	if db.QueryRowContext(ctx, `SELECT "model" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&m) == nil && m.Valid {
		return m.String
	}
	return ""
}

func (h *serverBotHost) DefaultModel(ctx context.Context) string {
	return h.s.defaultModelForBots(ctx)
}

func (h *serverBotHost) IsGenerating(threadID string) bool {
	return h.s.Threads != nil && h.s.Threads.Busy(threadID)
}

func (h *serverBotHost) StopGeneration(threadID string) {
	if h.s.Threads != nil {
		h.s.Threads.Stop(threadID)
	}
}

func botLaneUserMessage(opts bots.StartBotTurnOpts) *jsonx.Object {
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", opts.UserText)
	um := jsonx.NewObject()
	um.Set("role", "user")
	um.Set("parts", append([]any{part}, opts.FileParts...))
	return um
}

func (h *serverBotHost) StartBotTurn(ctx context.Context, opts bots.StartBotTurnOpts) error {
	if h.s.Threads == nil {
		return fmt.Errorf("threads service unavailable")
	}
	model := opts.Model
	if model == "" {
		model = h.ThreadModel(ctx, opts.ThreadID)
	}
	if model == "" {
		model = h.DefaultModel(ctx)
	}
	if model == "" {
		if db := h.s.DB(); db != nil {
			if m, why := h.s.automatedTurnModel(ctx, db, opts.ThreadID, "Bots", "", nil); why == "" && m != "" {
				model = m
			}
		}
	}
	if model == "" {
		return fmt.Errorf("no model configured")
	}
	if db := h.s.DB(); db != nil {
		model = qualifyBotModel(ctx, db, model)
	}
	// Remember active bot for this thread before launching the turn so
	// idleGenerating, InsertTurnAssistant, and Bash env all resolve it immediately.
	h.s.turnBots.set(opts.ThreadID, opts.BotID, opts.RoomThreadID, model)

	data := jsonx.NewObject()
	data.Set("threadId", opts.ThreadID)
	data.Set("model", model)
	if opts.UserText != "" {
		data.Set("userMessage", botLaneUserMessage(opts))
	} else {
		data.Set("userMessage", nil)
	}
	data.Set("source", opts.Source)
	data.Set("botId", opts.BotID)
	if opts.RoomThreadID != "" {
		data.Set("roomThreadId", opts.RoomThreadID)
	}
	if opts.EphemeralContext != "" {
		data.Set("ephemeralContext", opts.EphemeralContext)
	}
	frame := jsonx.NewObject()
	frame.Set("type", "generate_response")
	frame.Set("data", data)
	_, sent, busy := h.s.Threads.StartTurn(opts.ThreadID, jsonx.Marshal(frame))
	if !sent {
		if busy {
			return fmt.Errorf("thread %s is busy", opts.ThreadID)
		}
		return fmt.Errorf("failed to start bot turn on thread %s", opts.ThreadID)
	}
	return nil
}

func (h *serverBotHost) PostRoomMessage(ctx context.Context, threadID, text string, botAuthor *bots.BotAuthorMeta, personalMeta map[string]any, source string) string {
	h.s.openDB()
	db := h.s.DB()
	if db == nil || strings.TrimSpace(text) == "" {
		return ""
	}
	uiID := dbrow.NewID()
	rowID := threadID + "--" + uiID
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", text)
	msg := jsonx.NewObject()
	msg.Set("id", uiID)
	msg.Set("role", "assistant")
	msg.Set("parts", []any{part})

	md := jsonx.NewObject()
	if source != "" {
		md.Set("source", source)
	}
	if botAuthor != nil {
		ba := jsonx.NewObject()
		ba.Set("botId", botAuthor.BotID)
		ba.Set("slug", botAuthor.Slug)
		ba.Set("name", botAuthor.Name)
		if botAuthor.Avatar != nil && *botAuthor.Avatar != "" {
			ba.Set("avatar", *botAuthor.Avatar)
		}
		ba.Set("color", botAuthor.Color)
		stampBotRan(ctx, db, ba, botAuthor.Model)
		md.Set("botAuthor", ba)
	}
	if len(personalMeta) > 0 {
		if raw, err := json.Marshal(personalMeta); err == nil {
			if v, err := jsonx.Parse(raw); err == nil {
				md.Set("personal", v)
			}
		}
	}
	err := msgtree.Insert(ctx, db, msgtree.Request{
		ThreadID: threadID,
		Row: msgtree.Row{
			ID:       rowID,
			Message:  jsonx.MarshalString(msg),
			Metadata: jsonx.MarshalString(md),
			SlotID:   rowID,
		},
		AppendToActivePath: true,
		ParentFromPath:     true,
		KeepDepth:          true,
		Role:               "assistant",
	})
	if err != nil {
		log.Printf("[Bots] PostRoomMessage insert on %s: %v", threadID, err)
		return ""
	}
	if h.ths != nil && h.s.Threads != nil {
		if row := h.ths.TurnAssistantForBroadcast(ctx, rowID); row != nil {
			_ = h.s.Threads.Broadcast(ctx, "message_added", json.RawMessage(jsonx.Marshal(row)), nil)
		}
	}
	return rowID
}

func (h *serverBotHost) MessageText(ctx context.Context, messageID string) string {
	h.s.openDB()
	db := h.s.DB()
	if db == nil || messageID == "" {
		return ""
	}
	var raw sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT "message" FROM "chat_messages" WHERE "id" = ?`, messageID).Scan(&raw); err != nil || !raw.Valid {
		return ""
	}
	v, err := jsonx.Parse([]byte(raw.String))
	if err != nil {
		return ""
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return ""
	}
	return extractTextParts(o)
}

func extractTextParts(msg *jsonx.Object) string {
	if msg == nil {
		return ""
	}
	parts, _ := msg.Val("parts").([]any)
	var xs []string
	for _, p := range parts {
		po, _ := jsonx.AsObject(p)
		if po == nil || po.Val("type") != "text" {
			continue
		}
		if s, ok := po.Val("text").(string); ok && strings.TrimSpace(s) != "" {
			xs = append(xs, s)
		}
	}
	return strings.TrimSpace(xmas.Strip(strings.Join(xs, "\n")))
}

func (h *serverBotHost) RecentTranscript(ctx context.Context, threadID string, limit int) string {
	h.s.openDB()
	db := h.s.DB()
	if db == nil || limit <= 0 {
		return ""
	}
	rows, err := db.QueryContext(ctx, `
		SELECT "message", "metadata" FROM "chat_messages"
		WHERE "thread_id" = ?
		ORDER BY rowid DESC LIMIT ?`, threadID, limit)
	if err != nil {
		return ""
	}
	defer rows.Close()
	var lines []string
	for rows.Next() {
		var msgRaw, mdRaw sql.NullString
		if rows.Scan(&msgRaw, &mdRaw) != nil {
			continue
		}
		mv, err := jsonx.Parse([]byte(msgRaw.String))
		mo, _ := jsonx.AsObject(mv)
		if err != nil || mo == nil {
			continue
		}
		text := extractTextParts(mo)
		if text == "" {
			continue
		}
		if len(text) > 300 {
			text = text[:300] + "…"
		}
		role, _ := mo.Val("role").(string)
		speaker := "User"
		if role == "assistant" {
			speaker = "Alma (@alma)"
			if mdRaw.Valid && mdRaw.String != "" {
				if v, err := jsonx.Parse([]byte(mdRaw.String)); err == nil {
					if md, ok := jsonx.AsObject(v); ok && md != nil {
						if jsonx.Truthy(md.Val("personalDuplicateOf")) {
							continue
						}
						if ba, ok := jsonx.AsObject(md.Val("botAuthor")); ok && ba != nil {
							n, _ := ba.Val("name").(string)
							sl, _ := ba.Val("slug").(string)
							if n != "" {
								speaker = n
								if sl != "" {
									speaker += " (@" + sl + ")"
								}
							}
						}
					}
				}
			}
		}
		lines = append(lines, fmt.Sprintf("[%s]: %s", speaker, text))
	}
	// Reverse to chronological order.
	for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
		lines[i], lines[j] = lines[j], lines[i]
	}
	return strings.Join(lines, "\n")
}

func (h *serverBotHost) RoomLog(ctx context.Context, threadID string, limit int) []bots.RoomLine {
	h.s.openDB()
	db := h.s.DB()
	if db == nil || limit <= 0 {
		return nil
	}
	rows, err := db.QueryContext(ctx, `
		SELECT rowid, "id", "message", "metadata", "created_at" FROM "chat_messages"
		WHERE "thread_id" = ?
		ORDER BY rowid DESC LIMIT ?`, threadID, limit)
	if err != nil {
		return nil
	}
	defer rows.Close()
	var out []bots.RoomLine
	authors := map[string]bots.RoomLine{} // by message id, the left-out ones too
	for rows.Next() {
		var seq int64
		var id string
		var msgRaw, mdRaw, createdRaw sql.NullString
		if rows.Scan(&seq, &id, &msgRaw, &mdRaw, &createdRaw) != nil {
			continue
		}
		mv, err := jsonx.Parse([]byte(msgRaw.String))
		mo, _ := jsonx.AsObject(mv)
		if err != nil || mo == nil {
			continue
		}
		md := roomRowMeta(mdRaw)
		line := roomAuthor(mo, md)
		authors[id] = line
		text := extractTextParts(mo)
		var files []any
		parts, _ := mo.Val("parts").([]any)
		for _, p := range parts {
			part, ok := jsonx.AsObject(p)
			if !ok || part.Val("type") != "file" {
				continue
			}
			if url, _ := part.Val("url").(string); url != "" {
				files = append(files, part)
			}
		}
		if text == "" && len(files) > 0 {
			text = "[attachment]"
		}
		if line.Kind == "" || text == "" || personal.IsQuietRunReply(text) || jsonx.Truthy(md.Val("personalDuplicateOf")) {
			continue
		}
		line.ID, line.Text, line.FileParts, line.Seq = id, text, files, seq
		if createdRaw.Valid {
			if t, err := time.Parse(time.RFC3339Nano, createdRaw.String); err == nil {
				line.At = t
			}
		}
		for _, q := range threadshttp.QuotesOf(md) {
			line.Quotes = append(line.Quotes, bots.RoomQuote{ID: q.MessageID, Text: q.Text, Note: q.Note, Kind: map[string]string{"user": "human"}[q.Role]})
		}
		out = append(out, line)
	}
	rows.Close() // the authors' lookup may need this connection
	slices.Reverse(out)
	h.roomQuoteAuthors(ctx, db, threadID, out, authors)
	return out
}

// roomQuoteAuthors names who wrote each quoted message: from the messages
// just read (known), else from the room's older ones.
func (h *serverBotHost) roomQuoteAuthors(ctx context.Context, db *sql.DB, threadID string, lines []bots.RoomLine, known map[string]bots.RoomLine) {
	for i := range lines {
		for j := range lines[i].Quotes {
			q := &lines[i].Quotes[j]
			if q.Kind != "" { // the owner's own message
				continue
			}
			by, ok := known[q.ID]
			if !ok {
				by, ok = known[threadID+"--"+q.ID]
			}
			if !ok {
				var msgRaw, mdRaw sql.NullString
				if db.QueryRowContext(ctx, `
					SELECT "message", "metadata" FROM "chat_messages"
					WHERE "id" IN (?, ?) AND "thread_id" = ?`, q.ID, threadID+"--"+q.ID, threadID).Scan(&msgRaw, &mdRaw) == nil {
					if v, err := jsonx.Parse([]byte(msgRaw.String)); err == nil {
						if mo, ok := jsonx.AsObject(v); ok {
							by = roomAuthor(mo, roomRowMeta(mdRaw))
						}
					}
				}
				known[q.ID] = by // a message that is gone is looked for once
			}
			q.Kind, q.BotID, q.Name, q.Slug = by.Kind, by.BotID, by.Name, by.Slug
		}
	}
}

// roomRowMeta is a message row's metadata column, never nil.
func roomRowMeta(raw sql.NullString) *jsonx.Object {
	if raw.Valid && raw.String != "" {
		if v, err := jsonx.Parse([]byte(raw.String)); err == nil {
			if md, ok := jsonx.AsObject(v); ok {
				return md
			}
		}
	}
	return jsonx.NewObject()
}

// roomAuthor is who wrote a room's message: the Kind, BotID, Name and Slug
// of its RoomLine, Kind "" for a role a room does not show.
func roomAuthor(msg, md *jsonx.Object) bots.RoomLine {
	switch msg.Val("role") {
	case "user":
		return bots.RoomLine{Kind: "human"}
	case "assistant":
	default:
		return bots.RoomLine{}
	}
	if md.Val("source") == "room-system" {
		return bots.RoomLine{Kind: "system"}
	}
	line := bots.RoomLine{Kind: "bot"}
	if ba, ok := jsonx.AsObject(md.Val("botAuthor")); ok {
		line.BotID, _ = ba.Val("botId").(string)
		line.Name, _ = ba.Val("name").(string)
		line.Slug, _ = ba.Val("slug").(string)
	}
	if line.BotID == "" {
		line.BotID, line.Name, line.Slug = bots.DefaultBotID, "Alma", "alma"
	}
	return line
}

// RoomLanes is each member's hidden lane thread in a room.
func (h *serverBotHost) RoomLanes(ctx context.Context, roomThreadID string) map[string]string {
	h.s.openDB()
	db := h.s.DB()
	out := map[string]string{}
	if db == nil || roomThreadID == "" {
		return out
	}
	rows, err := db.QueryContext(ctx, `
		SELECT "id", json_extract("metadata", '$.botLane.botId') FROM "chat_threads"
		WHERE json_valid("metadata") AND json_extract("metadata", '$.botLane.roomThreadId') = ?
		ORDER BY "created_at" ASC`, roomThreadID)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var bot sql.NullString
		if rows.Scan(&id, &bot) == nil && bot.String != "" {
			out[bot.String] = id // the newest lane wins
		}
	}
	return out
}

// CreateRoomLane makes a member's hidden lane thread: a teamChannel thread
// (no list, no sidebar, no auto-title) marked botLane.
func (h *serverBotHost) CreateRoomLane(ctx context.Context, roomThreadID, botID, title, model string) (string, error) {
	meta := jsonx.NewObject()
	meta.Set("teamChannel", true)
	lane := jsonx.NewObject()
	lane.Set("botId", botID)
	lane.Set("roomThreadId", roomThreadID)
	meta.Set("botLane", lane)
	h.s.openDB()
	if db := h.s.DB(); db != nil {
		var ws sql.NullString
		if db.QueryRowContext(ctx, `SELECT "workspace_id" FROM "chat_threads" WHERE "id" = ?`, roomThreadID).Scan(&ws) == nil && ws.String != "" {
			meta.Set("projectId", ws.String)
		}
	}
	return h.s.createThreadForBots(ctx, title, model, meta)
}

func (h *serverBotHost) ThreadMessageCount(ctx context.Context, threadID string) int {
	h.s.openDB()
	db := h.s.DB()
	if db == nil {
		return 0
	}
	var n int
	_ = db.QueryRowContext(ctx, `SELECT COUNT(*) FROM "chat_messages" WHERE "thread_id" = ?`, threadID).Scan(&n)
	return n
}

// NotifyRoomReply tells the owner's phones a bot replied in a room (its
// lane's own turn end is kept quiet).
func (h *serverBotHost) NotifyRoomReply(ctx context.Context, roomThreadID, messageID string) {
	h.s.replyNotify(roomThreadID, messageID, "")
}

func (h *serverBotHost) RepeatOf(ctx context.Context, threadID, messageID string) string {
	path, ok := h.s.personalActivePath(ctx, threadID)
	if !ok {
		return ""
	}
	dup, _ := cronops.RepeatedReply(path, messageID)
	return dup
}

func (h *serverBotHost) HideMessage(ctx context.Context, messageID, reason string) {
	if h.ths != nil {
		_ = h.ths.NoticeHideRepeat(ctx, messageID, reason)
	}
}

func (h *serverBotHost) SmallText(ctx context.Context, system, prompt, model string) string {
	text, ok, _ := genSmallText(ctx, h.gen, h.s.DB, system, prompt, model, "[Bots] router model failed")
	if !ok {
		return ""
	}
	return text
}

func (h *serverBotHost) CostOf(ctx context.Context, model string, usage map[string]any) float64 {
	if len(usage) == 0 || model == "" {
		return 0
	}
	u := jsonx.NewObject()
	for k, v := range usage {
		u.Set(k, v)
	}
	if cost, ok := h.s.costOfGo(ctx, model, u); ok {
		return cost
	}
	return 0
}

func (h *serverBotHost) Broadcast(ctx context.Context, typ string, data any) {
	if h.s.Threads != nil {
		_ = h.s.Threads.Broadcast(ctx, typ, data, nil)
	}
}

func (h *serverBotHost) DispatchTask(ctx context.Context, in bots.DispatchGoalTaskInput) (*bots.DispatchedRunInfo, error) {
	a := h.s.ensurePersonalAgentForBots()
	if a == nil {
		return nil, fmt.Errorf("personal agent unavailable")
	}
	run, err := a.Dispatch(ctx, personal.DispatchInput{
		Title:          in.Title,
		Task:           in.Task,
		Model:          in.Model,
		SourceThreadID: in.SourceThreadID,
		BotID:          in.BotID,
		RoomThreadID:   in.RoomThreadID,
		GoalTaskID:     in.GoalTaskID,
		Note:           "Goal Blackboard task dispatched from a collaborative Bot Room.",
	})
	if err != nil {
		return nil, err
	}
	id, _ := run.Val("id").(string)
	tid, _ := run.Val("threadId").(string)
	st, _ := run.Val("status").(string)
	var raw any
	_ = json.Unmarshal(jsonx.Marshal(run), &raw)
	return &bots.DispatchedRunInfo{ID: id, ThreadID: tid, Status: st, Raw: raw}, nil
}

// onTeamChannelMemberSubmit routes a Team channel member's post to any joined
// persistent bots (e.g. `@designer` or `always` mode memberships).
func (s *Server) onTeamChannelMemberSubmit(ctx context.Context, threadID, authorName, text string) {
	if s.Bots == nil || threadID == "" || strings.TrimSpace(text) == "" {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	s.Bots.HandleTeamChannelPost(ctx, bots.TeamChannelPostOpts{
		ThreadID:   threadID,
		Text:       text,
		AuthorName: authorName,
	})
}

// boundChannel is the bridges' chanbind.Resolver: the enabled bot a chat
// belongs to, its DM thread (made if the bot has none yet) and the model
// that thread runs on.
func (s *Server) boundChannel(ctx context.Context, platform, chatID string) (chanbind.Binding, bool) {
	if s.Bots == nil || platform == "" || chatID == "" {
		return chanbind.Binding{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	bot, err := s.Bots.Registry.BoundBot(ctx, platform, chatID)
	if err != nil {
		log.Printf("[chanbind] %s %s: %v", platform, chatID, err)
	}
	if bot == nil {
		return chanbind.Binding{}, false
	}
	tid, err := s.ensureBotDMThread(ctx, bot)
	if err != nil || tid == "" {
		log.Printf("[chanbind] %s %s → %s: no DM thread: %v", platform, chatID, bot.Slug, err)
		return chanbind.Binding{}, false
	}
	b := chanbind.Binding{BotID: bot.ID, BotName: bot.Name, ThreadID: tid}
	if bot.Model != nil && *bot.Model != "" {
		b.Model = *bot.Model
	} else if db := s.DB(); db != nil {
		var m sql.NullString
		if db.QueryRowContext(ctx, `SELECT model FROM chat_threads WHERE id = ?`, tid).Scan(&m) == nil && m.Valid {
			b.Model = m.String
		}
	}
	return b, true
}

// resolveExternalGroupBot checks whether any custom bot joined to an external
// group chat (Telegram / Discord / Feishu / Lark / Weixin) should answer `text`.
func (s *Server) resolveExternalGroupBot(ctx context.Context, platform, chatID, text string) (botID, model, badge string, ok bool) {
	if s.Bots == nil || platform == "" || chatID == "" || strings.TrimSpace(text) == "" {
		return "", "", "", false
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	matched := s.Bots.Registry.ResolveExternalGroupBots(ctx, platform, chatID, text, "", 1)
	if len(matched) == 0 {
		return "", "", "", false
	}
	b := matched[0]
	if b.Model != nil {
		model = *b.Model
	}
	if !b.IsDefault {
		if av := bots.ExternalAvatar(b.Avatar); av != "" {
			badge = "[" + av + " " + b.Name + "]"
		} else {
			badge = "[" + b.Name + "]"
		}
	}
	return b.ID, model, badge, true
}

// memoryThreadBot is memories.Service.ThreadBot: the (non-default) bot a
// thread speaks for and its memory folder; "" for the default Alma agent.
func (s *Server) memoryThreadBot(ctx context.Context, threadID string) (string, string) {
	if s.Bots == nil || threadID == "" {
		return "", ""
	}
	b, _ := s.resolveTurnBot(ctx, threadID, "", "")
	if b == nil || b.IsDefault {
		return "", ""
	}
	return b.ID, s.Bots.Registry.MemoryDir(b)
}

// searchBotChats is the chat half of GET /api/bots/:id/memory/search: the
// messages of the bot's own chats (threadshttp.SearchMessages scoped to
// the bot), best match first. The default bot's chats are all of them.
func (s *Server) searchBotChats(ctx context.Context, bot *bots.BotProfile, q string, limit int) []bots.MemoryHit {
	db := s.DB()
	if db == nil || bot == nil {
		return nil
	}
	o := threadshttp.MessageSearchOpts{Limit: limit}
	if !bot.IsDefault {
		o.BotID = bot.ID
	}
	res, err := threadshttp.SearchMessages(ctx, db, q, o)
	if err != nil {
		log.Printf("[bots] chat search for %s: %v", bot.ID, err)
		return nil
	}
	out := make([]bots.MemoryHit, 0, len(res.Results))
	for _, h := range res.Results {
		out = append(out, bots.MemoryHit{
			Source: "chat", Text: h.Snippet, Score: h.Score,
			ThreadID: h.ThreadID, ThreadTitle: h.ThreadTitle, MessageID: h.MessageID,
			Author: h.Author, Timestamp: h.Timestamp,
		})
	}
	return out
}

// searchBotMemories is the semantic half of GET /api/bots/:id/memory/search.
func (s *Server) searchBotMemories(ctx context.Context, bot *bots.BotProfile, q string, limit int) []bots.MemoryHit {
	if s.memories == nil || bot == nil {
		return nil
	}
	id := bot.ID
	if bot.IsDefault {
		id = ""
	}
	hits, ok := s.memories.SearchAgent(ctx, id, q, limit)
	if !ok {
		return nil
	}
	out := make([]bots.MemoryHit, 0, len(hits))
	for _, h := range hits {
		out = append(out, bots.MemoryHit{Source: "memory", ID: h.ID, Content: h.Content, Score: h.Score})
	}
	return out
}

// qualifyBotModel is model as "providerId:modelId". The desktop bot editor
// saved a model's bare id, so an Ollama tag "deepseek-v4.1-flash:1214"
// went out as provider "deepseek-v4.1-flash", model "1214", and every room
// turn of that bot failed "Provider not found or disabled" (Discord: Pin).
// A model whose prefix is no provider is looked up by its whole id among
// the enabled providers' models (one with a real key first); unknown, it
// stays as it was.
func qualifyBotModel(ctx context.Context, db *sql.DB, model string) string {
	pid, _, ok := strings.Cut(model, ":")
	if ok && pid != "" {
		var one int
		if err := db.QueryRowContext(ctx, `SELECT 1 FROM providers WHERE id = ?`, pid).Scan(&one); err != sql.ErrNoRows {
			return model
		}
	}
	var id string
	err := db.QueryRowContext(ctx, `SELECT id FROM providers
		WHERE enabled = 1 AND (models LIKE ? OR available_models LIKE ?)
		ORDER BY (api_key != '' AND api_key != 'dummy') DESC LIMIT 1`,
		`%"`+model+`"%`, `%"`+model+`"%`).Scan(&id)
	if err != nil || id == "" {
		return model
	}
	log.Printf("[Bots] model %q has no provider; running it as %s:%s", model, id, model)
	return id + ":" + model
}
