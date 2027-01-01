// Package smartclassify groups Alma Chat threads and Herdr Chat sessions into
// concise, task-oriented semantic categories using the configured tool model.
//
// Two-phase anti-drift clustering:
//   - Full recluster (or initial run): sends up to 60 recent unlocked sessions
//     to the tool model to produce 2–7 mutually exclusive categories by what
//     each session is actually working on, then incrementally assigns any
//     remaining sessions in batches of 40 against that fixed taxonomy.
//   - Incremental update: computes a content fingerprint per session and skips
//     unchanged or user-locked sessions. Only dirty/new sessions are sent, and
//     the prompt strongly prefers existing categories so the sidebar stays
//     stable instead of drifting on every refresh.
//
// State is persisted as JSON on disk (atomic temp-file rename) and broadcast
// over WebSocket so Desktop, iOS, and Android share one classification view.
package smartclassify

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the route kill-switch group for Alma's /api/smart-categories routes.
const Group = "smart-classify"

// ErrNoModel indicates no tool model is configured or auto-detected.
var ErrNoModel = errors.New("no tool model configured")

const (
	stateVersion       = 1
	maxCategories      = 8
	maxReclusterBatch  = 60
	maxIncrBatch       = 40
	maxTotalSessions   = 120
	maxCategoryIDLen   = 64
	maxCategoryNameLen = 40
	maxDescLen         = 120
	maxSnippetChars    = 240
)

var (
	catIDRe    = lazyre.New(`^[a-zA-Z0-9_-]+$`)
	validIcons = map[string]bool{
		"bug":      true,
		"sparkles": true,
		"code":     true,
		"rocket":   true,
		"book":     true,
		"palette":  true,
		"wrench":   true,
		"message":  true,
		"layers":   true,
	}
)

// Category is one semantic bucket produced by the tool model (or renamed by the user).
type Category struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Icon        string `json:"icon"`
	Description string `json:"description,omitempty"`
	Order       int    `json:"order"`
}

// Assignment maps one session (threadId or Herdr tabId) to a Category.
type Assignment struct {
	CategoryID  string `json:"categoryId"`
	Fingerprint string `json:"fingerprint"`
	AssignedAt  int64  `json:"assignedAt"`
	Locked      bool   `json:"locked,omitempty"`
}

// State is the persisted and wire JSON representation of smart categories.
type State struct {
	Version     int                   `json:"version"`
	Categories  []Category            `json:"categories"`
	Assignments map[string]Assignment `json:"assignments"`
	UpdatedAt   int64                 `json:"updatedAt"`
	Model       string                `json:"model,omitempty"`
	Running     bool                  `json:"running"`
	Error       string                `json:"error,omitempty"`
	ErrorCode   string                `json:"errorCode,omitempty"`
}

// SessionInput is the lightweight per-session summary fed to the tool model.
type SessionInput struct {
	ID        string
	Title     string
	Workspace string
	Agent     string
	Snippet   string
	Labels    []string
	UpdatedAt int64
}

// GenerateFunc calls the tool model and returns (text, modelID, err).
// Returning ErrNoModel marks ErrorCode="no_tool_model".
type GenerateFunc func(ctx context.Context, system, prompt string) (text string, model string, err error)

// CollectFunc returns active sessions (newest first, up to maxTotalSessions)
// and the full set of still-existing session IDs for stale assignment pruning.
// If allActiveIDs is nil/empty, pruning is skipped so offline/empty moments do
// not wipe cached assignments.
type CollectFunc func(ctx context.Context) (sessions []SessionInput, allActiveIDs map[string]bool, err error)

