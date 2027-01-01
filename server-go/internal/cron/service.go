// Package cron is cronService.ts in Go (B12): jobs.json and runs.json, the
// timers of every job (croner for cron patterns, intervals, one-shots), run
// time limits, retries, failure notices and the 8 /api/cron routes. A run
// is still started by Node: the service sends generate_response on
// /ws/threads like Node's CronService did, and asks Node (POST
// /__alma_go/cron, the bridge secret) for what lives in Node's memory or
// code: the personal agent's run observer, thread creation with the default
// workspace, a main-session prompt with its conversation context, the
// stored reply's text, Telegram/Discord delivery and posting a reply.
package cron

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"log"
	"math"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	defaultTimeoutSeconds = 600
	minTimeoutSeconds     = 30
	maxTimeoutSeconds     = 24 * 60 * 60
	orphanedRunIdleMS     = 5 * 60 * 1000
	watchdogIntervalMS    = 15_000
	maxResultLength       = 4000
)

// Service is the cron scheduler. The zero value is "not started" (Node's
// cronService === null) until Start.
type Service struct {
	DB       func() *sql.DB
	Settings func(context.Context) (*jsonx.Object, error)
	// Node calls POST /__alma_go/cron with body; long lifts the bridge's
	// 10 s timeout (deliveries).
	Node func(ctx context.Context, body any, long bool) (any, error)
	// PickModel is the model for a run neither the job nor chat.defaultModel
	// names: the automated-turn chain (a recent thread's model, the first
	// enabled one). Most people never set a default model, since every chat
	// sends the composer's, and the editor has no model field, so without
	// it every run failed with "No model configured" (Discord: humorce).
	// nil or "" keeps that failure.
	PickModel func(ctx context.Context) string

	postBackMu sync.Mutex // postback.go
	// GoOps answers an op in Go before Node is asked (G10, internal/cronops);
	// handled=false, or a nil GoOps (the kill switch), asks Node.
	GoOps func(op string, body *jsonx.Object) (out *jsonx.Object, handled bool, err error)
	// MainThread is the personal agent's main conversation ("" none): a
	// main-session job with no threadId posts there. nil: none.
	MainThread func(ctx context.Context) string
	// Bot is the bot a routine belongs to (payload.botId): its DM thread,
	// where a main-session run with no threadId posts, and its model.
	// ok false: no such bot (the run fails instead of speaking as Alma).
	// nil: payload.botId is ignored.
	Bot func(ctx context.Context, botID string) (RoutineBot, bool)
	// ThreadBot is the bot a thread speaks for ("" = the default agent),
	// so a routine asked for in a bot's chat is the bot's. nil: none.
	ThreadBot func(ctx context.Context, threadID string) string
	// OnStarted runs (in its own goroutine) each time the scheduler starts.
	OnStarted func()
	// BotCheckInRemoved runs (in its own goroutine) when someone deletes a
	// bot's check-in routine: they don't want the bot texting first.
	BotCheckInRemoved func(botID string)
	// Notify is onStateChanged: broadcastThreadSync('cron_state_changed', {}).
	Notify func()
	// WSURL is ws://127.0.0.1:<public port>/ws/threads.
	WSURL func() string
	Now   func() time.Time

	wsRetry time.Duration // the socket's redial delay (0: wsRetryDelay)

	mu      sync.Mutex
	flight  flight
	started bool
	stopped bool
	dir     string
	tz      string
	self    bool // G22: started by SelfStart; Node's first op start adopts it
	// holdMu guards hold (G22): non-nil while a self-started scheduler
	// keeps its /ws/threads socket closed, closed when it may connect.
	holdMu sync.Mutex
	hold   chan struct{}

	jobs []any
	runs []any

	activeJobs map[string]stopper
	active     map[string]*activeGen
	consumed   map[string]bool
	retry      map[string]*jsTimer
	pending    map[string]*pendingDispatch
	runThreads map[string]string
	watchdog   *jsTimer
	ws         *wsClient

	phases chan *jsonx.Object
	// live is the interval phases this loop observed (liveIntervalPhases),
	// read by nextRunAt.
	live map[string]livePhase
}

// RoutineBot is what a bot's routine run needs from the bot.
type RoutineBot struct {
	ID              string
	DMThreadID      string
	Model           string
	ReasoningEffort string
	WorkspaceID     string
}

