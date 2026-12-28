package app

// Persisted, tool-model-generated human-readable summaries for collapsed
// activity segments (Alma Chat) and step runs (Herdr Chat).
//
// Each group is identified by a canonical SHA-256 key over its ordered
// tool-call IDs (`alma:<16hex>` or `herdr:<16hex>`). Desktop batches lookups
// per frame (1 HTTP request instead of N), caches hits forever in memory,
// and receives asynchronous completions over /ws/threads (`tool_group_summary`)
// and /ws/herdr/chat (`step_summary`).

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

type tgsHerdrToolPayload struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Summary string `json:"summary,omitempty"`
	Arg     string `json:"arg,omitempty"`
	IsError bool   `json:"is_error,omitempty"`
}

type tgsHerdrGroupPayload struct {
	SegmentKey  string                `json:"segment_key"`
	FirstItemID string                `json:"first_item_id,omitempty"`
	Tools       []tgsHerdrToolPayload `json:"tools"`
	Thinking    []string              `json:"thinking,omitempty"`
}

type tgsHerdrBatch struct {
	hostID    string
	paneID    string
	sessionID string
	backend   *herdr.ChatBackend
	groups    []tgsHerdrGroupPayload
}

const (
	tgsMaxCache = 2048
	tgsMaxAsked = 4096
)

type tgsState struct {
	mu         sync.Mutex
	cache      map[string]api.ToolGroupSummaryText
	cacheKeys  []string
	asked      map[string]bool
	askedKeys  []string
	almaOff    bool
	herdrOff   map[string]bool
	almaQ      map[string][]api.ToolGroupSummarySegment
	almaTimer  *time.Timer
	herdrQ     map[string]*tgsHerdrBatch
	herdrTimer *time.Timer
}

func (st *tgsState) putLocked(key string, text api.ToolGroupSummaryText) bool {
	if st.cache == nil {
		st.cache = map[string]api.ToolGroupSummaryText{}
	}
	prev, had := st.cache[key]
	if had && prev == text {
		return false
	}
	if !had {
		st.cacheKeys = append(st.cacheKeys, key)
	}
	st.cache[key] = text
	for (len(st.cache) > tgsMaxCache || len(st.cacheKeys) > tgsMaxCache) && len(st.cacheKeys) > 0 {
		old := st.cacheKeys[0]
		st.cacheKeys[0] = ""
		st.cacheKeys = st.cacheKeys[1:]
		if old != key {
			delete(st.cache, old)
			delete(st.asked, old)
		}
	}
	if len(st.cacheKeys) == 0 {
		st.cacheKeys = nil
	} else if cap(st.cacheKeys) > tgsMaxCache*2 && len(st.cacheKeys) <= tgsMaxCache {
		st.cacheKeys = append([]string(nil), st.cacheKeys...)
	}
	return true
}

func (st *tgsState) markAskedLocked(key string) {
	if st.asked == nil {
		st.asked = map[string]bool{}
	}
	if st.asked[key] {
		return
	}
	st.asked[key] = true
	st.askedKeys = append(st.askedKeys, key)
	for (len(st.asked) > tgsMaxAsked || len(st.askedKeys) > tgsMaxAsked) && len(st.askedKeys) > 0 {
		old := st.askedKeys[0]
		st.askedKeys[0] = ""
		st.askedKeys = st.askedKeys[1:]
		if old != key {
			delete(st.asked, old)
		}
	}
	if len(st.askedKeys) == 0 {
		st.askedKeys = nil
	} else if cap(st.askedKeys) > tgsMaxAsked*2 && len(st.askedKeys) <= tgsMaxAsked {
		st.askedKeys = append([]string(nil), st.askedKeys...)
	}
}

var tgsStates sync.Map // *App -> *tgsState

func (a *App) tgs() *tgsState {
	if v, ok := tgsStates.Load(a); ok {
		return v.(*tgsState)
	}
	st := &tgsState{
		cache:    map[string]api.ToolGroupSummaryText{},
		asked:    map[string]bool{},
		herdrOff: map[string]bool{},
		almaQ:    map[string][]api.ToolGroupSummarySegment{},
		herdrQ:   map[string]*tgsHerdrBatch{},
	}
	actual, _ := tgsStates.LoadOrStore(a, st)
	return actual.(*tgsState)
}