// Service owns one smart-classification store (either Alma Chat or Herdr Chat).
type Service struct {
	// Kind is "alma" or "herdr" (used in prompts and logs).
	Kind string
	// StateFile is the disk path for JSON persistence (empty = in-memory only).
	StateFile string
	// Collect gathers session inputs to classify.
	Collect CollectFunc
	// Generate calls the configured tool model.
	Generate GenerateFunc
	// DefaultLanguage resolves the user's preferred UI language (e.g. "zh", "en", "ja", "ko").
	DefaultLanguage func(ctx context.Context) string
	// OnChange is called after every state transition (start, finish, edit).
	OnChange func(state State)
	// Now returns the current time (default time.Now).
	Now func() time.Time

	mu     sync.Mutex
	loaded bool
	state  State

	// Debounced background trigger state.
	debounceMu    sync.Mutex
	debounceTimer *time.Timer
	lastAutoAt    int64
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func emptyState() State {
	return State{
		Version:     stateVersion,
		Categories:  []Category{},
		Assignments: map[string]Assignment{},
	}
}

func cloneState(in State) State {
	out := in
	out.Version = stateVersion
	out.Categories = make([]Category, len(in.Categories))
	copy(out.Categories, in.Categories)
	out.Assignments = make(map[string]Assignment, len(in.Assignments))
	for k, v := range in.Assignments {
		out.Assignments[k] = v
	}
	return out
}

func (s *Service) loadLocked() {
	if s.loaded {
		return
	}
	s.loaded = true
	s.state = emptyState()
	if s.StateFile == "" {
		return
	}
	raw, err := os.ReadFile(s.StateFile)
	if err != nil {
		return
	}
	var disk State
	if err := json.Unmarshal(raw, &disk); err != nil {
		return
	}
	s.state = sanitizeState(disk)
	s.state.Running = false // never restore stale in-flight flag after restart
}

func sanitizeState(in State) State {
	out := emptyState()
	out.UpdatedAt = in.UpdatedAt
	out.Model = strings.TrimSpace(in.Model)
	out.Error = strings.TrimSpace(in.Error)
	out.ErrorCode = strings.TrimSpace(in.ErrorCode)
	seen := map[string]bool{}
	for _, c := range in.Categories {
		clean, ok := cleanCategory(c)
		if !ok || seen[clean.ID] {
			continue
		}
		seen[clean.ID] = true
		out.Categories = append(out.Categories, clean)
	}
	sortCategories(out.Categories)
	for i := range out.Categories {
		out.Categories[i].Order = i
	}
	for sid, a := range in.Assignments {
		sid = strings.TrimSpace(sid)
		if sid == "" || !seen[a.CategoryID] {
			continue
		}
		out.Assignments[sid] = Assignment{
			CategoryID:  a.CategoryID,
			Fingerprint: strings.TrimSpace(a.Fingerprint),
			AssignedAt:  a.AssignedAt,
			Locked:      a.Locked,
		}
	}
	return out
}

func (s *Service) saveDiskLocked() {
	if s.StateFile == "" {
		return
	}
	snap := cloneState(s.state)
	snap.Running = false
	data, err := json.Marshal(snap)
	if err != nil {
		return
	}
	dir := filepath.Dir(s.StateFile)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp := s.StateFile + ".tmp"
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		return
	}
	_ = os.Rename(tmp, s.StateFile)
}

func (s *Service) emit(st State) {
	if s.OnChange != nil {
		s.OnChange(st)
	}
}

// Snapshot returns a thread-safe copy of the current state.
func (s *Service) Snapshot() State {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return cloneState(s.state)
}

// StateObject converts a State into a *jsonx.Object for /ws/herdr or /ws/threads.
func StateObject(st State) *jsonx.Object {
	b, err := json.Marshal(cloneState(st))
	if err != nil {
		return jsonx.NewObject()
	}
	v, err := jsonx.Parse(b)
	if err != nil {
		return jsonx.NewObject()
	}
	if o, ok := jsonx.AsObject(v); ok {
		return o
	}
	return jsonx.NewObject()
}

// SnapshotObject returns Snapshot() as *jsonx.Object.
func (s *Service) SnapshotObject() *jsonx.Object {
	return StateObject(s.Snapshot())
}

// HasCategories reports whether the user has already populated smart categories.
// Used to gate automatic incremental classification so users who never use Smart
// mode incur zero background tool-model calls.
func (s *Service) HasCategories() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.loadLocked()
	return len(s.state.Categories) > 0
}

// ScheduleIncremental gently queues a debounced incremental update if the user
// already has smart categories populated. Coalesces bursts and rate-limits to
// at most once per 30 seconds.
func (s *Service) ScheduleIncremental() {
	if !s.HasCategories() {
		return
	}
	s.debounceMu.Lock()
	defer s.debounceMu.Unlock()
	nowMs := s.now().UnixMilli()
	delay := 5 * time.Second
	if elapsed := time.Duration(nowMs-s.lastAutoAt) * time.Millisecond; s.lastAutoAt > 0 && elapsed < 30*time.Second {
		delay = 30*time.Second - elapsed
	}
	if s.debounceTimer != nil {
		s.debounceTimer.Stop()
	}
	s.debounceTimer = time.AfterFunc(delay, func() {
		s.debounceMu.Lock()
		s.lastAutoAt = s.now().UnixMilli()
		s.debounceMu.Unlock()
		_, _ = s.Classify(context.Background(), "incremental", "")
	})
}

