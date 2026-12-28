package cron

import (
	"context"
	"fmt"
	"log"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// findJob is this.jobs.find(j => j.id === id) (undefined → nil).
func (s *Service) findJob(id any) any {
	for _, j := range s.jobs {
		if _, ok := jsonx.AsObject(j); ok && strictEq(get(j, "id"), id) {
			return j
		}
	}
	return nil
}

// getJob is CronService.getJob (in memory, no reload).
func (s *Service) getJob(id any) any { return s.findJob(id) }

func (s *Service) observe(hook string, kv ...any) *jsonx.Object {
	o, err := s.node(false, "observe", append([]any{"hook", hook}, kv...)...)
	if err != nil {
		log.Printf("[CronService] Run observer failed: %v", err)
		return nil
	}
	return o
}

func (s *Service) skipReason(job any) string {
	o := s.observe("before", "job", job)
	if r, ok := get(o, "skip").(string); ok && r != "" {
		return r
	}
	return ""
}

// executeOneShot consumes a one-shot before running it.
func (s *Service) executeOneShot(t *task, job any) {
	id := get(job, "id")
	k := mapKey(id)
	s.consumed[k] = true
	s.toggleJob(t, id, false)
	if err := s.executeJobErr(t, job); err != nil {
		runID := ""
		if a := s.active[k]; a != nil {
			runID = a.runID
		}
		s.failRun(t, id, err.Error(), runID, "")
		delete(s.active, k)
		delete(s.pending, k)
	}
	if s.active[k] == nil {
		delete(s.consumed, k)
	}
}

func (s *Service) executeJob(t *task, job any) { _ = s.executeJobErr(t, job) }

// executeJobErr is CronService.executeJob (it never throws in practice; the
// error is kept for executeOneShot's catch).
func (s *Service) executeJobErr(t *task, job any) error {
	id := get(job, "id")
	k := mapKey(id)
	name := toStr(get(job, "name"))
	if gen := s.active[k]; gen != nil {
		now := s.nowMS()
		v := s.evaluateRun(gen, now)
		if v == nil {
			log.Printf("[CronService] Job %q is still running (%ss), skipping this tick", name, jsonx.FormatNumber(jsRound(float64(now-gen.startedAt)/1000)))
			return nil
		}
		s.endStuckRun(t, id, gen, v, now)
	}
	if skip := s.skipReason(job); skip != "" {
		log.Printf("[CronService] Job %q skipped: %s", name, skip)
		s.recordRun(t, id, nil, "[Skipped] "+skip, "")
		return nil
	}
	log.Printf("[CronService] Executing job %q (%s)", name, toStr(get(job, "executionMode")))
	var err error
	if get(job, "executionMode") == "main" {
		err = s.executeMainSession(t, job, 0)
	} else {
		err = s.executeIsolated(t, job, 0)
	}
	if err != nil {
		log.Printf("[CronService] Job %q failed: %s", name, err.Error())
		a := s.active[k]
		runID := ""
		if a != nil {
			runID = a.runID
		}
		s.failRun(t, id, err.Error(), runID, "")
		if a != nil && !a.settling {
			delete(s.active, k)
		}
	}
	return nil
}

// mcpServerIDs is the job's payload.mcpServerIds: the MCP servers its runs
// may use (Discord: dcca233). A cron turn has no tool analysis, so without
// them a run sees no MCP tool.
func mcpServerIDs(payload any) []any {
	list, _ := get(payload, "mcpServerIds").([]any)
	var ids []any
	for _, v := range list {
		if id, ok := v.(string); ok && id != "" {
			ids = append(ids, id)
		}
	}
	return ids
}

func (s *Service) generate(threadID string, model any, text any, reasoningEffort string, mcpServers []any, gen *activeGen) {
	part := jsonx.NewObject()
	part.Set("type", "text")
	set(part, "text", text)
	um := jsonx.NewObject()
	um.Set("role", "user")
	um.Set("parts", []any{part})
	meta := jsonx.NewObject()
	set(meta, "sentAtTimeZone", optStr(s.tz))
	set(meta, "cronRunId", optStr(gen.runID))
	set(meta, "cronAttemptId", optStr(gen.attemptID))
	d := jsonx.NewObject()
	d.Set("threadId", threadID)
	set(d, "model", model)
	if reasoningEffort != "" {
		d.Set("reasoningEffort", reasoningEffort)
	}
	d.Set("userMessage", um)
	if len(mcpServers) > 0 {
		d.Set("enabledMCPServerIds", mcpServers)
	}
	d.Set("source", "cron")
	d.Set("userMessageMetadata", meta)
	s.wsSend("generate_response", d)
}

// createThread is databaseService.createThread + updateThread(metadata) in
// Node (workspaceId null: Node's default workspace).
func (s *Service) createThread(title string, model any, workspaceID any, metadata *jsonx.Object, reasoningEffort string) (string, error) {
	o, err := s.node(false, "thread", "title", title, "model", model, "workspaceId", workspaceID, "metadata", metadata, "reasoningEffort", optStr(reasoningEffort))
	if err != nil {
		return "", err
	}
	id, _ := get(o, "id").(string)
	return id, nil
}

// pickModel is PickModel's answer, or nil.
func (s *Service) pickModel() any {
	if s.PickModel == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if m := s.PickModel(ctx); m != "" {
		return m
	}
	return nil
}

func (s *Service) executeIsolated(t *task, job any, retryCount int) error {
	if !s.wsConnect(t) {
		return fmt.Errorf("WebSocket not connected")
	}
	id := get(job, "id")
	k := mapKey(id)
	payload := get(job, "payload")
	bot, isBot, err := s.routineBot(payload)
	if err != nil {
		return err
	}
	model := get(payload, "model")
	if !truthy(model) && isBot && bot.Model != "" {
		model = bot.Model
	}
	if !truthy(model) {
		model = get(get(s.readSettings(), "chat"), "defaultModel")
	}
	if !truthy(model) {
		model = s.pickModel()
	}
	if !truthy(model) {
		return fmt.Errorf("No model configured")
	}
	title := "⏰ Cron: " + toStr(get(job, "name"))
	if retryCount > 0 {
		title += fmt.Sprintf(" (Retry %d)", retryCount)
	}
	effort := normalizeReasoningEffort(get(payload, "reasoningEffort"))
	var workspaceID any
	meta := jsonx.NewObject()
	meta.Set("isCron", true)
	// A bot's routine with no channel to deliver to answers in the bot's DM,
	// as a main-session routine does.
	deliverThread := ""
	if isBot {
		botRoutineMeta(meta, bot)
		if effort == "" {
			effort = normalizeReasoningEffort(bot.ReasoningEffort)
		}
		if bot.WorkspaceID != "" {
			workspaceID = bot.WorkspaceID
		}
		if !truthy(deliverTarget(payload)) && bot.DMThreadID != "" {
			deliverThread = bot.DMThreadID
			meta.Set("cronFor", deliverThread)
		}
	}
	threadID, err := s.createThread(title, model, workspaceID, meta, effort)
	if err != nil {
		return err
	}
	runID := ""
	limitRetries := 0
	if prev := s.active[k]; prev != nil {
		if retryCount > 0 || prev.limitRetries > 0 {
			runID = prev.runID
			limitRetries = prev.limitRetries
		}
	}
	if runID == "" {
		runID = s.startRun(id)
	}
	now := s.nowMS()
	gen := &activeGen{threadID: threadID, deliverThreadID: deliverThread, jobID: id, startedAt: now, lastActivityAt: now, retryCount: retryCount, limitRetries: limitRetries, runID: runID, attemptID: randomUUID()}
	s.active[k] = gen
	s.runThreads[runID] = threadID
	s.setRunThread(runID, threadID)
	s.observe("start", "job", job, "runId", runID, "threadId", threadID)

	raw := get(payload, "agentTurn")
	if !truthy(raw) {
		raw = get(payload, "systemEvent")
	}
	if !truthy(raw) {
		raw = "[CronJob: " + toStr(get(job, "name")) + "]"
	}
	text := raw
	if truthy(get(payload, "viaAgent")) {
		text = toStr(raw) + "\n\n" + viaAgentNote
	} else if deliverTo := get(payload, "deliverTo"); truthy(deliverTo) {
		platform, err := getDeliveryPlatform(payload)
		if err != nil {
			return err
		}
		text = toStr(raw) + "\n\n[System: This is a cron job. Your ENTIRE response will be sent directly to " + platform + " target " + toStr(deliverTo) +
			". Output ONLY the final content — no meta-commentary, no \"行\", no \"我去做了\", no explanation of what you're doing. If you need to run commands, do so silently and output only the result. If there is NOTHING to report (e.g., no new version found, no updates), output EXACTLY \"(no output)\" and nothing else — do NOT explain why there is nothing to report.]"
	}
	s.generate(threadID, model, text, effort, mcpServerIDs(payload), gen)
	log.Printf("[CronService] Isolated job %q triggered in thread %s", toStr(get(job, "name")), threadID)
	return nil
}

func (s *Service) executeMainSession(t *task, job any, retryCount int) error {
	id := get(job, "id")
	k := mapKey(id)
	payload := get(job, "payload")
	threadID := get(payload, "threadId")
	bot, isBot, err := s.routineBot(payload)
	if err != nil {
		return err
	}
	if !truthy(threadID) && isBot {
		// A bot's routine with no chat of its own posts in the bot's DM.
		if bot.DMThreadID == "" {
			return fmt.Errorf("Bot %s has no DM thread", bot.ID)
		}
		threadID = bot.DMThreadID
	}
	if !truthy(threadID) && s.MainThread != nil {
		// A job with no chat of its own follows the main conversation
		// (Discord: humorce), else the heartbeat thread.
		if m := s.MainThread(context.Background()); m != "" {
			threadID = m
		}
	}
	if !truthy(threadID) {
		threadID = get(get(s.readSettings(), "heartbeat"), "threadId")
	}
	if !truthy(threadID) {
		return fmt.Errorf("No threadId specified for main session execution and no heartbeat thread found")
	}
	tid := toStr(threadID)
	// Node builds the prompt: the thread, its conversation file or recent
	// lines, and the model (payload, thread, default).
	prep, err := s.node(false, "main-prepare", "job", job, "threadId", threadID)
	if err != nil {
		return err
	}
	if get(prep, "found") != true {
		return fmt.Errorf("Thread %s not found", tid)
	}
	model := get(prep, "model")
	if !truthy(model) {
		model = s.pickModel()
	}
	if !truthy(model) {
		return fmt.Errorf("No model configured for main session cron job")
	}
	messageText := get(prep, "messageText")
	workspaceID := get(prep, "workspaceId")
	effort := normalizeReasoningEffort(get(prep, "reasoningEffort"))
	if effort == "" {
		effort = normalizeReasoningEffort(get(payload, "reasoningEffort"))
	}

	runID := s.waitForMainDispatch(t, id, tid, retryCount)
	if runID == "" {
		return nil
	}
	if !s.wsOpen() {
		delete(s.pending, k)
		s.failRun(t, id, "Backend disconnected before dispatch", runID, "")
		delete(s.active, k)
		delete(s.consumed, k)
		return nil
	}
	meta := jsonx.NewObject()
	meta.Set("isCron", true)
	meta.Set("cronFor", threadID)
	if isBot {
		botRoutineMeta(meta, bot)
		if effort == "" {
			effort = normalizeReasoningEffort(bot.ReasoningEffort)
		}
	}
	side, err := s.createThread("⏰ Cron: "+toStr(get(job, "name")), model, nullIfFalsy(workspaceID), meta, effort)
	if err != nil {
		return err
	}
	limitRetries := 0
	if prev := s.active[k]; prev != nil {
		limitRetries = prev.limitRetries
	}
	now := s.nowMS()
	gen := &activeGen{threadID: side, deliverThreadID: tid, jobID: id, startedAt: now, lastActivityAt: now, retryCount: retryCount, limitRetries: limitRetries, runID: runID, attemptID: randomUUID()}
	s.active[k] = gen
	delete(s.pending, k)
	s.runThreads[runID] = side
	s.setRunThread(runID, side)
	s.observe("start", "job", job, "runId", runID, "threadId", side)
	s.generate(side, model, messageText, effort, mcpServerIDs(payload), gen)
	log.Printf("[CronService] Main session job %q running in side thread %s for %s with model %s", toStr(get(job, "name")), side, tid, toStr(model))
	return nil
}

func nullIfFalsy(v any) any {
	if truthy(v) {
		return v
	}
	return nil
}

func (s *Service) waitForMainDispatch(t *task, jobID any, threadID string, retryCount int) string {
	k := mapKey(jobID)
	runID := ""
	if prev := s.active[k]; prev != nil && (retryCount > 0 || prev.limitRetries > 0) {
		runID = prev.runID
	}
	if runID == "" {
		runID = s.startRun(jobID)
	}
	p := &pendingDispatch{jobID: jobID, threadID: threadID, runID: runID}
	s.pending[k] = p
	deadline := s.nowMS() + 180_000
	for s.nowMS() < deadline {
		if s.pending[k] != p || s.getJob(jobID) == nil || s.stopped {
			return ""
		}
		if !s.threadExists(threadID) {
			break
		}
		if s.wsOpen() {
			p.reserved = true
			return runID
		}
		t.sleep(1000)
	}
	if s.pending[k] == p {
		delete(s.pending, k)
		s.failRun(t, jobID, "Timed out waiting for a connected backend", runID, "")
		delete(s.active, k)
		delete(s.consumed, k)
	}
	return ""
}

// startRun opens a run record at trigger time.
func (s *Service) startRun(jobID any) string {
	id := randomUUID()
	r := jsonx.NewObject()
	r.Set("id", id)
	set(r, "jobId", jobID)
	r.Set("startedAt", s.nowISO())
	r.Set("completedAt", nil)
	r.Set("result", nil)
	r.Set("error", nil)
	s.runs = append(s.runs, r)
	if err := s.saveRuns(); err != nil {
		log.Printf("[CronService] Failed to persist run start: %v", err)
	}
	return id
}

// setRunThread names the conversation a run is written in, so its history
// can open it.
func (s *Service) setRunThread(runID, threadID string) {
	if runID == "" {
		return
	}
	for _, r := range s.runs {
		if get(r, "id") != runID {
			continue
		}
		o, ok := jsonx.AsObject(r)
		if !ok || get(o, "threadId") == threadID {
			return
		}
		o.Set("threadId", threadID)
		if err := s.saveRuns(); err != nil {
			log.Printf("[CronService] Failed to persist run thread: %v", err)
		}
		return
	}
}

// recordRun closes a run (the given one, else the job's newest open one,
// else a new single-shot record) and updates the job's stats. "" when runID
// names a run that is already closed.
func (s *Service) recordRun(t *task, jobID any, result any, errText any, runID string) string {
	now := s.nowISO()
	closed := ""
	kept := errText
	if e, ok := errText.(string); ok {
		kept = keptError(e)
	}
	var open *jsonx.Object
	if runID != "" {
		for _, r := range s.runs {
			if get(r, "id") == runID && get(r, "completedAt") == nil {
				open, _ = jsonx.AsObject(r)
				break
			}
		}
	} else {
		for i := len(s.runs) - 1; i >= 0; i-- {
			r := s.runs[i]
			if strictEq(get(r, "jobId"), jobID) && get(r, "completedAt") == nil {
				open, _ = jsonx.AsObject(r)
				break
			}
		}
	}
	if open != nil {
		open.Set("completedAt", now)
		open.Set("result", result)
		open.Set("error", kept)
		open.Delete("snoozedUntil")
		open.Delete("snoozeReason")
		closed = toStr(open.Val("id"))
	} else if runID != "" && s.hasRun(runID) {
		return ""
	} else {
		closed = randomUUID()
		r := jsonx.NewObject()
		r.Set("id", closed)
		set(r, "jobId", jobID)
		r.Set("startedAt", now)
		r.Set("completedAt", now)
		r.Set("result", result)
		r.Set("error", kept)
		s.runs = append(s.runs, r)
	}
	if job, ok := jsonx.AsObject(s.findJob(jobID)); ok {
		job.Set("lastRunAt", now)
		raw := errText
		if !truthy(raw) {
			raw = result
		}
		if !truthy(raw) {
			raw = "ok"
		}
		rs := toStr(raw)
		if u := utf16Units(rs); len(u) > maxResultLength {
			rs = fromUnits(u[:maxResultLength]) + "... (truncated)"
		}
		job.Set("lastRunResult", rs)
		job.Set("runCount", jsPlusOne(job.Val("runCount"), job.Has("runCount")))
		job.Set("updatedAt", now)
	}
	if err := s.saveJobs(); err != nil {
		log.Printf("[CronService] Failed to record run: %v", err)
	} else if err := s.saveRuns(); err != nil {
		log.Printf("[CronService] Failed to record run: %v", err)
	}
	thread := s.runThreads[closed]
	delete(s.runThreads, closed)
	job := s.findJob(jobID)
	if job == nil {
		o := jsonx.NewObject()
		set(o, "id", jobID)
		o.Set("name", "Routine")
		o.Set("payload", jsonx.NewObject())
		job = o
	}
	s.observe("end", "job", job, "runId", closed, "result", result, "error", errText, "threadId", optStr(thread))
	return closed
}

func (s *Service) hasRun(id string) bool {
	for _, r := range s.runs {
		if get(r, "id") == id {
			return true
		}
	}
	return false
}

// jsPlusOne is `x += 1` on a JSON value.
func jsPlusOne(v any, present bool) any {
	if !present {
		return nil // NaN, which JSON.stringify writes as null
	}
	switch x := v.(type) {
	case float64:
		return x + 1
	case string:
		return x + "1"
	case nil:
		return float64(1)
	case bool:
		if x {
			return float64(2)
		}
		return float64(1)
	}
	return jsonx.ToString(v) + "1"
}

// ── WebSocket events ──

func (s *Service) handleWsMessage(t *task, msg *jsonx.Object) {
	typ, _ := get(msg, "type").(string)
	data := get(msg, "data")
	switch typ {
	case "message_delta", "message_added", "message_updated", "thread_generating":
		if typ == "thread_generating" && get(data, "isGenerating") != true {
			return
		}
		var tid any
		if typ == "thread_generating" {
			tid = get(data, "id")
		} else {
			tid = get(data, "threadId")
		}
		if !truthy(tid) {
			return
		}
		now := s.nowMS()
		for _, info := range s.active {
			if strictEq(any(info.threadID), tid) {
				info.lastActivityAt = now
			}
		}
	case "generation_completed", "generation_error":
		for _, k := range s.activeOrder() {
			info := s.active[k]
			if !strictEq(any(info.threadID), get(data, "threadId")) {
				continue
			}
			if info.settling {
				return
			}
			if !ownsGeneration(info, data) {
				continue
			}
			info.settling = true
			if typ == "generation_completed" {
				s.spawn(func(t *task) {
					s.handleIsolatedJobResponse(t, info.jobID, info.threadID, get(data, "assistantMessageId"))
					jk := mapKey(info.jobID)
					if s.active[jk] == info {
						delete(s.active, jk)
						delete(s.consumed, jk)
					}
				})
			} else {
				s.onGenerationError(info, data)
			}
			return
		}
	}
}

// ownsGeneration is whether a generation event belongs to the run: its own
// cron turn, or the recovery turn of a run cut off by a restart.
func ownsGeneration(info *activeGen, data any) bool {
	if info.recovering {
		return get(data, "source") == "recovery"
	}
	return get(data, "source") == "cron" && strictEq(get(data, "cronRunId"), optStr(info.runID)) && strictEq(get(data, "cronAttemptId"), optStr(info.attemptID))
}

// activeOrder is the Map's insertion order. Go maps have none; jobs with
// two active entries for one thread do not happen (one entry per job, a
// thread per run), so any order finds the same entry.
func (s *Service) activeOrder() []string {
	out := make([]string, 0, len(s.active))
	for k := range s.active {
		out = append(out, k)
	}
	return out
}

const (
	cronLimitMarginMS  = int64(30_000)
	cronLimitMaxWaitMS = int64(24 * 60 * 60 * 1000)
	cronLimitMaxRuns   = 4
)

var cronLimitBackoffMS = []int64{5 * 60_000, 15 * 60_000, 45 * 60_000}

// cronUsageLimitRE mirrors retry-classify.ts / turns/retryshell.go's
// usageLimitRE. Captured stream errors (e.g. an ACP adapter's JSON-RPC
// -32603 "Internal error: Your workspace is out of credits…") arrive as
// formatted text only, with no details/statusCode, so the structured check
// below cannot see them; without this wording check cron would burn its
// three rapid retries instead of snoozing the run on a usage limit.
var cronUsageLimitRE = lazyre.New(`(?i)usage limit|usage_limit|hit your (?:(?:weekly|daily|\d+-hour|session)\s+)?(?:usage\s+)?limit|\d+-hour limit\b|weekly limit\b|insufficient_quota|exceeded your current quota|quota (?:has been )?exceeded|out of credits|credit balance is too low|insufficient (?:balance|credits?)|billing hard limit|余额不足|额度已用完|用量已达上限`)

// cronBillingRE is the part of it that is about money: such a limit has no
// reset to wait for, so it counts as quota, like insufficient_quota.
var cronBillingRE = lazyre.New(`(?i)insufficient_quota|exceeded your current quota|out of credits|credit balance is too low|insufficient (?:balance|credits?)|billing hard limit|余额不足|额度已用完`)

func cronAutoResumeOn(settings any) bool {
	g := get(settings, "general")
	return get(g, "autoResumeUsageLimit") != false
}

func cronLimitInfo(data any) (limit bool, resetAtMS int64, quota bool) {
	d := data
	if det := get(data, "details"); det != nil {
		if _, ok := jsonx.AsObject(det); ok {
			d = det
		}
	}
	code := ""
	switch v := get(d, "code").(type) {
	case string:
		code = v
	case float64:
		if v == 429 {
			code = "429"
		}
	}
	typ, _ := get(d, "type").(string)
	k := strings.ToLower(code + " " + typ)
	sc, _ := get(d, "statusCode").(float64)
	limit = sc == 429 || code == "429"
	for _, tok := range []string{"rate_limit", "ratelimit", "usage_limit", "insufficient_quota", "quota_exceeded", "resource_exhausted", "too_many_requests"} {
		limit = limit || strings.Contains(k, tok)
	}
	textQuota := false
	if !limit {
		// Text-only errors (captured stream errors, ACP JSON-RPC failures)
		// carry the provider's wording in error/message, not in structured
		// details. Use the same wording retry-classify.ts treats as a usage
		// limit so cron snoozes instead of failing after three retries.
		var text strings.Builder
		addText := func(v any) {
			if s, ok := v.(string); ok && s != "" {
				text.WriteString(s)
				text.WriteByte('\n')
			}
		}
		addText(get(data, "error"))
		addText(get(data, "message"))
		addText(get(d, "message"))
		addText(get(d, "responseBody"))
		limit = cronUsageLimitRE.MatchString(text.String())
		textQuota = limit && cronBillingRE.MatchString(text.String())
	}
	if !limit {
		return false, 0, false
	}
	if s, ok := get(d, "resetAt").(string); ok && s != "" {
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			resetAtMS = t.UnixMilli()
		}
	}
	quota = textQuota || strings.Contains(k, "insufficient_quota") || strings.Contains(k, "quota_exceeded")
	return true, resetAtMS, quota
}