// routineBot is the bot a job's payload.botId names; ok false when it
// names none (the default Alma agent's job).
func (s *Service) routineBot(payload any) (RoutineBot, bool, error) {
	id := strings.TrimSpace(toStr(get(payload, "botId")))
	if id == "" || id == "alma" || id == "undefined" || id == "null" || s.Bot == nil {
		return RoutineBot{}, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	b, ok := s.Bot(ctx, id)
	if !ok {
		return RoutineBot{}, false, fmt.Errorf("Bot %s not found", id)
	}
	return b, true, nil
}

// botRoutineMeta marks a routine's run thread as the bot's, so the turn
// runs as the bot: its SOUL.md, its memory, its author on the card.
func botRoutineMeta(meta *jsonx.Object, b RoutineBot) {
	o := jsonx.NewObject()
	o.Set("botId", b.ID)
	meta.Set("botRoutine", o)
}

type stopper interface{ stop() }

type activeGen struct {
	threadID        string
	jobID           any
	startedAt       int64
	lastActivityAt  int64
	retryCount      int
	limitRetries    int
	snoozedUntil    int64 // Unix ms while snoozed on a usage/rate limit
	runID           string
	attemptID       string
	settling        bool
	deliverThreadID string
	// recovering: adopted at startup (adoptRestartedRuns). The backend
	// restarted mid-run, and startup recovery resumes the run's thread with
	// a turn of its own (source "recovery"), whose end closes the run.
	recovering bool
}

type pendingDispatch struct {
	jobID    any
	threadID string
	runID    string
	reserved bool
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}
func (s *Service) nowMS() int64   { return s.now().UnixMilli() }
func (s *Service) nowISO() string { return nowISO(s.now()) }

func randomUUID() string {
	var b [16]byte
	_, _ = rand.Read(b[:])
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	h := hex.EncodeToString(b[:])
	return h[0:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
}

func (s *Service) notify() {
	if s.Notify != nil {
		s.Notify()
	}
}

// node runs one Node op; an {error} answer becomes an error.
func (s *Service) node(long bool, op string, kv ...any) (*jsonx.Object, error) {
	b := jsonx.NewObject()
	b.Set("op", op)
	for i := 0; i+1 < len(kv); i += 2 {
		set(b, kv[i].(string), kv[i+1])
	}
	timeout := 30 * time.Second
	if long {
		timeout = 15 * time.Minute
	}
	var v any
	if out, ok, err := s.goOp(op, b); ok {
		if err != nil {
			return nil, err
		}
		v = out
	} else {
		ctx, cancel := context.WithTimeout(context.Background(), timeout)
		defer cancel()
		if v, err = s.Node(ctx, b, long); err != nil {
			return nil, err
		}
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		o = jsonx.NewObject()
	}
	if e, ok := o.Get("error"); ok && e != nil {
		return o, errors.New(toStr(e))
	}
	return o, nil
}

func (s *Service) goOp(op string, b *jsonx.Object) (*jsonx.Object, bool, error) {
	if s.GoOps == nil {
		return nil, false, nil
	}
	return s.GoOps(op, b)
}

// readSettings is the stored settings object (nil when unreadable).
func (s *Service) readSettings() *jsonx.Object {
	if s.Settings == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	o, err := s.Settings(ctx)
	if err != nil {
		return nil
	}
	return o
}

// ── Run time limit ──

func validateTimeoutSeconds(v any, label string) error {
	if nullish(v) {
		return nil
	}
	n, ok := v.(float64)
	if !ok || n != math.Trunc(n) || math.IsInf(n, 0) || (n != 0 && (n < minTimeoutSeconds || n > maxTimeoutSeconds)) {
		return fmt.Errorf("%s must be 0 (no limit) or a whole number of seconds from %d to %d", label, minTimeoutSeconds, maxTimeoutSeconds)
	}
	return nil
}

func resolveTimeoutSeconds(payload any, settings any) float64 {
	own := get(payload, "timeoutSeconds")
	if !nullish(own) && validateTimeoutSeconds(own, "timeoutSeconds") == nil {
		return own.(float64)
	}
	global := get(get(settings, "cron"), "defaultTimeoutSeconds")
	if !nullish(global) {
		if validateTimeoutSeconds(global, "cron.defaultTimeoutSeconds") == nil {
			return global.(float64)
		}
		log.Printf("[CronService] Ignoring invalid cron.defaultTimeoutSeconds: %s", jsonx.MarshalString(global))
	}
	return defaultTimeoutSeconds
}

var validReasoningEfforts = map[string]bool{
	"off": true, "low": true, "medium": true, "high": true,
	"xhigh": true, "max": true, "ultra": true, "persistent": true,
}

const reasoningEffortErrMsg = "reasoningEffort must be one of off, low, medium, high, xhigh, max, ultra, persistent"

func validateReasoningEffort(v any) (string, error) {
	if nullish(v) {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", errors.New(reasoningEffortErrMsg)
	}
	norm := strings.ToLower(jsonx.TrimJS(s))
	if norm == "" {
		return "", nil
	}
	if !validReasoningEfforts[norm] {
		return "", errors.New(reasoningEffortErrMsg)
	}
	return norm, nil
}

func normalizeReasoningEffort(v any) string {
	s, err := validateReasoningEffort(v)
	if err != nil {
		return ""
	}
	return s
}

func getDeliveryPlatform(payload any) (string, error) {
	p := get(payload, "deliveryPlatform")
	if isUndef(p) || p == "telegram" {
		return "telegram", nil
	}
	if p == "discord" || p == "weixin" || p == "feishu" || p == "lark" || p == "dingtalk" {
		return p.(string), nil
	}
	if p, ok := p.(string); ok && strings.HasPrefix(p, "plugin:") { // a plugin's channel (#512)
		return p, nil
	}
	return "", errors.New("deliveryPlatform must be telegram, discord, weixin, feishu, lark, dingtalk or a plugin's channel (plugin:<plugin>:<channel>)")
}

func (s *Service) applyDefaultTimezone(scheduleType any, payload any) *jsonx.Object {
	next := jsonx.NewObject()
	if truthy(payload) {
		next = spread(payload)
	}
	if scheduleType == "cron" && !truthy(get(next, "timezone")) && s.tz != "" {
		next.Set("timezone", s.tz)
	}
	return next
}

type verdict struct {
	timeout bool
	limit   float64
	idleMS  int64
}

func evaluateActiveGeneration(info *activeGen, now int64, limitSeconds float64, generating func() bool) *verdict {
	if info.settling {
		return nil
	}
	if limitSeconds > 0 && float64(now-info.startedAt) >= limitSeconds*1000 {
		return &verdict{timeout: true, limit: limitSeconds}
	}
	idle := now - info.lastActivityAt
	if idle >= orphanedRunIdleMS && !generating() {
		return &verdict{idleMS: idle}
	}
	return nil
}

func (s *Service) threadGenerating(id string) bool {
	db := s.sqlite()
	if db == nil {
		return true
	}
	var g sql.NullInt64
	err := db.QueryRow("SELECT is_generating FROM chat_threads WHERE id = ?", id).Scan(&g)
	if errors.Is(err, sql.ErrNoRows) {
		return false
	}
	if err != nil {
		return true
	}
	return g.Valid && g.Int64 != 0
}

// threadExists is !!databaseService.getThreadById(id) (a failed read throws
// in Node; here it reads as present, which only delays a failure).
func (s *Service) threadExists(id string) bool {
	db := s.sqlite()
	if db == nil {
		return true
	}
	var x string
	err := db.QueryRow("SELECT id FROM chat_threads WHERE id = ?", id).Scan(&x)
	return !errors.Is(err, sql.ErrNoRows)
}

// threadCronFor is whether the thread exists and the conversation a
// routine's side thread belongs to (its metadata's cronFor). Without a
// database, or on a failed read, the thread reads as present.
func (s *Service) threadCronFor(id string) (bool, string) {
	db := s.sqlite()
	if db == nil {
		return true, ""
	}
	var meta sql.NullString
	err := db.QueryRow("SELECT metadata FROM chat_threads WHERE id = ?", id).Scan(&meta)
	if errors.Is(err, sql.ErrNoRows) {
		return false, ""
	}
	if err != nil || !meta.Valid {
		return true, ""
	}
	v, perr := jsonx.Parse([]byte(meta.String))
	if perr != nil {
		return true, ""
	}
	cronFor, _ := get(v, "cronFor").(string)
	return true, cronFor
}

func (s *Service) evaluateRun(info *activeGen, now int64) *verdict {
	if info.snoozedUntil > 0 && now < info.snoozedUntil+60_000 {
		return nil
	}
	limit := resolveTimeoutSeconds(get(s.getJob(info.jobID), "payload"), s.readSettings())
	return evaluateActiveGeneration(info, now, limit, func() bool { return s.threadGenerating(info.threadID) })
}

// ── Lifecycle ──

// Start is CronService.start, for Node's initializeCronService: dir is
// Node's CRON_DIR and tz its Intl time zone. A second Start (Node
// restarted) drops what the old Node had in flight without recording it,
// as a crashed backend would, and loads again.
func (s *Service) Start(dir, tz string) {
	s.releaseWS()
	s.start(dir, tz)
}

func (s *Service) start(dir, tz string) {
	s.run(func(t *task) {
		if s.started {
			s.reset()
		}
		s.started = true
		s.stopped = false
		s.dir, s.tz = dir, tz
		s.activeJobs = map[string]stopper{}
		s.active = map[string]*activeGen{}
		s.consumed = map[string]bool{}
		s.retry = map[string]*jsTimer{}
		s.pending = map[string]*pendingDispatch{}
		s.runThreads = map[string]string{}
		if s.phases == nil {
			s.phases = make(chan *jsonx.Object, 1024)
			go s.phaseWorker()
		}
		s.loadFromFile()
		s.connectWS()
		s.loadAndScheduleAll(t)
		s.watchdog = s.setInterval(watchdogIntervalMS, func(t *task) { s.cleanupStuckGenerations(t, s.nowMS()) })
		log.Printf("[CronService] Started")
	})
	if s.OnStarted != nil {
		go s.OnStarted()
	}
}

// SelfStart (G22) is Start for a lazy launch whose Node is idle: Node's
// initializeGoCron at boot would have sent it, and the launch no longer
// starts Node for it. Node's first op start with the same dir and zone,
// once it is woken, adopts the running scheduler instead of resetting it
// (which would drop a run in flight and re-arm every interval).
//
// Its /ws/threads socket waits: dialled while Node is idle it would wake
// Node at once. Node's op start, or the first run that needs the socket
// (wsOpen), lets it connect.
func (s *Service) SelfStart(dir, tz string) {
	s.holdMu.Lock()
	if s.hold == nil {
		s.hold = make(chan struct{})
	}
	s.holdMu.Unlock()
	s.start(dir, tz)
	s.mu.Lock()
	s.self = true
	s.mu.Unlock()
}

// nodeStart is Node's op start: Start, unless it adopts SelfStart's.
func (s *Service) nodeStart(dir, tz string) {
	if s.adopts(dir, tz) {
		log.Printf("[CronService] Node started: the scheduler Go started is kept")
		s.releaseWS()
		return
	}
	s.Start(dir, tz)
}

// KeepForNext (G240b) keeps a started scheduler for the next Node child
// when this one is parked: that child's op start adopts it, as it adopts
// SelfStart's, instead of resetting it. A reset reloads runs.json and takes
// the run Go started a moment ago (the one whose turn woke Node) for one a
// restart cut off, so its real completion is dropped and the run times out
// (Discord: Ian).
func (s *Service) KeepForNext() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.started {
		s.self = true
	}
}

// releaseWS lets a held /ws/threads socket connect.
func (s *Service) releaseWS() {
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	if s.hold != nil {
		close(s.hold)
		s.hold = nil
	}
}

// wsHold is the hold channel, nil when the socket may connect.
func (s *Service) wsHold() chan struct{} {
	s.holdMu.Lock()
	defer s.holdMu.Unlock()
	return s.hold
}

// adopts reports (once) whether Node's op start finds SelfStart's
// scheduler running with its dir and zone.
func (s *Service) adopts(dir, tz string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	ok := s.self && s.started && s.dir == dir && s.tz == tz
	s.self = false
	return ok
}

// reset tears down timers and the socket without recording anything.
func (s *Service) reset() {
	s.stopped = true
	for id, j := range s.activeJobs {
		s.forgetPhase(id)
		j.stop()
	}
	for _, tm := range s.retry {
		tm.clear()
	}
	s.watchdog.clear()
	if s.ws != nil {
		s.ws.close()
		s.ws = nil
	}
}

// Started reports whether Node has started the service.
func (s *Service) Started() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.started
}

