package herdr

import (
	"context"
	"errors"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sync"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/httpx"
)

// TranscriptFor is herdr's transcriptFor(pane) in Node
// (nodebridge.Client.HerdrTranscript, B83): the pane's session file, or the
// lookup's error code; found is false when Node has no herdr service.
type TranscriptFor func(ctx context.Context, pane string) (path, format, sessionID, code string, found bool, err error)

// chatState is what the chat routes keep across requests, as Node's
// service does: the image store's seen names and the model reader's caches.
type chatState struct {
	once   sync.Once
	images *herdrtranscript.ImageStore
	models *herdrtranscript.ModelReader
}

func (s *Service) chatInit() {
	s.chat.once.Do(func() {
		s.chat.images = herdrtranscript.NewImageStore(filepath.Join(s.dir(), "images"))
		if s.chat.models == nil {
			s.chat.models = herdrtranscript.NewModelReader()
		}
	})
}

// transcript asks Node for the pane's session file. ok=false defers; an
// answer with code is sent as the routes' lookup error.
func (s *Service) transcript(w http.ResponseWriter, r *http.Request, withDetail bool) (q map[string]string, t *herdrtranscript.Transcript, sessionID string, ok bool) {
	q, ok = paneQuery(r)
	if !ok {
		return nil, nil, "", false
	}
	path, format, sessionID, code, found, err := s.Transcript(r.Context(), q["pane"])
	if err != nil || !found {
		return nil, nil, "", false
	}
	if code != "" {
		e := obj("code", code, "message", "no chat transcript for this pane")
		// What a Codex pane's lookup tried (the chat route only); Node adds it itself.
		if withDetail && s.Runtime != nil {
			if d := s.Runtime.Transcripts.For(q["pane"]).Detail; d != nil {
				e.Set("detail", d.JSON())
			}
		}
		httpx.JSON(w, r, http.StatusOK, obj("error", e))
		return nil, nil, "", true
	}
	if !chatFormat(format) {
		return nil, nil, "", false
	}
	s.chatInit()
	return q, &herdrtranscript.Transcript{Path: path, Format: format, Images: s.chat.images}, sessionID, true
}

// chatFormat is whether a pane's session file is one the chat reads:
// what the phone draws from it, GET /api/herdr/sent serves from too.
func chatFormat(format string) bool {
	switch format {
	case herdrtranscript.Claude, herdrtranscript.Pi, herdrtranscript.Codex, herdrtranscript.Agy, herdrtranscript.OpenCode, herdrtranscript.Grok, herdrtranscript.CodeBuddy:
		return true
	}
	return false
}

// queryInt is `q[k] !== undefined ? Number.parseInt(q[k], 10) : NaN`.
func queryInt(q map[string]string, k string) (float64, bool) {
	raw, has := q[k]
	if !has {
		return 0, false
	}
	return herdrtranscript.ParseInt(raw)
}

// offsetOf is a finite JS number as a file offset: negative stays -1, one
// past any file stays past it.
func offsetOf(n float64) int64 {
	switch {
	case n < 0:
		return -1
	case n > 1<<62:
		return 1 << 62
	}
	return int64(n)
}

// beforeOf is `before` as the routes read it: -1 when absent or not a
// finite number.
func beforeOf(q map[string]string) int64 {
	n, ok := queryInt(q, "before")
	if !ok || math.IsInf(n, 0) {
		return -1
	}
	return offsetOf(n)
}

// clampInt is index.ts's clampInt.
func clampInt(q map[string]string, k string, fallback, lo, hi int) int {
	n, ok := herdrtranscript.ParseInt(q[k])
	if !ok || math.IsInf(n, 0) {
		return fallback
	}
	return int(math.Min(float64(hi), math.Max(float64(lo), n)))
}

// home is os.homedir(); "" defers.
func home() string {
	h, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return h
}

