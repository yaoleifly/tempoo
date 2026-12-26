package server

// G188: /api/subagents (`alma subagent list|send|stop`, server.ts
// listSubagents / sendSubagent / stopSubagentRoute over subagentControl.ts)
// while the Node child is idle. Node holds no run then, so the live runs
// are the ones Go drives (turns.LiveSubagents, and the records Go owns),
// and a send or stop reaches them the way Node's goControl would. The
// records are Go's copy (the mirror) or tasks.json read as G22 reads it.
// With Node up, or a record Go cannot read alike, Node answers.
// Kill switch ALMA_NODE_GEN_LAZY_SUBAGENTS=1.

import (
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/threadshttp"
	"github.com/yetone/alma/server-go/internal/turns"
)

func (s *Server) registerSubagentsIdle(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/subagents", g22IdleGroup, false, s.subagentsListIdle)
	r.Handle(http.MethodPost, "/api/subagents/:taskId/send", g22IdleGroup, true, s.subagentSendIdle)
	r.Handle(http.MethodPost, "/api/subagents/:taskId/stop", g22IdleGroup, false, s.subagentStopIdle)
}

// subagentLiveIDs, subagentLiveMeta, subagentNow and subagentControlOp are
// Go's runs and clock (tests replace them).
var (
	subagentLiveIDs   = turns.LiveSubagents
	subagentLiveMeta  = turns.LiveSubagentMeta
	subagentNow       = time.Now
	subagentControlOp = turns.ControlSubagent
)

// formatSubagentDuration matches subagentControl.ts formatSubagentDuration.
func formatSubagentDuration(ms int64) string {
	if ms < 0 {
		ms = 0
	}
	secs := ms / 1000
	if secs < 60 {
		return fmt.Sprintf("%ds", secs)
	}
	mins := secs / 60
	if mins < 60 {
		return fmt.Sprintf("%dm%02ds", mins, secs%60)
	}
	hours := mins / 60
	return fmt.Sprintf("%dh%02dm", hours, mins%60)
}

func parseSubagentISO(s string) (time.Time, bool) {
	if s == "" {
		return time.Time{}, false
	}
	tm, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return time.Time{}, false
	}
	return tm.UTC(), true
}

// latestSubagentISO picks the latest valid ISO timestamp among candidates,
// falling back to the first non-empty string if none parses.
func latestSubagentISO(candidates ...string) string {
	var best string
	var bestT time.Time
	hasBest := false
	firstNonEmpty := ""
	for _, c := range candidates {
		if c == "" {
			continue
		}
		if firstNonEmpty == "" {
			firstNonEmpty = c
		}
		if tm, ok := parseSubagentISO(c); ok {
			if !hasBest || tm.After(bestT) {
				best, bestT, hasBest = c, tm, true
			}
		}
	}
	if hasBest {
		return best
	}
	return firstNonEmpty
}

// subagentRestartMarker is subagentControl.ts RESTART_MARKER.
const subagentRestartMarker = "Process terminated on app restart"