// Stop is CronService.stop (the Go server shutting down).
func (s *Service) Stop() {
	s.run(func(t *task) {
		if !s.started {
			return
		}
		s.stopped = true
		for _, p := range s.pending {
			s.recordRun(t, p.jobID, nil, "Service stopped before dispatch", "")
		}
		s.pending = map[string]*pendingDispatch{}
		for id, j := range s.activeJobs {
			s.forgetPhase(id)
			j.stop()
		}
		s.activeJobs = map[string]stopper{}
		for _, tm := range s.retry {
			tm.clear()
		}
		s.retry = map[string]*jsTimer{}
		for k := range s.active {
			s.recordRun(t, s.active[k].jobID, nil, "Service stopped before completion was verified", "")
		}
		s.active = map[string]*activeGen{}
		if s.ws != nil {
			s.ws.close()
			s.ws = nil
		}
		s.watchdog.clear()
		s.started = false
		log.Printf("[CronService] Stopped")
	})
}

func (s *Service) cleanupStuckGenerations(t *task, now int64) {
	type pair struct {
		k    string
		info *activeGen
	}
	var list []pair
	for k, info := range s.active {
		list = append(list, pair{k, info})
	}
	for _, p := range list {
		if v := s.evaluateRun(p.info, now); v != nil {
			s.endStuckRun(t, p.info.jobID, p.info, v, now)
		}
	}
}