// Assign manually moves sessionID to categoryID (setting Locked=true), or
// removes its assignment when categoryID is empty.
func (s *Service) Assign(sessionID, categoryID string) (State, error) {
	sessionID = strings.TrimSpace(sessionID)
	categoryID = strings.TrimSpace(categoryID)
	if sessionID == "" {
		return s.Snapshot(), errors.New("id is required")
	}
	s.mu.Lock()
	s.loadLocked()
	if categoryID == "" {
		delete(s.state.Assignments, sessionID)
	} else {
		found := false
		for _, c := range s.state.Categories {
			if c.ID == categoryID {
				found = true
				break
			}
		}
		if !found {
			snap := cloneState(s.state)
			s.mu.Unlock()
			return snap, errors.New("unknown categoryId")
		}
		prev := s.state.Assignments[sessionID]
		s.state.Assignments[sessionID] = Assignment{
			CategoryID:  categoryID,
			Fingerprint: prev.Fingerprint,
			AssignedAt:  s.now().UnixMilli(),
			Locked:      true,
		}
	}
	s.state.UpdatedAt = s.now().UnixMilli()
	s.saveDiskLocked()
	snap := cloneState(s.state)
	s.mu.Unlock()
	s.emit(snap)
	return snap, nil
}

// Rename changes a category's display name.
func (s *Service) Rename(categoryID, name string) (State, error) {
	categoryID = strings.TrimSpace(categoryID)
	clean := cleanText(name, maxCategoryNameLen)
	if categoryID == "" || clean == "" {
		return s.Snapshot(), errors.New("id and name are required")
	}
	s.mu.Lock()
	s.loadLocked()
	found := false
	for i := range s.state.Categories {
		if s.state.Categories[i].ID == categoryID {
			s.state.Categories[i].Name = clean
			found = true
			break
		}
	}
	if !found {
		snap := cloneState(s.state)
		s.mu.Unlock()
		return snap, errors.New("unknown category id")
	}
	s.state.UpdatedAt = s.now().UnixMilli()
	s.saveDiskLocked()
	snap := cloneState(s.state)
	s.mu.Unlock()
	s.emit(snap)
	return snap, nil
}

// Remove deletes a category and unassigns its members.
func (s *Service) Remove(categoryID string) (State, error) {
	categoryID = strings.TrimSpace(categoryID)
	if categoryID == "" {
		return s.Snapshot(), errors.New("id is required")
	}
	s.mu.Lock()
	s.loadLocked()
	next := make([]Category, 0, len(s.state.Categories))
	for _, c := range s.state.Categories {
		if c.ID != categoryID {
			next = append(next, c)
		}
	}
	for i := range next {
		next[i].Order = i
	}
	s.state.Categories = next
	for sid, a := range s.state.Assignments {
		if a.CategoryID == categoryID {
			delete(s.state.Assignments, sid)
		}
	}
	s.state.UpdatedAt = s.now().UnixMilli()
	s.saveDiskLocked()
	snap := cloneState(s.state)
	s.mu.Unlock()
	s.emit(snap)
	return snap, nil
}

// Fingerprint computes a stable 12-hex content hash for one session.
func Fingerprint(in SessionInput) string {
	h := sha1.New()
	writePart := func(s string) {
		h.Write([]byte(strings.TrimSpace(s)))
		h.Write([]byte{0})
	}
	writePart(in.Title)
	writePart(in.Workspace)
	writePart(in.Agent)
	writePart(truncateRunes(strings.TrimSpace(in.Snippet), maxSnippetChars))
	if len(in.Labels) > 0 {
		ls := append([]string(nil), in.Labels...)
		sort.Strings(ls)
		writePart(strings.Join(ls, ","))
	}
	return hex.EncodeToString(h.Sum(nil))[:12]
}

// StartAsync begins classification in a background goroutine if not already
// running (or returns immediately if incremental mode finds nothing dirty).
// The returned State reflects Running=true immediately when work is dispatched.
func (s *Service) StartAsync(mode, language string) State {
	mode = normalizeMode(mode)
	s.mu.Lock()
	s.loadLocked()
	if s.state.Running {
		snap := cloneState(s.state)
		s.mu.Unlock()
		return snap
	}
	s.state.Running = true
	s.state.Error = ""
	s.state.ErrorCode = ""
	snap := cloneState(s.state)
	s.mu.Unlock()
	s.emit(snap)

	go func() {
		_, _ = s.runHeld(context.Background(), mode, language)
	}()
	return snap
}

// Classify runs classification synchronously and returns the resulting state.
func (s *Service) Classify(ctx context.Context, mode, language string) (State, error) {
	mode = normalizeMode(mode)
	s.mu.Lock()
	s.loadLocked()
	if s.state.Running {
		snap := cloneState(s.state)
		s.mu.Unlock()
		return snap, nil
	}
	s.state.Running = true
	s.state.Error = ""
	s.state.ErrorCode = ""
	snap := cloneState(s.state)
	s.mu.Unlock()
	s.emit(snap)
	return s.runHeld(ctx, mode, language)
}

func normalizeMode(mode string) string {
	if strings.EqualFold(strings.TrimSpace(mode), "recluster") {
		return "recluster"
	}
	return "incremental"
}

