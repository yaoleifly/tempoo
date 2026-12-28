package herdr

// GET and PUT /api/herdr/done, the agent chats the user is done with on this
// computer: tabId -> unix ms it was marked Done. Kept in
// <DataDir>/herdr/done-tabs.json, so the desktop and the phones show the same
// Done section; every change is pushed on /ws/herdr as
// {"type":"done","tabs":{...}} and to each socket that connects.
//
// Only a person marks a chat Done; time never does. It comes back to the list
// by itself as soon as anything happens in it (tabwatch.go). Not to be
// confused with StatusDone, an agent that finished and wasn't looked at yet.
//
// Go's alone: a Node herdr service has no such route, and clients hide Done
// for a computer that never says what is in it.

import (
	"context"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// doneKeepMS is how long a mark outlives its tab: herdr may be down, or
// still opening its chats again.
const doneKeepMS = 30 * 24 * 60 * 60_000

// DoneChanged hands the updated tab->markedMs map to the /ws/herdr hub.
type DoneChanged func(ctx context.Context, tabs map[string]int64) error

type doneState struct {
	mu     sync.Mutex
	loaded bool
	byTab  map[string]int64
}

func (s *Service) doneFile() string { return filepath.Join(s.dir(), "done-tabs.json") }

func (s *Service) loadDoneLocked() {
	d := &s.done
	if d.loaded {
		return
	}
	d.loaded, d.byTab = true, map[string]int64{}
	b, err := os.ReadFile(s.doneFile())
	if err != nil {
		return
	}
	if v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(b))); err == nil {
		if o, ok := jsonx.AsObject(v); ok {
			d.byTab = cleanLaterObject(o, 0)
		}
	}
}

// saveDoneLocked keeps next and tells the clients.
func (s *Service) saveDoneLocked(next map[string]int64) {
	s.done.byTab = next
	s.writeTabFile(s.doneFile(), laterToJSON(next))
	if s.DoneChanged != nil {
		_ = s.DoneChanged(context.Background(), cloneLaterMap(next))
	}
}

// DoneTabs returns the tab->markedMs JSON object for /ws/herdr connect.
func (s *Service) DoneTabs() *jsonx.Object { return laterToJSON(s.doneNow()) }

// doneNow is a copy of the chats marked Done.
func (s *Service) doneNow() map[string]int64 {
	s.done.mu.Lock()
	defer s.done.mu.Unlock()
	s.loadDoneLocked()
	return cloneLaterMap(s.done.byTab)
}

// undone takes tabs out of Done.
func (s *Service) undone(tabs ...string) {
	s.done.mu.Lock()
	defer s.done.mu.Unlock()
	s.loadDoneLocked()
	next := cloneLaterMap(s.done.byTab)
	for _, t := range tabs {
		delete(next, t)
	}
	if len(next) != len(s.done.byTab) {
		s.saveDoneLocked(next)
	}
}

func (s *Service) getDone(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	httpx.JSON(w, r, http.StatusOK, obj("tabs", s.DoneTabs()))
	return nil
}

// putDone is PUT /api/herdr/done {"tab","done"}: true marks the chat Done
// now, a unix ms puts an earlier mark back, false, null or 0 takes it out.
// A chat still at work, or waiting for an answer, can't be Done. Marking one
// Done ends its Later.
func (s *Service) putDone(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	o, ok := httpx.JSONBody(r, body, over)
	if !ok || !utf8.Valid(body) {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "expected {tab, done}")
		return nil
	}
	tab, _ := o.Val("tab").(string)
	if tab = strings.TrimSpace(tab); tab == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "tab is required")
		return nil
	}
	now := s.clock().UnixMilli()
	var at int64
	switch v := o.Val("done").(type) {
	case nil:
	case bool:
		if v {
			at = now
		}
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			v = 0
		}
		at = min(max(int64(v), 0), now)
	default:
		rpcError(w, r, http.StatusBadRequest, "bad_request", "done must be true, false or a unix ms number")
		return nil
	}
	if at == 0 {
		s.undone(tab)
		return s.getDone(w, r, nil, false)
	}
	if s.unitBusy(tab) {
		rpcError(w, r, http.StatusConflict, "busy", "This chat isn't finished yet.")
		return nil
	}
	s.done.mu.Lock()
	s.loadDoneLocked()
	next := cloneLaterMap(s.done.byTab)
	next[tab] = at
	s.saveDoneLocked(next)
	s.done.mu.Unlock()
	s.unlater(tab)
	s.TabsSeen()
	return s.getDone(w, r, nil, false)
}
