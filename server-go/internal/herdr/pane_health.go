package herdr

// Pane health detection for abnormal coding-agent states in Herdr panes
// (Discord: Taichi94):
//
//  1. Usage limit reached — an agent hit its provider/plan quota (Codex
//     "You've hit your usage limit. ... or try again at 3:06 PM.", Claude Code
//     "You've hit your weekly limit · resets 5am (Asia/Shanghai)", pi/omp
//     rate-limit error, etc.) so the pane is NOT "done".
//  2. Disconnected / exited agent — the agent process exited to a bare shell
//     after printing a reconnect/resume command (Codex "Disconnected from this
//     task. Any running work continues. To reconnect, run: codex resume <id>"
//     above a PowerShell/POSIX prompt, Claude "claude --resume <id>", etc.) so
//     the pane is NOT "idle" and can be resumed in one click.
//  3. Account / authentication error — the agent's login expired or was logged
//     out ("Not logged in · Please run /login", 401/authentication_failed),
//     the account was banned/suspended/disabled/region-blocked, or billing
//     credits ran out with no reset window, so the pane is NOT "done" and can
//     fail over to another account or agent.

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Canonical usage-limit window kinds.
const (
	UsageLimitWindow5h      = "5h"
	UsageLimitWindowSession = "session"
	UsageLimitWindowDaily   = "daily"
	UsageLimitWindowWeekly  = "weekly"
	UsageLimitWindowMonthly = "monthly"
)

// UsageLimitInfo describes a detected provider/plan usage limit on a pane.
type UsageLimitInfo struct {
	Message    string
	ResetText  string
	ResetAt    int64  // Unix ms; 0 when unknown
	WindowKind string // "5h" | "session" | "daily" | "weekly" | "monthly" | ""
}

// JSON encodes UsageLimitInfo for snapshots and /api/herdr/workspaces.
func (u *UsageLimitInfo) JSON() *jsonx.Object {
	if u == nil {
		return nil
	}
	o := jsonx.NewRecord(4)
	o.Set("message", u.Message)
	if u.ResetText != "" {
		o.Set("reset_text", u.ResetText)
	}
	if u.ResetAt > 0 {
		o.Set("reset_at", float64(u.ResetAt))
	}
	if u.WindowKind != "" {
		o.Set("window_kind", u.WindowKind)
	}
	return o
}

// Equal reports whether two UsageLimitInfo pointers carry identical values.
func (u *UsageLimitInfo) Equal(other *UsageLimitInfo) bool {
	if u == nil || other == nil {
		return u == other
	}
	return u.Message == other.Message && u.ResetText == other.ResetText && u.ResetAt == other.ResetAt && u.WindowKind == other.WindowKind
}

// DisconnectedInfo describes an agent that disconnected/exited to a bare shell
// with a known session that can be resumed.
type DisconnectedInfo struct {
	Agent     string
	SessionID string
	Command   string
	Reason    string
}

// JSON encodes DisconnectedInfo for snapshots and /api/herdr/workspaces.
func (d *DisconnectedInfo) JSON() *jsonx.Object {
	if d == nil {
		return nil
	}
	o := jsonx.NewRecord(4)
	o.Set("agent", d.Agent)
	if d.SessionID != "" {
		o.Set("session_id", d.SessionID)
	}
	if d.Command != "" {
		o.Set("command", d.Command)
	}
	if d.Reason != "" {
		o.Set("reason", d.Reason)
	}
	return o
}

// Equal reports whether two DisconnectedInfo pointers carry identical values.
func (d *DisconnectedInfo) Equal(other *DisconnectedInfo) bool {
	if d == nil || other == nil {
		return d == other
	}
	return d.Agent == other.Agent && d.SessionID == other.SessionID && d.Command == other.Command && d.Reason == other.Reason
}

// Canonical account-error kinds.
const (
	AccountErrorLoggedOut = "logged_out"
	AccountErrorBanned    = "banned"
	AccountErrorBilling   = "billing"
)

// AccountErrorInfo describes a non-transient account or authentication failure
// on a pane (logged out, banned/suspended, or billing balance exhausted).
type AccountErrorInfo struct {
	Kind    string // "logged_out" | "banned" | "billing"
	Message string
}

// JSON encodes AccountErrorInfo for snapshots and /api/herdr/workspaces.
func (a *AccountErrorInfo) JSON() *jsonx.Object {
	if a == nil {
		return nil
	}
	o := jsonx.NewRecord(2)
	o.Set("kind", a.Kind)
	o.Set("message", a.Message)
	return o
}

// Equal reports whether two AccountErrorInfo pointers carry identical values.
func (a *AccountErrorInfo) Equal(other *AccountErrorInfo) bool {
	if a == nil || other == nil {
		return a == other
	}
	return a.Kind == other.Kind && a.Message == other.Message
}