// runHeld executes one classification cycle assuming s.state.Running is already true.
func (s *Service) runHeld(ctx context.Context, mode, language string) (State, error) {
	finish := func(errCode, errMsg string, updated bool) State {
		s.mu.Lock()
		s.state.Running = false
		s.state.ErrorCode = errCode
		s.state.Error = errMsg
		if updated {
			s.state.UpdatedAt = s.now().UnixMilli()
			s.saveDiskLocked()
		}
		snap := cloneState(s.state)
		s.mu.Unlock()
		s.emit(snap)
		return snap
	}

	if s.Collect == nil || s.Generate == nil {
		return finish("failed", "smart classification is not configured", false), errors.New("smart classification not configured")
	}
	sessions, activeIDs, err := s.Collect(ctx)
	if err != nil {
		log.Printf("[SmartClassify:%s] collect failed: %v", s.Kind, err)
		return finish("failed", err.Error(), false), err
	}
	if len(sessions) > maxTotalSessions {
		sessions = sessions[:maxTotalSessions]
	}

	// Snapshot current state and prune stale assignments for deleted sessions.
	s.mu.Lock()
	cur := cloneState(s.state)
	pruned := false
	if len(activeIDs) > 0 {
		for sid := range cur.Assignments {
			if !activeIDs[sid] {
				delete(cur.Assignments, sid)
				pruned = true
			}
		}
	}
	if len(sessions) == 0 {
		if pruned {
			s.state.Assignments = cur.Assignments
			s.saveDiskLocked()
		}
		s.mu.Unlock()
		return finish("", "", pruned), nil
	}
	s.mu.Unlock()

	// Resolve language hint.
	lang := strings.TrimSpace(language)
	if lang == "" && s.DefaultLanguage != nil {
		lang = strings.TrimSpace(s.DefaultLanguage(ctx))
	}

	// Precompute fingerprints and decide incremental vs full recluster.
	fps := make(map[string]string, len(sessions))
	for _, sess := range sessions {
		fps[sess.ID] = Fingerprint(sess)
	}
	catByID := make(map[string]Category, len(cur.Categories))
	for _, c := range cur.Categories {
		catByID[c.ID] = c
	}

	effectiveMode := mode
	if effectiveMode == "incremental" && len(cur.Categories) == 0 {
		effectiveMode = "recluster"
	}

	var nextCats []Category
	var nextAssign map[string]Assignment
	var usedModel string

	if effectiveMode == "incremental" {
		var dirty []SessionInput
		for _, sess := range sessions {
			a, ok := cur.Assignments[sess.ID]
			if ok && a.Locked && catByID[a.CategoryID].ID != "" {
				continue
			}
			if ok && a.Fingerprint == fps[sess.ID] && catByID[a.CategoryID].ID != "" {
				continue
			}
			dirty = append(dirty, sess)
		}
		if len(dirty) == 0 {
			if pruned {
				s.mu.Lock()
				s.state.Assignments = cur.Assignments
				s.mu.Unlock()
			}
			return finish("", "", pruned), nil
		}

		nextCats = append([]Category(nil), cur.Categories...)
		nextAssign = make(map[string]Assignment, len(cur.Assignments))
		for k, v := range cur.Assignments {
			nextAssign[k] = v
		}
		for start := 0; start < len(dirty); start += maxIncrBatch {
			end := min(start+maxIncrBatch, len(dirty))
			batch := dirty[start:end]
			cats, assigns, model, gerr := s.callIncremental(ctx, nextCats, batch, lang)
			if gerr != nil {
				if errors.Is(gerr, ErrNoModel) {
					return finish("no_tool_model", "No tool model configured", false), gerr
				}
				log.Printf("[SmartClassify:%s] incremental call failed: %v", s.Kind, gerr)
				return finish("failed", gerr.Error(), false), gerr
			}
			if model != "" {
				usedModel = model
			}
			nextCats = mergeCategories(nextCats, cats)
			nowMs := s.now().UnixMilli()
			validCat := catSet(nextCats)
			for _, sess := range batch {
				if cid, ok := assigns[sess.ID]; ok && validCat[cid] {
					nextAssign[sess.ID] = Assignment{
						CategoryID:  cid,
						Fingerprint: fps[sess.ID],
						AssignedAt:  nowMs,
					}
				}
			}
		}
	} else {
		// Full recluster: preserve user-locked assignments and their categories.
		lockedCats := map[string]Category{}
		nextAssign = map[string]Assignment{}
		var unlocked []SessionInput
		for _, sess := range sessions {
			if a, ok := cur.Assignments[sess.ID]; ok && a.Locked && catByID[a.CategoryID].ID != "" {
				a.Fingerprint = fps[sess.ID]
				nextAssign[sess.ID] = a
				lockedCats[a.CategoryID] = catByID[a.CategoryID]
				continue
			}
			unlocked = append(unlocked, sess)
		}
		// Keep locked assignments for older sessions not in the top 120 as well.
		for sid, a := range cur.Assignments {
			if a.Locked && catByID[a.CategoryID].ID != "" {
				if _, exists := nextAssign[sid]; !exists {
					nextAssign[sid] = a
					lockedCats[a.CategoryID] = catByID[a.CategoryID]
				}
			}
		}

		for _, c := range cur.Categories {
			if _, ok := lockedCats[c.ID]; ok {
				nextCats = append(nextCats, c)
			}
		}

		if len(unlocked) > 0 {
			firstEnd := min(len(unlocked), maxReclusterBatch)
			phase1 := unlocked[:firstEnd]
			cats, assigns, model, gerr := s.callRecluster(ctx, nextCats, phase1, lang)
			if gerr != nil {
				if errors.Is(gerr, ErrNoModel) {
					return finish("no_tool_model", "No tool model configured", false), gerr
				}
				log.Printf("[SmartClassify:%s] recluster call failed: %v", s.Kind, gerr)
				return finish("failed", gerr.Error(), false), gerr
			}
			if model != "" {
				usedModel = model
			}
			nextCats = mergeCategories(nextCats, cats)
			nowMs := s.now().UnixMilli()
			validCat := catSet(nextCats)
			for _, sess := range phase1 {
				if cid, ok := assigns[sess.ID]; ok && validCat[cid] {
					nextAssign[sess.ID] = Assignment{
						CategoryID:  cid,
						Fingerprint: fps[sess.ID],
						AssignedAt:  nowMs,
					}
				}
			}
			// Phase 2: assign overflow batches (61..120) against Phase 1 taxonomy.
			for start := firstEnd; start < len(unlocked); start += maxIncrBatch {
				end := min(start+maxIncrBatch, len(unlocked))
				batch := unlocked[start:end]
				moreCats, moreAssigns, m2, gerr := s.callIncremental(ctx, nextCats, batch, lang)
				if gerr != nil {
					log.Printf("[SmartClassify:%s] phase2 batch failed (keeping phase1): %v", s.Kind, gerr)
					break
				}
				if m2 != "" && usedModel == "" {
					usedModel = m2
				}
				nextCats = mergeCategories(nextCats, moreCats)
				validCat = catSet(nextCats)
				for _, sess := range batch {
					if cid, ok := moreAssigns[sess.ID]; ok && validCat[cid] {
						nextAssign[sess.ID] = Assignment{
							CategoryID:  cid,
							Fingerprint: fps[sess.ID],
							AssignedAt:  nowMs,
						}
					}
				}
			}
		}
	}

	// Drop empty non-locked categories and normalize order.
	usedCatCount := map[string]int{}
	for _, a := range nextAssign {
		usedCatCount[a.CategoryID]++
	}
	finalCats := make([]Category, 0, len(nextCats))
	for _, c := range nextCats {
		if usedCatCount[c.ID] > 0 {
			finalCats = append(finalCats, c)
		}
	}
	for i := range finalCats {
		finalCats[i].Order = i
	}
	validFinal := catSet(finalCats)
	for sid, a := range nextAssign {
		if !validFinal[a.CategoryID] {
			delete(nextAssign, sid)
		}
	}

	s.mu.Lock()
	s.state.Categories = finalCats
	s.state.Assignments = nextAssign
	if usedModel != "" {
		s.state.Model = usedModel
	}
	s.mu.Unlock()
	return finish("", "", true), nil
}

