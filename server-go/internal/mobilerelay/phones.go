package mobilerelay

// B82: DELETE /api/mobile-relay/phones/:id. Go deletes the phone's push rows
// and records it as revoked (mobilepush.Service.RevokePhone, one IMMEDIATE
// transaction); Node then drops its cache of the revoked list and closes
// every phone socket (the others redial, the removed one is refused), and
// the answer carries the status as GET /status builds it.

import (
	"context"
	"errors"
	"net/http"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// Phones is what the paired-phone delete needs from the rest of the server.
type Phones struct {
	// IsPhone is isPhoneRequest.
	IsPhone func(r *http.Request) bool
	// Revoke is mobilepush.Service.RevokePhone; httpx.ErrDefer when the
	// push service is not ready (Node's 503) or nothing could be written.
	Revoke func(ctx context.Context, id string) (removed, revocable bool, err error)
	// Removed tells Node: drop the revoked cache, close the phone sockets.
	Removed func(ctx context.Context) error
}

func (s *Service) removePhone(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	p := s.Phones
	if (p.IsPhone != nil && p.IsPhone(r)) || strings.Join(r.Header.Values("X-Alma-Device"), ", ") != "" {
		httpx.Error(w, r, http.StatusForbidden, "Only this computer can remove a paired phone")
		return nil
	}
	// What the answer's status needs is checked before anything is written.
	if s.Settings == nil {
		return httpx.ErrDefer
	}
	stored, err := s.Settings.Stored(r.Context())
	if err != nil {
		return httpx.ErrDefer
	}
	c, ok := readConfig(stored)
	if !ok {
		return httpx.ErrDefer
	}
	removed, revocable, err := p.Revoke(r.Context(), router.Param(r, "id"))
	if err != nil {
		return httpx.ErrDefer
	}
	if !removed {
		httpx.Error(w, r, http.StatusNotFound, "No such phone")
		return nil
	}
	// Committed: from here a failure is this request's 500, as Node's would
	// be, since a retry would find no such phone.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(r.Context()), 10*time.Second)
	defer cancel()
	if err := p.Removed(ctx); err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	live, err := s.live(r, false)
	var status *jsonx.Object
	if err == nil {
		if status, ok = s.publicStatus(c, live); !ok {
			err = errors.New("Remote Access status is unavailable")
		}
	}
	if err != nil {
		httpx.Error(w, r, http.StatusInternalServerError, err.Error())
		return nil
	}
	out := jsonx.NewObject()
	out.Set("ok", true)
	out.Set("revocable", revocable)
	out.Set("status", status)
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}