var (
	healthAnsiRe = lazyre.New(`\x1b(?:\[[0-?]*[ -/]*[@-~]|\][^\x07\x1b]*(?:\x07|\x1b\\)|[@-Z\\-_])`)

	// High-signal usage limit banners printed by coding agents. Deliberately
	// specific so ordinary code/discussion mentioning "usage limit" never matches.
	reUsageLimitStrong = lazyre.New(`(?i)(?:^|[\s■⚠✕✗•·│:(])(?:you['’]ve hit your (?:(?:monthly|weekly|daily|\d+-hour|session)\s+)?(?:usage\s+)?limit\b|you have hit your (?:(?:monthly|weekly|daily|\d+-hour|session)\s+)?(?:usage\s+)?limit\b|(?:claude\s+|codex\s+)?(?:\d+-hour\s+)?usage limit reached\b|\d+-hour limit reached\b|(?:monthly|weekly|daily) limit reached\b|usage_limit_reached\b|out of (?:its|your) allowance\b)`)
	reUsageLimitError  = lazyre.New(`(?i)(?:usage_limit_reached|rate_limit_exceeded|rate_limit_error|usage limit reached|hit your (?:(?:monthly|weekly|daily|\d+-hour|session)\s+)?(?:usage\s+)?limit|(?:monthly|weekly|daily) limit reached|out of (?:its|your) allowance|quota exceeded|insufficient_quota|too many requests|429\b.*(?:rate|limit|quota|rejected|too many|allowance))`)
	reScreenLimitMark  = lazyre.New(`(?i)^(?:[■⚠✕✗!]\s*|(?:api\s+)?error:\s*)(?:.*(?:rate limit|usage limit|quota exceeded|too many requests|out of (?:its|your) allowance|429\b|hit your (?:(?:monthly|weekly|daily|\d+-hour|session)\s+)?(?:usage\s+)?limit).*)`)
	reBillingQuota     = lazyre.New(`(?i)(?:insufficient[_\s]quota|out of credits|credit balance is too low|insufficient (?:balance|credits?)|billing hard limit|check your (?:plan and )?billing)`)

	// High-signal authentication / logout / ban / billing banners printed by coding agents.
	// Deliberately specific so ordinary code discussion mentioning "login" or "401" never matches.
	reLoggedOutStrong = lazyre.New(`(?i)(?:not logged in\s*[·•:\-]\s*please run /login|please run /login\b|run\s+` + "`?" + `(?:claude|codex|agy)?\s*/?login` + "`?" + `\s+to\s+(?:authenticate|sign in|log in|continue)|invalid api key\s*[·•:\-]\s*(?:fix external api key|please run /login)|you are not logged in\b|oauth token (?:has )?expired|your (?:access |session )?token (?:has )?(?:expired|been revoked)|session (?:has )?expired[.,:\s]+(?:please )?(?:log ?in|sign ?in|re-?authenticate|run /login)|token[_\s]?(?:expired|revoked)|refresh_token_reused|authentication_failed\b|authentication_error\b|not authenticated[.,:\s]+(?:please )?(?:log ?in|sign ?in|run\s+(?:claude|codex|/?login)))`)
	reLoggedOutError  = lazyre.New(`(?i)(?:not logged in\b|please (?:run /login|log ?in|sign ?in|re-?authenticate)|authentication[_\s]?(?:failed|error|required)|invalid[_\s]+(?:api[_\s]+key|bearer|access[_\s]+token|credentials|auth)|oauth.*(?:expired|invalid|revoked)|invalid_grant|unauthorized\b|401\b.*(?:unauthorized|authentication|invalid|expired|token|key))`)

	reBannedStrong = lazyre.New(`(?i)(?:your account (?:has been |is )?(?:banned|suspended|disabled|deactivated|terminated|locked|restricted|blocked)|your account can['’]t receive replies|account[_\s]?(?:banned|suspended|disabled|deactivated|terminated)|organization (?:has been )?(?:disabled|suspended|banned)|workspace (?:has been )?(?:disabled|suspended|banned)|access (?:has been )?(?:revoked|suspended|terminated)|not available in your (?:country|region)|unsupported_country_region_territory)`)
	reBannedError  = lazyre.New(`(?i)(?:account.*(?:banned|suspended|disabled|deactivated|terminated|blocked|restricted)|organization.*(?:disabled|suspended|banned)|forbidden.*(?:account|region|country|suspended|banned|disabled)|403\b.*(?:forbidden|suspended|banned|disabled|deactivated|account|region|country|blocked))`)

	reScreenAccountMark = lazyre.New(`(?i)^(?:[■⚠✕✗!]\s*|(?:api\s+)?error:\s*)(?:.*(?:not logged in|/login|authentication|unauthorized|401\b|403\b|account.*(?:banned|suspended|disabled|deactivated|can['’]t receive|blocked)|credit balance is too low|out of credits|insufficient[_\s](?:quota|credits?|balance)|billing hard limit).*)`)

	// Window kind extraction patterns (precedence: monthly > weekly > daily > 5h > session).
	reWindowMonthly = lazyre.New(`(?i)\b(?:monthly|30[- ]?days?\s+(?:usage\s+|rate\s+)?(?:limit|quota|allowance|window)|per[- ]?month)\b`)
	reWindowWeekly  = lazyre.New(`(?i)\b(?:weekly|7[- ]?days?\s+(?:usage\s+|rate\s+)?(?:limit|quota|allowance|window)|per[- ]?week)\b`)
	reWindowDaily   = lazyre.New(`(?i)\b(?:daily|24[- ]?(?:hours?|hrs?)\s+(?:usage\s+|rate\s+)?(?:limit|quota|allowance|window)|per[- ]?day)\b`)
	reWindow5h      = lazyre.New(`(?i)\b(?:5[- ]?(?:hours?|hrs?)|5h\s+(?:usage\s+|rate\s+)?(?:limit|quota|allowance|window))\b`)
	reWindowSession = lazyre.New(`(?i)\b(?:session\s+(?:usage\s+|rate\s+)?(?:limit|quota|allowance|window)|\d+[- ]?(?:hours?|hrs?)\s+(?:usage\s+|rate\s+)?(?:limit|quota|allowance|window))\b`)

	// Reset time extraction patterns.
	reRetryAfterHTTP  = lazyre.New(`(?i)\bretry[-_\s]?after\s*[:=]\s*([A-Z][a-z]{2},\s+\d{1,2}\s+[A-Z][a-z]{2}\s+\d{4}\s+\d{2}:\d{2}:\d{2}\s+GMT)`)
	reRetryAfterDur   = lazyre.New(`(?i)\bretry[-_\s]?after\s*[:=]\s*(\d+(?:\.\d+)?)\s*(ms|s|sec|secs|seconds?|m|min|mins|minutes?|h|hr|hrs|hours?|d|days?)?\b`)
	reJSONResetsAt    = lazyre.New(`(?i)"resets_?at"\s*:\s*(\d{9,13})\b`)
	reJSONResetsAtISO = lazyre.New(`(?i)"resets_?at"\s*:\s*"([^"]+)"`)
	reJSONResetsInSec = lazyre.New(`(?i)"(?:resets_in_seconds|retry_after_seconds)"\s*:\s*(\d+(?:\.\d+)?)\b`)
	reResetIn         = lazyre.New(`(?i)\b(?:try again|resets?)\s+in\s+(?:(\d+)\s*(?:days?|d)\b(?:\s*(?:,\s*and\b|,|\band\b)\s*|\s+)?)?(?:(\d+)\s*(?:hours?|hrs?|h)\b(?:\s*(?:,\s*and\b|,|\band\b)\s*|\s+)?)?(?:(\d+)\s*(?:minutes?|mins?|m)\b(?:\s*(?:,\s*and\b|,|\band\b)\s*|\s+)?)?(?:(\d+)\s*(?:seconds?|secs?|s)\b)?`)
	reResetAt         = lazyre.New(`(?i)\b(?:try again\s+(?:at|on|before|after)|not asked again\s+(?:before|until|after|at)|available again\s+(?:at|on|after|before)|resets?(?:\s+(?:at|on))?)\s+(\d{4}-\d{2}-\d{2}[T ]\d{1,2}:\d{2}(?::\d{2})?(?:\.\d+)?(?:[+-]\d{2}:?\d{2})?|[A-Za-z]{3,9}\s+\d{1,2}(?:st|nd|rd|th)?(?:,\s*\d{4})?(?:,?\s+at)?,?\s+(?:\d{1,2}:\d{2}(?:\s*(?:am|pm))?|\d{1,2}\s*(?:am|pm))|\d{1,2}(?::\d{2})?\s*(?:am|pm)|\d{1,2}:\d{2})(?:\s*(?:\(([^)]+)\)|((?:UTC|GMT)(?:[+-]\d{1,2}(?::?\d{2})?)?|Z)\b))?`)
	reFixedZone       = lazyre.New(`(?i)^(?:UTC|GMT)(?:\s*([+-])\s*(\d{1,2})(?::?(\d{2}))?)?$`)
	reOrdSuffix       = lazyre.New(`(\d+)(?:st|nd|rd|th)\b`)
	reDateAtSep       = lazyre.New(`(?i),?\s+at\s+`)
	reModelSwitchRow  = lazyre.New(`(?i)^(?:(?:default\s+|session-only\s+)?model:\s+\S|model\s+changed\s+to\b|set\s+model\s+to\b)`)
	// PowerShell and Windows prompts (e.g. "PS C:\Users\foo>", "C:\Users\foo>").
	reWinShellPrompt    = lazyre.New(`^(?:PS\s+[A-Za-z]:\\[^>]*>|PS\s+[^>]*>|[A-Za-z]:\\[^>]*>)$`)
	reStrictShellEnd    = lazyre.New(`[%$#>❯➜λ»→]$`)
	reStrictShellHead   = lazyre.New(`^[➜❯λ]\s`)
	reAgentFooterNotice = lazyre.New(`(?i)(?:\?\s*for shortcuts|shift\+tab\s+to\s+cycle|\besc(?:ape)?\s+to\s+cancel\b|\benter\s+to\s+(?:confirm|select|submit)\b|\bpress enter to confirm\b)`)
	reCodexBanner       = lazyre.New(`(?i)^[\s│|╭╰>_]*(?:openai codex\b|(?:started )?new session\b)`)
	reCodexFullContext  = lazyre.New(`(?i)\b100%\s+(?:context\s+)?left\b`)
	reCodexTurnRow      = lazyre.New(`^(?:[•●⏺]\s|›\s+\S|Worked for\b)`)

	// Disconnected / reconnect lines printed by agents before returning to shell.
	reCodexDisconnected = lazyre.New(`(?i)disconnected from this task\b[^\n]*`)
	reCodexResumeCmd    = lazyre.New(`(?i)\b(?:to reconnect,\s*run:|to continue this session,\s*run:?)\s*(codex(?:\.exe)?\s+resume\s+([A-Za-z0-9._-]+))`)
	reClaudeResumeCmd   = lazyre.New(`(?i)\b(?:resume this session with:?|to continue,\s*run:?)\s*(claude(?:\.exe)?\s+(?:--resume|-r)\s+([A-Za-z0-9._-]+))`)
	rePiResumeCmd       = lazyre.New(`(?i)\b((?:pi|omp)(?:\.exe)?\s+(?:--session|--resume)\s+([A-Za-z0-9._:/\\-]+))`)
	// agy leaves "Resume with -c (or command below):" and the command on the next row.
	reAgyResumeCmd      = lazyre.New(`(?i)\bresume with\b[^\n]*:\s*\n\s*((?:\S*[/\\])?(?:agy|antigravity)(?:\.exe)?\s+(?:--conversation|--resume|-r)[=\s]\s*([A-Za-z0-9._-]+))`)
	reDisconnectedHint  = lazyre.New(`(?i)(?:disconnected from this task|connection (?:closed|lost)|session disconnected|exited unexpectedly|to reconnect,\s*run:)`)

	// Prompt rows that delimit the live composer vs previous user messages on screen.
	reLivePromptRow = lazyre.New(`^[>❯›]\s*$`)
	reSentPromptRow = lazyre.New(`^[>❯›]\s+\S`)
)

