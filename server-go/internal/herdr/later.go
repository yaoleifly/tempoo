package herdr

// GET and PUT /api/herdr/later, the chats put off until later on this computer
// (HerdrLater in electron/herdr/later.ts): tabId -> unix ms timestamp when the
// chat comes back. Kept on the computer in <DataDir>/herdr/later-tabs.json, so
// the desktop, the phone and every other client of it show the same Later
// section; every change (and expiry) is pushed to the clients on /ws/herdr as
// {"type":"later","tabs":{...}} and to each socket that connects.

import (
	"context"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// LaterChanged hands the updated tab->untilMs map to Node's herdr service
// (nodebridge.Client.HerdrLater) or the Go Runtime's /ws/herdr hub.
type LaterChanged func(ctx context.Context, tabs map[string]int64) error

type laterState struct {
	mu     sync.Mutex
	loaded bool
	byTab  map[string]int64
	timer  *time.Timer
	// asked is the panes that were already asking when their tab was put
	// off (tabwatch.go); nil until read.
	asked map[string][]string
}

func (s *Service) laterFile() string { return filepath.Join(s.dir(), "later-tabs.json") }

// parseLaterUntil converts a JSON timestamp (finite positive number in unix ms)
// into int64 ms. Returns (0, false) for null, false, <=0, or non-finite values.
func parseLaterUntil(v any) (int64, bool) {
	f, ok := v.(float64)
	if !ok || math.IsNaN(f) || math.IsInf(f, 0) || f <= 0 {
		return 0, false
	}
	ms := int64(math.Round(f))
	if ms <= 0 {
		return 0, false
	}
	return ms, true
}

func cleanLaterObject(o *jsonx.Object, nowMs int64) map[string]int64 {
	out := map[string]int64{}
	if o == nil {
		return out
	}
	for _, k := range o.Keys() {
		tab := strings.TrimSpace(k)
		if tab == "" {
			continue
		}
		if ms, ok := parseLaterUntil(o.Val(k)); ok && ms > nowMs {
			out[tab] = ms
		}
	}
	return out
}

func laterToJSON(m map[string]int64) *jsonx.Object {
	o := jsonx.NewObject()
	if len(m) == 0 {
		return o
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		o.Set(k, float64(m[k]))
	}
	return o
}

func cloneLaterMap(m map[string]int64) map[string]int64 {
	out := make(map[string]int64, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func (s *Service) pruneLaterLocked(nowMs int64) bool {
	pruned := false
	for k, until := range s.later.byTab {
		if until <= nowMs {
			delete(s.later.byTab, k)
			pruned = true
		}
	}
	return pruned
}

func (s *Service) armLaterTimerLocked(nowMs int64) {
	if s.later.timer != nil {
		s.later.timer.Stop()
		s.later.timer = nil
	}
	var soonest int64
	for _, until := range s.later.byTab {
		if until > nowMs && (soonest == 0 || until < soonest) {
			soonest = until
		}
	}
	if soonest == 0 {
		return
	}
	delay := time.Duration(soonest-nowMs)*time.Millisecond + 25*time.Millisecond
	if delay < 25*time.Millisecond {
		delay = 25 * time.Millisecond
	}
	t := new(*time.Timer) // read with mu held: it may fire before it is stored
	*t = time.AfterFunc(delay, func() {
		s.onLaterExpired(t)
	})
	s.later.timer = *t
}

func (s *Service) onLaterExpired(fired **time.Timer) {
	s.later.mu.Lock()
	if s.later.timer != *fired {
		s.later.mu.Unlock()
		return
	}
	s.later.timer = nil
	nowMs := s.clock().UnixMilli()
	pruned := s.pruneLaterLocked(nowMs)
	s.armLaterTimerLocked(nowMs)
	if !pruned {
		s.later.mu.Unlock()
		return
	}
	next := cloneLaterMap(s.later.byTab)
	s.writeLaterDiskLocked(next)
	cb := s.LaterChanged
	s.later.mu.Unlock()
	if cb != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := cb(ctx, next); err != nil {
			log.Printf("herdr: telling clients about expired later tabs failed: %v", err)
		}
	}
}

// StopLaterTimer stops any pending server-side expiry timer.
func (s *Service) StopLaterTimer() {
	if s == nil {
		return
	}
	s.later.mu.Lock()
	if s.later.timer != nil {
		s.later.timer.Stop()
		s.later.timer = nil
	}
	s.later.mu.Unlock()
}

func (s *Service) loadLaterLocked() bool {
	l := &s.later
	nowMs := s.clock().UnixMilli()
	if l.loaded {
		if s.pruneLaterLocked(nowMs) {
			s.writeLaterDiskLocked(l.byTab)
			s.armLaterTimerLocked(nowMs)
		}
		return true
	}
	l.byTab = map[string]int64{}
	hadFile := false
	rawCount := 0
	if b, err := os.ReadFile(s.laterFile()); err == nil {
		if hasSurrogateEscape(b) {
			return false
		}
		hadFile = true
		if v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(b))); err == nil {
			if o, ok := jsonx.AsObject(v); ok {
				rawCount = len(o.Keys())
				l.byTab = cleanLaterObject(o, nowMs)
			}
		}
	}
	l.loaded = true
	if hadFile && len(l.byTab) != rawCount {
		s.writeLaterDiskLocked(l.byTab)
	}
	s.armLaterTimerLocked(nowMs)
	return true
}

