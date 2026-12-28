package server

// #382: chats that a plugin carries in (internal/pluginchannels). This file
// gives that service its conversations, its turns and the way back to Node.

import (
	"cmp"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"time"

	"github.com/yetone/alma/server-go/internal/bots"
	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/cloudstt"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nooutput"
	"github.com/yetone/alma/server-go/internal/pluginchannels"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/speechcfg"
	"github.com/yetone/alma/server-go/internal/threadshttp"
)

const (
	pluginTurnCap  = time.Hour // one turn, and the wait for one before it
	pluginTurnPoll = 300 * time.Millisecond
)

func (s *Server) newPluginChannels() *pluginchannels.Service {
	return pluginchannels.New(pluginchannels.Config{
		DB:         s.DB,
		Settings:   s.Settings.Stored,
		BotID:      s.pluginChatBotID,
		NewThread:  s.pluginChatThread,
		Run:        s.pluginChatTurn,
		Transcribe: s.pluginChatHear,
		Send:       s.pluginChatSend,
		NewID:      rand.Text,
		Logf:       log.Printf,
	})
}

// pluginChatPush sends something of Alma's own to an allowed chat of a
// plugin's channel (#512): `alma send`, a routine's report.
func (s *Server) pluginChatPush(ctx context.Context, channel, chat, text string, files []pluginchannels.File) error {
	if s.PluginChats == nil {
		return errors.New("Channels of plugins are not available here")
	}
	return s.PluginChats.Push(ctx, channel, chat, text, files)
}

func (s *Server) registerPluginChannels(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/plugin-channels", g22IdleGroup, false, func(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
		if s.PluginChats == nil {
			return httpx.ErrDefer
		}
		httpx.JSON(w, r, http.StatusOK, s.PluginChats.Status(r.Context()))
		return nil
	})
}

// pluginRT asks Node's plugin host (electron/server.ts,
// /__alma_go/pluginchannel-rt).
func (s *Server) pluginRT(ctx context.Context, ask map[string]any, out any) error {
	body, err := json.Marshal(ask)
	if err != nil {
		return err
	}
	data, err := s.Bridge.PluginChannel(ctx, body)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// pluginChatSend has the plugin send one message.
func (s *Server) pluginChatSend(ctx context.Context, o pluginchannels.Outgoing) error {
	files := make([]map[string]any, len(o.Files))
	for i, f := range o.Files {
		files[i] = map[string]any{"kind": f.Kind, "name": f.Name, "mime": f.Mime, "size": f.Size, "path": f.Path}
	}
	var out struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := s.pluginRT(ctx, map[string]any{"channel": o.Channel, "account": o.Account, "chatId": o.ChatID,
		"kind": o.Kind, "text": o.Text, "replyTo": o.ReplyTo, "attachments": files}, &out); err != nil {
		return err
	}
	if !out.OK {
		return fmt.Errorf("the plugin could not send: %.200s", out.Error)
	}
	return nil
}

// pluginChatHear is what is said in a voice message: by the cloud speech
// provider that is picked, else by the local model, when it is downloaded
// (whisper.cpp lives in Node's process).
func (s *Server) pluginChatHear(ctx context.Context, path string) (string, error) {
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return "", err
	}
	cloud, failed := speechcfg.CloudSTT(st) != "", error(nil)
	if cloud {
		out, err := (&cloudstt.Service{DB: s.DB, Resolve: s.systemProxy}).TranscribeFile(ctx, path)
		switch {
		case errors.Is(err, cloudstt.ErrDefer): // Node runs this provider
		case err == nil && out != nil && out.Text != "":
			return out.Text, nil
		default:
			cloud, failed = false, err
		}
	}
	if !cloud {
		model := "base"
		if w, ok := jsonx.AsObject(settingsVal(st, "whisper")); ok && jsonx.Truthy(w.Val("model")) {
			model = jsonx.ToString(w.Val("model"))
		}
		if _, err := os.Stat(filepath.Join(s.cfg.DataDir, "whisper_models", "ggml-"+model+".bin")); err != nil {
			return "", errors.Join(failed, errors.New("no speech provider is picked and no local speech model is downloaded"))
		}
	}
	var out struct {
		Text  string `json:"text"`
		Error string `json:"error"`
	}
	if err := s.pluginRT(ctx, map[string]any{"op": "transcribe", "path": path, "skipCloud": !cloud}, &out); err != nil {
		return "", errors.Join(failed, err)
	}
	if out.Error != "" {
		return "", errors.Join(failed, errors.New(out.Error))
	}
	return out.Text, nil
}

func settingsVal(st *jsonx.Object, key string) any {
	if st == nil {
		return nil
	}
	return st.Val(key)
}