func stripHealthAnsi(s string) string {
	return healthAnsiRe.ReplaceAllString(s, "")
}

func isHealthRule(s string) bool {
	if len([]rune(s)) < 4 {
		return false
	}
	for _, r := range s {
		if !strings.ContainsRune("─━═-_╭╮╰╯┌┐└┘│", r) {
			return false
		}
	}
	return true
}

// parseZoneLocation resolves an IANA zone ("America/Los_Angeles") or a
// fixed UTC/GMT offset ("UTC+8", "GMT-5:30", "Z").
func parseZoneLocation(tzName string) *time.Location {
	tz := strings.TrimSpace(tzName)
	if tz == "" {
		return nil
	}
	if strings.EqualFold(tz, "Z") || strings.EqualFold(tz, "UTC") || strings.EqualFold(tz, "GMT") {
		return time.UTC
	}
	if m := reFixedZone.FindStringSubmatch(tz); m != nil {
		if m[1] == "" {
			return time.UTC
		}
		h, _ := strconv.Atoi(m[2])
		min := 0
		if m[3] != "" {
			min, _ = strconv.Atoi(m[3])
		}
		off := (h*60 + min) * 60
		if m[1] == "-" {
			off = -off
		}
		return time.FixedZone(tz, off)
	}
	if loaded, err := time.LoadLocation(tz); err == nil {
		return loaded
	}
	return nil
}

const (
	monthDayPastWindow   = 45 * 24 * time.Hour
	monthDayFutureWindow = 180 * 24 * time.Hour
)

// NormalizeWindowKind maps a canonical or provider-specific window identifier
// to one of "5h" | "session" | "daily" | "weekly" | "monthly", or "".
func NormalizeWindowKind(raw string) string {
	k := strings.ToLower(strings.TrimSpace(raw))
	if k == "" {
		return ""
	}
	switch k {
	case UsageLimitWindow5h, "five_hour", "fivehour", "five-hour", "5-hour":
		return UsageLimitWindow5h
	case UsageLimitWindowSession:
		return UsageLimitWindowSession
	case UsageLimitWindowDaily, "one_day", "oneday", "1d", "24h", "day":
		return UsageLimitWindowDaily
	case UsageLimitWindowWeekly, "seven_day", "sevenday", "7d", "week":
		return UsageLimitWindowWeekly
	case UsageLimitWindowMonthly, "thirty_day", "thirtyday", "30d", "month":
		return UsageLimitWindowMonthly
	}
	switch {
	case strings.Contains(k, "monthly") || strings.Contains(k, "thirty_day") || strings.Contains(k, "30_day"):
		return UsageLimitWindowMonthly
	case strings.Contains(k, "weekly") || strings.Contains(k, "seven_day") || strings.Contains(k, "7_day"):
		return UsageLimitWindowWeekly
	case strings.Contains(k, "daily") || strings.Contains(k, "one_day") || strings.Contains(k, "24_hour"):
		return UsageLimitWindowDaily
	case strings.Contains(k, "five_hour") || strings.Contains(k, "5_hour"):
		return UsageLimitWindow5h
	case strings.Contains(k, "session"):
		return UsageLimitWindowSession
	}
	return ""
}

func windowKindFromMinutes(mins float64) string {
	switch {
	case mins >= 25*1440:
		return UsageLimitWindowMonthly
	case mins >= 5*1440:
		return UsageLimitWindowWeekly
	case mins >= 1440:
		return UsageLimitWindowDaily
	case mins >= 240 && mins <= 360:
		return UsageLimitWindow5h
	case mins > 0:
		return UsageLimitWindowSession
	default:
		return ""
	}
}

func windowKindRank(kind string) int {
	switch kind {
	case UsageLimitWindowMonthly:
		return 5
	case UsageLimitWindowWeekly:
		return 4
	case UsageLimitWindowDaily:
		return 3
	case UsageLimitWindow5h:
		return 2
	case UsageLimitWindowSession:
		return 1
	default:
		return 0
	}
}

// ParseUsageLimitWindowKind extracts a canonical quota window kind from text
// with precedence: monthly > weekly > daily > 5h > session.
func ParseUsageLimitWindowKind(text string) string {
	if text == "" {
		return ""
	}
	switch {
	case reWindowMonthly.MatchString(text):
		return UsageLimitWindowMonthly
	case reWindowWeekly.MatchString(text):
		return UsageLimitWindowWeekly
	case reWindowDaily.MatchString(text):
		return UsageLimitWindowDaily
	case reWindow5h.MatchString(text):
		return UsageLimitWindow5h
	case reWindowSession.MatchString(text):
		return UsageLimitWindowSession
	default:
		return ""
	}
}

func formatResetTarget(target, now time.Time) string {
	t := target.In(now.Location())
	if t.Year() == now.Year() && t.YearDay() == now.YearDay() {
		return t.Format("3:04 PM")
	}
	return t.Format("Jan 2 3:04 PM")
}

func resolveMonthDayYear(ref time.Time, month time.Month, day, hour, min int, loc *time.Location) time.Time {
	cand := time.Date(ref.Year(), month, day, hour, min, 0, 0, loc)
	if cand.Before(ref.Add(-monthDayPastWindow)) {
		cand = cand.AddDate(1, 0, 0)
	} else if cand.After(ref.Add(monthDayFutureWindow)) {
		cand = cand.AddDate(-1, 0, 0)
	}
	return cand
}