func (s *Service) setRunSnooze(runID string, untilMS int64) {
	if runID == "" {
		return
	}
	iso := time.UnixMilli(untilMS).UTC().Format("2006-01-02T15:04:05.000Z")
	for _, r := range s.runs {
		if get(r, "id") != runID {
			continue
		}
		if o, ok := jsonx.AsObject(r); ok {
			o.Set("snoozedUntil", iso)
			o.Set("snoozeReason", "usage_limit")
			_ = s.saveRuns()
			s.notify()
		}
		return
	}
}

func (s *Service) onGenerationError(info *activeGen, data any) {
	errMsg := get(data, "error")
	if !truthy(errMsg) {
		errMsg = get(data, "message")
	}
	if !truthy(errMsg) {
		errMsg = "Unknown generation error"
	}
	msg := toStr(errMsg)
	log.Printf("[CronService] Generation error for job %q: %s", toStr(info.jobID), msg)
	jk := mapKey(info.jobID)
	if info.recovering {
		// The resumed turn failed: that is the run's outcome.
		s.run2(func(t *task) {
			s.failRun(t, info.jobID, "Resumed after a restart, then failed: "+msg, info.runID, "")
		})
		delete(s.active, jk)
		delete(s.consumed, jk)
		return
	}
	if isLimit, resetAtMS, isQuota := cronLimitInfo(data); isLimit && cronAutoResumeOn(s.readSettings()) && !(isQuota && resetAtMS <= 0) && info.limitRetries < cronLimitMaxRuns {
		nowMS := s.nowMS()
		var waitMS int64
		switch {
		case resetAtMS > nowMS && resetAtMS-nowMS <= cronLimitMaxWaitMS:
			waitMS = (resetAtMS - nowMS) + cronLimitMarginMS
		case resetAtMS > 0 && resetAtMS <= nowMS:
			waitMS = cronLimitMarginMS
		default:
			idx := info.limitRetries
			if idx >= len(cronLimitBackoffMS) {
				idx = len(cronLimitBackoffMS) - 1
			}
			waitMS = cronLimitBackoffMS[idx]
		}
		wakeAt := nowMS + waitMS
		info.limitRetries++
		info.snoozedUntil = wakeAt
		info.lastActivityAt = wakeAt
		s.setRunSnooze(info.runID, wakeAt)
		log.Printf("[CronService] Job %q hit usage limit; snoozed until %s (attempt %d/%d)",
			toStr(info.jobID), time.UnixMilli(wakeAt).UTC().Format(time.RFC3339), info.limitRetries, cronLimitMaxRuns)
		s.retry[jk] = s.setTimeout(float64(waitMS), func(t *task) {
			delete(s.retry, jk)
			if s.active[jk] != info {
				return
			}
			info.snoozedUntil = 0
			job := s.getJob(info.jobID)
			if job != nil && (get(job, "enabled") == true || truthy(get(job, "enabled")) || s.consumed[jk]) {
				var err error
				if get(job, "executionMode") == "main" {
					err = s.executeMainSession(t, job, info.retryCount)
				} else {
					err = s.executeIsolated(t, job, info.retryCount)
				}
				if err != nil {
					log.Printf("[CronService] Failed to resume snoozed job %q: %v", toStr(info.jobID), err)
					s.failRun(t, info.jobID, "Snoozed resume could not start: "+err.Error(), info.runID, "")
					delete(s.active, jk)
					delete(s.consumed, jk)
				}
			} else {
				s.recordRun(t, info.jobID, nil, "Job disabled before resume", "")
				delete(s.active, jk)
				delete(s.consumed, jk)
			}
		})
		return
	}
	if info.retryCount < 3 {
		delay := float64(info.retryCount+1) * 5000
		log.Printf("[CronService] Retrying job %q in %sms (attempt %d/3)...", toStr(info.jobID), jsonx.FormatNumber(delay), info.retryCount+1)
		s.retry[jk] = s.setTimeout(delay, func(t *task) {
			delete(s.retry, jk)
			if s.active[jk] != info {
				return
			}
			job := s.getJob(info.jobID)
			if job != nil && (get(job, "enabled") == true || truthy(get(job, "enabled")) || s.consumed[jk]) {
				var err error
				if get(job, "executionMode") == "main" {
					err = s.executeMainSession(t, job, info.retryCount+1)
				} else {
					err = s.executeIsolated(t, job, info.retryCount+1)
				}
				if err != nil {
					log.Printf("[CronService] Failed to start retry for job %q: %v", toStr(info.jobID), err)
					s.failRun(t, info.jobID, "Retry could not start: "+err.Error(), info.runID, "")
					delete(s.active, jk)
					delete(s.consumed, jk)
				}
			} else {
				s.recordRun(t, info.jobID, nil, "Job disabled before retry", "")
				delete(s.active, jk)
				delete(s.consumed, jk)
			}
		})
	} else {
		log.Printf("[CronService] Job %q failed permanently after %d retries.", toStr(info.jobID), info.retryCount)
		s.run2(func(t *task) {
			s.failRun(t, info.jobID, fmt.Sprintf("[Failed after %d retries] %s", info.retryCount, msg), info.runID, "")
		})
		delete(s.active, jk)
		delete(s.consumed, jk)
	}
}