func (s *Service) callRecluster(ctx context.Context, pinnedCats []Category, sessions []SessionInput, lang string) ([]Category, map[string]string, string, error) {
	targetMin := 2
	targetMax := 7
	if len(sessions) <= 2 {
		targetMin, targetMax = 1, len(sessions)
	} else {
		est := int(math.Ceil(float64(len(sessions)) / 3.0))
		targetMax = min(max(est, 3), 7)
		targetMin = min(2, targetMax)
	}
	system := fmt.Sprintf(`You organize %s chat sessions into clear, mutually exclusive, task-oriented categories based on what each session is actually working on (e.g., specific feature areas, bug fixes, UI polish, releases/ops, research, daily tasks).
Rules:
1. Produce between %d and %d concise categories (never one category per session unless there are <=2 sessions).
2. Category names must be short and scannable: 2–4 words in English, or 3–8 characters in Chinese/Japanese/Korean.
3. Write category names and descriptions in %s.
4. Pick one icon key per category from ONLY this list: bug, sparkles, code, rocket, book, palette, wrench, message, layers.
5. Group by the actual topic/task, NOT mechanically by workspace name unless the sessions truly divide cleanly along those tasks.
6. Assign EVERY session id in the input to one category id.
7. Output STRICT JSON only (no markdown fences, no commentary):
{"categories":[{"id":"short_slug","name":"Category Name","icon":"code","description":"1 short phrase"}],"assignments":{"<session_id>":"<category_id>"}}`,
		kindLabel(s.Kind), targetMin, targetMax, languageDirective(lang))

	prompt := buildSessionPrompt(pinnedCats, sessions, false)
	raw, model, err := s.Generate(ctx, system, prompt)
	if err != nil {
		return nil, nil, model, err
	}
	cats, assigns, perr := parseLLMOutput(raw, pinnedCats)
	return cats, assigns, model, perr
}