func parseResetAtMatch(m []string, now time.Time) (string, int64) {
	raw := strings.TrimSpace(m[1])
	tzName := strings.TrimSpace(m[2])
	if tzName == "" {
		tzName = strings.TrimSpace(m[3])
	}
	loc := now.Location()
	validTZ := false
	if tzName != "" {
		if loaded := parseZoneLocation(tzName); loaded != nil {
			loc = loaded
			validTZ = true
		}
	}
	display := raw
	if validTZ {
		display = raw + " (" + tzName + ")"
	}
	ref := now.In(loc)
	cleaned := reOrdSuffix.ReplaceAllString(raw, "$1")
	cleaned = reDateAtSep.ReplaceAllString(cleaned, " ")
	cleaned = strings.Join(strings.Fields(cleaned), " ")
	upper := strings.ToUpper(cleaned)

	// Full RFC3339 with embedded offset (e.g. "2026-12-19T15:00:00-08:00").
	if t, err := time.Parse(time.RFC3339Nano, cleaned); err == nil {
		return display, t.UnixMilli()
	}

	// ISO-like date+time formats ("2026-12-16 11:30", "2026-12-16T11:30:00").
	isoLayouts := []string{
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02T15:04",
		"2006-01-02 15:04",
	}
	for _, layout := range isoLayouts {
		if t, err := time.ParseInLocation(layout, cleaned, loc); err == nil {
			return display, t.UnixMilli()
		}
	}

	// Full date + time formats ("Dec 16, 2026 3:06 PM", "December 16, 2026 3:06 PM").
	fullLayouts := []string{
		"Jan 2, 2006 3:04 PM",
		"Jan 2, 2006 3:04PM",
		"Jan 2, 2006 3 PM",
		"Jan 2, 2006 3PM",
		"Jan 2, 2006 15:04",
		"Jan 2 2006 3:04 PM",
		"Jan 2 2006 3:04PM",
		"Jan 2 2006 3 PM",
		"Jan 2 2006 3PM",
		"Jan 2 2006 15:04",
		"January 2, 2006 3:04 PM",
		"January 2, 2006 3:04PM",
		"January 2, 2006 3 PM",
		"January 2, 2006 3PM",
		"January 2, 2006 15:04",
		"January 2 2006 3:04 PM",
		"January 2 2006 3:04PM",
		"January 2 2006 3 PM",
		"January 2 2006 3PM",
		"January 2 2006 15:04",
	}
	for _, layout := range fullLayouts {
		if t, err := time.ParseInLocation(layout, cleaned, loc); err == nil {
			return display, t.UnixMilli()
		}
		if t, err := time.ParseInLocation(layout, upper, loc); err == nil {
			return display, t.UnixMilli()
		}
	}

	mdLayouts := []string{
		"Jan 2 3:04 PM",
		"Jan 2 3:04PM",
		"Jan 2 3 PM",
		"Jan 2 3PM",
		"Jan 2 15:04",
		"Jan 2, 3:04 PM",
		"Jan 2, 3:04PM",
		"Jan 2, 3 PM",
		"Jan 2, 3PM",
		"Jan 2, 15:04",
		"January 2, 3:04 PM",
		"January 2, 3:04PM",
		"January 2, 3 PM",
		"January 2, 3PM",
		"January 2, 15:04",
		"January 2 3:04 PM",
		"January 2 3:04PM",
		"January 2 3 PM",
		"January 2 3PM",
		"January 2 15:04",
	}
	for _, layout := range mdLayouts {
		if t, err := time.ParseInLocation(layout, cleaned, loc); err == nil {
			cand := resolveMonthDayYear(ref, t.Month(), t.Day(), t.Hour(), t.Minute(), loc)
			return display, cand.UnixMilli()
		}
		if t, err := time.ParseInLocation(layout, upper, loc); err == nil {
			cand := resolveMonthDayYear(ref, t.Month(), t.Day(), t.Hour(), t.Minute(), loc)
			return display, cand.UnixMilli()
		}
	}

	// Clock-only formats ("3:06 PM", "11:30am", "5am", "15:06").
	clockLayouts := []string{"3:04 PM", "3:04PM", "3 PM", "3PM", "15:04"}
	for _, layout := range clockLayouts {
		if t, err := time.ParseInLocation(layout, upper, loc); err == nil {
			cand := time.Date(ref.Year(), ref.Month(), ref.Day(), t.Hour(), t.Minute(), 0, 0, loc)
			if !cand.After(ref.Add(-2 * time.Minute)) {
				cand = cand.AddDate(0, 0, 1)
			}
			return display, cand.UnixMilli()
		}
	}
	return display, 0
}

// ParseResetTime extracts a human reset string and Unix ms timestamp from a
// usage-limit notice such as "or try again at 3:06 PM.",
// "resets Dec 19 at 3pm (America/Los_Angeles)", "resets in 4d 3h",
// "not asked again before Dec 19 15:00 UTC-8", "retry-after: 120", or JSON
// `"resets_at": 1797652881` / `"resets_in_seconds": 3600`.
// When multiple valid reset timestamps appear in text, the latest one is chosen.
func ParseResetTime(text string, now time.Time) (string, int64) {
	if now.IsZero() {
		now = time.Now()
	}
	bestText := ""
	var bestAt int64
	fallbackText := ""
	consider := func(txt string, at int64) {
		if at > 0 {
			if at > bestAt {
				bestAt = at
				bestText = txt
			}
			return
		}
		if fallbackText == "" && txt != "" {
			fallbackText = txt
		}
	}

	hasExactJSONAt := false
	for _, m := range reJSONResetsAt.FindAllStringSubmatch(text, -1) {
		if raw, err := strconv.ParseInt(m[1], 10, 64); err == nil && raw > 0 {
			ms := raw * 1000
			if raw >= 1e12 {
				ms = raw
			}
			target := time.UnixMilli(ms).In(now.Location())
			consider(formatResetTarget(target, now), ms)
			hasExactJSONAt = true
		}
	}
	for _, m := range reJSONResetsAtISO.FindAllStringSubmatch(text, -1) {
		if t, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(m[1])); err == nil {
			target := t.In(now.Location())
			consider(formatResetTarget(target, now), target.UnixMilli())
			hasExactJSONAt = true
		}
	}
	if !hasExactJSONAt {
		for _, m := range reJSONResetsInSec.FindAllStringSubmatch(text, -1) {
			if sec, err := strconv.ParseFloat(m[1], 64); err == nil && sec > 0 {
				target := now.Add(time.Duration(math.Round(sec*1000)) * time.Millisecond)
				consider(formatResetTarget(target, now), target.UnixMilli())
			}
		}
	}
	for _, m := range reRetryAfterHTTP.FindAllStringSubmatch(text, -1) {
		if t, err := time.Parse(time.RFC1123, strings.TrimSpace(m[1])); err == nil {
			consider(formatResetTarget(t, now), t.UnixMilli())
		}
	}
	for _, m := range reRetryAfterDur.FindAllStringSubmatch(text, -1) {
		if n, err := strconv.ParseFloat(m[1], 64); err == nil && n > 0 {
			unit := strings.ToLower(m[2])
			var d time.Duration
			switch {
			case unit == "ms":
				d = time.Duration(math.Round(n)) * time.Millisecond
			case strings.HasPrefix(unit, "d"):
				d = time.Duration(math.Round(n*86400)) * time.Second
			case strings.HasPrefix(unit, "h"):
				d = time.Duration(math.Round(n*3600)) * time.Second
			case strings.HasPrefix(unit, "m"):
				d = time.Duration(math.Round(n*60)) * time.Second
			default:
				d = time.Duration(math.Round(n*1000)) * time.Millisecond
			}
			if d > 0 {
				target := now.Add(d)
				consider(formatResetTarget(target, now), target.UnixMilli())
			}
		}
	}
	for _, m := range reResetIn.FindAllStringSubmatch(text, -1) {
		if m[1] == "" && m[2] == "" && m[3] == "" && m[4] == "" {
			continue
		}
		var d time.Duration
		if m[1] != "" {
			if n, err := strconv.Atoi(m[1]); err == nil {
				d += time.Duration(n) * 24 * time.Hour
			}
		}
		if m[2] != "" {
			if n, err := strconv.Atoi(m[2]); err == nil {
				d += time.Duration(n) * time.Hour
			}
		}
		if m[3] != "" {
			if n, err := strconv.Atoi(m[3]); err == nil {
				d += time.Duration(n) * time.Minute
			}
		}
		if m[4] != "" {
			if n, err := strconv.Atoi(m[4]); err == nil {
				d += time.Duration(n) * time.Second
			}
		}
		if d > 0 {
			target := now.Add(d)
			consider(formatResetTarget(target, now), target.UnixMilli())
		}
	}
	for _, m := range reResetAt.FindAllStringSubmatch(text, -1) {
		txt, at := parseResetAtMatch(m, now)
		consider(txt, at)
	}
	if bestAt > 0 {
		return bestText, bestAt
	}
	return fallbackText, 0
}

// IsBillingQuotaWithoutReset reports whether u looks like a billing/credits
// exhaustion with no reset timestamp (waiting will not lift it).
func IsBillingQuotaWithoutReset(u *UsageLimitInfo) bool {
	return u != nil && u.ResetAt <= 0 && reBillingQuota.MatchString(u.Message)
}

func normalizeIncidentPart(s string) string {
	return strings.ToLower(strings.Join(strings.Fields(s), " "))
}

// IncidentKey returns a stable key identifying one usage-limit incident on a
// pane so cancelling or firing an auto-snooze does not re-arm on redecoration.
func (u *UsageLimitInfo) IncidentKey() string {
	if u == nil {
		return ""
	}
	if u.ResetAt > 0 {
		return "at:" + strconv.FormatInt(u.ResetAt/60_000, 10)
	}
	if t := normalizeIncidentPart(u.ResetText); t != "" {
		return "txt:" + t
	}
	if m := normalizeIncidentPart(u.Message); m != "" {
		return "msg:" + m
	}
	return ""
}

