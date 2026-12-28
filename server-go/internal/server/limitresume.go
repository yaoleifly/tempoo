package server

// A turn stopped by a provider's usage or rate limit comes back by itself
// when the limit lifts (Discord: chumyin). On the limit's generation_error
// the thread gets a scheduled send, "Continue", due at the reset time the
// provider gave (details.resetAt) plus a margin; with no reset time, after
// a backoff (5, 15, 45 minutes). It is an ordinary scheduled send: the
// composer's banner shows it, Send now and Cancel work on it, it outlives a
// restart, and whichever server holds the sends (Go or Node) sends it.
//
// Not armed: an exhausted quota with no reset time (that is billing, and
// does not lift by waiting), a cron run (its schedule runs it again), a
// thread that already has a scheduled send, or the fifth limit in a row on
// one thread without a turn finishing in between.

import (
	"bytes"
	"context"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	limitResumeText         = "Continue"
	limitResumeMargin       = 30 * time.Second
	limitResumeExpiredGrace = 60 * time.Second
	limitResumeMaxWait      = 35 * 24 * time.Hour
	limitResumeMaxRuns      = 4
)

// limitResume counts the limits in a row per thread.
type limitResume struct {
	mu           sync.Mutex
	runs         map[string]int
	lastIncident map[string]string
	now          func() time.Time
	delay        time.Duration // before the scheduled send is written
	enabled      func() bool   // general.autoResumeUsageLimit (nil: on)
	// set is the scheduled send's write; false when the thread has one.
	set func(threadID string, at time.Time) bool
	// unset drops the send set for at, if it is still that one.
	unset func(threadID string, at time.Time)
	// pending: the sends this server set, by thread.
	pending map[string]time.Time
}

// limitInfo reads a generation_error's data: whether it is a usage or rate
// limit, when it lifts (zero when the provider did not say), and whether
// it is an exhausted quota. The same test as the desktop card's ux33Parse.
func limitInfo(data *jsonx.Object) (limit bool, resetAt time.Time, quota bool) {
	limit, resetAt, quota, _, _ = limitDetails(data)
	return limit, resetAt, quota
}

func limitDetails(data *jsonx.Object) (limit bool, resetAt time.Time, quota bool, windowKind string, incidentKey string) {
	if data == nil {
		return false, time.Time{}, false, "", ""
	}
	d := data
	if det, ok := jsonx.AsObject(data.Val("details")); ok && det != nil {
		d = det
	}
	code := ""
	switch v := d.Val("code").(type) {
	case string:
		code = v
	case float64:
		if v == 429 {
			code = "429"
		}
	}
	typ, _ := d.Val("type").(string)
	k := strings.ToLower(code + " " + typ)
	sc, _ := d.Val("statusCode").(float64)
	limit = sc == 429 || code == "429"
	for _, s := range []string{"rate_limit", "ratelimit", "usage_limit", "insufficient_quota", "quota_exceeded", "resource_exhausted", "too_many_requests"} {
		limit = limit || strings.Contains(k, s)
	}
	if !limit {
		return false, time.Time{}, false, "", ""
	}
	if s, ok := d.Val("resetAt").(string); ok {
		resetAt, _ = time.Parse(time.RFC3339Nano, s)
	}
	quota = strings.Contains(k, "insufficient_quota") || strings.Contains(k, "quota_exceeded")

	if wk, ok := d.Val("windowKind").(string); ok {
		windowKind = herdr.NormalizeWindowKind(wk)
	}
	if windowKind == "" {
		if wk, ok := d.Val("window_kind").(string); ok {
			windowKind = herdr.NormalizeWindowKind(wk)
		}
	}
	if windowKind == "" {
		var parts []string
		for _, raw := range []any{d.Val("message"), data.Val("error"), d.Val("responseBody")} {
			if s, ok := raw.(string); ok && s != "" {
				parts = append(parts, s)
			}
		}
		if len(parts) > 0 {
			windowKind = herdr.ParseUsageLimitWindowKind(strings.Join(parts, " "))
		}
	}

	if !resetAt.IsZero() {
		incidentKey = "at:" + strconv.FormatInt(resetAt.UnixMilli()/60_000, 10)
	} else if mid, ok := data.Val("messageId").(string); ok && strings.TrimSpace(mid) != "" {
		incidentKey = "turn:" + strings.TrimSpace(mid)
	}
	return true, resetAt, quota, windowKind, incidentKey
}