// pluginChatBot is the bot that answers in a chat.
func (s *Server) pluginChatBot(ctx context.Context, c pluginchannels.Chat) (*bots.BotProfile, error) {
	if s.Bots == nil {
		return nil, errors.New("bots are not ready")
	}
	if c.Bot == "" {
		return s.Bots.Registry.GetDefaultBot(ctx)
	}
	b, err := s.Bots.Registry.GetBot(ctx, c.Bot)
	switch {
	case err != nil:
		return nil, err
	case b == nil:
		return nil, errors.New("this chat's bot no longer exists: pick another one")
	case !b.Enabled:
		return nil, fmt.Errorf("this chat's bot %q is switched off", b.Name)
	}
	return b, nil
}

func (s *Server) pluginChatBotID(ctx context.Context, c pluginchannels.Chat) (string, error) {
	bot, err := s.pluginChatBot(ctx, c)
	if err != nil || bot == nil {
		return "", err
	}
	return bot.ID, nil
}

// pluginChatOwn makes the conversation the bot's: its persona, memory and
// workspace are looked up by the thread, not by the turn (#562).
func (s *Server) pluginChatOwn(ctx context.Context, db *sql.DB, threadID, botID string) error {
	var owner sql.NullString
	if err := db.QueryRowContext(ctx, `SELECT CASE WHEN json_valid(metadata) THEN json_extract(metadata, '$.botChat.botId') END FROM chat_threads WHERE id = ?`, threadID).Scan(&owner); err != nil {
		return err
	}
	if owner.String == botID {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	own, meta, upd := jsonx.NewObject(), jsonx.NewObject(), jsonx.NewObject()
	own.Set("botId", botID)
	meta.Set("botChat", own)
	upd.Set("metadata", meta)
	if _, err := threadshttp.UpdateThread(tx, threadID, upd, true); err != nil {
		return err
	}
	return tx.Commit()
}

// pluginChatThread makes a chat's conversation. One with other people in it is
// isolated (no persona file, profile, memories or crew in its prompt) and
// incognito (nothing it says becomes a memory), or it is not made at all.
func (s *Server) pluginChatThread(ctx context.Context, t pluginchannels.Turn) (string, error) {
	db := s.DB()
	if db == nil {
		return "", errors.New("no database")
	}
	bot, err := s.pluginChatBot(ctx, t.Chat)
	if err != nil {
		return "", err
	}
	var model, workspace any
	if bot != nil && bot.Model != nil && *bot.Model != "" {
		model = qualifyBotModel(ctx, db, *bot.Model)
	}
	if bot != nil && !t.Chat.Guest() && bot.WorkspaceID != nil && *bot.WorkspaceID != "" {
		workspace = *bot.WorkspaceID
	}
	id, err := chanops.CreateThread(ctx, db, chanops.Cut16Lossy(t.ChannelName+" · "+t.Chat.Name, 80), model, workspace, nil)
	if err != nil || !t.Chat.Guest() {
		return id, err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `UPDATE "chat_threads" SET "is_incognito" = 1 WHERE "id" = ?`, id); err != nil {
		return "", err
	}
	meta, upd := jsonx.NewObject(), jsonx.NewObject()
	meta.Set("isolated", true)
	upd.Set("metadata", meta)
	if _, err := threadshttp.UpdateThread(tx, id, upd, true); err != nil {
		return "", err
	}
	return id, tx.Commit()
}

// pluginChatTurn runs one turn and returns its answer (an empty one for a bot
// that has nothing to say).
func (s *Server) pluginChatTurn(ctx context.Context, threadID string, t pluginchannels.Turn) (answer pluginchannels.Answer, err error) {
	if err := s.goReady(ctx); err != nil {
		return answer, err
	}
	db := s.DB()
	if db == nil || s.Threads == nil || !s.Threads.Controls() {
		return answer, errors.New("the server cannot run turns yet")
	}
	if t.Chat.Guest() && !threadIsolated(ctx, db, threadID) {
		return answer, errors.New("this chat's conversation is no longer isolated: send /new there")
	}
	bot, err := s.pluginChatBot(ctx, t.Chat)
	if err != nil {
		return answer, err
	}
	if bot != nil && !t.Chat.Guest() {
		if err := s.pluginChatOwn(ctx, db, threadID, bot.ID); err != nil {
			return answer, err
		}
	}
	model, standIn, err := s.pluginChatModel(ctx, db, threadID, bot, t.Chat.Tools)
	if err != nil {
		return answer, err
	}
	frame, err := s.pluginChatFrame(threadID, model, standIn, bot, t)
	if err != nil {
		return answer, err
	}
	before := ""
	for start := time.Now(); ; {
		if before, _, err = lastAnswer(ctx, db, threadID); err != nil {
			return answer, err
		}
		_, sent, busy := s.Threads.StartTurn(threadID, frame)
		if sent {
			break
		}
		if !busy {
			return answer, errors.New("the turn could not be started")
		}
		// The owner is writing in this conversation on their own screen.
		if time.Since(start) > pluginTurnCap {
			return answer, errors.New("the conversation stayed busy")
		}
		if err := pause(ctx, pluginTurnPoll); err != nil {
			return answer, err
		}
	}
	for start := time.Now(); ; {
		if err := pause(ctx, pluginTurnPoll); err != nil {
			return answer, err
		}
		if !s.Threads.Busy(threadID) {
			break
		}
		if time.Since(start) > pluginTurnCap {
			return answer, errors.New("the turn took over an hour")
		}
	}
	id, parts, err := lastAnswer(ctx, db, threadID)
	if err != nil {
		return answer, err
	}
	if id == "" || id == before {
		return answer, errors.New("the turn ended without an answer; open the conversation in Alma to see why")
	}
	if text := pluginchannels.AnswerText(parts); !nooutput.IsSentinel(text) {
		answer.Text = text
	}
	answer.Files, answer.Done = pluginchannels.AnswerFiles(parts, filepath.Join(s.cfg.DataDir, "gallery_cache"))
	return answer, nil
}

func pause(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}

func lastAnswer(ctx context.Context, db *sql.DB, threadID string) (id string, parts []any, err error) {
	m, err := chanops.LastAssistant(ctx, db, threadID)
	if err != nil || m == nil {
		return "", nil, err
	}
	id, _ = m.Val("id").(string)
	parts, _ = m.Val("parts").([]any)
	return id, parts, nil
}

// pluginChatModel is the bot's model, else the default one. An agent (ACP)
// brings tools of its own that Alma cannot take away, so a chat without tools
// never runs on one.
func (s *Server) pluginChatModel(ctx context.Context, db *sql.DB, threadID string, bot *bots.BotProfile, tools bool) (model string, standIn bool, err error) {
	row, ok := readThreadSendRow(ctx, db, threadID)
	if !ok || row == nil {
		return "", false, errors.New("the conversation is gone: send /new in the chat")
	}
	var tries []string
	if bot != nil && bot.Model != nil && *bot.Model != "" {
		tries = append(tries, qualifyBotModel(ctx, db, *bot.Model))
	}
	if st, err := s.Settings.Stored(ctx); err == nil && st != nil {
		if chat, ok := jsonx.AsObject(st.Val("chat")); ok {
			if def, _ := chat.Val("defaultModel").(string); def != "" {
				tries = append(tries, def)
			}
		}
	}
	if len(tries) == 0 {
		tries = append(tries, "")
	}
	agent := ""
	for _, preferred := range tries {
		model, standIn, why := s.automatedTurnPick(ctx, db, threadID, "PluginChannel", preferred, row.model)
		switch {
		case why != "":
			return "", false, errors.New("no model could be picked: " + why)
		case model == "":
		case !tools && turnModelIsACP(ctx, db, model):
			agent = model
		default:
			return model, standIn, nil
		}
	}
	if agent != "" {
		return "", false, fmt.Errorf("%s is an agent with tools of its own: give this chat's bot another model, or allow tools here", agent)
	}
	return "", false, errors.New("no model is set up")
}

func (s *Server) pluginChatFrame(threadID, model string, standIn bool, bot *bots.BotProfile, t pluginchannels.Turn) ([]byte, error) {
	var parts []any
	if t.Text != "" {
		part := jsonx.NewObject()
		part.Set("type", "text")
		part.Set("text", t.Text)
		parts = append(parts, part)
	}
	for _, f := range t.Files {
		data, err := os.ReadFile(f.Path)
		if err != nil {
			return nil, fmt.Errorf("a received file is gone: %w", err)
		}
		mime := cmp.Or(f.Mime, "application/octet-stream")
		part := jsonx.NewObject()
		part.Set("type", "file")
		part.Set("url", "data:"+mime+";base64,"+base64.StdEncoding.EncodeToString(data))
		part.Set("mediaType", mime)
		if f.Name != "" {
			part.Set("filename", f.Name)
		}
		parts = append(parts, part)
	}
	user := jsonx.NewObject()
	user.Set("role", "user")
	user.Set("parts", parts)
	meta := jsonx.NewObject()
	meta.Set("source", pluginchannels.Source)
	data := jsonx.NewObject()
	data.Set("threadId", threadID)
	data.Set("model", model)
	setStandIn(data, standIn)
	data.Set("userMessage", user)
	data.Set("source", pluginchannels.Source)
	data.Set("userMessageMetadata", meta)
	name, soul := "", ""
	if bot != nil {
		if bot.ReasoningEffort != nil && *bot.ReasoningEffort != "" {
			data.Set("reasoningEffort", *bot.ReasoningEffort)
		}
		if t.Chat.Guest() {
			name, soul = bot.Name, s.Bots.Registry.ReadSoul(bot)
		} else {
			data.Set("botId", bot.ID)
		}
	}
	if !t.Chat.Tools {
		data.Set("noTools", true)
	}
	data.Set("ephemeralContext", pluginchannels.Guide(t, name, soul))
	frame := jsonx.NewObject()
	frame.Set("type", "generate_response")
	frame.Set("data", data)
	return jsonx.Marshal(frame), nil
}