// chatPage is GET /api/herdr/chat.
func (s *Service) chatPage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Transcript == nil {
		return httpx.ErrDefer
	}
	q, t, sessionID, ok := s.transcript(w, r, true)
	if !ok {
		return httpx.ErrDefer
	}
	if t == nil {
		return nil
	}
	h := home()
	if h == "" {
		return readFailed(w, r, errors.New("no home folder"))
	}
	// Errors (read_failed in Node, with Node's message) are Node's to send,
	// or, with Node's herdr routes off, this route's (readFailed).
	var page *herdrtranscript.Page
	var err error
	// An agy rewind that only its index shows yet (Discord: OLIVERRRR).
	if t.Format == herdrtranscript.Agy {
		if _, err := t.AgyIndexed(herdrtranscript.AgyIndexEntry(t.Path), nil); err != nil {
			return readFailed(w, r, err)
		}
	}
	if _, hasBefore := q["before"]; !hasBefore {
		if since, ok := queryInt(q, "since"); ok && !math.IsInf(since, 0) {
			if page, err = t.ReadSince(offsetOf(since), 2000, 32<<20); err != nil {
				return readFailed(w, r, err)
			}
		}
	}
	if page == nil {
		if page, err = t.ReadBefore(beforeOf(q), clampInt(q, "limit", 60, 1, 400)); err != nil {
			return readFailed(w, r, err)
		}
	}
	if t.Format == herdrtranscript.Claude {
		if _, err := herdrtranscript.SettleBackgroundSubagents(t.Path, page.Items, s.clock()); err != nil {
			return readFailed(w, r, err)
		}
	}
	queued, err := t.PendingQueue()
	if err != nil {
		return readFailed(w, r, err)
	}
	var asked []string
	if s.Runtime != nil {
		asked = s.Runtime.agyQueue.askedOf(q["pane"])
	}
	markEditable(queued, asked)
	if t.Format == herdrtranscript.Agy && s.Runtime != nil {
		if waiting, ok := s.Runtime.agyQueued(q["pane"], agyQueueLook); ok {
			queued = waiting
		}
	}
	todos, err := t.LatestTodos()
	if err != nil {
		return readFailed(w, r, err)
	}
	settings, err := t.AgentSettings()
	if err != nil {
		return readFailed(w, r, err)
	}
	var models any
	if t.Format == herdrtranscript.Claude {
		m, err := s.chat.models.Get(t.Path, sessionID, settings.Cwd)
		if err != nil {
			return readFailed(w, r, err)
		}
		if m != nil {
			models = m.JS()
		}
	}
	// A rewound agy conversation is another branch: a client holding the
	// abandoned one takes this page in place of what it has.
	if sessionID, err = branchSession(t, sessionID); err != nil {
		return readFailed(w, r, err)
	}
	httpx.JSON(w, r, http.StatusOK, obj(
		"session_id", sessionID,
		"page", page.JS(),
		"queued", herdrtranscript.QueueJS(queued),
		"todos", herdrtranscript.TodosJS(todos),
		"settings", settings.JS(models),
		"home", h,
		"file", t.Path,
	))
	return nil
}

// subagentPage is GET /api/herdr/subagent.
func (s *Service) subagentPage(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Transcript == nil {
		return httpx.ErrDefer
	}
	q, t, _, ok := s.transcript(w, r, false)
	if !ok {
		return httpx.ErrDefer
	}
	if t == nil {
		return nil
	}
	// pi's subagents (pi-subagents) are pi sessions of their own; Claude
	// Code's are sidechain files.
	pi := t.Format == herdrtranscript.Pi
	find := herdrtranscript.FindClaudeSubagent
	if pi {
		find = herdrtranscript.FindPiSubagent
	}
	agent, err := find(t.Path, q["tool"])
	if err != nil {
		return readFailed(w, r, err)
	}
	if agent == nil {
		httpx.JSON(w, r, http.StatusOK, obj("error", obj("code", "subagent_not_found", "message", "no transcript for this subagent")))
		return nil
	}
	sub := &herdrtranscript.Transcript{Path: agent.File, Sidechain: true, Images: s.chat.images}
	if pi {
		sub = &herdrtranscript.Transcript{Path: agent.File, Format: herdrtranscript.Pi, Images: s.chat.images}
	}
	page, err := sub.ReadBefore(beforeOf(q), clampInt(q, "limit", 200, 1, 400))
	if err != nil {
		return readFailed(w, r, err)
	}
	httpx.JSON(w, r, http.StatusOK, obj("agent", agent.JS(), "page", page.JS()))
	return nil
}

// readFailed is the chat routes' read_failed: Node's to send while Node
// serves herdr, this route's when herdr runs on Go alone. Handed to Node
// then, the request found no route and the chat said "HTTP 404" (Discord:
// Zhu_Low_Key).
func readFailed(w http.ResponseWriter, r *http.Request, err error) error {
	if !herdrtranscript.Lenient() {
		return httpx.ErrDefer
	}
	msg := "read failed"
	if err != nil {
		msg = err.Error()
	}
	httpx.JSON(w, r, http.StatusOK, obj("error", obj("code", "read_failed", "message", msg)))
	return nil
}