func (s *Service) callIncremental(ctx context.Context, existingCats []Category, sessions []SessionInput, lang string) ([]Category, map[string]string, string, error) {
	room := max(0, maxCategories-len(existingCats))
	newRule := "Do NOT invent new categories; assign every session to the closest existing category id."
	if room > 0 {
		newRule = fmt.Sprintf("STRONGLY prefer assigning to existing category ids. Only create a new category (at most %d new) if a session clearly does not fit any existing one.", min(room, 2))
	}
	system := fmt.Sprintf(`You assign new or updated %s chat sessions into existing task categories.
Rules:
1. %s
2. Keep any new category name short (2–4 English words or 3–8 CJK characters), written in %s, with an icon from ONLY: bug, sparkles, code, rocket, book, palette, wrench, message, layers.
3. Assign EVERY input session id to a category id.
4. Output STRICT JSON only (no markdown fences, no commentary):
{"categories":[...only NEW categories if any...],"assignments":{"<session_id>":"<category_id>"}}`,
		kindLabel(s.Kind), newRule, languageDirective(lang))

	prompt := buildSessionPrompt(existingCats, sessions, true)
	raw, model, err := s.Generate(ctx, system, prompt)
	if err != nil {
		return nil, nil, model, err
	}
	cats, assigns, perr := parseLLMOutput(raw, existingCats)
	return cats, assigns, model, perr
}

func kindLabel(kind string) string {
	if kind == "herdr" {
		return "coding-agent (Herdr)"
	}
	return "AI assistant (Alma)"
}

func languageDirective(lang string) string {
	switch strings.ToLower(strings.TrimSpace(lang)) {
	case "zh", "zh-cn", "zh-hans":
		return "Simplified Chinese (简体中文)"
	case "zh-tw", "zh-hk", "zh-hant":
		return "Traditional Chinese (繁體中文)"
	case "ja", "ja-jp":
		return "Japanese (日本語)"
	case "ko", "ko-kr":
		return "Korean (한국어)"
	case "en", "en-us", "en-gb":
		return "English"
	default:
		return "the dominant language used by the session titles and snippets"
	}
}

