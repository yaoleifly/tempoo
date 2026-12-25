package telegrambridge

import (
	"net/http"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// PendingGroup is the kill-switch name (ALMA_GO_ROUTES) of POST
// /api/reaction/set (server.ts setReactionApi), the reader of the pending
// reaction callback (G13e).
const PendingGroup = "telegram-pending"

// RegisterPending adds POST /api/reaction/set.
func (s *Service) RegisterPending(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/reaction/set", PendingGroup, true, s.reactionSet)
}

var loneSurrogate = lazyre.New(`(?i)\\u[d][89a-f][0-9a-f]{2}`)

func (s *Service) reactionSet(w http.ResponseWriter, r *http.Request, raw []byte, over bool) error {
	if !s.pendingInGo() {
		return httpx.ErrDefer
	}
	var in *jsonx.Object
	if len(raw) == 0 && !over && r.Header.Get("Content-Encoding") == "" {
		in = jsonx.NewObject() // express.json's req.body for no body
	} else {
		o, ok := httpx.JSONBody(r, raw, over)
		if !ok || loneSurrogate.Match(raw) {
			return httpx.ErrDefer
		}
		in = o
	}
	emoji, isStr := in.Val("emoji").(string)
	if !isStr || emoji == "" {
		httpx.JSON(w, r, http.StatusBadRequest, obj("success", false, "error", `Missing "emoji" field`))
		return nil
	}
	success, handled := s.PendingReaction(emoji, in.Val("messageId"))
	if !handled {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, http.StatusOK, obj("success", success, "emoji", emoji))
	return nil
}