// ParseUsageLimitText inspects a single agent error/notice string (from a
// transcript API error or terminal error banner) for a usage-limit message.
func ParseUsageLimitText(text string, now time.Time, knownError bool) *UsageLimitInfo {
	clean := strings.TrimSpace(stripHealthAnsi(text))
	if clean == "" {
		return nil
	}
	if knownError {
		if !reUsageLimitError.MatchString(clean) && !reUsageLimitStrong.MatchString(clean) {
			return nil
		}
	} else {
		if !reUsageLimitStrong.MatchString(clean) {
			return nil
		}
	}
	msg := clean
	if len(msg) > 280 {
		msg = strings.TrimSpace(msg[:280]) + "…"
	}
	resetText, resetAt := ParseResetTime(clean, now)
	return &UsageLimitInfo{
		Message:    msg,
		ResetText:  resetText,
		ResetAt:    resetAt,
		WindowKind: ParseUsageLimitWindowKind(clean),
	}
}

// ParseScreenUsageLimit inspects the tail of a terminal screen (above any live
// prompt box and after the last echoed user message) for an agent usage-limit
// banner (e.g., Codex's "You've hit your usage limit. ... or try again at 3:06 PM.").
func ParseScreenUsageLimit(screen string, now time.Time) *UsageLimitInfo {
	if screen == "" {
		return nil
	}
	rawLines := strings.Split(stripHealthAnsi(screen), "\n")
	lines := make([]string, len(rawLines))
	for i, l := range rawLines {
		lines[i] = strings.TrimSpace(l)
	}
	// Stop above the live prompt / status footer at the bottom of the TUI.
	end := len(lines)
	for i := len(lines) - 1; i >= 0 && i >= len(lines)-10; i-- {
		if reLivePromptRow.MatchString(lines[i]) {
			end = i
			break
		}
	}
	// Walk upward from end collecting up to 12 meaningful lines, stopping at
	// an echoed user message so earlier turns cannot trigger a false positive.
	var tail []string
	for i := end - 1; i >= 0 && len(tail) < 12; i-- {
		l := lines[i]
		if l == "" || isHealthRule(l) {
			continue
		}
		if reSentPromptRow.MatchString(l) || reModelSwitchRow.MatchString(l) {
			break
		}
		tail = append(tail, l)
	}
	if len(tail) == 0 {
		return nil
	}
	// Reverse tail into top-to-bottom reading order.
	for i, j := 0, len(tail)-1; i < j; i, j = i+1, j-1 {
		tail[i], tail[j] = tail[j], tail[i]
	}
	// Scan for a strong usage-limit line or marked error line; join the
	// following wrapped line(s) so "or try again at 3:06 PM." stays attached.
	for i := len(tail) - 1; i >= 0; i-- {
		line := tail[i]
		if !reUsageLimitStrong.MatchString(line) && !reScreenLimitMark.MatchString(line) {
			continue
		}
		parts := []string{strings.TrimLeft(line, "■⚠✕✗•·│ ")}
		for j := i + 1; j < len(tail) && j <= i+3; j++ {
			next := tail[j]
			if reSentPromptRow.MatchString(next) || strings.HasPrefix(next, "Tip:") {
				break
			}
			parts = append(parts, next)
		}
		joined := strings.TrimSpace(strings.Join(parts, " "))
		if info := ParseUsageLimitText(joined, now, reScreenLimitMark.MatchString(line)); info != nil {
			return info
		}
	}
	return nil
}

// looksLikeAnyShellPrompt extends LooksLikeShellPrompt with Windows PowerShell
// and cmd.exe prompts ("PS C:\Users\foo>", "C:\Users\foo>").
func looksLikeAnyShellPrompt(screen string) bool {
	if LooksLikeShellPrompt(screen) {
		return true
	}
	line := jsTrim(lastLine(screen))
	return reWinShellPrompt.MatchString(line)
}

// IsBareShellScreen reports whether screen ends at a bare shell prompt (such as
// ">", "❯", "PS C:\...>", "user@host ~ % ") with no agent composer, footer,
// picker, or permission/question dialog on screen. Used to clear stale
// "blocked" status when a Herdr agent exited/disconnected back to a shell
// without a reconnect banner (Discord: jym).
func IsBareShellScreen(screen string) bool {
	if screen == "" {
		return false
	}
	clean := stripHealthAnsi(screen)
	line := jsTrim(lastLine(clean))
	if line == "" {
		return false
	}
	if !reWinShellPrompt.MatchString(line) {
		if !reStrictShellEnd.MatchString(line) && !reStrictShellHead.MatchString(line) {
			return false
		}
		// Reject XML/HTML closing tags like "</tag>" that end with ">".
		if strings.HasSuffix(line, ">") && strings.Contains(line, "<") {
			return false
		}
	}
	if WaitsOnPerson(clean) || PickerOpen(clean) || InputBoxShows(clean) || ParsePermissionPrompt(clean) != nil {
		return false
	}
	if _, ok := ClaudeComposer(clean); ok {
		return false
	}
	if _, ok := CodexComposer(clean); ok {
		return false
	}
	if _, ok := PiComposer(clean); ok {
		return false
	}
	rawLines := strings.Split(clean, "\n")
	for i, seen := len(rawLines)-1, 0; i >= 0 && seen < 6; i-- {
		t := strings.TrimSpace(rawLines[i])
		if t == "" {
			continue
		}
		seen++
		if reAgentFooterNotice.MatchString(t) {
			return false
		}
	}
	return true
}

// CodexScreenShowsNewSession reports whether a Codex TUI screen shows a freshly
// started empty session (after `/new` or `/clear`) with no conversation turns
// above its composer (Discord: xy). Codex writes no new rollout file until the
// first message is sent, so its screen is what tells Alma it left the old chat.
func CodexScreenShowsNewSession(screen string) bool {
	if screen == "" {
		return false
	}
	clean := stripHealthAnsi(screen)
	if WaitsOnPerson(clean) || PickerOpen(clean) {
		return false
	}
	rows := crlf.Split(clean, -1)
	for i, l := range rows {
		rows[i] = trimEndJS(l)
	}
	composerIdx := -1
	for i := len(rows) - 1; i >= 0; i-- {
		if !codexRow.MatchString(rows[i]) {
			continue
		}
		end := i + 1
		for end < len(rows) && rows[end] != "" {
			end++
		}
		footerOK := true
		for _, l := range rows[end:] {
			if l != "" && !codexLead.MatchString(l) {
				footerOK = false
				break
			}
		}
		if footerOK {
			composerIdx = i
			break
		}
	}
	if composerIdx < 0 {
		return false
	}
	// The banner is a row of its own: "new session" inside an answer whose
	// first row has scrolled away is not one. With no banner, only an empty
	// screen above the composer is a fresh one, not the tail of an answer a
	// short session still reads "100% left" under (Discord: lingran).
	hasBanner, other := false, false
	for i := 0; i < composerIdx; i++ {
		trimmed := strings.TrimSpace(rows[i])
		if trimmed == "" {
			continue
		}
		if reCodexTurnRow.MatchString(trimmed) {
			return false
		}
		if reCodexBanner.MatchString(trimmed) {
			hasBanner = true
		} else {
			other = true
		}
	}
	if hasBanner {
		return true
	}
	if other {
		return false
	}
	for i := composerIdx + 1; i < len(rows); i++ {
		if reCodexFullContext.MatchString(rows[i]) {
			return true
		}
	}
	return false
}

// sleepNoticeMark and sleepNoticeEnd open and close sleepNoticeText.
const (
	sleepNoticeMark = "[Alma] Asleep:"
	sleepNoticeEnd  = "alma herdr sleep'"
)