func (s *Service) endStuckRun(t *task, jobID any, info *activeGen, v *verdict, now int64) {
	k := mapKey(jobID)
	if s.active[k] != info || info.settling {
		return
	}
	age := float64(now-info.startedAt) / 1000
	idle := float64(now-info.lastActivityAt) / 1000
	kind := "orphaned"
	if v.timeout {
		kind = "timeout"
	}
	log.Printf("[CronService] Ending run of job %q (%s; thread: %s, age: %ss, idle: %ss)", toStr(jobID), kind, info.threadID,
		jsonx.FormatNumber(jsRound(age)), jsonx.FormatNumber(jsRound(idle)))
	s.stopOwnedGeneration(info)
	if tm := s.retry[k]; tm != nil {
		tm.clear()
	}
	delete(s.retry, k)
	delete(s.active, k)
	delete(s.consumed, k)
	job := s.getJob(jobID)
	if v.timeout {
		limit := formatSeconds(v.limit)
		errText := fmt.Sprintf("Timed out after %s (time limit %s; last activity %s before) — generation stopped", limit, limit, formatSeconds(idle))
		notice := errText
		if job != nil {
			id := toStr(get(job, "id"))
			u := utf16Units(id)
			if len(u) > 8 {
				id = fromUnits(u[:8])
			}
			notice = fmt.Sprintf("Timed out after %s and was stopped, so there is no result this time. To give it longer: alma cron update %s --timeout 30m (or --timeout 0 for no limit).", limit, id)
		}
		s.failRun(t, jobID, errText, info.runID, notice)
	} else if info.recovering {
		s.failRun(t, jobID, restartedRunError, info.runID, "Alma restarted during this run, and the run was not resumed.")
	} else {
		s.failRun(t, jobID,
			fmt.Sprintf("Generation ended without a completion event (no activity for %s) — no result", formatSeconds(float64(v.idleMS)/1000)),
			info.runID, "Its generation ended without producing a result.")
	}
}

