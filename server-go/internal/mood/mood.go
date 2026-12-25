// Package mood builds a turn's parent-thread, emotion and fatigue prompts,
// the way electron/mood-context.ts loadMoodContextInNode does for
// prepareTurnRequest.
//
// go-bridge(mood): Node POSTs {threadId} to BridgePath and gets
// {"result": Context}, or {"fallback": reason} where Go does not reproduce
// Node's reading (a date V8 parses by its own rules, fatigueService's
// auto-wake write, an odd fatigue.json — see vitals.Fatigue).
package mood

import (
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/vitals"
)

const (
	BridgePath = "/__alma_go/turn/mood"
	Env        = "ALMA_GO_MOOD_URL"
)

// ChildEnv points the Node child at BridgePath; ALMA_NODE_MOOD=1 keeps it
// in Node.
func ChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, Env+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_MOOD") != "1" {
		out = append(out, Env+"="+url)
	}
	return out
}

// Context is mood-context.ts MoodContext.
type Context struct {
	ParentThreadPrompt string `json:"parentThreadPrompt"`
	EmotionPrompt      string `json:"emotionPrompt"`
	FatiguePrompt      string `json:"fatiguePrompt"`
}

var errNode = errors.New("mood: node")

// Bridge serves BridgePath.
type Bridge struct {
	DB   func() *sql.DB
	Home func() string    // vitals.Homes when nil (both homes: this one)
	Now  func() time.Time // time.Now when nil
}

type thread struct {
	exists   bool
	parentID string
}

func lookupThread(db *sql.DB, id string) (thread, error) {
	var parent sql.NullString
	err := db.QueryRow(`SELECT parent_thread_id FROM chat_threads WHERE id = ?`, id).Scan(&parent)
	if errors.Is(err, sql.ErrNoRows) {
		return thread{}, nil
	}
	if err != nil {
		return thread{}, err
	}
	return thread{exists: true, parentID: parent.String}, nil
}

func parentPrompt(db *sql.DB, t thread) (string, error) {
	if t.parentID == "" {
		return "", nil
	}
	var title sql.NullString
	err := db.QueryRow(`SELECT title FROM chat_threads WHERE id = ?`, t.parentID).Scan(&title)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	name := title.String
	if name == "" {
		name = "Unknown"
	}
	return "\n\nPARENT THREAD — This conversation was forked from thread \"" + name + "\" (" + t.parentID +
		"). If you need context from the previous conversation, use: `alma thread messages " + t.parentID +
		" --limit 20` to read recent messages from the parent thread.", nil
}

// emotion is parseEmotionMd's result. Numbers are JS numbers (NaN kept).
type emotion struct {
	mood            string
	energy, valence float64
	body, updated   string
}

var emotionRE = lazyre.New(`(?s)\A---\n(.*?)\n---\n?(.*)`)

// metaVal is `isNaN(Number(raw)) ? raw : Number(raw)`.
type metaVal struct {
	set   bool
	isNum bool
	num   float64
	str   string
}

func (v metaVal) truthy() bool {
	if !v.set {
		return false
	}
	if v.isNum {
		return v.num != 0 && !math.IsNaN(v.num)
	}
	return v.str != ""
}

// jsNum is String(n).
func jsNum(n float64) string {
	switch {
	case math.IsNaN(n):
		return "NaN"
	case math.IsInf(n, 1):
		return "Infinity"
	case math.IsInf(n, -1):
		return "-Infinity"
	}
	return jsonx.FormatNumber(n)
}

func (v metaVal) String() string {
	if v.isNum {
		return jsNum(v.num)
	}
	return v.str
}

// number is Number(meta[k] || 5).
func (v metaVal) number() float64 {
	if !v.truthy() {
		return 5
	}
	if v.isNum {
		return v.num
	}
	return math.NaN() // a string Number() could not read
}

func parseEmotionMd(content string) emotion {
	m := emotionRE.FindStringSubmatch(content)
	if m == nil {
		return emotion{mood: "neutral", energy: 5, valence: 5, body: jsonx.TrimJS(content)}
	}
	meta := map[string]metaVal{}
	for _, line := range strings.Split(m[1], "\n") {
		i := strings.IndexByte(line, ':')
		if i <= 0 {
			continue
		}
		k := jsonx.TrimJS(line[:i])
		if k == "__proto__" {
			continue
		}
		raw := jsonx.TrimJS(line[i+1:])
		if n := jsonx.StringToNumber(raw); !math.IsNaN(n) {
			meta[k] = metaVal{set: true, isNum: true, num: n}
		} else {
			meta[k] = metaVal{set: true, str: raw}
		}
	}
	e := emotion{mood: "neutral", energy: meta["energy"].number(), valence: meta["valence"].number(), body: jsonx.TrimJS(m[2])}
	if v := meta["mood"]; v.truthy() {
		e.mood = v.String()
	}
	if v := meta["updated"]; v.truthy() {
		e.updated = v.String()
	}
	return e
}

// jsRound is Math.round.
func jsRound(x float64) float64 {
	f := math.Floor(x)
	if x-f >= 0.5 {
		f++
	}
	return f
}