// observe is OnBroadcast's part: a limit's generation_error arms the
// resume; a finished turn ends the run of limits; a thread's other end
// leaves the count as it is.
func (l *limitResume) observe(frame []byte) {
	if l == nil || !bytes.Contains(frame, []byte(`"generation_`)) {
		return
	}
	v, err := jsonx.Parse(frame)
	if err != nil {
		return
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return
	}
	typ, _ := o.Val("type").(string)
	data, _ := jsonx.AsObject(o.Val("data"))
	if data == nil {
		return
	}
	id, _ := data.Val("threadId").(string)
	if id == "" {
		return
	}
	switch typ {
	case "generation_completed":
		// The turn went through (a retry by hand, or the resume itself):
		// a resume still waiting is not wanted any more.
		l.mu.Lock()
		delete(l.runs, id)
		delete(l.lastIncident, id)
		at, ok := l.pending[id]
		delete(l.pending, id)
		l.mu.Unlock()
		if ok && l.unset != nil && at.After(l.now()) {
			go l.unset(id, at)
		}
		return
	case "generation_error":
	default:
		return
	}
	if _, cron := data.Val("cronRunId").(string); cron {
		return
	}
	if l.enabled != nil && !l.enabled() {
		return
	}
	limit, resetAt, quota, windowKind, incidentKey := limitDetails(data)
	if !limit {
		l.mu.Lock()
		delete(l.runs, id)
		delete(l.lastIncident, id)
		l.mu.Unlock()
		return
	}
	at, ok := l.when(id, resetAt, quota, windowKind, incidentKey)
	if !ok {
		return
	}
	go func() {
		if l.delay > 0 {
			time.Sleep(l.delay)
		}
		if l.set(id, at) {
			l.mu.Lock()
			if l.pending == nil {
				l.pending = map[string]time.Time{}
			}
			l.pending[id] = at
			l.mu.Unlock()
			log.Printf("[LimitResume] thread %s: continues at %s", id, at.UTC().Format(time.RFC3339))
		}
	}()
}

// when is the time a limit on id lifts enough to try again; false: not
// armed.
func (l *limitResume) when(id string, resetAt time.Time, quota bool, windowKind, incidentKey string) (time.Time, bool) {
	now := l.now()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.runs == nil {
		l.runs = map[string]int{}
	}
	if l.lastIncident == nil {
		l.lastIncident = map[string]string{}
	}
	if incidentKey != "" && l.lastIncident[id] == incidentKey {
		return time.Time{}, false
	}
	n := l.runs[id]
	if n >= limitResumeMaxRuns {
		log.Printf("[LimitResume] thread %s: %d limits in a row, not resumed again", id, n)
		return time.Time{}, false
	}
	var at time.Time
	switch {
	case resetAt.After(now) && resetAt.Sub(now) <= limitResumeMaxWait:
		at = resetAt.Add(limitResumeMargin)
	case !resetAt.IsZero() && !resetAt.After(now.Add(-limitResumeExpiredGrace)):
		// Expired resetAt beyond clock-skew grace: do not arm or fall back to backoff.
		return time.Time{}, false
	case !resetAt.IsZero() && !resetAt.After(now):
		// Within clock-skew grace: arm once at now + margin (incidentKey dedups repeats).
		at = now.Add(limitResumeMargin)
	case quota:
		return time.Time{}, false
	default:
		backoffs := herdr.ResumeBackoffSchedule(windowKind)
		at = now.Add(backoffs[min(n, len(backoffs)-1)])
	}
	l.runs[id] = n + 1
	if incidentKey != "" {
		l.lastIncident[id] = incidentKey
	}
	return at, true
}

// limitResumeSet writes the scheduled send through this server's own
// route, Go's or Node's, unless the thread already has one, and auto-snoozes
// the thread until at so it appears in the Snoozed shelf with countdown.
func (s *Server) limitResumeSet(threadID string, at time.Time) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	path := "/api/threads/" + url.PathEscape(threadID) + "/scheduled-send"
	code, v := s.selfCall(ctx, http.MethodGet, path, nil)
	if code != http.StatusOK {
		log.Printf("[LimitResume] thread %s: reading its scheduled send: %d", threadID, code)
		return false
	}
	if o, _ := jsonx.AsObject(v); o != nil && o.Val("scheduledSend") != nil {
		return false // the user's own send stays
	}
	body := jsonx.NewObject()
	body.Set("text", limitResumeText)
	body.Set("at", float64(at.UnixMilli()))
	if code, _ := s.selfCall(ctx, http.MethodPut, path, body); code != http.StatusOK {
		log.Printf("[LimitResume] thread %s: scheduling the resume: %d", threadID, code)
		return false
	}
	s.limitResumeSnooze(ctx, threadID, at)
	return true
}