// ScreenShowsAsleep is whether screen ends at Alma's sleep notice: the
// notice (wrapped over any number of rows) and then only the shell's
// prompt, at most two rows of it. Such a pane is a chat Alma put to sleep,
// not an agent that crashed, even where the resume command its agent
// printed on quitting sits above the notice (Discord: lzyleo.).
func ScreenShowsAsleep(screen string) bool {
	if screen == "" {
		return false
	}
	clean := stripHealthAnsi(screen)
	at := strings.LastIndex(clean, sleepNoticeMark)
	if at < 0 || !looksLikeAnyShellPrompt(clean) {
		return false
	}
	// Rows wrap the notice anywhere, so its end is found in the rows
	// joined; the rows after the one it ends on are the prompt.
	rows := strings.Split(clean[at:], "\n")
	joined := ""
	end := -1
	for i, r := range rows {
		joined += strings.TrimRight(r, " \t\r")
		if strings.Contains(joined, sleepNoticeEnd) {
			end = i
			break
		}
	}
	if end < 0 {
		return false
	}
	after := 0
	for _, r := range rows[end+1:] {
		if strings.TrimSpace(r) != "" {
			after++
		}
	}
	return after >= 1 && after <= 2
}

// ParseScreenDisconnected detects when an agent has disconnected or exited to
// a bare shell prompt and printed a reconnect/resume command (e.g., Codex's
// "Disconnected from this task. Any running work continues. To reconnect, run:
// codex resume <id>" followed by "PS ...>").
func ParseScreenDisconnected(screen string) *DisconnectedInfo {
	if screen == "" {
		return nil
	}
	clean := stripHealthAnsi(screen)
	if !looksLikeAnyShellPrompt(clean) {
		return nil
	}
	rawLines := strings.Split(clean, "\n")
	var tail []string
	// Skip the trailing shell prompt line itself and inspect up to 14 non-empty lines above it.
	seenPrompt := false
	for i := len(rawLines) - 1; i >= 0 && len(tail) < 14; i-- {
		l := strings.TrimSpace(rawLines[i])
		if l == "" {
			continue
		}
		if !seenPrompt {
			seenPrompt = true
			continue
		}
		tail = append(tail, l)
	}
	if len(tail) == 0 {
		return nil
	}
	for i, j := 0, len(tail)-1; i < j; i, j = i+1, j-1 {
		tail[i], tail[j] = tail[j], tail[i]
	}
	block := strings.Join(tail, "\n")

	if m := reCodexResumeCmd.FindStringSubmatch(block); m != nil {
		reason := "Disconnected from task"
		if dm := reCodexDisconnected.FindString(block); dm != "" {
			reason = strings.TrimSpace(dm)
		}
		return &DisconnectedInfo{
			Agent:     "codex",
			SessionID: m[2],
			Command:   strings.TrimSpace(m[1]),
			Reason:    reason,
		}
	}
	if m := reClaudeResumeCmd.FindStringSubmatch(block); m != nil {
		reason := "Session exited"
		if dm := reDisconnectedHint.FindString(block); dm != "" {
			reason = strings.TrimSpace(dm)
		}
		return &DisconnectedInfo{
			Agent:     "claude",
			SessionID: m[2],
			Command:   strings.TrimSpace(m[1]),
			Reason:    reason,
		}
	}
	if m := reAgyResumeCmd.FindStringSubmatch(block); m != nil {
		return &DisconnectedInfo{
			Agent:     "agy",
			SessionID: m[2],
			Command:   strings.TrimSpace(m[1]),
			Reason:    "Session exited",
		}
	}
	if reDisconnectedHint.MatchString(block) {
		if m := rePiResumeCmd.FindStringSubmatch(block); m != nil {
			cmd := strings.TrimSpace(m[1])
			agent := "pi"
			if strings.HasPrefix(strings.ToLower(cmd), "omp") {
				agent = "omp"
			}
			return &DisconnectedInfo{
				Agent:     agent,
				SessionID: m[2],
				Command:   cmd,
				Reason:    strings.TrimSpace(reDisconnectedHint.FindString(block)),
			}
		}
	}
	return nil
}

// TranscriptUsageLimit checks the final turn of an agent's transcript for a
// usage-limit error (Claude Code synthetic/API rate_limit message, Codex error
// or exhausted rate_limits on an aborted turn, pi/omp stopReason=error).
// Returns nil once a subsequent user message or normal assistant turn begins.
func TranscriptUsageLimit(agent string, lines []string, now time.Time) *UsageLimitInfo {
	switch agent {
	case "claude":
		return claudeTranscriptUsageLimit(lines, now)
	case "codex":
		return codexTranscriptUsageLimit(lines, now)
	case "pi", "omp":
		return piTranscriptUsageLimit(lines, now)
	}
	return nil
}

func claudeTranscriptUsageLimit(lines []string, now time.Time) *UsageLimitInfo {
	for i := len(lines) - 1; i >= 0; i-- {
		j := parseLine(lines[i])
		if j == nil || j.Val("isSidechain") == true {
			continue
		}
		switch j.Val("type") {
		case "system":
			continue
		case "user":
			if j.Val("isMeta") == true || j.Val("isCompactSummary") == true {
				continue
			}
			// A newer user prompt was sent after any previous limit.
			return nil
		case "assistant":
			msg := objOrEmpty(j.Val("message"))
			var text strings.Builder
			for _, blk := range blockList(msg.Val("content")) {
				if blk.Val("type") == "text" {
					if text.Len() > 0 {
						text.WriteByte(' ')
					}
					text.WriteString(orBlank(blk.Val("text")))
				}
			}
			body := strings.TrimSpace(text.String())
			isApiErr := j.Val("isApiErrorMessage") == true
			apiErr := orBlank(j.Val("apiError"))
			errKind := orBlank(j.Val("error"))
			errType := orBlank(j.Val("apiErrorType"))
			statusNum, _ := numAt(j, "apiErrorStatus")
			synthetic := orBlank(msg.Val("model")) == "<synthetic>"
			limitFlag := isApiErr && (apiErr == "usage_limit_reached" || errKind == "rate_limit" || errType == "rate_limit_error" || statusNum == 429)
			if !limitFlag && !synthetic {
				return nil
			}
			info := ParseUsageLimitText(body, now, limitFlag)
			if info == nil && limitFlag {
				info = &UsageLimitInfo{Message: "Usage limit reached"}
			}
			if info == nil {
				return nil
			}
			// Prefer exact Unix timestamp & window kind from quotaLimits / apiErrorParams.rate_limit_info.
			if ms, wk := extractClaudeQuotaLimit(j); ms > 0 || wk != "" {
				if ms > 0 {
					info.ResetAt = ms
					if info.ResetText == "" {
						info.ResetText = formatResetTarget(time.UnixMilli(ms), now)
					}
				}
				if wk != "" {
					info.WindowKind = wk
				}
			}
			return info
		}
	}
	return nil
}

func epochToMs(raw float64) int64 {
	if raw <= 0 || math.IsNaN(raw) || math.IsInf(raw, 0) {
		return 0
	}
	if raw > 1e12 {
		return int64(math.Round(raw))
	}
	return int64(math.Round(raw * 1000))
}

