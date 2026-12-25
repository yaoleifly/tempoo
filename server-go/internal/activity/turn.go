package activity

// go-bridge(turnactivity): the activity-recorder context a chat turn
// carries (the "Activity Recorder context injection" block of
// prepareTurnRequest in electron/server.ts, over activityContext.ts
// getRecentDigest / renderDigestMarkdown / renderCapabilityHint and
// server.ts looksLikeGreeting). Node POSTs TurnContextRequest to
// TurnContextPath and gets {"result": {userInput, greeting, digest, hint,
// capabilityHint}} or {"fallback": reason}; on a fallback Node computes it
// itself. Whether the store exists and the recorder is enabled stay Node's
// checks, and so does the embedder's semantic path for a non-greeting.

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/internal/activity/activityhint"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	TurnContextPath = "/__alma_go/turn/activity"
	TurnContextEnv  = "ALMA_GO_TURN_ACTIVITY_URL"
)

// TurnContextChildEnv points the Node child at TurnContextPath;
// ALMA_NODE_TURN_ACTIVITY=1 keeps it in Node.
func TurnContextChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, TurnContextEnv+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_TURN_ACTIVITY") != "1" {
		out = append(out, TurnContextEnv+"="+url)
	}
	return out
}

// TurnPart is one content part of the last user message, reduced to the
// two fields the extraction reads (null where it is not a string).
type TurnPart struct {
	Type *string `json:"type"`
	Text *string `json:"text"`
}

// TurnContextRequest is the bridge body. LastUser is the last user
// message's content: absent/null without one, a string, or its parts.
type TurnContextRequest struct {
	LastUser json.RawMessage `json:"lastUser"`
}

// TurnContext is the answer. Digest and Hint are set only for a greeting
// with something to report.
type TurnContext struct {
	UserInput      string
	Greeting       bool
	Digest, Hint   *string
	CapabilityHint string
}

var errTurnNode = errors.New("turnactivity: left to Node")

// cutSystemSuffix is raw cut at raw.match(/\n\n(?:##\s|---\s*$)/m).
func cutSystemSuffix(raw string) string {
	for i := 0; i+2 <= len(raw); i++ {
		if raw[i] != '\n' || raw[i+1] != '\n' {
			continue
		}
		rest := raw[i+2:]
		if strings.HasPrefix(rest, "##") {
			if c, n := utf8.DecodeRuneInString(rest[2:]); n > 0 && jsonx.IsJSSpace(c) {
				return raw[:i]
			}
		}
		if strings.HasPrefix(rest, "---") {
			// \s*$ (multiline): the whitespace run after --- reaches the
			// end or holds a line terminator.
			ok := true
			for _, c := range rest[3:] {
				if c == '\n' || c == '\r' || c == 0x2028 || c == 0x2029 {
					break
				}
				if !jsonx.IsJSSpace(c) {
					ok = false
					break
				}
			}
			if ok {
				return raw[:i]
			}
		}
	}
	return raw
}

// extractUserInput is the loop over modelMessages for the last user
// message's typed input.
func extractUserInput(lastUser json.RawMessage) (string, error) {
	raw := strings.TrimSpace(string(lastUser))
	if raw == "" || raw == "null" {
		return "", nil
	}
	text := ""
	if raw[0] == '"' {
		if err := json.Unmarshal(lastUser, &text); err != nil {
			return "", errTurnNode
		}
	} else {
		var parts []*TurnPart
		if err := json.Unmarshal(lastUser, &parts); err != nil {
			return "", errTurnNode
		}
		for _, p := range parts {
			if p != nil && p.Type != nil && *p.Type == "text" && p.Text != nil {
				text = *p.Text
			}
		}
	}
	return jsonx.TrimJS(cutSystemSuffix(text)), nil
}

// jsSpaceClass is JS `\s` as an RE2 class body (Go's \s is ASCII only).
const jsSpaceClass = `\t\n\x0B\f\r \x{00A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}`

// greetingPatterns is GREETING_PATTERNS.
var greetingPatterns = []*lazyre.Regexp{
	lazyre.New(`(?i)^(hi+|hello+|hey+|yo+|sup|hola|halo|howdy|aloha)[` + jsSpaceClass + `!.,~?]*$`),
	lazyre.New(`(?i)^(good[` + jsSpaceClass + `]+(morning|afternoon|evening|night)|morning|afternoon|evening)[` + jsSpaceClass + `!.,~?]*$`),
	lazyre.New(`(?i)^(你好|您好|嗨|哈喽|哈罗|早|早啊|早安|早上好|中午好|下午好|晚上好|晚安|喂|喵|在吗|在不|hi呀|hi啊)[` + jsSpaceClass + `!?。，~]*$`),
	lazyre.New(`(?i)^(おはよう|こんにちは|こんばんは|やあ|もしもし|ハロー)[` + jsSpaceClass + `!?。、~]*$`),
	lazyre.New(`(?i)^(안녕|안녕하세요)[` + jsSpaceClass + `!?~]*$`),
}