// limitResumeSnooze puts threadID into the Snoozed shelf until at (unless it
// is already manually snoozed until a later time).
func (s *Server) limitResumeSnooze(ctx context.Context, threadID string, at time.Time) {
	tpath := "/api/threads/" + url.PathEscape(threadID)
	if code, v := s.selfCall(ctx, http.MethodGet, tpath, nil); code == http.StatusOK {
		if o, _ := jsonx.AsObject(v); o != nil {
			if md, _ := jsonx.AsObject(o.Val("metadata")); md != nil {
				if u, ok := md.Val("snoozedUntil").(string); ok && u != "" {
					if prev, err := time.Parse(time.RFC3339, u); err == nil && prev.After(at) {
						reason, _ := md.Val("snoozeReason").(string)
						if reason != "usage_limit" {
							return // keep a longer manual snooze
						}
					}
				}
			}
		}
	}
	meta := jsonx.NewObject()
	meta.Set("snoozedUntil", at.UTC().Format(time.RFC3339))
	meta.Set("snoozedAt", time.Now().UTC().Format(time.RFC3339))
	meta.Set("snoozeReason", "usage_limit")
	patch := jsonx.NewObject()
	patch.Set("metadata", meta)
	patch.Set("skipUpdatedAt", true)
	if code, _ := s.selfCall(ctx, http.MethodPut, tpath, patch); code != http.StatusOK {
		log.Printf("[LimitResume] thread %s: setting snooze metadata: %d", threadID, code)
	}
}

// limitResumeUnset deletes the thread's scheduled send if it is still the
// resume set for at; a send the user set or changed stays.
func (s *Server) limitResumeUnset(threadID string, at time.Time) {
	s.limitResumeDelete(threadID, func(ms int64) bool { return ms == at.UnixMilli() }, "went through")
}

// limitResumeDrop deletes the thread's resume whenever it is set for: the
// user stopped the thread's work.
func (s *Server) limitResumeDrop(threadID string) {
	s.limitResumeDelete(threadID, func(int64) bool { return true }, "stopped")
}

func (s *Server) limitResumeDelete(threadID string, at func(ms int64) bool, why string) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	path := "/api/threads/" + url.PathEscape(threadID) + "/scheduled-send"
	code, v := s.selfCall(ctx, http.MethodGet, path, nil)
	if code != http.StatusOK {
		return
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return
	}
	ss, _ := jsonx.AsObject(o.Val("scheduledSend"))
	if ss == nil {
		return
	}
	text, _ := ss.Val("text").(string)
	ms, _ := ss.Val("at").(float64)
	if text != limitResumeText || !at(int64(ms)) {
		return
	}
	if code, _ := s.selfCall(ctx, http.MethodDelete, path, nil); code == http.StatusOK {
		log.Printf("[LimitResume] thread %s: %s, resume dropped", threadID, why)
	}
	s.limitResumeClearSnooze(ctx, threadID)
}

func (s *Server) limitResumeClearSnooze(ctx context.Context, threadID string) {
	tpath := "/api/threads/" + url.PathEscape(threadID)
	code, v := s.selfCall(ctx, http.MethodGet, tpath, nil)
	if code != http.StatusOK {
		return
	}
	o, _ := jsonx.AsObject(v)
	if o == nil {
		return
	}
	md, _ := jsonx.AsObject(o.Val("metadata"))
	if md == nil || md.Val("snoozeReason") != "usage_limit" {
		return
	}
	meta := jsonx.NewObject()
	meta.Set("snoozedUntil", nil)
	meta.Set("snoozedAt", nil)
	meta.Set("snoozeReason", nil)
	patch := jsonx.NewObject()
	patch.Set("metadata", meta)
	patch.Set("skipUpdatedAt", true)
	_, _ = s.selfCall(ctx, http.MethodPut, tpath, patch)
}