func (s *Service) laterPayloadLocked() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("tabs", laterToJSON(s.later.byTab))
	return o
}

func (s *Service) writeLaterDiskLocked(m map[string]int64) {
	s.writeTabFile(s.laterFile(), laterToJSON(m))
}

// writeTabFile writes o to file, whole or not at all.
func (s *Service) writeTabFile(file string, o *jsonx.Object) {
	if err := os.MkdirAll(s.dir(), 0o755); err != nil {
		return
	}
	data := jsonx.Marshal(o)
	tmp := file + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err == nil {
		if os.Rename(tmp, file) == nil {
			return
		}
		_ = os.Remove(tmp)
	}
	_ = os.WriteFile(file, data, 0o644)
}

func (s *Service) saveLaterLocked(next map[string]int64) *jsonx.Object {
	nowMs := s.clock().UnixMilli()
	for k, v := range next {
		if v <= nowMs {
			delete(next, k)
		}
	}
	s.later.byTab = next
	s.writeLaterDiskLocked(next)
	s.armLaterTimerLocked(nowMs)
	out := s.laterPayloadLocked()
	if s.LaterChanged != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := s.LaterChanged(ctx, cloneLaterMap(next)); err != nil {
			log.Printf("herdr: telling Node about later tabs failed: %v", err)
		}
	}
	return out
}

// LaterTabs returns the active tab->untilMs JSON object for /ws/herdr connect.
func (s *Service) LaterTabs() *jsonx.Object {
	s.later.mu.Lock()
	defer s.later.mu.Unlock()
	if !s.loadLaterLocked() {
		return jsonx.NewObject()
	}
	return laterToJSON(s.later.byTab)
}

// unlater takes tabs out of Later: deleted or archived, marked Done, or
// asking something (tabwatch.go).
func (s *Service) unlater(tabs ...string) {
	s.later.mu.Lock()
	defer s.later.mu.Unlock()
	if !s.loadLaterLocked() {
		return
	}
	next := cloneLaterMap(s.later.byTab)
	for _, t := range tabs {
		delete(next, t)
	}
	if len(next) != len(s.later.byTab) {
		s.saveLaterLocked(next)
	}
}

func (s *Service) getLater(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	s.later.mu.Lock()
	defer s.later.mu.Unlock()
	if !s.loadLaterLocked() {
		return httpx.ErrDefer
	}
	httpx.JSON(w, r, http.StatusOK, s.laterPayloadLocked())
	return nil
}

// putLater is PUT /api/herdr/later:
//   - {"tab":"<id>","until":<unixMs>} sets Later until unixMs (if > now)
//   - {"tab":"<id>","until":null|false|0} (or omitted until) cancels Later
//   - {"tabs":{"<id>":<unixMs>,...}} replaces the whole map
func (s *Service) putLater(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	o := jsonx.NewObject()
	if len(body) > 0 || over {
		if hasSurrogateEscape(body) || !utf8.Valid(body) {
			return httpx.ErrDefer
		}
		var ok bool
		if o, ok = httpx.JSONBody(r, body, over); !ok {
			return httpx.ErrDefer
		}
	}
	tab, _ := o.Val("tab").(string)
	tab = strings.TrimSpace(tab)
	rawTabs, hasTabsKey := o.Get("tabs")
	tabsObj, isTabsObj := jsonx.AsObject(rawTabs)
	if hasTabsKey && !isTabsObj {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "tabs must be an object")
		return nil
	}
	if tab == "" && !hasTabsKey {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "tab or tabs is required")
		return nil
	}
	put, err := s.putLaterTabs(w, r, o, tab, tabsObj, hasTabsKey, s.asking())
	if len(put) > 0 {
		s.undone(put...) // put off isn't done with
		s.TabsSeen()
	}
	return err
}

// putLaterTabs is putLater's change; the tabs newly put off. What one of them
// asks already (asking) waits with it.
func (s *Service) putLaterTabs(w http.ResponseWriter, r *http.Request, o *jsonx.Object, tab string, tabsObj *jsonx.Object, hasTabsKey bool, asking map[string][]string) ([]string, error) {
	s.later.mu.Lock()
	defer s.later.mu.Unlock()
	if !s.loadLaterLocked() {
		return nil, httpx.ErrDefer
	}
	nowMs := s.clock().UnixMilli()
	was := s.later.byTab
	var next map[string]int64
	if hasTabsKey {
		next = cleanLaterObject(tabsObj, nowMs)
	} else {
		next = cloneLaterMap(s.later.byTab)
		untilVal, hasUntil := o.Get("until")
		if !hasUntil || untilVal == nil || untilVal == false {
			delete(next, tab)
		} else if ms, ok := parseLaterUntil(untilVal); ok && ms > nowMs {
			next[tab] = ms
		} else if f, isNum := untilVal.(float64); isNum && !math.IsNaN(f) && !math.IsInf(f, 0) {
			// 0 or past timestamp clears Later.
			delete(next, tab)
		} else {
			rpcError(w, r, http.StatusBadRequest, "bad_request", "until must be a unix ms number or null")
			return nil, nil
		}
	}
	asked := s.cloneAskedLocked()
	var put []string
	for t, until := range next {
		if was[t] != until {
			put = append(put, t)
			asked[t] = asking[t]
		}
	}
	out := s.saveLaterLocked(next)
	s.keepAskedLocked(asked)
	httpx.JSON(w, r, http.StatusOK, out)
	return put, nil
}
