package cron

import (
	"log"
	"math"
	"time"

	"github.com/yetone/alma/server-go/internal/cron/croner"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// loadAndScheduleAll schedules every enabled job; cron jobs without a time
// zone get the local one, saved back.
func (s *Service) loadAndScheduleAll(t *task) {
	jobs := s.listJobs()
	// Index persisted starts once; a run cut off before completion may not
	// have updated the job's lastRunAt yet.
	starts := make(map[string]float64)
	for _, r := range s.runs {
		at := persistedTime(get(r, "startedAt"))
		if math.IsInf(at, -1) {
			continue
		}
		k := mapKey(get(r, "jobId"))
		if prev, ok := starts[k]; !ok || at > prev {
			starts[k] = at
		}
	}
	updated := false
	enabled := 0
	for _, job := range jobs {
		o, ok := jsonx.AsObject(job)
		if !ok {
			continue
		}
		next := s.applyDefaultTimezone(o.Val("scheduleType"), get(o, "payload"))
		if jsonx.MarshalString(next) != marshalOrUndefined(get(o, "payload")) {
			o.Set("payload", next)
			updated = true
		}
		if truthy(o.Val("enabled")) {
			enabled++
			s.scheduleJob(t, o, starts)
		}
	}
	if updated {
		if err := s.saveJobs(); err != nil {
			log.Printf("[CronService] save jobs: %v", err)
		}
	}
	log.Printf("[CronService] Loaded %d/%d jobs", enabled, len(jobs))
}

func marshalOrUndefined(v any) string {
	if isUndef(v) {
		return "undefined"
	}
	return jsonx.MarshalString(v)
}

type timerJob struct{ t *jsTimer }

func (j timerJob) stop() { j.t.clear() }

// longTimeout is setLongTimeout: arms in chunks of 2^31-1 ms.
type longTimeout struct {
	s   *Service
	cur *jsTimer
}

func (l *longTimeout) stop() { l.cur.clear() }

func (s *Service) setLongTimeout(dueAt int64, fn func(*task)) *longTimeout {
	l := &longTimeout{s: s}
	var arm func(*task)
	arm = func(*task) {
		remaining := dueAt - s.nowMS()
		if remaining > maxTimerDelayMS {
			l.cur = s.setTimeout(maxTimerDelayMS, arm)
			return
		}
		l.cur = s.setTimeout(math.Max(0, float64(remaining)), fn)
	}
	arm(nil)
	return l
}

// persistedTime reads the ISO timestamps stored by the scheduler. Missing or
// invalid timestamps must not wake Node during startup for date parsing.
func persistedTime(v any) float64 {
	if str, ok := v.(string); ok {
		if ms, ok := dateParseISO(str); ok {
			return ms
		}
	}
	return math.Inf(-1)
}

// untilFirstTick recovers the remaining interval from durable activity.
// A long outage makes the first tick immediately due, not one tick per
// missed interval. A future timestamp never postpones it beyond one period.
func untilFirstTick(job *jsonx.Object, starts map[string]float64, now, ms float64) float64 {
	last := math.Inf(-1)
	if at, ok := starts[mapKey(job.Val("id"))]; ok {
		last = at
	}
	for _, field := range []string{"createdAt", "updatedAt", "lastRunAt"} {
		last = math.Max(last, persistedTime(job.Val(field)))
	}
	if math.IsInf(last, -1) {
		return ms
	}
	return math.Max(0, math.Min(ms, last+ms-now))
}

// scheduleJob is CronService.scheduleJob. The callbacks keep the job object
// they were scheduled with, as Node's closures do. A non-nil starts map is
// supplied when restoring jobs; a normal add, edit or toggle starts afresh.
func (s *Service) scheduleJob(t *task, job *jsonx.Object, starts map[string]float64) {
	id := job.Val("id")
	k := mapKey(id)
	s.unscheduleJob(id)
	name := toStr(job.Val("name"))
	schedule := job.Val("schedule")
	switch job.Val("scheduleType") {
	case "at":
		atVal := schedule
		if _, ok := schedule.(string); !ok {
			atVal = get(schedule, "at")
			if !truthy(atVal) {
				atVal = toStr(schedule)
			}
		}
		atStr := toStr(atVal)
		var dueAt float64
		if relativeRE.MatchString(atStr) {
			created := s.dateParse(job.Val("createdAt"))
			ms, err := parseInterval(atStr)
			if err != nil {
				log.Printf("[CronService] Failed to schedule job %q: %v", name, err)
				return
			}
			dueAt = created + ms
		} else {
			dueAt = s.dateParse(atVal)
			if math.IsNaN(dueAt) {
				log.Printf("[CronService] Invalid schedule for at job %q: %s", name, toStr(schedule))
				return
			}
		}
		// NaN (a relative schedule with an unreadable createdAt) compares
		// false, as in Node: it is armed and fires at once.
		if dueAt-float64(s.nowMS()) <= 0 {
			if truthy(job.Val("lastRunAt")) {
				log.Printf("[CronService] One-shot job %q already ran at %s, auto-disabling", name, toStr(job.Val("lastRunAt")))
				s.toggleJob(t, id, false)
				return
			}
			log.Printf("[CronService] One-shot job %q is in the past, executing now", name)
			s.spawn(func(t *task) { s.executeOneShot(t, job) })
			return
		}
		due := int64(dueAt)
		if math.IsNaN(dueAt) {
			due = s.nowMS()
		}
		s.activeJobs[k] = s.setLongTimeout(due, func(t *task) { s.executeOneShot(t, job) })
		log.Printf("[CronService] Scheduled one-shot %q at %s", name, toStr(schedule))
	case "every":
		everyStr, ok := schedule.(string)
		if !ok {
			everyStr, ok = get(schedule, "every").(string)
		}
		if !ok || everyStr == "" {
			log.Printf("[CronService] Invalid schedule for every job %q: %s", name, jsonx.MarshalString(schedule))
			return
		}
		ms, err := parseInterval(everyStr)
		if err != nil {
			log.Printf("[CronService] Failed to schedule job %q: %v", name, err)
			return
		}
		if err := validateNativeInterval(ms); err != nil {
			log.Printf("[CronService] Failed to schedule job %q: %v", name, err)
			return
		}
		now := float64(s.nowMS())
		first := ms
		if starts != nil {
			first = untilFirstTick(job, starts, now, ms)
		}
		s.observePhase(k, id, everyStr, ms, now+first)
		running := false
		s.activeJobs[k] = timerJob{s.setIntervalFrom(first, ms, func(t *task) {
			s.observePhase(k, id, everyStr, ms, float64(s.nowMS())+ms)
			s.notify()
			if running {
				log.Printf("[CronService] Interval job %q is still running, skipping tick.", name)
				return
			}
			running = true
			s.executeJob(t, job)
			running = false
		})}
		log.Printf("[CronService] Scheduled interval %q every %s", name, toStr(schedule))
	case "cron":
		cronVal := schedule
		if _, ok := schedule.(string); !ok {
			cronVal = get(schedule, "cron")
			if !truthy(cronVal) {
				cronVal = toStr(schedule)
			}
		}
		payload := job.Val("payload")
		if nullish(payload) {
			log.Printf("[CronService] Failed to schedule job %q: TypeError: Cannot read properties of %s (reading 'timezone')", name, jsNullish(payload))
			return
		}
		tz := ""
		if z := get(payload, "timezone"); truthy(z) {
			tz = toStr(z)
		}
		pattern, ok := cronVal.(string)
		if !ok {
			log.Printf("[CronService] Failed to schedule job %q: TypeError: Invalid pattern", name)
			return
		}
		c, err := croner.Parse(pattern, tz)
		if err != nil {
			log.Printf("[CronService] Failed to schedule job %q: %v", name, err)
			return
		}
		cj := &cronJob{s: s, c: c, fn: func(t *task) { s.executeJob(t, job) }}
		cj.schedule()
		s.activeJobs[k] = cj
		suffix := ""
		if tz != "" {
			suffix = " (TZ: " + tz + ")"
		}
		log.Printf("[CronService] Scheduled cron %q with pattern %s%s", name, pattern, suffix)
	}
}

func (s *Service) unscheduleJob(id any) {
	k := mapKey(id)
	s.forgetPhase(k)
	if j := s.activeJobs[k]; j != nil {
		j.stop()
		delete(s.activeJobs, k)
	}
}

// dateParse is new Date(v).getTime() / Date.parse(v): exact ISO forms here,
// anything else from V8 through Node.
func (s *Service) dateParse(v any) float64 {
	if sv, ok := v.(string); ok {
		if ms, ok := dateParseISO(sv); ok {
			return ms
		}
	}
	if f, ok := v.(float64); ok { // new Date(number)
		if math.Abs(f) > 8.64e15 {
			return math.NaN()
		}
		return math.Trunc(f)
	}
	o, err := s.node(false, "date", "value", v)
	if err != nil {
		return math.NaN()
	}
	if f, ok := get(o, "ms").(float64); ok {
		return f
	}
	return math.NaN()
}

// ── croner's scheduling loop (protect: true) ──

type cronJob struct {
	s          *Service
	c          *croner.Cron
	fn         func(*task)
	timer      *jsTimer
	stopped    bool
	blocking   bool
	currentRun time.Time
}

const cronerMaxDelay = 30 * 1000

// schedule is Cron.schedule: wait at most 30 s, then check the target.
func (j *cronJob) schedule() {
	if j.stopped {
		return
	}
	now := j.s.now()
	next, ok := j.c.Next(now)
	if !ok {
		return
	}
	after := now
	if !j.currentRun.IsZero() {
		after = j.currentRun
	}
	target, ok := j.c.Next(after)
	if !ok {
		return
	}
	wait := float64(next.UnixMilli() - now.UnixMilli())
	if wait > cronerMaxDelay {
		wait = cronerMaxDelay
	}
	j.timer = j.s.setTimeout(wait, func(t *task) { j.checkTrigger(t, target) })
}

func (j *cronJob) checkTrigger(t *task, target time.Time) {
	if j.stopped {
		return
	}
	now := j.s.now()
	if now.UnixMilli() >= target.UnixMilli() && !j.blocking {
		j.blocking = true
		j.currentRun = now
		j.s.spawn(func(t *task) {
			j.fn(t)
			j.blocking = false
		})
	}
	j.schedule()
}

func (j *cronJob) stop() {
	j.stopped = true
	j.timer.clear()
}