// subagentStamp is a toISOString() stamp: localeCompare orders two of them
// as their bytes do.
var subagentStamp = lazyre.New(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}\.\d{3}Z$`)

// subagentRecordsIdle is listTaskRecords() while Node is idle; ok=false
// asks Node.
func (s *Server) subagentRecordsIdle() ([]*jsonx.Object, bool) {
	recs, why := s.subagentRecordsIdleWhy()
	return recs, why == ""
}

// subagentRecordsIdleWhy is subagentRecordsIdle with why it asks Node (a
// fixed phrase, G431).
func (s *Server) subagentRecordsIdleWhy() ([]*jsonx.Object, string) {
	var text string
	if s.taskMirror.Ready() {
		text = s.taskMirror.List()
	} else {
		t, why := s.idleAgentTasksWhy()
		if why != "" {
			return nil, why
		}
		text = t
	}
	if loneSurrogateEsc.MatchString(text) {
		return nil, "task list lone surrogate"
	}
	v, err := jsonx.Parse([]byte(text))
	if err != nil {
		return nil, "task list not JSON"
	}
	arr, ok := v.([]any)
	if !ok {
		return nil, "task list not an array"
	}
	recs := make([]*jsonx.Object, 0, len(arr))
	for _, e := range arr {
		o, ok := jsonx.AsObject(e)
		if !ok {
			return nil, "task record not an object"
		}
		recs = append(recs, o)
	}
	return recs, ""
}

// subagentLiveIdle is liveSubagentIds() with Node idle, and isAgentRunning.
func (s *Server) subagentLiveIdle(recs []*jsonx.Object) map[string]bool {
	live := map[string]bool{}
	for _, id := range subagentLiveIDs() {
		live[id] = true
	}
	if s.taskMirror.Ready() {
		for _, t := range recs {
			if id, ok := t.Val("id").(string); ok && s.taskMirror.Running(id) {
				live[id] = true
			}
		}
	}
	return live
}

// subagentStateOf is subagentState(t, live).
func subagentStateOf(t *jsonx.Object, live map[string]bool) string {
	if id, ok := t.Val("id").(string); ok && live[id] {
		return "running"
	}
	switch t.Val("status") {
	case "running", "resumed", "created":
		return "terminated"
	}
	res := t.Val("result")
	ro, isObj := jsonx.AsObject(res)
	if isObj && ro.Val("error") == subagentRestartMarker {
		return "terminated"
	}
	if jsonx.Truthy(res) && !(isObj && jsonx.Truthy(ro.Val("success"))) {
		return "failed"
	}
	return "completed"
}

// subagentRow is listSubagents' row; ok=false when Node's would differ.
func subagentRow(t *jsonx.Object, live map[string]bool, meta map[string]turns.SubagentLiveMeta, now time.Time) (*jsonx.Object, bool) {
	row := jsonx.NewObject()
	id, ok := t.Val("id").(string)
	if !ok {
		return nil, false // live.has(t.id) of a non-string id
	}
	copyKey := func(to, from string) {
		if v, has := t.Get(from); has {
			row.Set(to, v)
		}
	}
	strKey := func(o *jsonx.Object, k string) string {
		if o == nil {
			return ""
		}
		if s, ok := o.Val(k).(string); ok {
			return s
		}
		return ""
	}
	res := t.Val("result")
	var ro *jsonx.Object
	if jsonx.Truthy(res) {
		var isObj bool
		ro, isObj = jsonx.AsObject(res)
		if !isObj {
			return nil, false
		}
	}
	state := subagentStateOf(t, live)
	liveMeta := meta[id]
	startedAt := liveMeta.StartedAt
	if startedAt == "" {
		startedAt = strKey(t, "startedAt")
	}
	if startedAt == "" {
		startedAt = strKey(t, "createdAt")
	}
	var lastActivityAt string
	if state == "running" {
		lastActivityAt = latestSubagentISO(liveMeta.LastActivityAt, strKey(t, "lastActivityAt"), strKey(t, "updatedAt"), startedAt)
	} else {
		lastActivityAt = latestSubagentISO(strKey(t, "lastActivityAt"), strKey(ro, "completedAt"), strKey(t, "updatedAt"), startedAt)
	}

	copyKey("id", "id")
	copyKey("description", "description")
	copyKey("subagentType", "subagentType")
	copyKey("agentName", "agentProfileName")
	row.Set("state", state)
	row.Set("runInBackground", jsonx.Truthy(t.Val("runInBackground")))
	copyKey("parentThreadId", "parentThreadId")
	copyKey("createdAt", "createdAt")
	if startedAt != "" {
		row.Set("startedAt", startedAt)
	}
	copyKey("updatedAt", "updatedAt")
	if lastActivityAt != "" {
		row.Set("lastActivityAt", lastActivityAt)
	}
	if startT, ok := parseSubagentISO(startedAt); ok {
		var endT time.Time
		hasEnd := false
		if state == "running" {
			endT, hasEnd = now.UTC(), true
		} else {
			for _, cand := range []string{strKey(ro, "completedAt"), strKey(t, "updatedAt"), lastActivityAt} {
				if et, ok := parseSubagentISO(cand); ok {
					endT, hasEnd = et, true
					break
				}
			}
		}
		if hasEnd {
			ms := endT.Sub(startT).Milliseconds()
			if ms < 0 {
				ms = 0
			}
			row.Set("elapsedMs", float64(ms))
			row.Set("elapsed", formatSubagentDuration(ms))
		}
	}
	if ro != nil && !jsonx.Truthy(ro.Val("success")) {
		if v, has := ro.Get("error"); has {
			row.Set("error", v)
		}
	}
	return row, true
}

// taskByToolCall looks up a spawned subagent Task by (parentMessageId,
// parentToolCallId) for FixStuckToolStates on stream timeout/error.
func (s *Server) taskByToolCall(messageID, toolCallID string) (threadshttp.StuckTaskInfo, bool) {
	if toolCallID == "" {
		return threadshttp.StuckTaskInfo{}, false
	}
	recs, ok := s.subagentRecordsIdle()
	if !ok || len(recs) == 0 {
		return threadshttp.StuckTaskInfo{}, false
	}
	var best *jsonx.Object
	bestExact := false
	bestUpdated := ""
	for _, r := range recs {
		tc, _ := r.Val("parentToolCallId").(string)
		if tc != toolCallID {
			continue
		}
		pm, _ := r.Val("parentMessageId").(string)
		exact := messageID != "" && pm == messageID
		upd, _ := r.Val("updatedAt").(string)
		if best == nil || (exact && !bestExact) || (exact == bestExact && upd > bestUpdated) {
			best, bestExact, bestUpdated = r, exact, upd
		}
	}
	if best == nil {
		return threadshttp.StuckTaskInfo{}, false
	}
	id, _ := best.Val("id").(string)
	if id == "" {
		return threadshttp.StuckTaskInfo{}, false
	}
	status, _ := best.Val("status").(string)
	live := s.subagentLiveIdle(recs)
	running := live[id] || status == "running" || status == "created" || status == "resumed"
	return threadshttp.StuckTaskInfo{ID: id, Status: status, Running: running}, true
}

// subagentSortKey is (t.updatedAt || ”); ok=false for one localeCompare
// would throw on or order otherwise than its bytes.
func subagentSortKey(t *jsonx.Object) (string, bool) {
	v := t.Val("updatedAt")
	if !jsonx.Truthy(v) {
		return "", true
	}
	s, ok := v.(string)
	if !ok || !subagentStamp.MatchString(s) {
		return "", false
	}
	return s, true
}

func (s *Server) subagentsListIdle(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if !s.idleFor("SUBAGENTS") {
		return httpx.ErrDefer
	}
	recs, ok := s.subagentRecordsIdle()
	if !ok {
		return httpx.ErrDefer
	}
	live := s.subagentLiveIdle(recs)
	meta := subagentLiveMeta()
	now := subagentNow().UTC()
	type keyed struct {
		row *jsonx.Object
		key string
	}
	rows := make([]keyed, 0, len(recs))
	for _, t := range recs {
		row, ok := subagentRow(t, live, meta, now)
		if !ok {
			return httpx.ErrDefer
		}
		key, ok := subagentSortKey(t)
		if !ok {
			return httpx.ErrDefer
		}
		rows = append(rows, keyed{row, key})
	}
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].key > rows[j].key })
	list := make([]any, len(rows))
	for i, k := range rows {
		list[i] = k.row
	}
	o := jsonx.NewObject()
	o.Set("subagents", list)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// subagentKnownIdle is !!getTaskRecord(id) while Node is idle; ok=false
// asks Node.
func (s *Server) subagentKnownIdle(id string) (found, ok bool) {
	if s.taskMirror.Ready() {
		_, found = s.taskMirror.Get(id)
		return found, true
	}
	_, found, ok = s.idleAgentTask(id)
	return found, ok
}

func (s *Server) subagentSendIdle(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	if !s.idleFor("SUBAGENTS") {
		return httpx.ErrDefer
	}
	in, ok := httpx.JSONBody(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	id := router.Param(r, "taskId")
	text := ""
	if v, ok := in.Val("text").(string); ok {
		text = jsonx.TrimJS(v)
	}
	if text == "" {
		httpx.Error(w, r, http.StatusBadRequest, "text is required")
		return nil
	}
	found, ok := s.subagentKnownIdle(id)
	if !ok {
		return httpx.ErrDefer
	}
	if !found {
		httpx.Error(w, r, http.StatusNotFound, "No subagent "+id)
		return nil
	}
	if !subagentControlOp("send", id, text) {
		httpx.Error(w, r, http.StatusConflict, "Subagent "+id+" is not running. Continue it with the Task tool's resume and the new instructions.")
		return nil
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	o.Set("delivered", "before its next step")
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

func (s *Server) subagentStopIdle(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if !s.idleFor("SUBAGENTS") {
		return httpx.ErrDefer
	}
	id := router.Param(r, "taskId")
	found, ok := s.subagentKnownIdle(id)
	if !ok {
		return httpx.ErrDefer
	}
	if !found {
		httpx.Error(w, r, http.StatusNotFound, "No subagent "+id)
		return nil
	}
	if !subagentControlOp("stop", id, "") {
		httpx.Error(w, r, http.StatusConflict, "Subagent "+id+" is not running.")
		return nil
	}
	o := jsonx.NewObject()
	o.Set("ok", true)
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}