// looksLikeGreeting is server.ts looksLikeGreeting. ok is false for text
// holding ſ (U+017F) or K (U+212A): RE2's (?i) folds them to s and k, a
// non-unicode JS /i does not.
func looksLikeGreeting(text string) (greeting, ok bool) {
	t := jsonx.TrimJS(text)
	n := len(toU16(t))
	if n == 0 || n > 30 {
		return false, true
	}
	if strings.ContainsAny(t, "ſK") {
		return false, false
	}
	for _, p := range greetingPatterns {
		if p.MatchString(t) {
			return true, true
		}
	}
	return false, true
}

// relativeMinutes is activityContext.ts relativeMinutes.
func relativeMinutes(ms float64) string {
	m := jsRound(ms / 60000)
	if m < 1 {
		return "just now"
	}
	if m < 60 {
		return num(m) + "m"
	}
	return num(jsRound(m/60)) + "h"
}

// recentDigest is getRecentDigest(store, {lookbackMs, maxAnalyzed,
// maxChars}) at now: "" where Node returns null.
func recentDigest(db *sql.DB, now time.Time, lookbackMs, maxAnalyzed float64, maxChars int) (string, error) {
	nowMs := float64(now.UnixMilli())
	open, err := sessionRows(queryRows(db, `SELECT * FROM activity_sessions WHERE ended_at IS NULL`))
	if err != nil {
		return "", err
	}
	since := nowMs - lookbackMs
	recentAll, err := sessionRows(listSessions(db, 200, 0, &since, nil, ""))
	if err != nil {
		return "", err
	}
	var recent []session
	for _, s := range recentAll {
		if s.status == "analyzed" && jsonx.Truthy(s.title) && float64(len(recent)) < maxAnalyzed {
			recent = append(recent, s)
		}
	}
	midnight := localMidnight(now)
	today, err := sessionRows(listSessions(db, 500, 0, &midnight, nil, ""))
	if err != nil {
		return "", err
	}
	total := 0.0
	apps := &appDurations{}
	for _, s := range today {
		var d float64
		switch {
		case s.durationMs != nil:
			d = *s.durationMs
		case s.endedAt != nil && *s.endedAt != 0:
			d = *s.endedAt - s.startedAt
		}
		total += math.Max(0, d)
		per, err := perAppSession(db, s, nowMs)
		if err != nil {
			return "", err
		}
		for _, k := range per.keys {
			apps.add(k, per.m[k])
		}
	}
	type appDur struct {
		app string
		ms  float64
	}
	top := make([]appDur, 0, len(apps.keys))
	for _, k := range apps.keys {
		top = append(top, appDur{k, jsRound(apps.m[k])})
	}
	sort.SliceStable(top, func(i, j int) bool { return top[i].ms > top[j].ms })
	if len(top) > 3 { // topApps.slice(0, 5), then .slice(0, 3) to render
		top = top[:3]
	}

	lines := []string{"## Recent activity context"}
	if len(open) > 0 {
		s := open[0]
		names := s.appNames
		if len(names) > 3 {
			names = names[:3]
		}
		joined := strings.Join(names, ", ")
		if joined == "" {
			joined = "(unknown)"
		}
		lines = append(lines, "- Currently active: "+joined+" ("+num(jsRound((nowMs-s.startedAt)/60000))+" min, "+
			jsonx.ToString(s.obj.Val("eventCount"))+" events, "+jsonx.ToString(s.obj.Val("snapshotCount"))+" snapshots)")
	}
	if total > 0 {
		parts := make([]string, 0, len(top))
		for _, a := range top {
			parts = append(parts, a.app+" ("+num(jsRound(a.ms/60000))+"m)")
		}
		line := "- Today so far: " + num(jsRound(total/60000)) + " min across " + num(float64(len(today))) + " sessions"
		if t := strings.Join(parts, ", "); t != "" {
			line += " — top: " + t
		}
		lines = append(lines, line)
	}
	if len(recent) > 0 {
		lines = append(lines, "- Recent sessions (last "+num(jsRound(lookbackMs/60000))+" min):")
		for _, s := range recent {
			dur := 0.0
			if s.durationMs != nil {
				dur = *s.durationMs
			}
			desc := ""
			switch d := s.obj.Val("analysisDescription").(type) {
			case nil:
			case string:
				var ok bool
				if desc, ok = jsSlice(collapse(d), 140); !ok {
					return "", errDefer
				}
			default:
				return "", errDefer // (x ?? '').replace of a non-string throws
			}
			lines = append(lines, "  - "+relativeMinutes(nowMs-s.startedAt)+" ago, ~"+num(jsRound(dur/60000))+"m: **"+
				jsonx.ToString(s.title)+"** — "+desc)
		}
	}
	if len(lines) == 1 {
		return "", nil
	}
	text := strings.Join(lines, "\n")
	if len(toU16(text)) > maxChars {
		head, ok := jsSlice(text, maxChars-15)
		if !ok {
			return "", errDefer
		}
		text = head + "\n… [truncated]"
	}
	return text, nil
}

