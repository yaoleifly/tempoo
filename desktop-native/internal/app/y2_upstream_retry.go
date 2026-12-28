package app

// Live upstream retry feedback (Discord: xiaoyumuxi): when the backend emits
// `generation_retry` for a failing upstream LLM request (HTTP 499, 500, 502,
// 503, 504, 429, network drop, stream timeout, empty stream), keep per-thread
// state so the quiet typing indicator immediately replaces "Thinking..." with
// the status code, concise detail, countdown and attempt count, clearing as
// soon as output resumes or the turn ends.

import (
	"encoding/json"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type y2UpstreamRetry struct {
	attempt     int
	maxAttempts int
	statusCode  int
	message     string
	retryAt     time.Time
	model       string // set when the turn moves on to another model (chat.fallbackModels)
}

var y2RetryNow = time.Now

const y2RetryDetailMaxRunes = 48

// y2RetryFg is the quiet warm-amber tint for upstream retry notices (matching
// mobile Theme.Personal.ochre): legible immediately without adding a loud card.
func y2RetryFg(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#d6a458")
	}
	return ui.Hex("#b07a22")
}

func (a *App) y2RetryFor(threadID string) *y2UpstreamRetry {
	if threadID == "" || a.y2Retries == nil {
		return nil
	}
	return a.y2Retries[threadID]
}

func (a *App) y2ClearUpstreamRetry(threadID string) {
	if threadID == "" || a.y2Retries == nil {
		return
	}
	if _, ok := a.y2Retries[threadID]; ok {
		delete(a.y2Retries, threadID)
		a.y2RetrySeq++
	}
}

func (a *App) y2ScheduleRetryTick(seq int) {
	if a.win == nil && a.post == nil {
		return
	}
	now := y2RetryNow()
	var soonest time.Time
	for _, r := range a.y2Retries {
		if r == nil || !r.retryAt.After(now) {
			continue
		}
		if soonest.IsZero() || r.retryAt.Before(soonest) {
			soonest = r.retryAt
		}
	}
	if soonest.IsZero() {
		return
	}
	rem := soonest.Sub(now)
	// Wake right when the displayed ceil(seconds) value changes.
	step := rem % time.Second
	if step <= 0 {
		step = time.Second
	}
	if step < 100*time.Millisecond {
		step = 100 * time.Millisecond
	}
	time.AfterFunc(step, func() {
		a.update(func() {
			if a.y2RetrySeq != seq {
				return
			}
			a.y2ScheduleRetryTick(seq)
		})
	})
}