// run2 runs fn inside the current macrotask (the caller holds the loop).
func (s *Service) run2(fn func(*task)) { fn(&task{s: s, yielded: true}) }

func (s *Service) handleIsolatedJobResponse(t *task, jobID any, threadID string, assistantMessageID any) {
	jk := mapKey(jobID)
	active := s.active[jk]
	stillCurrent := func() bool { return s.getJob(jobID) != nil && active != nil && s.active[jk] == active }
	if !stillCurrent() || active.threadID != threadID {
		return
	}
	job := s.getJob(jobID)
	if job == nil {
		return
	}
	var resp *jsonx.Object
	if truthy(assistantMessageID) {
		r, err := s.node(false, "response", "messageId", assistantMessageID)
		if err != nil {
			if !stillCurrent() {
				return
			}
			s.failRun(t, jobID, "Failed to finalize response: Error: "+err.Error(), active.runID, "")
			return
		}
		resp = r
	}
	if resp == nil || get(resp, "found") != true || get(resp, "threadId") != threadID || get(resp, "role") != "assistant" {
		s.failRun(t, jobID, "Completed generation has no persisted assistant result", active.runID, "")
		return
	}
	responseText, _ := get(resp, "responseText").(string)
	parts := jsonx.ToNumber(get(resp, "partCount"))
	// The cards the run drew go to its conversation with the text.
	cards, _ := get(resp, "cards").([]any)
	if responseText == "" && active.deliverThreadID != "" && parts > 0 {
		s.deliverToThread(t, job, active, "", true, cards, stillCurrent)
		return
	}
	if responseText == "" {
		s.failRun(t, jobID, "Generation completed without a text result", active.runID, "")
		return
	}
	payload := get(job, "payload")
	platform, err := getDeliveryPlatform(payload)
	if err != nil {
		s.failRun(t, jobID, "Failed to finalize response: Error: "+err.Error(), active.runID, "")
		return
	}
	deliverTo := deliverTarget(payload)
	log.Printf("[CronService] Delivery check: platform=%s, hasTarget=%v, hasSendFn=true", platform, truthy(deliverTo))
	switch {
	case truthy(deliverTo):
		text, quiet := finalDeliveryReply(resp, responseText)
		if quiet {
			s.recordRun(t, jobID, text, "[Delivery Skipped] Nothing to report", "")
			return
		}
		err := s.deliver(t, platform, deliverTo, text)
		if !stillCurrent() {
			return
		}
		if err != nil {
			s.recordRun(t, jobID, text, "[Delivery Failed] "+err.Error(), "")
		} else {
			s.recordRun(t, jobID, text, "[Delivery Success]", "")
		}
	case active.deliverThreadID != "":
		text, quiet := finalDeliveryReply(resp, responseText)
		s.deliverToThread(t, job, active, text, quiet, cards, stillCurrent)
	default:
		s.recordRun(t, jobID, responseText, nil, "")
	}
	log.Printf("[CronService] Keeping cron thread %s for diary review", threadID)
}