// tgsSegmentKey computes `<scope>:<first 16 hex chars of SHA-256(scope + ":" + join(ids, "|"))>`,
// identical to server-go, electron, iOS, and Android.
func tgsSegmentKey(scope string, ids []string) string {
	var stack [256]byte
	n := 0
	// Fast path: assemble directly into stack buffer when small enough.
	fit := len(scope)+1 <= len(stack)
	var b []byte
	if fit {
		b = stack[:0]
		b = append(b, scope...)
		b = append(b, ':')
	}
	count := 0
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if fit {
			extra := len(id)
			if count > 0 {
				extra++
			}
			if len(b)+extra <= len(stack) {
				if count > 0 {
					b = append(b, '|')
				}
				b = append(b, id...)
			} else {
				fit = false
			}
		}
		count++
		n += len(id) + 1
	}
	if count == 0 {
		return ""
	}
	var sum [sha256.Size]byte
	if fit {
		sum = sha256.Sum256(b)
	} else {
		h := sha256.New()
		h.Write([]byte(scope))
		h.Write([]byte{':'})
		first := true
		for _, id := range ids {
			id = strings.TrimSpace(id)
			if id == "" {
				continue
			}
			if !first {
				h.Write([]byte{'|'})
			}
			first = false
			h.Write([]byte(id))
		}
		h.Sum(sum[:0])
	}
	var out [32]byte
	if len(scope)+1+16 <= len(out) {
		pos := copy(out[:], scope)
		out[pos] = ':'
		hex.Encode(out[pos+1:pos+17], sum[:8])
		return string(out[:pos+17])
	}
	return scope + ":" + hex.EncodeToString(sum[:8])
}

// tgsPick picks the localized summary text for UI language lang.
func tgsPick(s api.ToolGroupSummaryText, lang string) string {
	l := strings.ToLower(lang)
	switch {
	case strings.HasPrefix(l, "zh"):
		if s.Zh != "" {
			return s.Zh
		}
	case strings.HasPrefix(l, "ja"):
		if s.Ja != "" {
			return s.Ja
		}
	case strings.HasPrefix(l, "ru"):
		if s.Ru != "" {
			return s.Ru
		}
	case strings.HasPrefix(l, "ko"):
		if s.Ko != "" {
			return s.Ko
		}
	}
	if s.En != "" {
		return s.En
	}
	if s.Zh != "" {
		return s.Zh
	}
	if s.Ja != "" {
		return s.Ja
	}
	if s.Ru != "" {
		return s.Ru
	}
	return s.Ko
}

func tgsParseMap(m map[string]any) (api.ToolGroupSummaryText, bool) {
	if m == nil {
		return api.ToolGroupSummaryText{}, false
	}
	str := func(k string) string { s, _ := m[k].(string); return strings.TrimSpace(s) }
	t := api.ToolGroupSummaryText{
		En: str("en"),
		Zh: str("zh"),
		Ja: str("ja"),
		Ru: str("ru"),
		Ko: str("ko"),
	}
	if t.En == "" && t.Zh == "" && t.Ja == "" && t.Ru == "" && t.Ko == "" {
		return t, false
	}
	return t, true
}

func (a *App) tgsPut(key string, text api.ToolGroupSummaryText) {
	if key == "" || (text.En == "" && text.Zh == "" && text.Ja == "" && text.Ru == "" && text.Ko == "") {
		return
	}
	st := a.tgs()
	st.mu.Lock()
	changed := st.putLocked(key, text)
	st.mu.Unlock()
	if changed {
		a.update(func() {})
	}
}

// tgsOnAlmaEvent handles `/ws/threads` `tool_group_summary` events.
func (a *App) tgsOnAlmaEvent(raw json.RawMessage) {
	var ev struct {
		SegmentKey string                   `json:"segmentKey"`
		Summaries  api.ToolGroupSummaryText `json:"summaries"`
	}
	if json.Unmarshal(raw, &ev) != nil || ev.SegmentKey == "" {
		return
	}
	a.tgsPut(ev.SegmentKey, ev.Summaries)
}

// tgsOnHerdrEvent handles `/ws/herdr/chat` `step_summary` events.
func (a *App) tgsOnHerdrEvent(segmentKey string, sums map[string]any) {
	if t, ok := tgsParseMap(sums); ok {
		a.tgsPut(segmentKey, t)
	}
}