// decay is decayEmotion; errNode for a date V8 reads by its own rules.
func decay(e emotion, maxAge float64, now time.Time) (emotion, error) {
	if e.updated == "" {
		return e, nil
	}
	t, ok := vitals.ParseISO(e.updated, now.Location())
	if !ok {
		return e, errNode
	}
	age := float64(now.UnixMilli()) - t
	if age <= 0 || age > maxAge {
		e.mood, e.valence = "cheerful", 6
		return e, nil
	}
	d := age / maxAge
	e.valence = jsRound(e.valence + float64((6-e.valence)*d))
	return e, nil
}

const hourMs = 60 * 60 * 1000

// readFile is existsSync + readFileSync('utf-8'); a read error throws.
func readFile(p string) (string, bool, error) {
	if _, err := os.Stat(p); err != nil {
		return "", false, nil
	}
	b, err := os.ReadFile(p)
	if err != nil {
		return "", false, err
	}
	return jsonx.DecodeUTF8(b), true, nil
}

func (b *Bridge) emotionPrompt(db *sql.DB, home, threadID string, t thread, now time.Time) (string, error) {
	dir := filepath.Join(home, ".config", "alma", "emotions")
	base := emotion{mood: "cheerful", energy: 7, valence: 7, body: "default personality — curious, slightly sassy, warm"}
	text, ok, err := readFile(filepath.Join(dir, "base.md"))
	if err != nil {
		return "", nil // the catch
	}
	if ok {
		if base, err = decay(parseEmotionMd(text), 6*hourMs, now); err != nil {
			return "", err
		}
	}
	var ctx *emotion
	if t.exists {
		var chat sql.NullString
		err := db.QueryRow(`SELECT external_chat_id FROM channel_mappings WHERE thread_id = ? AND is_active = 1 LIMIT 1`, threadID).Scan(&chat)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		if chat.String != "" {
			p := filepath.Join(dir, "context", chat.String+".md")
			if runtime.GOOS == "windows" && len(p) >= 248 {
				return "", errNode // Go's \\?\ path: not Node's file
			}
			text, ok, err := readFile(p)
			if err != nil {
				return "", nil
			}
			if ok {
				raw := parseEmotionMd(text)
				d, err := decay(raw, 2*hourMs, now)
				if err != nil {
					return "", err
				}
				ctx = &emotion{mood: d.mood, valence: d.valence, body: raw.body}
			}
		}
	}
	n := jsNum
	ctxValence, blendedMood := base.valence, base.mood
	if ctx != nil {
		ctxValence, blendedMood = ctx.valence, ctx.mood
	}
	blended := jsRound(float64(base.valence*0.3) + float64(ctxValence*0.7))
	var sb strings.Builder
	sb.WriteString("\n\nEMOTION SYSTEM — You have a layered emotion system that influences your tone, word choice, and reactions.\nCurrent state:\n")
	sb.WriteString("- Base mood: " + base.mood + " (energy: " + n(base.energy) + "/10, valence: " + n(base.valence) + "/10)")
	if base.body != "" {
		sb.WriteString(" — " + base.body)
	}
	sb.WriteString("\n")
	if ctx != nil {
		sb.WriteString("- Context mood: " + ctx.mood + " (valence: " + n(ctx.valence) + "/10) — " + ctx.body)
	} else {
		sb.WriteString("- Context mood: (none yet for this chat)")
	}
	sb.WriteString("\n- BLENDED: " + blendedMood + " (valence: " + n(blended) + "/10, energy: " + n(base.energy) + "/10)")
	sb.WriteString(emotionHowTo)
	return sb.String(), nil
}

func fatiguePrompt(home string, now time.Time) (string, error) {
	f, level, err := vitals.Fatigue(home, now)
	if err != nil {
		return "", errNode
	}
	text := fatigueAwakeText
	switch level {
	case "sleeping":
		text = fatigueSleepingText
	case "sleepy":
		text = fatigueSleepyText
	case "tired":
		text = fatigueTiredText
	}
	return strings.Replace(text, "${fatigue}", jsonx.FormatNumber(f), 1), nil
}

// Load builds the three prompts. errNode: Node's.
func (b *Bridge) Load(threadID string) (*Context, error) {
	home, fatHome, ok := vitals.Homes(os.Getenv) // os.homedir(), fatigueService's
	if b.Home != nil {
		home = b.Home()
		fatHome, ok = home, home != ""
	}
	now := time.Now()
	if b.Now != nil {
		now = b.Now()
	}
	if !ok {
		return nil, errNode
	}
	var db *sql.DB
	if b.DB != nil {
		db = b.DB()
	}
	if db == nil {
		return nil, errNode
	}
	t, err := lookupThread(db, threadID)
	if err != nil {
		return nil, errNode
	}
	c := &Context{}
	if c.ParentThreadPrompt, err = parentPrompt(db, t); err != nil {
		return nil, errNode
	}
	if c.EmotionPrompt, err = b.emotionPrompt(db, home, threadID, t, now); err != nil {
		return nil, err
	}
	if c.FatiguePrompt, err = fatiguePrompt(fatHome, now); err != nil {
		return nil, err
	}
	return c, nil
}

// ServeHTTP is the bridge.
func (b *Bridge) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req struct {
		ThreadID string `json:"threadId"`
	}
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		http.Error(w, `{"error":"bad mood request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	c, err := b.Load(req.ThreadID)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]string{"fallback": err.Error()})
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"result": c})
}