func buildSessionPrompt(existing []Category, sessions []SessionInput, incremental bool) string {
	var b strings.Builder
	if len(existing) > 0 {
		if incremental {
			b.WriteString("Existing categories:\n")
		} else {
			b.WriteString("Pinned categories (you may reuse these ids if sessions fit them):\n")
		}
		for _, c := range existing {
			fmt.Fprintf(&b, "- id=%q name=%q icon=%q", c.ID, c.Name, c.Icon)
			if c.Description != "" {
				fmt.Fprintf(&b, " desc=%q", c.Description)
			}
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	b.WriteString("Sessions to classify:\n")
	for _, sess := range sessions {
		title := cleanText(sess.Title, 100)
		if title == "" {
			title = "(untitled)"
		}
		fmt.Fprintf(&b, "- id=%q title=%q", sess.ID, title)
		if ws := cleanText(sess.Workspace, 48); ws != "" {
			fmt.Fprintf(&b, " workspace=%q", ws)
		}
		if ag := cleanText(sess.Agent, 24); ag != "" {
			fmt.Fprintf(&b, " agent=%q", ag)
		}
		if len(sess.Labels) > 0 {
			fmt.Fprintf(&b, " labels=%q", cleanText(strings.Join(sess.Labels, ","), 60))
		}
		if sn := cleanText(sess.Snippet, maxSnippetChars); sn != "" {
			fmt.Fprintf(&b, " summary=%q", sn)
		}
		b.WriteByte('\n')
	}
	return b.String()
}

type llmPayload struct {
	Categories []struct {
		ID          string `json:"id"`
		Name        string `json:"name"`
		Icon        string `json:"icon"`
		Description string `json:"description"`
	} `json:"categories"`
	Assignments map[string]string `json:"assignments"`
}

func parseLLMOutput(raw string, existing []Category) ([]Category, map[string]string, error) {
	blob := extractJSONObject(raw)
	if blob == "" {
		return nil, nil, errors.New("tool model did not return valid JSON")
	}
	var payload llmPayload
	if err := json.Unmarshal([]byte(blob), &payload); err != nil {
		return nil, nil, fmt.Errorf("parse classification JSON: %w", err)
	}

	// Build lookup maps for existing categories (by ID and lowercase name) to prevent duplicates.
	byID := map[string]Category{}
	byName := map[string]string{} // lower(name) -> canonical id
	for _, c := range existing {
		byID[c.ID] = c
		byName[strings.ToLower(c.Name)] = c.ID
	}

	idRemap := map[string]string{}
	var newCats []Category
	for _, rawCat := range payload.Categories {
		rawID := strings.TrimSpace(rawCat.ID)
		name := cleanText(rawCat.Name, maxCategoryNameLen)
		if name == "" {
			continue
		}
		// Deduplicate against existing or already-seen categories by name or id.
		if canonID, dup := byName[strings.ToLower(name)]; dup {
			if rawID != "" {
				idRemap[rawID] = canonID
			}
			continue
		}
		if _, exists := byID[rawID]; exists && rawID != "" {
			idRemap[rawID] = rawID
			continue
		}
		cid := sanitizeCategoryID(rawID, name)
		for _, clash := byID[cid]; clash; _, clash = byID[cid] {
			cid = cid + "_2"
			if len(cid) > maxCategoryIDLen {
				cid = hashCategoryID(cid)
			}
		}
		cat := Category{
			ID:          cid,
			Name:        name,
			Icon:        normalizeIcon(rawCat.Icon),
			Description: cleanText(rawCat.Description, maxDescLen),
		}
		byID[cid] = cat
		byName[strings.ToLower(name)] = cid
		if rawID != "" && rawID != cid {
			idRemap[rawID] = cid
		}
		newCats = append(newCats, cat)
	}

	assigns := map[string]string{}
	for sid, target := range payload.Assignments {
		sid = strings.TrimSpace(sid)
		target = strings.TrimSpace(target)
		if sid == "" || target == "" {
			continue
		}
		if mapped, ok := idRemap[target]; ok {
			target = mapped
		}
		if _, ok := byID[target]; !ok {
			// Also check if model output the category name instead of its id.
			if canon, ok2 := byName[strings.ToLower(target)]; ok2 {
				target = canon
			} else {
				continue
			}
		}
		assigns[sid] = target
	}
	if len(assigns) == 0 && len(newCats) == 0 {
		return nil, nil, errors.New("tool model returned empty classification")
	}
	return newCats, assigns, nil
}

func extractJSONObject(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return ""
	}
	// Strip markdown fences if present.
	if strings.HasPrefix(s, "```") {
		if nl := strings.IndexByte(s, '\n'); nl >= 0 {
			s = s[nl+1:]
		}
		if end := strings.LastIndex(s, "```"); end >= 0 {
			s = s[:end]
		}
		s = strings.TrimSpace(s)
	}
	start := strings.IndexByte(s, '{')
	end := strings.LastIndexByte(s, '}')
	if start < 0 || end <= start {
		return ""
	}
	return s[start : end+1]
}

func cleanCategory(c Category) (Category, bool) {
	id := strings.TrimSpace(c.ID)
	if id == "" || len(id) > maxCategoryIDLen || !catIDRe.MatchString(id) {
		return Category{}, false
	}
	name := cleanText(c.Name, maxCategoryNameLen)
	if name == "" {
		return Category{}, false
	}
	return Category{
		ID:          id,
		Name:        name,
		Icon:        normalizeIcon(c.Icon),
		Description: cleanText(c.Description, maxDescLen),
		Order:       c.Order,
	}, true
}

func sanitizeCategoryID(rawID, name string) string {
	rawID = strings.TrimSpace(rawID)
	if rawID != "" && len(rawID) <= maxCategoryIDLen && catIDRe.MatchString(rawID) {
		return rawID
	}
	var b strings.Builder
	b.WriteString("cat_")
	for _, r := range strings.ToLower(rawID) {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else if unicode.IsSpace(r) {
			b.WriteByte('_')
		}
		if b.Len() >= 32 {
			break
		}
	}
	if b.Len() > 4 {
		return b.String()
	}
	return hashCategoryID(name)
}

func hashCategoryID(seed string) string {
	sum := sha1.Sum([]byte(seed))
	return "cat_" + hex.EncodeToString(sum[:])[:10]
}

func normalizeIcon(raw string) string {
	k := strings.ToLower(strings.TrimSpace(raw))
	if validIcons[k] {
		return k
	}
	return "layers"
}

func cleanText(raw string, maxRunes int) string {
	var b strings.Builder
	b.Grow(len(raw))
	space := false
	for _, r := range raw {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			if !space {
				b.WriteByte(' ')
				space = true
			}
			continue
		}
		space = false
		b.WriteRune(r)
	}
	return truncateRunes(strings.TrimSpace(b.String()), maxRunes)
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return strings.TrimSpace(string(runes[:maxRunes]))
}