func extractClaudeQuotaLimit(j *jsonx.Object) (int64, string) {
	var bestReset int64
	var bestWinMin float64
	bestWK := ""
	hasBest := false

	consider := func(b *jsonx.Object, slot string) {
		if b == nil {
			return
		}
		status := strings.ToLower(strings.TrimSpace(orBlank(b.Val("status"))))
		if status == "allowed" || status == "ok" || status == "active" {
			return
		}
		if pct, ok := numAt(b, "used_percent"); ok && pct < 100 && status != "rejected" && status != "limited" && status != "exhausted" {
			return
		}
		if pct, ok := numAt(b, "usedPercent"); ok && pct < 100 && status != "rejected" && status != "limited" && status != "exhausted" {
			return
		}
		var resetMs int64
		if r, ok := numAt(b, "resetsAt"); ok && r > 0 {
			resetMs = epochToMs(r)
		} else if r, ok := numAt(b, "resets_at"); ok && r > 0 {
			resetMs = epochToMs(r)
		} else if s := strings.TrimSpace(orBlank(b.Val("resetsAt"))); s != "" {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				resetMs = t.UnixMilli()
			}
		} else if s := strings.TrimSpace(orBlank(b.Val("resets_at"))); s != "" {
			if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
				resetMs = t.UnixMilli()
			}
		}
		var winMin float64
		if wm, ok := numAt(b, "windowMinutes"); ok && wm > 0 {
			winMin = wm
		} else if wm, ok := numAt(b, "window_minutes"); ok && wm > 0 {
			winMin = wm
		}
		wk := windowKindFromMinutes(winMin)
		if wk == "" {
			for _, field := range []string{"rateLimitType", "rate_limit_type", "windowKind", "window_kind", "window", "type"} {
				if wk = NormalizeWindowKind(orBlank(b.Val(field))); wk != "" {
					break
				}
			}
		}
		if wk == "" && slot != "" {
			wk = NormalizeWindowKind(slot)
		}
		if resetMs == 0 && wk == "" {
			return
		}
		if !hasBest ||
			resetMs > bestReset ||
			(resetMs == bestReset && winMin > bestWinMin) ||
			(resetMs == bestReset && winMin == bestWinMin && windowKindRank(wk) > windowKindRank(bestWK)) {
			hasBest = true
			bestReset = resetMs
			bestWinMin = winMin
			bestWK = wk
		}
	}

	var walk func(v any, slot string, depth int)
	walk = func(v any, slot string, depth int) {
		if v == nil || depth > 3 {
			return
		}
		if arr, ok := v.([]any); ok {
			for _, el := range arr {
				walk(el, slot, depth+1)
			}
			return
		}
		o := objOf(v)
		if o == nil {
			return
		}
		consider(o, slot)
		for _, k := range o.Keys() {
			child := o.Val(k)
			if objOf(child) != nil {
				walk(child, k, depth+1)
			} else if _, ok := child.([]any); ok {
				walk(child, k, depth+1)
			}
		}
	}

	walk(j.Val("quotaLimits"), "", 0)
	if p := objOf(j.Val("apiErrorParams")); p != nil {
		walk(p.Val("rate_limit_info"), "", 0)
	}
	return bestReset, bestWK
}

func selectCodexExhaustedWindow(rl *jsonx.Object, now time.Time) *UsageLimitInfo {
	if rl == nil {
		return nil
	}
	var bestReset int64
	var bestWinMin float64
	bestWK := ""
	hasBest := false

	for _, slot := range rl.Keys() {
		if slot == "credits" {
			continue
		}
		b := objOf(rl.Val(slot))
		if b == nil {
			continue
		}
		pct, ok := numAt(b, "used_percent")
		if !ok || pct < 100 {
			continue
		}
		var resetMs int64
		if r, ok := numAt(b, "resets_at"); ok && r > 0 {
			resetMs = epochToMs(r)
		}
		var winMin float64
		if wm, ok := numAt(b, "window_minutes"); ok && wm > 0 {
			winMin = wm
		}
		wk := windowKindFromMinutes(winMin)
		if wk == "" {
			wk = NormalizeWindowKind(slot)
		}
		if !hasBest ||
			resetMs > bestReset ||
			(resetMs == bestReset && winMin > bestWinMin) ||
			(resetMs == bestReset && winMin == bestWinMin && windowKindRank(wk) > windowKindRank(bestWK)) {
			hasBest = true
			bestReset = resetMs
			bestWinMin = winMin
			bestWK = wk
		}
	}
	if !hasBest {
		return nil
	}
	info := &UsageLimitInfo{
		Message:    "You've hit your usage limit.",
		WindowKind: bestWK,
	}
	if bestReset > 0 {
		info.ResetAt = bestReset
		info.ResetText = formatResetTarget(time.UnixMilli(bestReset), now)
	}
	return info
}

func codexHasAvailableCredits(rl *jsonx.Object) bool {
	if rl == nil {
		return false
	}
	credits := objOf(rl.Val("credits"))
	if credits == nil {
		return false
	}
	if credits.Val("unlimited") == true {
		return true
	}
	if credits.Val("has_credits") != true {
		return false
	}
	if bal, ok := numAt(credits, "balance"); ok {
		return !math.IsNaN(bal) && !math.IsInf(bal, 0) && bal > 0
	}
	if raw, ok := credits.Val("balance").(string); ok {
		cleaned := strings.TrimSpace(raw)
		cleaned = strings.TrimPrefix(cleaned, "$")
		cleaned = strings.ReplaceAll(cleaned, ",", "")
		if cleaned != "" {
			if n, err := strconv.ParseFloat(cleaned, 64); err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
				return n > 0
			}
		}
	}
	return true
}

func codexTranscriptUsageLimit(lines []string, now time.Time) *UsageLimitInfo {
	sawAborted := false
	sawComplete := false
	sawAssistant := false
	var pendingTokenLimit *UsageLimitInfo
	for i := len(lines) - 1; i >= 0; i-- {
		j := parseLine(lines[i])
		if j == nil {
			continue
		}
		p := objOrEmpty(j.Val("payload"))
		typ := orBlank(p.Val("type"))
		switch j.Val("type") {
		case "event_msg":
			switch typ {
			case "error":
				msg := orBlank(p.Val("message"))
				if info := ParseUsageLimitText(msg, now, true); info != nil {
					return info
				}
				return nil
			case "turn_aborted":
				reason := orBlank(p.Val("reason"))
				msg := orBlank(p.Val("message"))
				if info := ParseUsageLimitText(msg+" "+reason, now, true); info != nil {
					return info
				}
				if strings.EqualFold(strings.TrimSpace(reason), "interrupted") {
					return nil
				}
				sawAborted = true
			case "task_complete":
				sawComplete = true
				if strings.TrimSpace(orBlank(p.Val("last_agent_message"))) != "" {
					sawAssistant = true
				}
			case "task_started", "user_message":
				if sawAssistant {
					return nil
				}
				return pendingTokenLimit
			case "agent_message":
				sawAssistant = true
				if !sawAborted {
					return nil
				}
			case "item_completed":
				if item := objOf(p.Val("item")); item != nil && orBlank(item.Val("type")) == "AgentMessage" {
					sawAssistant = true
					if !sawAborted {
						return nil
					}
				}
			case "token_count":
				if !sawAborted && !sawComplete {
					continue
				}
				rl := objOf(p.Val("rate_limits"))
				if rl == nil {
					continue
				}
				explicitReached := strings.TrimSpace(orBlank(rl.Val("rate_limit_reached_type"))) != "" || rl.Val("spend_control_reached") == true
				if !explicitReached && codexHasAvailableCredits(rl) {
					continue
				}
				if info := selectCodexExhaustedWindow(rl, now); info != nil {
					if explicitReached || sawAborted {
						return info
					}
					if pendingTokenLimit == nil && !sawAssistant {
						pendingTokenLimit = info
					}
				}
			}
		case "response_item":
			if typ == "message" && orBlank(p.Val("role")) == "assistant" {
				sawAssistant = true
				if !sawAborted {
					return nil
				}
			}
		}
	}
	if sawAssistant {
		return nil
	}
	return pendingTokenLimit
}

func piTranscriptUsageLimit(lines []string, now time.Time) *UsageLimitInfo {
	for i := len(lines) - 1; i >= 0; i-- {
		j := parseLine(lines[i])
		if j == nil {
			continue
		}
		if j.Val("type") == "model_change" {
			return nil
		}
		if j.Val("type") != "message" {
			continue
		}
		m := objOrEmpty(j.Val("message"))
		switch m.Val("role") {
		case "user", "toolResult":
			return nil
		case "assistant":
			if m.Val("stopReason") != "error" {
				return nil
			}
			errMsg := orBlank(m.Val("errorMessage"))
			if errMsg == "" {
				for _, blk := range blockList(m.Val("content")) {
					if blk.Val("type") == "text" {
						errMsg += " " + orBlank(blk.Val("text"))
					}
				}
			}
			return ParseUsageLimitText(errMsg, now, true)
		}
	}
	return nil
}