// finalDeliveryReply picks the final text after the last tool call (and its
// quiet flag), falling back to the full responseText when finalText is empty.
func finalDeliveryReply(resp *jsonx.Object, responseText string) (string, bool) {
	if text, _ := get(resp, "finalText").(string); text != "" {
		return text, get(resp, "quietFinal") == true
	}
	return responseText, get(resp, "quiet") == true
}

// viaAgentNote tells a run via the personal agent who reads its reply.
const viaAgentNote = "[System: This is a scheduled task. Your final reply goes to the user's personal agent, not to the user: the agent decides whether and how to tell them. Report what you found plainly and completely, with the facts, numbers, names, dates and links it needs, and no meta-commentary. If there is NOTHING worth reporting, output EXACTLY \"(no output)\" and nothing else.]"

// deliverTarget is the job's external delivery target. A job run via the
// personal agent (payload.viaAgent) has none: its result goes to the agent,
// which decides whether and how to tell the user (Discord: Aice).
func deliverTarget(payload any) any {
	if truthy(get(payload, "viaAgent")) {
		return nil
	}
	return get(payload, "deliverTo")
}

// routineReplyTo is personal/replyTarget.routineReplyTo.
func routineReplyTo(payload any, threadID string) any {
	r := get(payload, "replyTo")
	if truthy(get(payload, "personalCheckIn")) || !truthy(r) || threadID == "" || !strictEq(get(r, "threadId"), threadID) {
		return undefined
	}
	return r
}