// tgsAlmaFor returns the persisted localized summary for a settled Alma Chat
// ActivitySegment, scheduling a debounced batch resolve on cache miss.
func (a *App) tgsAlmaFor(m *api.Message, g *msgGroup, settled bool) string {
	if a == nil || m == nil || g == nil {
		return ""
	}
	// The key is a hash of every call's id: made again only when an id
	// changed, as this is asked for each run in sight on every frame.
	n, same := 0, true
	for _, ph := range g.phases {
		for _, idx := range ph.items {
			if idx < 0 || idx >= len(m.Message.Parts) {
				continue
			}
			pt := &m.Message.Parts[idx]
			if pt.IsTool() && pt.ToolCallID != "" {
				if same = same && n < len(g.tgsIDs) && g.tgsIDs[n] == pt.ToolCallID; !same {
					g.tgsIDs = append(g.tgsIDs[:n], pt.ToolCallID)
				}
				n++
			}
		}
	}
	if n == 0 {
		return ""
	}
	ids := g.tgsIDs[:n]
	if !same || len(g.tgsIDs) != n || g.tgsKey == "" {
		g.tgsIDs, g.tgsKey = ids, tgsSegmentKey("alma", ids)
	}
	key := g.tgsKey
	if key == "" {
		return ""
	}
	st := a.tgs()
	st.mu.Lock()
	if hit, ok := st.cache[key]; ok {
		st.mu.Unlock()
		return tgsPick(hit, i18n.Language())
	}
	if !settled || st.almaOff || st.asked[key] || a.client == nil {
		st.mu.Unlock()
		return ""
	}
	st.markAskedLocked(key)
	idsCopy := append([]string(nil), ids...)
	st.almaQ[m.ThreadID] = append(st.almaQ[m.ThreadID], api.ToolGroupSummarySegment{
		SegmentKey:  key,
		MessageID:   m.ID,
		ToolCallIDs: idsCopy,
	})
	if st.almaTimer == nil {
		st.almaTimer = time.AfterFunc(40*time.Millisecond, a.tgsFlushAlma)
	}
	st.mu.Unlock()
	return ""
}

func (a *App) tgsFlushAlma() {
	st := a.tgs()
	st.mu.Lock()
	st.almaTimer = nil
	batches := st.almaQ
	st.almaQ = map[string][]api.ToolGroupSummarySegment{}
	st.mu.Unlock()

	client := a.client
	if client == nil || len(batches) == 0 {
		return
	}
	for threadID, segs := range batches {
		if len(segs) == 0 {
			continue
		}
		go func(tid string, list []api.ToolGroupSummarySegment) {
			ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
			defer cancel()
			resp, err := client.ToolGroupSummariesBatch(ctx, tid, list, true)
			if err != nil {
				if strings.Contains(err.Error(), "404") {
					st.mu.Lock()
					st.almaOff = true
					st.mu.Unlock()
				}
				return
			}
			if resp == nil {
				return
			}
			changed := false
			st.mu.Lock()
			for k, v := range resp.Summaries {
				if st.putLocked(k, v) {
					changed = true
				}
			}
			st.mu.Unlock()
			if changed {
				a.update(func() {})
			}
		}(threadID, segs)
	}
}

func tgsHerdrToolArg(t *herdr.ToolCall) string {
	if t == nil || len(t.Input) == 0 {
		return ""
	}
	for _, k := range []string{"toolSummary", "description", "command", "CommandLine", "file_path", "filePath", "TargetFile", "path", "pattern", "query", "url", "prompt"} {
		if s := herdr.ChatFirstString(k, t.Input); s != "" {
			return hdcClip(strings.Join(strings.Fields(s), " "), 90)
		}
	}
	return ""
}