// ParseAccountErrorText inspects an error string or agent banner for a
// non-transient account/authentication failure (logged out, banned/suspended,
// or billing balance exhausted with no reset window). When knownError is true
// (API error / screen error marker), looser error patterns also match.
func ParseAccountErrorText(text string, knownError bool) *AccountErrorInfo {
	clean := strings.TrimSpace(stripHealthAnsi(text))
	if clean == "" {
		return nil
	}
	kind := ""
	switch {
	case reBannedStrong.MatchString(clean):
		kind = AccountErrorBanned
	case reLoggedOutStrong.MatchString(clean):
		kind = AccountErrorLoggedOut
	case reBillingQuota.MatchString(clean):
		// Only classify billing exhaustion as an AccountError when there is no
		// reset timestamp (otherwise it is a normal resettable usage limit).
		if _, resetAt := ParseResetTime(clean, time.Now()); resetAt == 0 {
			kind = AccountErrorBilling
		}
	case knownError && reBannedError.MatchString(clean):
		kind = AccountErrorBanned
	case knownError && reLoggedOutError.MatchString(clean):
		kind = AccountErrorLoggedOut
	}
	if kind == "" {
		return nil
	}
	msg := clean
	if len([]rune(msg)) > 280 {
		msg = strings.TrimSpace(string([]rune(msg)[:280])) + "…"
	}
	return &AccountErrorInfo{Kind: kind, Message: msg}
}

// ParseScreenAccountError inspects the tail of a terminal screen (above any
// live prompt row) for a logged-out, banned/suspended, or billing-exhausted
// banner printed by a coding agent.
func ParseScreenAccountError(screen string) *AccountErrorInfo {
	if screen == "" {
		return nil
	}
	rawLines := strings.Split(stripHealthAnsi(screen), "\n")
	lines := make([]string, len(rawLines))
	for i, l := range rawLines {
		lines[i] = strings.TrimSpace(strings.TrimSuffix(l, "\r"))
	}
	end := len(lines)
	start := max(0, len(lines)-10)
	for i := len(lines) - 1; i >= start; i-- {
		if reLivePromptRow.MatchString(lines[i]) {
			end = i
			break
		}
	}
	var tail []string
	for i := end - 1; i >= 0 && len(tail) < 12; i-- {
		l := lines[i]
		if l == "" || isHealthRule(l) {
			continue
		}
		if reSentPromptRow.MatchString(l) || reModelSwitchRow.MatchString(l) {
			break
		}
		tail = append(tail, l)
	}
	for i, j := 0, len(tail)-1; i < j; i, j = i+1, j-1 {
		tail[i], tail[j] = tail[j], tail[i]
	}
	for i := len(tail) - 1; i >= 0; i-- {
		line := tail[i]
		marked := reScreenAccountMark.MatchString(line)
		if !marked && !reLoggedOutStrong.MatchString(line) && !reBannedStrong.MatchString(line) && !reBillingQuota.MatchString(line) {
			continue
		}
		parts := []string{strings.TrimLeft(line, "■⚠✕✗•·│ \t")}
		for j := i + 1; j < len(tail) && j <= i+3; j++ {
			next := tail[j]
			if reSentPromptRow.MatchString(next) || strings.HasPrefix(next, "Tip:") {
				break
			}
			parts = append(parts, next)
		}
		joined := strings.TrimSpace(strings.Join(parts, " "))
		if info := ParseAccountErrorText(joined, marked); info != nil {
			return info
		}
	}
	return nil
}

// TranscriptAccountError checks the final turn of an agent's transcript for an
// authentication/logout, ban/suspension, or billing-exhausted error. Returns
// nil once a subsequent user message or normal assistant turn begins.
func TranscriptAccountError(agent string, lines []string) *AccountErrorInfo {
	switch agent {
	case "claude":
		return claudeTranscriptAccountError(lines)
	case "codex":
		return codexTranscriptAccountError(lines)
	case "pi", "omp":
		return piTranscriptAccountError(lines)
	}
	return nil
}

func claudeTranscriptAccountError(lines []string) *AccountErrorInfo {
	for i := len(lines) - 1; i >= 0; i-- {
		j := parseLine(lines[i])
		if j == nil || j.Val("isSidechain") == true {
			continue
		}
		switch j.Val("type") {
		case "system":
			continue
		case "user":
			if j.Val("isMeta") == true || j.Val("isCompactSummary") == true {
				continue
			}
			return nil
		case "assistant":
			msg := objOrEmpty(j.Val("message"))
			var text strings.Builder
			for _, blk := range blockList(msg.Val("content")) {
				if blk.Val("type") == "text" {
					if text.Len() > 0 {
						text.WriteByte(' ')
					}
					text.WriteString(orBlank(blk.Val("text")))
				}
			}
			body := strings.TrimSpace(text.String())
			isApiErr := j.Val("isApiErrorMessage") == true
			apiErr := orBlank(j.Val("apiError"))
			errKind := orBlank(j.Val("error"))
			errType := orBlank(j.Val("apiErrorType"))
			statusNum, _ := numAt(j, "apiErrorStatus")
			synthetic := orBlank(msg.Val("model")) == "<synthetic>"
			authFlag := isApiErr && (apiErr == "authentication_failed" || errKind == "authentication_failed" || errType == "authentication_error" || statusNum == 401)
			banFlag := isApiErr && (apiErr == "account_banned" || apiErr == "account_suspended" || errType == "permission_error" || statusNum == 403)
			billingFlag := isApiErr && (apiErr == "billing_error" || errKind == "billing_error" || statusNum == 402)
			if !authFlag && !banFlag && !billingFlag && !synthetic && !isApiErr {
				return nil
			}
			if info := ParseAccountErrorText(body, isApiErr || synthetic); info != nil {
				return info
			}
			if authFlag {
				m := body
				if m == "" {
					m = "Authentication failed (not logged in)"
				}
				return &AccountErrorInfo{Kind: AccountErrorLoggedOut, Message: m}
			}
			if billingFlag {
				m := body
				if m == "" {
					m = "Billing or credit limit reached"
				}
				return &AccountErrorInfo{Kind: AccountErrorBilling, Message: m}
			}
			if banFlag && body != "" && reBannedError.MatchString(body) {
				return &AccountErrorInfo{Kind: AccountErrorBanned, Message: body}
			}
			return nil
		}
	}
	return nil
}

func codexTranscriptAccountError(lines []string) *AccountErrorInfo {
	sawAborted := false
	for i := len(lines) - 1; i >= 0; i-- {
		j := parseLine(lines[i])
		if j == nil {
			continue
		}
		p := objOrEmpty(j.Val("payload"))
		typ := orBlank(p.Val("type"))
		switch j.Val("type") {
		case "event_msg":
			switch typ {
			case "error":
				return ParseAccountErrorText(orBlank(p.Val("message")), true)
			case "turn_aborted":
				reason := orBlank(p.Val("reason"))
				msg := orBlank(p.Val("message"))
				if info := ParseAccountErrorText(strings.TrimSpace(msg+" "+reason), true); info != nil {
					return info
				}
				if strings.EqualFold(strings.TrimSpace(reason), "interrupted") {
					return nil
				}
				sawAborted = true
			case "task_started", "user_message":
				return nil
			case "agent_message":
				if !sawAborted {
					return nil
				}
			case "item_completed":
				if item := objOf(p.Val("item")); item != nil && orBlank(item.Val("type")) == "AgentMessage" && !sawAborted {
					return nil
				}
			}
		case "response_item":
			if typ == "message" && orBlank(p.Val("role")) == "assistant" && !sawAborted {
				return nil
			}
		}
	}
	return nil
}

func piTranscriptAccountError(lines []string) *AccountErrorInfo {
	for i := len(lines) - 1; i >= 0; i-- {
		j := parseLine(lines[i])
		if j == nil {
			continue
		}
		if j.Val("type") == "model_change" {
			return nil
		}
		if j.Val("type") != "message" {
			continue
		}
		m := objOrEmpty(j.Val("message"))
		switch m.Val("role") {
		case "user", "toolResult":
			return nil
		case "assistant":
			if m.Val("stopReason") != "error" {
				return nil
			}
			errMsg := orBlank(m.Val("errorMessage"))
			if errMsg == "" {
				for _, blk := range blockList(m.Val("content")) {
					if blk.Val("type") == "text" {
						errMsg += " " + orBlank(blk.Val("text"))
					}
				}
			}
			return ParseAccountErrorText(errMsg, true)
		}
	}
	return nil
}
