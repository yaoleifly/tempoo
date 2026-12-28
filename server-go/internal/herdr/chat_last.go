package herdr

import (
	"encoding/json"
	"net/http"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/router"
)

// chatLastMax is the most panes one POST /api/herdr/chat/last reads.
const chatLastMax = 200

// registerChatLast adds POST /api/herdr/chat/last: the last transcript
// item (its id and time) of many panes in one request. The desktop's
// agents list wants only that, to sort and mark conversations, and asked
// GET /api/herdr/chat?limit=1 once a pane on connect: 480 requests for
// 480 panes, each reading the queue, todos, settings and models too.
//
// Body {"panes": [...]}; answer {"last": {pane: {"id", "time"} | null}}.
// null is what the chat page would have given no item for (a lookup
// error code, no items). A pane missing from "last" is one this route
// leaves to GET /api/herdr/chat (Node's, or a read error that route
// answers). Older servers have no such route (404): clients ask per pane.
func (s *Service) registerChatLast(r *router.Registry) {
	r.Handle(http.MethodPost, "/api/herdr/chat/last", Group, true, s.chatLast)
}

func (s *Service) chatLast(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	var in struct {
		Panes []string `json:"panes"`
	}
	if over || json.Unmarshal(body, &in) != nil || len(in.Panes) > chatLastMax {
		httpx.JSON(w, r, http.StatusBadRequest, obj("error", obj("code", "bad_request", "message", "panes: up to 200 pane ids")))
		return nil
	}
	last := obj()
	for _, pane := range in.Panes {
		if pane == "" || last.Has(pane) {
			continue
		}
		it, ok := s.lastItem(r, pane)
		if !ok {
			continue
		}
		if it == nil {
			last.Set(pane, nil)
			continue
		}
		o := obj("id", it.ID)
		if it.Time != "" {
			o.Set("time", it.Time)
		}
		last.Set(pane, o)
	}
	httpx.JSON(w, r, http.StatusOK, obj("last", last))
	return nil
}

// lastItem is the last item GET /api/herdr/chat?pane=&limit=1 would send
// (nil for none); ok=false where that route defers or reads in error.
func (s *Service) lastItem(r *http.Request, pane string) (it *herdrtranscript.Item, ok bool) {
	path, format, _, code, found, err := s.Transcript(r.Context(), pane)
	if err != nil || !found {
		return nil, false
	}
	if code != "" {
		return nil, true
	}
	if !chatFormat(format) || home() == "" {
		return nil, false
	}
	s.chatInit()
	// Only its id and time are wanted: no picture is stored for it, and the
	// call of a finished background task isn't looked for.
	t := (&herdrtranscript.Transcript{Path: path, Format: format, Images: s.chat.images}).Words()
	if t.Format == herdrtranscript.Agy {
		if _, err := t.AgyIndexed(herdrtranscript.AgyIndexEntry(t.Path), nil); err != nil {
			return nil, false
		}
	}
	page, err := t.ReadBefore(-1, 1)
	if err != nil {
		return nil, false
	}
	if t.Format == herdrtranscript.Claude {
		if _, err := herdrtranscript.SettleBackgroundSubagents(t.Path, page.Items, s.clock()); err != nil {
			return nil, false
		}
	}
	if len(page.Items) == 0 {
		return nil, true
	}
	return page.Items[len(page.Items)-1], true
}
