// Package chatsend is the Go port of the generic chat send routes in
// electron/server.ts (B93):
//
//	POST /api/chat/:chatId/send-photo
//	POST /api/chat/:chatId/send-document
//	POST /api/chat/:chatId/send-video
//	POST /api/chat/:chatId/send-voice
//	POST /api/chat/:chatId/send-audio   (Telegram only)
//	POST /api/chat/:chatId/send-text    ({text, platform?}: the text as is)
//
// Go owns the route: the body checks, the platform a chat id belongs to
// (detectPlatformForChatId's channel_mappings lookup),
// the JS Number() parse of a Telegram chat id, and the answer's shape.
// A WeChat chat id is the user id; Node's logged-in WeChat bot sends it.
//
// The bots are Node's: their connections, the Telegram bot's topic and group
// history, discord.js and the Feishu/Lark SDK clients. One narrow op,
// POST /__alma_go/chat-send (electron/go-chat-send-bridge.ts), hands Node a
// decided send — {platform, kind, chatId, filePath, caption} — and Node
// answers whether that platform's bot is running and, if it is, what the
// send returned or threw.
package chatsend

import (
	"context"
	"database/sql"
	"log"
	"math"
	"net/http"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/pluginchannels"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "chat-send"

// Send is the Node op: it returns Node's answer object, one of
// {inactive:true}, {sent:true, messageId?} or {failed:true, message?}.
type Send func(ctx context.Context, req *jsonx.Object) (*jsonx.Object, error)

// Service serves the routes.
type Service struct {
	DB func() *sql.DB
	// Send is nil when there is no Node bridge: every request is Node's.
	Send Send
	// NodeUp reports whether Node is running; a send is never started
	// without it (nothing reached a bot yet, so Node may answer instead).
	NodeUp func() bool
	// Weixin sends to WeChat when its bot runs in Go (G13b): Send's
	// answer, or ok false to leave the send to Node. nil: Node's.
	Weixin func(ctx context.Context, req *jsonx.Object) (out *jsonx.Object, ok bool)
	// Feishu sends to Feishu / Lark when the bot runs in Go (G21a), the
	// same way. nil: Node's.
	Feishu func(ctx context.Context, req *jsonx.Object, platform string) (out *jsonx.Object, ok bool)
	// Discord sends to Discord when the bot runs in Go (G21b), the same
	// way. nil: Node's.
	Discord func(ctx context.Context, req *jsonx.Object) (out *jsonx.Object, ok bool)
	// Telegram sends with the bot Go owns outright (G40), the same way.
	// nil: Node's.
	Telegram func(ctx context.Context, req *jsonx.Object) (out *jsonx.Object, ok bool)
	// Dingtalk sends to DingTalk (yetone/alma-releases#960): the robot is
	// Go's alone, so its answer is final.
	Dingtalk func(ctx context.Context, req *jsonx.Object) (out *jsonx.Object, ok bool)
	// Plugin sends to an allowed chat of a plugin's channel (#512,
	// pluginchannels.Service.Push).
	Plugin func(ctx context.Context, channel, chat, text string, files []pluginchannels.File) error
}

// kinds are the routes.
var kinds = []struct {
	name, kind string
}{
	{"send-photo", "photo"},
	{"send-document", "document"},
	{"send-video", "video"},
	{"send-voice", "voice"},
}

var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// Register adds the routes.
func (s *Service) Register(r *router.Registry) {
	for _, k := range kinds {
		k := k
		r.Handle(http.MethodPost, "/api/chat/:chatId/"+k.name, Group, true, func(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
			return s.platformSend(w, r, raw, over, k.kind)
		})
	}
	r.Handle(http.MethodPost, "/api/chat/:chatId/send-audio", Group, true, s.audio)
	r.Handle(http.MethodPost, "/api/chat/:chatId/send-text", Group, true, s.text)
}

// platforms are the ones a send-text may name.
var platforms = map[string]bool{"telegram": true, "discord": true, "feishu": true, "lark": true, "weixin": true, "dingtalk": true}

// POST /api/chat/:chatId/send-text: {text, platform?} sends the text as it
// is (no model, no file; newlines kept) — `alma send text`. A WeChat chat
// was reachable by file only, so a plain notice went through a one-off
// cron job and the model rewrote it (Discord: smithereens). platform names
// the channel; left out, the chat's mapping decides, and a WeChat user id
// (…@im.wechat) that has none is still WeChat's, not Telegram's.
func (s *Service) text(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	in, ok := body(r, raw, over)
	if ok {
		if channel, chat, is := pluginChat(r, in); is {
			return s.plugin(w, r, in, channel, chat, "text")
		}
	}
	if !ok || s.Send == nil || s.DB == nil {
		return httpx.ErrDefer
	}
	text, _ := in.Val("text").(string)
	if strings.TrimSpace(text) == "" {
		httpx.Error(w, r, http.StatusBadRequest, "text required")
		return nil
	}
	rawChat := router.Param(r, "chatId")
	platform, _ := in.Val("platform").(string)
	platform = strings.ToLower(strings.TrimSpace(platform))
	if platform == "wechat" {
		platform = "weixin"
	}
	if platform != "" && !platforms[platform] {
		httpx.Error(w, r, http.StatusBadRequest, "Unknown platform: use telegram, discord, feishu, lark, weixin, dingtalk or a plugin's channel (plugin:<plugin>:<channel>)")
		return nil
	}
	if platform == "" {
		db := s.DB()
		if db == nil {
			return httpx.ErrDefer
		}
		platform = Platform(r.Context(), db, rawChat)
		if platform == "telegram" && strings.HasSuffix(rawChat, "@im.wechat") {
			platform = "weixin"
		}
	}
	req := jsonx.NewObject()
	req.Set("platform", platform)
	req.Set("kind", "text")
	if platform == "telegram" {
		n, ok, deferIt := telegramChat(rawChat)
		if deferIt || !ok {
			httpx.Error(w, r, http.StatusBadRequest, "Invalid chatId")
			return nil
		}
		req.Set("chatId", n)
	} else {
		req.Set("chatId", rawChat)
	}
	req.Set("text", text)
	return s.send(w, r, platform, req)
}

// body is express.json's req.body: {} for an empty request, the object
// for a JSON object; anything else is Node's (ok=false).
func body(r *http.Request, raw []byte, over bool) (*jsonx.Object, bool) {
	if len(raw) == 0 && !over && r.Header.Get("Content-Encoding") == "" {
		return jsonx.NewObject(), true
	}
	o, ok := httpx.JSONBody(r, raw, over)
	if !ok || loneSurrogate.Match(raw) {
		return nil, false
	}
	return o, true
}

// platformSQL is detectPlatformForChatId's statement.
const platformSQL = `SELECT platform FROM channel_mappings WHERE external_chat_id = ? AND is_active = 1 LIMIT 1`

// Platform is detectPlatformForChatId: the active mapping's platform when
// it is discord, feishu, lark, weixin or dingtalk; else weixin for a WeChat
// user id (…@im.wechat), dingtalk for a DingTalk group (cid…), else
// telegram (a lookup error included, as Node swallows it).
func Platform(ctx context.Context, db *sql.DB, chatID string) string {
	var v any
	if err := db.QueryRowContext(ctx, platformSQL, chatID).Scan(&v); err == nil {
		if p, ok := v.(string); ok {
			switch p {
			case "discord", "feishu", "lark", "weixin", "dingtalk":
				return p
			}
		}
	}
	// A DingTalk group's conversation id: never a Telegram number.
	if strings.HasPrefix(chatID, "cid") {
		return "dingtalk"
	}
	// A WeChat user id with no mapping yet is still WeChat's: Telegram ids
	// are numbers (Discord: smithereens, `alma weixin send-photo`).
	if strings.HasSuffix(chatID, "@im.wechat") {
		return "weixin"
	}
	return "telegram"
}

// inactive is each platform's "bot not active" answer.
var inactive = map[string]string{
	"discord":  "Discord bot not active",
	"feishu":   "Feishu bot not active",
	"lark":     "Lark bot not active",
	"telegram": "Telegram bot not active",
	"weixin":   "WeChat bot not active",
	"dingtalk": "DingTalk bot not active",
}

// telegramChat is `Number(raw)` with the route's `!chatId || isNaN(chatId)`
// check: ok=false is the 400; defer=true is a value JSON cannot carry
// (±Infinity, which Node passes on as is).
func telegramChat(raw string) (n float64, ok, deferIt bool) {
	n = jsonx.StringToNumber(raw)
	if n == 0 || math.IsNaN(n) {
		return 0, false, false
	}
	if math.IsInf(n, 0) {
		return 0, true, true
	}
	return n, true, false
}

func (s *Service) platformSend(w http.ResponseWriter, r *http.Request, raw []byte, over bool, kind string) error {
	in, ok := body(r, raw, over)
	if ok {
		if channel, chat, is := pluginChat(r, in); is {
			return s.plugin(w, r, in, channel, chat, kind)
		}
	}
	if !ok || s.Send == nil || s.DB == nil {
		return httpx.ErrDefer
	}
	rawChat := router.Param(r, "chatId")
	filePath, _ := in.Get("filePath")
	if !jsonx.Truthy(filePath) {
		httpx.Error(w, r, http.StatusBadRequest, "filePath required")
		return nil
	}
	db := s.DB()
	if db == nil {
		return httpx.ErrDefer
	}
	platform := Platform(r.Context(), db, rawChat)
	req := jsonx.NewObject()
	req.Set("platform", platform)
	req.Set("kind", kind)
	switch platform {
	case "telegram":
		n, ok, deferIt := telegramChat(rawChat)
		if deferIt {
			return httpx.ErrDefer
		}
		if !ok {
			httpx.Error(w, r, http.StatusBadRequest, "Invalid chatId")
			return nil
		}
		req.Set("chatId", n)
	default:
		req.Set("chatId", rawChat)
	}
	req.Set("filePath", filePath)
	// send-voice passes no caption to any bot.
	if c, has := in.Get("caption"); has && kind != "voice" {
		req.Set("caption", c)
	}
	return s.send(w, r, platform, req)
}

// POST /api/chat/:chatId/send-audio: Telegram only, the chat id checked
// before the body; Node converts the file to OGG/Opus (ffmpeg) and sends it
// as a voice bubble.
func (s *Service) audio(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	in, ok := body(r, raw, over)
	if ok {
		if channel, chat, is := pluginChat(r, in); is {
			return s.plugin(w, r, in, channel, chat, "audio")
		}
	}
	if !ok || s.Send == nil {
		return httpx.ErrDefer
	}
	n, ok, deferIt := telegramChat(router.Param(r, "chatId"))
	if deferIt {
		return httpx.ErrDefer
	}
	if !ok {
		httpx.Error(w, r, http.StatusBadRequest, "Invalid chatId")
		return nil
	}
	filePath, _ := in.Get("filePath")
	if !jsonx.Truthy(filePath) {
		httpx.Error(w, r, http.StatusBadRequest, "filePath required")
		return nil
	}
	req := jsonx.NewObject()
	req.Set("platform", "telegram")
	req.Set("kind", "audio")
	req.Set("chatId", n)
	req.Set("filePath", filePath)
	return s.send(w, r, "telegram", req)
}

func (s *Service) send(w http.ResponseWriter, r *http.Request, platform string, req *jsonx.Object) error {
	var out *jsonx.Object
	var err error
	if platform == "weixin" && s.Weixin != nil {
		if o, ok := s.Weixin(r.Context(), req); ok {
			out = o
		}
	}
	if (platform == "feishu" || platform == "lark") && s.Feishu != nil {
		if o, ok := s.Feishu(r.Context(), req, platform); ok {
			out = o
		}
	}
	if platform == "discord" && s.Discord != nil {
		if o, ok := s.Discord(r.Context(), req); ok {
			out = o
		}
	}
	if platform == "telegram" && s.Telegram != nil {
		if o, ok := s.Telegram(r.Context(), req); ok {
			out = o
		}
	}
	if platform == "dingtalk" {
		if s.Dingtalk == nil {
			out = jsonx.NewObject()
			out.Set("inactive", true)
		} else if o, ok := s.Dingtalk(r.Context(), req); ok {
			out = o
		}
	}
	if out == nil {
		if s.NodeUp != nil && !s.NodeUp() {
			return httpx.ErrDefer // nothing sent: Node answers when it is back
		}
		out, err = s.Send(r.Context(), req)
	}
	if err != nil {
		if r.Context().Err() != nil {
			return nil
		}
		// The send may have reached the bot: never hand it to Node again.
		log.Printf("[chat-send] %s %s to %v: Node's send did not answer: %v", platform, req.Val("kind"), req.Val("chatId"), err)
		httpx.Error(w, r, http.StatusInternalServerError, "Send failed")
		return nil
	}
	switch {
	case out.Val("inactive") == true:
		httpx.Error(w, r, http.StatusBadRequest, inactive[platform])
	case out.Val("sent") == true:
		o := jsonx.NewObject()
		o.Set("ok", true)
		if id, has := out.Get("messageId"); has {
			o.Set("messageId", id)
		}
		httpx.JSON(w, r, http.StatusOK, o)
	case out.Val("failed") == true:
		// res.status(500).json({ error: error.message }): no key when the
		// thrown value has no message.
		o := jsonx.NewObject()
		if m, has := out.Get("message"); has {
			o.Set("error", m)
		}
		httpx.JSON(w, r, http.StatusInternalServerError, o)
	default:
		log.Printf("[chat-send] %s %s: bad answer from Node", platform, req.Val("kind"))
		httpx.Error(w, r, http.StatusInternalServerError, "Send failed")
	}
	return nil
}