// failRun closes a run as failed and tells the job's delivery target.
func (s *Service) failRun(t *task, jobID any, errText string, runID string, notice string) {
	closed := s.recordRun(t, jobID, nil, errText, runID)
	job := s.getJob(jobID)
	if job != nil && closed != "" {
		if notice == "" {
			notice = errText
		}
		s.spawn(func(t *task) { s.deliverFailureNotice(t, job, closed, notice) })
	}
}

func (s *Service) deliverFailureNotice(t *task, job any, runID, reason string) {
	payload := get(job, "payload")
	target := deliverTarget(payload)
	if !truthy(target) {
		s.failureNoticeInThread(t, job, runID, reason)
		return
	}
	var outcome string
	platform, err := getDeliveryPlatform(payload)
	if err == nil {
		text := fmt.Sprintf("⚠️ Scheduled task \"%s\" failed: %s", toStr(get(job, "name")), reason)
		err = s.deliver(t, platform, target, text)
	}
	if err != nil {
		outcome = "[Failure Notice Failed] " + err.Error()
	} else {
		outcome = "[Failure Notice Sent]"
	}
	s.annotateRun(get(job, "id"), runID, outcome)
}

// failureNoticeInThread is the failure notice of a main-session job with no
// delivery target: it goes into the conversation the job works for, where
// its replies would have gone, as a routine card (one try; a conversation
// that is busy or gone gets none). Without it a main job's failure was
// silent outside Settings (yetone/alma-releases#789).
func (s *Service) failureNoticeInThread(t *task, job any, runID, reason string) {
	payload := get(job, "payload")
	// Check in is an internal silent proactive routine: failures stay in
	// cron_runs rather than spamming error cards into Alma's personal chat.
	if truthy(get(payload, "personalCheckIn")) {
		return
	}
	tid := toStr(get(payload, "threadId"))
	if get(job, "executionMode") != "main" || !truthy(get(payload, "threadId")) || !s.threadExists(tid) {
		return
	}
	side := s.runThreads[runID]
	if side == "" {
		side = tid
	}
	meta := jsonx.NewObject()
	meta.Set("type", "routine")
	set(meta, "jobId", get(job, "id"))
	meta.Set("runId", runID)
	set(meta, "title", get(job, "name"))
	meta.Set("threadId", side)
	text := fmt.Sprintf("⚠️ Scheduled task \"%s\" failed: %s", toStr(get(job, "name")), reason)
	var o *jsonx.Object
	var err error
	t.await(func() { o, err = s.node(false, "post", "threadId", tid, "text", text, "meta", meta, "replyTo", undefined) })
	switch {
	case err != nil:
		s.annotateRun(get(job, "id"), runID, "[Failure Notice Failed] "+err.Error())
	case truthy(get(o, "id")):
		s.annotateRun(get(job, "id"), runID, "[Failure Notice Sent]")
	default:
		s.annotateRun(get(job, "id"), runID, "[Failure Notice Not Sent] The conversation was busy")
	}
}