func mergeCategories(base, added []Category) []Category {
	out := make([]Category, 0, len(base)+len(added))
	seen := map[string]bool{}
	seenName := map[string]bool{}
	for _, c := range base {
		if seen[c.ID] {
			continue
		}
		seen[c.ID] = true
		seenName[strings.ToLower(c.Name)] = true
		out = append(out, c)
	}
	for _, c := range added {
		if len(out) >= maxCategories {
			break
		}
		if seen[c.ID] || seenName[strings.ToLower(c.Name)] {
			continue
		}
		seen[c.ID] = true
		seenName[strings.ToLower(c.Name)] = true
		c.Order = len(out)
		out = append(out, c)
	}
	return out
}

func catSet(cats []Category) map[string]bool {
	m := make(map[string]bool, len(cats))
	for _, c := range cats {
		m[c.ID] = true
	}
	return m
}

func sortCategories(cats []Category) {
	sort.SliceStable(cats, func(i, j int) bool {
		if cats[i].Order != cats[j].Order {
			return cats[i].Order < cats[j].Order
		}
		return strings.ToLower(cats[i].Name) < strings.ToLower(cats[j].Name)
	})
}

// Register mounts GET <prefix>, POST <prefix>/classify, and PUT <prefix>.
func (s *Service) Register(r *router.Registry, group, prefix string) {
	prefix = strings.TrimRight(prefix, "/")
	r.Handle(http.MethodGet, prefix, group, false, s.handleGet)
	r.Handle(http.MethodPost, prefix+"/classify", group, true, s.handleClassify)
	r.Handle(http.MethodPut, prefix, group, true, s.handlePut)
}

func (s *Service) handleGet(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	httpx.JSON(w, r, http.StatusOK, s.SnapshotObject())
	return nil
}

func (s *Service) handleClassify(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	mode := "incremental"
	language := ""
	syncMode := false
	if len(strings.TrimSpace(string(body))) > 0 {
		o, ok := httpx.JSONBody(r, body, over)
		if !ok || !utf8.Valid(body) {
			httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
			return nil
		}
		if v, ok := o.Val("mode").(string); ok && v != "" {
			mode = v
		}
		if v, ok := o.Val("language").(string); ok && v != "" {
			language = v
		}
		if v, ok := o.Val("sync").(bool); ok {
			syncMode = v
		}
	}
	if syncMode {
		st, _ := s.Classify(r.Context(), mode, language)
		httpx.JSON(w, r, http.StatusOK, StateObject(st))
		return nil
	}
	st := s.StartAsync(mode, language)
	httpx.JSON(w, r, http.StatusOK, StateObject(st))
	return nil
}

func (s *Service) handlePut(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	o, ok := httpx.JSONBody(r, body, over)
	if !ok || !utf8.Valid(body) {
		httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": "invalid JSON body"})
		return nil
	}
	if assignRaw, has := o.Get("assign"); has {
		ao, ok := jsonx.AsObject(assignRaw)
		if !ok {
			httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": "assign must be an object"})
			return nil
		}
		id, _ := ao.Val("id").(string)
		catID, _ := ao.Val("categoryId").(string)
		st, err := s.Assign(id, catID)
		if err != nil {
			httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return nil
		}
		httpx.JSON(w, r, http.StatusOK, StateObject(st))
		return nil
	}
	if renameRaw, has := o.Get("rename"); has {
		ro, ok := jsonx.AsObject(renameRaw)
		if !ok {
			httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": "rename must be an object"})
			return nil
		}
		id, _ := ro.Val("id").(string)
		name, _ := ro.Val("name").(string)
		st, err := s.Rename(id, name)
		if err != nil {
			httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return nil
		}
		httpx.JSON(w, r, http.StatusOK, StateObject(st))
		return nil
	}
	if removeRaw, has := o.Get("remove"); has {
		var id string
		switch v := removeRaw.(type) {
		case string:
			id = v
		default:
			if ro, ok := jsonx.AsObject(v); ok {
				id, _ = ro.Val("id").(string)
			}
		}
		st, err := s.Remove(id)
		if err != nil {
			httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": err.Error()})
			return nil
		}
		httpx.JSON(w, r, http.StatusOK, StateObject(st))
		return nil
	}
	httpx.JSON(w, r, http.StatusBadRequest, map[string]any{"error": "expected assign, rename, or remove"})
	return nil
}