// tgsHerdrFor returns the persisted localized summary for a settled Herdr Chat
// steps group, scheduling a debounced batch resolve on cache miss.
func (a *App) tgsHerdrFor(sel *hdcSel, items []herdr.ChatItem, settled bool) string {
	if a == nil || len(items) == 0 {
		return ""
	}
	// Collect only tool IDs first so cache hits and already-asked groups skip
	// building payload structs and running strings.Fields on tool args every frame.
	var idBuf [16]string
	ids := idBuf[:0]
	for i := range items {
		it := &items[i]
		if it.Kind != herdr.KindTool || it.Tool == nil {
			continue
		}
		id := it.Tool.ID
		if id == "" {
			id = it.ID
		}
		if id != "" {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		return ""
	}
	key := tgsSegmentKey("herdr", ids)
	if key == "" {
		return ""
	}
	st := a.tgs()
	st.mu.Lock()
	if hit, ok := st.cache[key]; ok {
		st.mu.Unlock()
		return tgsPick(hit, i18n.Language())
	}
	if !settled || sel == nil || sel.Backend == nil || st.herdrOff[sel.HostID] || st.asked[key] {
		st.mu.Unlock()
		return ""
	}
	st.markAskedLocked(key)
	var tools []tgsHerdrToolPayload
	var thinking []string
	for i := range items {
		it := &items[i]
		switch it.Kind {
		case herdr.KindThinking:
			if txt := strings.TrimSpace(it.Text); txt != "" && len(thinking) < 3 {
				thinking = append(thinking, hdcClip(txt, 240))
			}
		case herdr.KindTool:
			if it.Tool == nil {
				continue
			}
			id := it.Tool.ID
			if id == "" {
				id = it.ID
			}
			if len(tools) < 24 {
				tools = append(tools, tgsHerdrToolPayload{
					ID:      id,
					Name:    it.Tool.Name,
					Summary: hdcClip(strings.TrimSpace(it.Tool.Summary), 120),
					Arg:     tgsHerdrToolArg(it.Tool),
					IsError: it.Tool.IsError,
				})
			}
		}
	}
	bKey := sel.HostID + "\x00" + sel.Pane.ID
	batch := st.herdrQ[bKey]
	if batch == nil {
		batch = &tgsHerdrBatch{
			hostID:    sel.HostID,
			paneID:    sel.Pane.ID,
			sessionID: sel.Pane.SessionID,
			backend:   sel.Backend,
		}
		st.herdrQ[bKey] = batch
	}
	batch.groups = append(batch.groups, tgsHerdrGroupPayload{
		SegmentKey:  key,
		FirstItemID: items[0].ID,
		Tools:       tools,
		Thinking:    thinking,
	})
	if st.herdrTimer == nil {
		st.herdrTimer = time.AfterFunc(40*time.Millisecond, a.tgsFlushHerdr)
	}
	st.mu.Unlock()
	return ""
}

func (a *App) tgsFlushHerdr() {
	st := a.tgs()
	st.mu.Lock()
	st.herdrTimer = nil
	batches := st.herdrQ
	st.herdrQ = map[string]*tgsHerdrBatch{}
	st.mu.Unlock()

	for _, b := range batches {
		if b == nil || b.backend == nil || len(b.groups) == 0 {
			continue
		}
		go a.tgsRunHerdrBatch(b, true, 0)
	}
}

func (a *App) tgsRunHerdrBatch(b *tgsHerdrBatch, generate bool, pollAttempt int) {
	ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
	defer cancel()
	body := map[string]any{
		"pane_id":    b.paneID,
		"session_id": b.sessionID,
		"generate":   generate,
		"groups":     b.groups,
	}
	res, err := b.backend.Post(ctx, "/api/herdr/step-summaries", body)
	if err != nil {
		return
	}
	st := a.tgs()
	if res.Status == 404 {
		st.mu.Lock()
		st.herdrOff[b.hostID] = true
		st.mu.Unlock()
		return
	}
	if !res.OK {
		return
	}
	m, _ := res.JSON.(map[string]any)
	if m == nil {
		return
	}
	changed := false
	if rawSums, ok := m["summaries"].(map[string]any); ok {
		st.mu.Lock()
		for k, v := range rawSums {
			if vm, ok := v.(map[string]any); ok {
				if parsed, ok := tgsParseMap(vm); ok {
					if st.putLocked(k, parsed) {
						changed = true
					}
				}
			}
		}
		st.mu.Unlock()
	}
	if changed {
		a.update(func() {})
	}
	// Fallback read-only poll for contexts without a live /ws/herdr/chat push
	// (e.g., subagent sheets or a momentary WS reconnect), capped at 2 polls.
	if pollAttempt >= 2 {
		return
	}
	rawPending, _ := m["pending"].([]any)
	if len(rawPending) == 0 {
		return
	}
	pendingSet := map[string]bool{}
	for _, x := range rawPending {
		if s, ok := x.(string); ok && s != "" {
			pendingSet[s] = true
		}
	}
	delay := 3500 * time.Millisecond
	if pollAttempt == 1 {
		delay = 6 * time.Second
	}
	time.AfterFunc(delay, func() {
		if a.ctx.Err() != nil {
			return
		}
		var still []tgsHerdrGroupPayload
		st.mu.Lock()
		for _, g := range b.groups {
			if pendingSet[g.SegmentKey] {
				if _, ok := st.cache[g.SegmentKey]; !ok {
					still = append(still, tgsHerdrGroupPayload{SegmentKey: g.SegmentKey})
				}
			}
		}
		st.mu.Unlock()
		if len(still) == 0 {
			return
		}
		next := *b
		next.groups = still
		a.tgsRunHerdrBatch(&next, false, pollAttempt+1)
	})
}