// deliver awaits Node's Telegram/Discord send.
func (s *Service) deliver(t *task, platform string, target any, text any) error {
	var err error
	t.await(func() { _, err = s.node(true, "deliver", "platform", platform, "target", target, "text", text) })
	return err
}

func (s *Service) annotateRun(jobID any, runID, note string) {
	var run *jsonx.Object
	for _, r := range s.runs {
		if get(r, "id") == runID {
			run, _ = jsonx.AsObject(r)
			break
		}
	}
	if run == nil {
		return
	}
	before := get(run, "error")
	if truthy(before) {
		run.Set("error", toStr(before)+" "+note)
	} else {
		run.Set("error", note)
	}
	if job, ok := jsonx.AsObject(s.findJob(jobID)); ok && truthy(before) && strictEq(get(job, "lastRunResult"), before) {
		job.Set("lastRunResult", run.Val("error"))
	}
	if err := s.saveJobs(); err != nil {
		log.Printf("[CronService] Failed to record failure notice outcome: %v", err)
		return
	}
	if err := s.saveRuns(); err != nil {
		log.Printf("[CronService] Failed to record failure notice outcome: %v", err)
	}
}

func (s *Service) stopOwnedGeneration(info *activeGen) {
	if !s.wsOpen() {
		return
	}
	d := jsonx.NewObject()
	d.Set("threadId", info.threadID)
	// A recovery turn carries no cron ids; the thread is the run's own
	// hidden one, so the stop is not scoped.
	if !info.recovering {
		exp := jsonx.NewObject()
		set(exp, "cronRunId", optStr(info.runID))
		set(exp, "cronAttemptId", optStr(info.attemptID))
		d.Set("expectedCronGeneration", exp)
	}
	s.wsSend("stop_generation", d)
}

func optStr(v string) any {
	if v == "" {
		return undefined
	}
	return v
}

// strictEq is === for JSON values (objects by identity).
func strictEq(a, b any) bool {
	switch x := a.(type) {
	case string, float64, bool, nil, undefinedT:
		return a == b
	case *jsonx.Object:
		y, ok := b.(*jsonx.Object)
		return ok && x == y
	}
	return false
}

func fromUnits(u []uint16) string { return string(utf16Decode(u)) }

// Dir is the jobs.json directory Node handed over at start ("" before).
func (s *Service) Dir() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.started {
		return ""
	}
	return s.dir
}
