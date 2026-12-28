package cron

import (
	"context"
	"errors"
	"fmt"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// listJobs re-reads jobs.json and returns a shallow copy of the list.
func (s *Service) listJobs() []any {
	s.reloadJobs()
	return append([]any{}, s.jobs...)
}

// addJob is CronService.addJob; opts is the request body (any JSON value,
// undefined when the body is not JSON).
func (s *Service) addJob(t *task, opts any) (*jsonx.Object, error) {
	payload := get(opts, "payload")
	if _, err := getDeliveryPlatform(payload); err != nil {
		return nil, err
	}
	if err := validateTimeoutSeconds(get(payload, "timeoutSeconds"), "timeoutSeconds"); err != nil {
		return nil, err
	}
	effort, err := validateReasoningEffort(get(payload, "reasoningEffort"))
	if err != nil {
		return nil, err
	}
	scheduleType := get(opts, "scheduleType")
	schedule := get(opts, "schedule")
	if scheduleType == "every" {
		ms, err := parseInterval(schedule)
		if err != nil {
			return nil, err
		}
		if err := validateNativeInterval(ms); err != nil {
			return nil, err
		}
	}
	if isUndef(opts) || opts == nil {
		return nil, errors.New("Cannot read properties of " + jsNullish(opts) + " (reading 'payload')")
	}
	s.reloadJobs()
	now := s.nowISO()
	job := jsonx.NewObject()
	job.Set("id", randomUUID())
	set(job, "name", get(opts, "name"))
	set(job, "scheduleType", scheduleType)
	if scheduleType == "at" && isRelative(schedule) {
		ms, err := parseInterval(schedule)
		if err != nil {
			return nil, err
		}
		iso, err := isoString(float64(s.nowMS()) + ms)
		if err != nil {
			return nil, err
		}
		job.Set("schedule", iso)
	} else {
		set(job, "schedule", schedule)
	}
	mode := get(opts, "executionMode")
	if !truthy(mode) {
		mode = "isolated"
	}
	job.Set("executionMode", mode)
	nextPayload := s.applyDefaultTimezone(scheduleType, payload)
	if hasIn(payload, "reasoningEffort") {
		if effort == "" {
			nextPayload.Delete("reasoningEffort")
		} else {
			nextPayload.Set("reasoningEffort", effort)
		}
	}
	if err := s.tagRoutineBot(nextPayload); err != nil {
		return nil, err
	}
	job.Set("payload", nextPayload)
	job.Set("enabled", get(opts, "enabled") != false)
	job.Set("createdAt", now)
	job.Set("updatedAt", now)
	job.Set("lastRunAt", nil)
	job.Set("lastRunResult", nil)
	job.Set("runCount", float64(0))
	s.jobs = append(s.jobs, job)
	if err := s.saveJobs(); err != nil {
		return nil, err
	}
	if job.Val("enabled") == true {
		s.scheduleJob(t, job, nil)
	}
	return job, nil
}

func (s *Service) removeJob(t *task, id any) (bool, error) {
	s.reloadJobs()
	s.unscheduleJob(id)
	k := mapKey(id)
	if tm := s.retry[k]; tm != nil {
		tm.clear()
	}
	delete(s.retry, k)
	delete(s.consumed, k)
	delete(s.pending, k)
	if gen := s.active[k]; gen != nil {
		if !gen.settling && s.wsOpen() {
			s.stopOwnedGeneration(gen)
			log.Printf("[CronService] Stopped active generation for deleted job %q (thread: %s)", toStr(id), gen.threadID)
		}
		delete(s.active, k)
	}
	idx := -1
	for i, j := range s.jobs {
		if _, ok := jsonx.AsObject(j); ok && strictEq(get(j, "id"), id) {
			idx = i
			break
		}
	}
	if idx == -1 {
		return false, nil
	}
	s.jobs = append(s.jobs[:idx:idx], s.jobs[idx+1:]...)
	for _, r := range s.runs {
		if o, ok := jsonx.AsObject(r); ok && strictEq(o.Val("jobId"), id) && get(o, "completedAt") == nil {
			o.Set("completedAt", s.nowISO())
			o.Set("error", "Job removed while running")
		}
	}
	if err := s.saveJobs(); err != nil {
		return false, err
	}
	if err := s.saveRuns(); err != nil {
		return false, err
	}
	return true, nil
}

// updateJob is CronService.updateJob; nil job when there is none with id.
func (s *Service) updateJob(t *task, id any, patch any) (*jsonx.Object, error) {
	s.reloadJobs()
	job, _ := jsonx.AsObject(s.findJob(id))
	if job == nil {
		return nil, nil
	}
	if nullish(patch) {
		return nil, errors.New("Cannot read properties of " + jsNullish(patch) + " (reading 'payload')")
	}
	merged := spread(job.Val("payload"))
	assign(merged, get(patch, "payload"))
	if _, err := getDeliveryPlatform(merged); err != nil {
		return nil, err
	}
	if pp := get(patch, "payload"); truthy(pp) {
		switch pp.(type) {
		case *jsonx.Object, []any:
		default:
			return nil, errors.New("Cannot use 'in' operator to search for 'timeoutSeconds' in " + toStr(pp))
		}
	}
	if pp := get(patch, "payload"); truthy(pp) && hasIn(pp, "timeoutSeconds") {
		if err := validateTimeoutSeconds(get(pp, "timeoutSeconds"), "timeoutSeconds"); err != nil {
			return nil, err
		}
	}
	var (
		hasEffortPatch bool
		effortPatch    string
	)
	if pp := get(patch, "payload"); truthy(pp) && hasIn(pp, "reasoningEffort") {
		var err error
		effortPatch, err = validateReasoningEffort(get(pp, "reasoningEffort"))
		if err != nil {
			return nil, err
		}
		hasEffortPatch = true
	}
	st := get(patch, "scheduleType")
	if nullish(st) {
		st = job.Val("scheduleType")
	}
	if st == "every" {
		sch := get(patch, "schedule")
		if nullish(sch) {
			sch = get(job, "schedule")
		}
		ms, err := parseInterval(sch)
		if err != nil {
			return nil, err
		}
		if err := validateNativeInterval(ms); err != nil {
			return nil, err
		}
	}
	if v := get(patch, "name"); !isUndef(v) {
		job.Set("name", v)
	}
	if v := get(patch, "schedule"); !isUndef(v) {
		job.Set("schedule", v)
	}
	if v := get(patch, "scheduleType"); !isUndef(v) {
		job.Set("scheduleType", v)
	}
	if !isUndef(get(patch, "schedule")) && job.Val("scheduleType") == "at" && isRelative(job.Val("schedule")) {
		ms, err := parseInterval(job.Val("schedule"))
		if err != nil {
			return nil, err
		}
		iso, err := isoString(float64(s.nowMS()) + ms)
		if err != nil {
			return nil, err
		}
		job.Set("schedule", iso)
	}
	if v := get(patch, "executionMode"); !isUndef(v) {
		job.Set("executionMode", v)
	}
	if v := get(patch, "enabled"); !isUndef(v) {
		job.Set("enabled", v)
	}
	if pp := get(patch, "payload"); !isUndef(pp) {
		p := spread(job.Val("payload"))
		assign(p, pp)
		if v, ok := p.Get("timeoutSeconds"); ok && v == nil {
			p.Delete("timeoutSeconds")
		}
		if v, ok := p.Get("threadId"); ok && v == nil {
			p.Delete("threadId") // back to following the main conversation
		}
		if hasEffortPatch {
			if effortPatch == "" {
				p.Delete("reasoningEffort")
			} else {
				p.Set("reasoningEffort", effortPatch)
			}
		}
		job.Set("payload", p)
	}
	job.Set("payload", s.applyDefaultTimezone(job.Val("scheduleType"), job.Val("payload")))
	job.Set("updatedAt", s.nowISO())
	if err := s.saveJobs(); err != nil {
		return nil, err
	}
	s.unscheduleJob(id)
	if truthy(job.Val("enabled")) {
		s.scheduleJob(t, job, nil)
	}
	return job, nil
}

// hasIn is `'k' in v` for an object v.
func hasIn(v any, k string) bool {
	if o, ok := jsonx.AsObject(v); ok {
		return o.Has(k)
	}
	return false
}

func (s *Service) toggleJob(t *task, id any, enabled bool) *jsonx.Object {
	s.reloadJobs()
	job, _ := jsonx.AsObject(s.findJob(id))
	if job == nil {
		return nil
	}
	job.Set("enabled", enabled)
	job.Set("updatedAt", s.nowISO())
	if err := s.saveJobs(); err != nil {
		log.Printf("[CronService] save jobs: %v", err)
	}
	if enabled {
		s.scheduleJob(t, job, nil)
	} else {
		s.unscheduleJob(id)
	}
	return job
}

func (s *Service) getJobRuns(jobID string, limit float64) []any {
	var out []any
	for _, r := range s.runs {
		if get(r, "jobId") == jobID {
			out = append(out, r)
		}
	}
	v8Sort(out, newestFirst)
	return jsSlice(out, limit)
}

// jsSlice is arr.slice(0, limit) for a number limit (NaN → 0, negative from
// the end).
func jsSlice(a []any, limit float64) []any {
	n := float64(len(a))
	var end float64
	switch {
	case limit != limit: // NaN
		end = 0
	case limit < 0:
		end = n + limit
		if end < 0 {
			end = 0
		}
	case limit > n:
		end = n
	default:
		end = float64(int64(limit))
	}
	out := a[:int(end)]
	if out == nil {
		out = []any{}
	}
	return out
}

// ── live interval phases (liveIntervalPhases in Node, read by references) ──

func (s *Service) observePhase(k string, id any, schedule string, ms, nextTickAt float64) {
	o := jsonx.NewObject()
	set(o, "id", id)
	o.Set("schedule", schedule)
	o.Set("intervalMs", ms)
	o.Set("nextTickAt", nextTickAt)
	if s.live == nil {
		s.live = map[string]livePhase{}
	}
	s.live[k] = livePhase{schedule: schedule, intervalMs: ms, nextTickAt: nextTickAt}
	s.queuePhase(o)
}

func (s *Service) forgetPhase(k string) {
	delete(s.live, k)
	o := jsonx.NewObject()
	o.Set("key", k)
	o.Set("forget", true)
	s.queuePhase(o)
}

func (s *Service) queuePhase(o *jsonx.Object) {
	if s.phases == nil || s.GoOps != nil {
		return // G10: Node reads s.live (cron-node 'phases')
	}
	select {
	case s.phases <- o:
	default:
	}
}

// phaseWorker forwards phases to Node in order, outside the loop.
func (s *Service) phaseWorker() {
	for o := range s.phases {
		if o.Has("forget") {
			// The id itself is what Node keys by; the map key is "s"+id
			// for string ids.
			k := toStr(o.Val("key"))
			o.Delete("key")
			o.Delete("forget")
			if len(k) > 0 && k[0] == 's' {
				o.Set("id", k[1:])
			} else {
				continue
			}
		}
		if _, err := s.node(false, "phase", "phase", o); err != nil {
			log.Printf("[CronService] interval phase: %v", err)
		}
	}
}

// livePhases answers cron-node 'phases' (G10): the interval phases this
// loop observed, by job id, which Node's references read in place of the
// ones Go used to push over the 'phase' op. {node: true} when that op still
// goes to Node (the kill switch): Node reads its own.
func (s *Service) livePhases() *jsonx.Object {
	out := jsonx.NewObject()
	if s.GoOps == nil {
		out.Set("node", true)
		return out
	}
	ph := jsonx.NewObject()
	keys := make([]string, 0, len(s.live))
	for k := range s.live {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys {
		if len(k) == 0 || k[0] != 's' {
			continue
		}
		p := s.live[k]
		o := jsonx.NewObject()
		o.Set("schedule", p.schedule)
		o.Set("intervalMs", p.intervalMs)
		o.Set("nextTickAt", p.nextTickAt)
		ph.Set(k[1:], o)
	}
	out.Set("phases", ph)
	return out
}

// tagRoutineBot settles whose routine a new job is: payload.botId (an id
// or a slug) becomes the bot's id, and a job with none that was asked for
// in a bot's chat (payload.threadId, else sourceThreadId) is that bot's.
// The default Alma agent's jobs carry no botId.
func (s *Service) tagRoutineBot(payload *jsonx.Object) error {
	if payload == nil || s.Bot == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	raw := strings.TrimSpace(toStr(get(payload, "botId")))
	if raw == "undefined" || raw == "null" {
		raw = ""
	}
	if raw == "alma" {
		payload.Delete("botId")
		return nil
	}
	if raw != "" {
		b, ok := s.Bot(ctx, raw)
		if !ok {
			return fmt.Errorf("Bot %s not found", raw)
		}
		payload.Set("botId", b.ID)
		return nil
	}
	if s.ThreadBot == nil {
		return nil
	}
	for _, k := range []string{"threadId", "sourceThreadId"} {
		tid := strings.TrimSpace(toStr(get(payload, k)))
		if tid == "" || tid == "undefined" || tid == "null" {
			continue
		}
		if bid := s.ThreadBot(ctx, tid); bid != "" && bid != "alma" {
			payload.Set("botId", bid)
		}
		return nil
	}
	return nil
}