// greetingHint is the MANDATORY personalization hint for userInput.
func greetingHint(userInput string) (string, bool) {
	head, ok := jsSlice(userInput, 60)
	if !ok {
		return "", false
	}
	return strings.Join([]string{
		"## ⚠️ MANDATORY: Personalize this greeting reply",
		"",
		`The user just said "` + head + `" — a bare greeting with no question. They are NOT asking for help. Your job is to make the reply feel like an actual friend who knows what they've been doing, NOT a generic assistant.`,
		"",
		"**Hard rules — do NOT violate any of these:**",
		`1. You MUST reference at least ONE specific thing from the "Recent activity context" above (a project name, app, PR, topic, or what they just shipped). Be concrete — name the thing.`,
		`2. You MUST NOT use any of these phrases or anything similar: "How can I help?", "What can I help you with?", "What can I do for you?", "How may I assist?".`,
		"3. Keep the reply to 1–2 sentences. Warm, natural, slightly playful is fine. No lists, no headers, no asking what they need.",
		`4. Do NOT recap or summarize what they did. Pick ONE thread and react to it like a friend would (curiosity, a tease, a "still on X?" — your call).`,
		"",
		`If the recent activity context is empty/sparse, then and only then a brief warm greeting is acceptable — but never the generic "How can I help?" pattern.`,
	}, "\n"), true
}

// CapabilityHint is activityContext.ts renderCapabilityHint (static, so
// the system prompt cache holds); the text is activityhint's, which the
// turn runner appends without importing this package.
func CapabilityHint() string { return activityhint.Capability() }

// ComputeTurnContext is the block's computation at now.
func ComputeTurnContext(db *sql.DB, now time.Time, req *TurnContextRequest) (*TurnContext, error) {
	in, err := extractUserInput(req.LastUser)
	if err != nil {
		return nil, err
	}
	greeting, ok := looksLikeGreeting(in)
	if !ok {
		return nil, errTurnNode
	}
	out := &TurnContext{UserInput: in, Greeting: greeting, CapabilityHint: CapabilityHint()}
	if !greeting {
		return out, nil
	}
	if db == nil {
		return nil, errTurnNode
	}
	digest, err := recentDigest(db, now, 48*60*60*1000, 5, 900)
	if err != nil {
		return nil, errTurnNode
	}
	if digest != "" {
		hint, ok := greetingHint(in)
		if !ok {
			return nil, errTurnNode
		}
		out.Digest, out.Hint = &digest, &hint
	}
	return out, nil
}

// ServeTurnContext is the bridge.
func ServeTurnContext(w http.ResponseWriter, r *http.Request, db *sql.DB, now time.Time) {
	var req TurnContextRequest
	raw, err := io.ReadAll(io.LimitReader(r.Body, 8<<20))
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		http.Error(w, `{"error":"bad turn activity request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	tc, err := ComputeTurnContext(db, now, &req)
	var body *jsjson.Object
	if err != nil {
		body = jsjson.Obj("fallback", err.Error())
	} else {
		var digest, hint any
		if tc.Digest != nil {
			digest, hint = *tc.Digest, *tc.Hint
		}
		body = jsjson.Obj("result", jsjson.Obj("userInput", tc.UserInput, "greeting", tc.Greeting,
			"digest", digest, "hint", hint, "capabilityHint", tc.CapabilityHint))
	}
	b, err := jsjson.Marshal(body)
	if err != nil {
		b, _ = jsjson.Marshal(jsjson.Obj("fallback", "turnactivity: encode"))
	}
	_, _ = w.Write(b)
}