func (a *App) y2UpstreamRetryOnEvent(ev api.Event) {
	switch ev.Type {
	case "generation_retry":
		var d struct {
			ThreadID    string `json:"threadId"`
			Clear       bool   `json:"clear"`
			Attempt     int    `json:"attempt"`
			MaxAttempts int    `json:"maxAttempts"`
			StatusCode  int    `json:"statusCode"`
			Message     string `json:"message"`
			RetryInMs   int64  `json:"retryInMs"`
			RetryAtMs   int64  `json:"retryAtMs"`
			Model       string `json:"model"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || d.ThreadID == "" {
			return
		}
		if d.Clear {
			a.y2ClearUpstreamRetry(d.ThreadID)
			return
		}
		now := y2RetryNow()
		var retryAt time.Time
		switch {
		case d.RetryInMs > 0:
			retryAt = now.Add(time.Duration(d.RetryInMs) * time.Millisecond)
		case d.RetryAtMs > 0:
			retryAt = time.UnixMilli(d.RetryAtMs)
		default:
			retryAt = now
		}
		if a.y2Retries == nil {
			a.y2Retries = map[string]*y2UpstreamRetry{}
		}
		a.y2Retries[d.ThreadID] = &y2UpstreamRetry{
			attempt:     d.Attempt,
			maxAttempts: d.MaxAttempts,
			statusCode:  d.StatusCode,
			message:     strings.TrimSpace(d.Message),
			retryAt:     retryAt,
			model:       strings.TrimSpace(d.Model),
		}
		a.y2RetrySeq++
		a.y2ScheduleRetryTick(a.y2RetrySeq)

	case "message_delta":
		if len(a.y2Retries) == 0 {
			return
		}
		if tid := ev.ThreadID(); tid != "" {
			a.y2ClearUpstreamRetry(tid)
		}

	case "message_added":
		if len(a.y2Retries) == 0 {
			return
		}
		if m, err := ev.Message(); err == nil && m.ThreadID != "" && m.Role() == "assistant" && y2HasAssistantOutput(m.Message.Parts) {
			a.y2ClearUpstreamRetry(m.ThreadID)
		}

	case "generating_snapshot":
		if len(a.y2Retries) == 0 {
			return
		}
		var d struct {
			IDs []string `json:"ids"`
		}
		if json.Unmarshal(ev.Data, &d) != nil {
			return
		}
		live := make(map[string]bool, len(d.IDs))
		for _, id := range d.IDs {
			live[id] = true
		}
		changed := false
		for tid := range a.y2Retries {
			if !live[tid] {
				delete(a.y2Retries, tid)
				changed = true
			}
		}
		if changed {
			a.y2RetrySeq++
		}

	case "thread_generating":
		var d struct {
			ID           string `json:"id"`
			IsGenerating bool   `json:"isGenerating"`
			Reason       string `json:"reason"`
			Model        string `json:"model"`
		}
		if json.Unmarshal(ev.Data, &d) != nil || d.ID == "" {
			return
		}
		if r := a.y2RetryFor(d.ID); d.IsGenerating && r != nil && r.model != "" && r.model == d.Model {
			// The backup model has started: say so until its first words.
			return
		}
		if d.IsGenerating || d.Reason != "reset" {
			a.y2ClearUpstreamRetry(d.ID)
		}

	case "generation_completed", "generation_stopped", "generation_error", "error":
		if tid := ev.ThreadID(); tid != "" {
			a.y2ClearUpstreamRetry(tid)
		} else if ev.Type == "error" && len(a.y2Retries) > 0 {
			a.y2Retries = nil
			a.y2RetrySeq++
		}
	}
}

func y2HasAssistantOutput(parts []api.Part) bool {
	for i := range parts {
		p := &parts[i]
		switch {
		case p.Type == "text" || p.Type == "output_text" || p.Type == "reasoning":
			if strings.TrimSpace(p.Text) != "" {
				return true
			}
		case p.IsTool() || p.Type == "file" || p.Type == "image" || p.Type == "output_image":
			return true
		}
	}
	return false
}

func y2RetryDetail(statusCode int, raw string) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if s == "" {
		return ""
	}
	if statusCode > 0 {
		codeStr := strconv.Itoa(statusCode)
		low := strings.ToLower(s)
		if low == codeStr || low == "http "+codeStr || low == "status "+codeStr || low == "client closed request" {
			return ""
		}
		if std := strings.ToLower(http.StatusText(statusCode)); std != "" && (low == std || low == codeStr+" "+std || low == "http "+codeStr+" "+std) {
			return ""
		}
	}
	runes := []rune(s)
	if len(runes) > y2RetryDetailMaxRunes {
		return strings.TrimSpace(string(runes[:y2RetryDetailMaxRunes-1])) + "…"
	}
	return s
}

func (r *y2UpstreamRetry) remainingSeconds(now time.Time) int {
	if r == nil || !r.retryAt.After(now) {
		return 0
	}
	sec := int(math.Ceil(r.retryAt.Sub(now).Seconds()))
	if sec < 1 {
		return 1
	}
	return sec
}

func (r *y2UpstreamRetry) label(now time.Time) string {
	if r == nil {
		return ""
	}
	if r.model != "" {
		reason := y2RetryDetail(r.statusCode, r.message)
		if reason == "" && r.statusCode > 0 {
			reason = "HTTP " + strconv.Itoa(r.statusCode)
		} else if reason == "" {
			reason = i18n.T("chat.retry.upstreamError", "Upstream error")
		}
		return i18n.T("chat.retry.switching", "{{reason}} · switching to {{model}}…",
			"reason", reason, "model", r.model[strings.Index(r.model, ":")+1:])
	}
	sec := r.remainingSeconds(now)
	att := r.attempt
	if att <= 0 {
		att = 1
	}
	maxAtt := r.maxAttempts
	if maxAtt < att {
		maxAtt = att
	}
	attS := strconv.Itoa(att)
	maxS := strconv.Itoa(maxAtt)
	if r.statusCode > 0 {
		codeS := strconv.Itoa(r.statusCode)
		var base string
		if sec > 0 {
			base = i18n.T("chat.retry.statusCountdown",
				"Upstream error ({{code}}) · retrying in {{seconds}}s ({{attempt}}/{{max}})…",
				"code", codeS, "seconds", strconv.Itoa(sec), "attempt", attS, "max", maxS)
		} else {
			base = i18n.T("chat.retry.statusRetrying",
				"Upstream error ({{code}}) · retrying ({{attempt}}/{{max}})…",
				"code", codeS, "attempt", attS, "max", maxS)
		}
		if detail := y2RetryDetail(r.statusCode, r.message); detail != "" {
			return base + " · " + detail
		}
		return base
	}
	reason := y2RetryDetail(0, r.message)
	if reason == "" {
		reason = i18n.T("chat.retry.upstreamError", "Upstream error")
	}
	if sec > 0 {
		return i18n.T("chat.retry.reasonCountdown",
			"{{reason}} · retrying in {{seconds}}s ({{attempt}}/{{max}})…",
			"reason", reason, "seconds", strconv.Itoa(sec), "attempt", attS, "max", maxS)
	}
	return i18n.T("chat.retry.reasonRetrying",
		"{{reason}} · retrying ({{attempt}}/{{max}})…",
		"reason", reason, "attempt", attS, "max", maxS)
}