func (s *Service) deliverToThread(t *task, job any, active *activeGen, text string, quiet bool, cards []any, stillCurrent func() bool) {
	id := get(job, "id")
	// A run that drew a card and said nothing (or "nothing to report")
	// still has the card to show.
	if quiet && len(cards) == 0 {
		s.recordRun(t, id, text, "[Delivery Skipped] Nothing to report", "")
		return
	}
	body := text
	if quiet {
		body = ""
	}
	meta := jsonx.NewObject()
	meta.Set("type", "routine")
	set(meta, "jobId", id)
	set(meta, "runId", optStr(active.runID))
	set(meta, "title", get(job, "name"))
	meta.Set("threadId", active.threadID)
	payload := get(job, "payload")
	if truthy(get(payload, "personalCheckIn")) {
		meta.Set("checkIn", true)
	}
	if bid := strings.TrimSpace(toStr(get(payload, "botId"))); bid != "" && bid != "alma" && bid != "undefined" && bid != "null" {
		// The card is the bot's: it speaks in its DM as itself.
		meta.Set("botId", bid)
	}
	deadline := s.nowMS() + 10*60_000
	for {
		if !stillCurrent() {
			return
		}
		if !s.threadExists(active.deliverThreadID) {
			s.recordRun(t, id, text, "[Delivery Failed] The conversation was deleted", "")
			return
		}
		args := []any{"threadId", active.deliverThreadID, "text", body, "meta", meta, "replyTo", routineReplyTo(payload, active.deliverThreadID)}
		if len(cards) > 0 {
			args = append(args, "cards", cards)
		}
		o, err := s.node(false, "post", args...)
		if err == nil && truthy(get(o, "id")) {
			s.recordRun(t, id, text, "[Delivery Success]", "")
			return
		}
		if err != nil {
			log.Printf("[CronService] post to thread: %v", err)
		}
		if s.nowMS() >= deadline {
			s.recordRun(t, id, text, "[Delivery Failed] The conversation stayed busy", "")
			return
		}
		t.sleep(2000)
	}
}
