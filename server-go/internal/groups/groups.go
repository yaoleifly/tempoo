// Package groups is the Go port of the input checks of the Telegram group
// routes in electron/server.ts (POST /api/groups/:chatId/{pin, unpin, send,
// send-photo, send-document, send-video, leave}).
//
// The 400s a request fails before the bot is asked are answered here. One
// that passes them goes to Bot (G40: the bot Go owns outright), else it is
// Node's (httpx.ErrDefer), "Telegram bot not active" included.
package groups

import (
	"context"
	"math"
	"net/http"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route group's kill-switch name.
const Group = "groups"

// check is one route's checks before the bot: the 400 message, or "".
type check func(chatID float64, body *jsonx.Object) string

func badChat(chatID float64) bool { return chatID == 0 || math.IsNaN(chatID) }

func field(body *jsonx.Object, key string) any {
	v, _ := body.Get(key)
	return v
}

func needs(key, msg string) check {
	return func(chatID float64, body *jsonx.Object) string {
		if badChat(chatID) {
			return "Invalid chatId"
		}
		if key != "" && !jsonx.Truthy(field(body, key)) {
			return msg
		}
		return ""
	}
}

var checks = []struct {
	name string
	fn   check
}{
	{"pin", func(chatID float64, body *jsonx.Object) string {
		if badChat(chatID) || !jsonx.Truthy(field(body, "messageId")) {
			return "chatId and messageId required"
		}
		return ""
	}},
	{"unpin", func(chatID float64, _ *jsonx.Object) string {
		if badChat(chatID) {
			return "chatId required"
		}
		return ""
	}},
	{"send", needs("message", "Message required")},
	{"send-photo", needs("filePath", "filePath required")},
	{"send-document", needs("filePath", "filePath required")},
	{"send-video", needs("filePath", "filePath required")},
	{"leave", needs("", "")},
}

var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

// Bot answers a request that passed the checks: its status and body;
// ok=false leaves it to Node.
type Bot func(ctx context.Context, route string, chatID float64, body *jsonx.Object) (status int, out *jsonx.Object, ok bool)

// Register adds the group's Go routes; bot may be nil (Node's).
func Register(r *router.Registry, bot Bot) {
	for _, c := range checks {
		fn, name := c.fn, c.name
		r.Handle(http.MethodPost, "/api/groups/:chatId/"+c.name, Group, true, func(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
			var body *jsonx.Object
			if len(raw) == 0 && !over && r.Header.Get("Content-Encoding") == "" {
				body = jsonx.NewObject() // Express 4's empty req.body
			} else {
				o, ok := httpx.JSONBody(r, raw, over)
				if !ok || loneSurrogate.Match(raw) {
					return httpx.ErrDefer
				}
				body = o
			}
			chatID := jsonx.StringToNumber(router.Param(r, "chatId"))
			msg := fn(chatID, body)
			if msg == "" {
				if bot != nil {
					if status, out, ok := bot(r.Context(), name, chatID, body); ok {
						httpx.JSON(w, r, status, out)
						return nil
					}
				}
				return httpx.ErrDefer // the bot's turn
			}
			httpx.Error(w, r, http.StatusBadRequest, msg)
			return nil
		})
	}
}
