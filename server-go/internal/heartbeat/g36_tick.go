package heartbeat

// G36: a tick of the Go timer while Node's HeartbeatService has not started
// (a lazy launch, Node idle) is run here, as HeartbeatService.tick would:
// the heartbeat thread, HEARTBEAT.md, group patrol, the emotion, diary,
// travel and task hints, the model, then the turn (Threads.StartTurn,
// source 'heartbeat', which the idle driver runs Node-less). Its reply is
// handled as handleHeartbeatResponse does: all-clear is quiet, a tool
// model's failure is retried on the main model, an alert goes to Telegram.
// Anything the port does not hold (a value of an unexpected type, a model
// pick that is Node's, an unknown timezone, no Go turn) leaves the tick to
// Node (wakeTick), before any state changed. ALMA_NODE_GEN_LAZY_HEARTBEATTICK=1
// turns it off.

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/chanops"
	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// GoTick is what a Go tick needs (G36); nil on Service: every idle tick
// wakes Node.
type GoTick struct {
	DB      func() *sql.DB
	DataDir string
	// Home is os.homedir() ("" = the process's).
	Home string
	// On is the kill switch (nil: on).
	On func() bool
	// StartTurn is Threads.StartTurn: sent=false, busy=false = no Go turn.
	StartTurn func(threadID string, frame []byte) (sent, busy bool)
	// GroupStatus is the merged getGroupStatus() (Telegram, Discord,
	// Feishu, Lark), each a JSON object.
	GroupStatus func() []any
	// ClearSkipped is clearGroupSkipped(chatId) (a string or a number).
	ClearSkipped func(chatID any)
	// Tasks is listTasks() as JSON text; ok=false: Node holds them.
	Tasks func() (string, bool)
	// ToolModel is getEffectiveToolModel().model; httpx.ErrDefer: Node's.
	ToolModel func() (any, error)
	// Telegram posts body to url (telegramBareFetch).
	Telegram func(ctx context.Context, url string, body []byte) error
	Now      func() time.Time
	Local    *time.Location
}

// goState is the Node service's in-memory state, for the ticks Go runs.
type goState struct {
	active        string
	activeAt      time.Time
	usedToolModel bool
	lastMessage   string
	lastAlert     *string
	alertCount    int
	lastEmotion   float64
	hints         map[string][]float64
	patrol        map[string]float64
	lastTick      float64
}

// activeStale: a reply Go never saw (its turn never reported an end) stops
// blocking the ticks after this long. An hour left a heartbeat whose model
// had failed quiet for two ticks at the default interval (Discord: lantian_x).
var activeStale = 20 * time.Minute

var errNode = errors.New("heartbeat: Node's")

// defaultPrompt is DEFAULT_HEARTBEAT_PROMPT.
const defaultPrompt = "Read HEARTBEAT.md if it exists (at ~/.config/alma/HEARTBEAT.md). Follow it strictly. Do not infer or repeat old tasks from prior chats.\n\nIMPORTANT: Reply HEARTBEAT_OK if nothing needs the user's personal attention — this includes cases where you handled things yourself (e.g., replied to group chats). Only reply with an alert (non-HEARTBEAT_OK) when the user personally needs to know or act on something. Do NOT report routine status like \"I replied to groups\" or \"HEARTBEAT.md not found\" — those are internal and should be HEARTBEAT_OK."

const reflectionRetryMs = 25 * 60 * 1000

const defaultHeartbeatMd = `# Heartbeat Checklist

- If the user hasn't interacted in over 4 hours (during active hours), send a brief check-in
- If nothing needs attention, reply HEARTBEAT_OK

<!-- Alma will update this file as you add periodic tasks via chat -->
`

func (g *GoTick) on() bool { return g != nil && (g.On == nil || g.On()) }

// threadExists: true when it cannot tell, so only a thread surely gone
// releases a pending heartbeat.
func (g *GoTick) threadExists(id string) bool {
	db := g.DB()
	if db == nil {
		return true
	}
	var one int
	err := db.QueryRow(`SELECT 1 FROM chat_threads WHERE id = ?`, id).Scan(&one)
	return !errors.Is(err, sql.ErrNoRows)
}

func (g *GoTick) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *GoTick) local() *time.Location {
	if g.Local != nil {
		return g.Local
	}
	return time.Local
}

func (g *GoTick) configDir() string {
	home := g.Home
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	return filepath.Join(home, ".config", "alma")
}

// ensureHeartbeatMd is ensureHeartbeatMd(): start() with the heartbeat on.
func (g *GoTick) ensureHeartbeatMd() {
	dir := g.configDir()
	if err := os.MkdirAll(dir, 0o777); err != nil {
		log.Printf("[Heartbeat] Failed to create HEARTBEAT.md: %v", err)
		return
	}
	p := filepath.Join(dir, "HEARTBEAT.md")
	if _, err := os.Stat(p); err == nil {
		return
	}
	if err := os.WriteFile(p, []byte(defaultHeartbeatMd), 0o666); err != nil {
		log.Printf("[Heartbeat] Failed to create HEARTBEAT.md: %v", err)
		return
	}
	log.Printf("[Heartbeat] Created default HEARTBEAT.md at %s", p)
}

// zoneName: an IANA name Go and Intl agree on.
var zoneName = lazyre.New(`^[A-Za-z][A-Za-z_]*(/[A-Za-z0-9_+\-]+)*$`)

// clock is getCurrentHour / getDateStr's zone: config.timezone (intl),
// else the local one. errNode: a timezone Go cannot be sure Intl reads the
// same way.
func (g *GoTick) clock(cfg *jsonx.Object) (loc *time.Location, intl bool, err error) {
	tz, ok := cfg.Get("timezone")
	if !ok || !jsonx.Truthy(tz) {
		return g.local(), false, nil
	}
	name, isStr := tz.(string)
	if !isStr || !zoneName.MatchString(name) || name == "Local" || name == "Factory" || name == "posixrules" {
		return nil, false, errNode
	}
	if loc, err = time.LoadLocation(name); err != nil {
		return nil, false, errNode
	}
	return loc, true, nil
}

// intlMidnight is the hour Intl.DateTimeFormat('en-US', {hour: 'numeric',
// hour12: false}) gives midnight: "00" in Node's ICU (h23), as the golden's
// "midnight in a timezone" recorded it, not the "24" of some older ones.
var intlMidnight = 0

// tickIn is what compose reads; tickOut what it decided.
type tickIn struct {
	now      float64 // ms
	cfg      *jsonx.Object
	loc      *time.Location
	intl     bool   // the hour is Intl's (a configured timezone)
	dir      string // ~/.config/alma
	travels  string // ~/.config/alma/travels
	groups   func() []any
	tasks    func() (string, bool)
	patrol   map[string]float64
	emotion  float64
	hints    map[string][]float64
	hasGroup bool
}

type patrolled struct {
	key    string
	chatID any
}

type tickOut struct {
	text       string // "" = skip (empty HEARTBEAT.md, no extras)
	reflection bool
	patrolled  []patrolled
	emotion    bool
	hints      []string
}

func num(v any) (float64, bool) { f, ok := v.(float64); return f, ok }

// jsStr is `${v}` (absent: undefined).
func jsStr(v any, present bool) string {
	if !present {
		return "undefined"
	}
	return jsonx.ToString(v)
}

// sliceEnd is Array.prototype.slice's end index for n.
func sliceEnd(n float64, length int) int {
	if math.IsNaN(n) {
		return 0
	}
	n = math.Trunc(n)
	if n < 0 {
		return int(math.Max(float64(length)+n, 0))
	}
	return int(math.Min(n, float64(length)))
}

func len16(s string) int {
	n := 0
	for _, r := range s {
		n += utf16.RuneLen(r)
	}
	return n
}

// jsRound is Math.round.
func jsRound(x float64) float64 {
	if math.IsNaN(x) || math.IsInf(x, 0) {
		return x
	}
	r := math.Floor(x + 0.5)
	if r == 0 && x < 0 {
		return 0 // -0 prints "0"
	}
	return r
}

var (
	isoDateTime = lazyre.New(`^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}(\.\d{3})?(Z|[+-]\d{2}:\d{2})$`)
	isoDate     = lazyre.New(`^\d{4}-\d{2}-\d{2}$`)
)

// dateMs is new Date(v).getTime() (absent: NaN); errNode for a value
// whose parse is V8's own (a non-ISO string, an object).
func dateMs(v any, present bool) (float64, error) {
	if !present {
		return math.NaN(), nil
	}
	switch x := v.(type) {
	case nil:
		return 0, nil
	case bool:
		if x {
			return 1, nil
		}
		return 0, nil
	case float64:
		if math.Abs(x) > 8.64e15 {
			return math.NaN(), nil
		}
		return math.Trunc(x), nil
	case string:
		switch {
		case isoDateTime.MatchString(x):
			t, err := time.Parse(time.RFC3339Nano, x)
			if err != nil {
				return math.NaN(), nil // out of range fields: Invalid Date
			}
			return float64(t.UnixMilli()), nil
		case isoDate.MatchString(x):
			t, err := time.Parse("2006-01-02", x)
			if err != nil {
				return math.NaN(), nil
			}
			return float64(t.UnixMilli()), nil
		}
	}
	return 0, errNode
}

// hourAt is getCurrentHour().
func hourAt(now float64, loc *time.Location, intl bool) int {
	h := time.UnixMilli(int64(now)).In(loc).Hour()
	if intl && h == 0 {
		return intlMidnight
	}
	return h
}

// dateStr is getDateStr(daysAgo).
func dateStr(now float64, daysAgo int, loc *time.Location) string {
	return time.UnixMilli(int64(now) - int64(daysAgo)*86400000).In(loc).Format("2006-01-02")
}

// diaryRecorded is isDiaryRecorded(date).
func diaryRecorded(dir, date string) bool {
	for _, name := range []string{".reflection-dates", ".last-reflection-date"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			for _, f := range strings.FieldsFunc(jsonx.DecodeUTF8(b), jsonx.IsJSSpace) {
				if f == date {
					return true
				}
			}
		}
	}
	diary, err := filepath.EvalSymlinks(filepath.Join(dir, "diary"))
	if err != nil {
		return false
	}
	if diary, err = filepath.Abs(diary); err != nil {
		return false
	}
	mem := filepath.Join(dir, "memory")
	if _, err := os.Stat(mem); err == nil {
		rm, err := filepath.EvalSymlinks(mem)
		if err != nil {
			return false // realpathSync throws: the catch
		}
		if rm, _ = filepath.Abs(rm); rm == diary {
			return false
		}
	}
	_, err = os.Stat(filepath.Join(diary, date+".md"))
	return err == nil
}

func mayHint(hints map[string][]float64, key string, now float64) bool {
	sent := hints[key]
	if len(sent) >= 2 {
		return false
	}
	return len(sent) == 0 || now-sent[len(sent)-1] >= reflectionRetryMs
}

func recordHint(hints map[string][]float64, key string, now float64) {
	day := key[strings.Index(key, ":")+1:]
	for k := range hints {
		if !strings.HasSuffix(k, ":"+day) {
			delete(hints, k)
		}
	}
	hints[key] = append(append([]float64{}, hints[key]...), now)
}

// chatKey is lastPatrolReply's Map key for chatId (SameValueZero).
func chatKey(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return "s:" + x, true
	case float64:
		return "n:" + jsonx.FormatNumber(x), true
	}
	return "", false
}

// patrolText is the group patrol's part of tick().
func patrolText(in *tickIn, out *tickOut, hour int) (string, error) {
	pc := jsonx.NewObject()
	pc.Set("enabled", true)
	pc.Set("cooldownMinutes", float64(30))
	pc.Set("quietMinutes", float64(5))
	pc.Set("maxGroupsPerTick", float64(3))
	gp, _ := in.cfg.Get("groupPatrol")
	if _, isStr := gp.(string); isStr {
		return "", errNode
	}
	spread(pc, gp)
	if !in.hasGroup || !jsonx.Truthy(pc.Val("enabled")) || hour >= 23 || hour < 8 {
		return "", nil
	}
	cooldown, ok1 := num(pc.Val("cooldownMinutes"))
	maxGroups, ok2 := num(pc.Val("maxGroupsPerTick"))
	if !ok1 || !ok2 {
		return "", errNode
	}
	cooldownMs := cooldown * 60 * 1000
	var active []*jsonx.Object
	for _, gv := range in.groups() {
		g, ok := jsonx.AsObject(gv)
		if !ok {
			return "", errNode
		}
		recent, ok1 := g.Val("recentMessages").([]any)
		skipped, ok2 := num(g.Val("skippedCount"))
		key, ok3 := chatKey(g.Val("chatId"))
		if !ok1 || !ok2 || !ok3 {
			return "", errNode
		}
		// recent activity, the cooldown, then (quiet or not) only a group
		// with messages skipped at the bot.
		_ = recent
		if skipped == 0 || in.now-in.patrol[key] < cooldownMs {
			continue
		}
		active = append(active, g)
	}
	active = active[:sliceEnd(maxGroups, len(active))]
	if len(active) == 0 {
		return "", nil
	}
	parts := make([]string, 0, len(active))
	for _, g := range active {
		platform := "telegram"
		if p, ok := g.Get("platform"); ok && jsonx.Truthy(p) {
			platform = jsonx.ToString(p)
		}
		chatID := g.Val("chatId")
		lines := []string{"Group chat " + jsonx.ToString(chatID) + " [" + platform + "]:"}
		skipped := g.Val("skippedCount").(float64)
		if skipped > 0 {
			lines = append(lines, "  "+jsonx.FormatNumber(skipped)+" unresponded messages")
		}
		if v, ok := g.Get("minutesSinceLastBotReply"); !ok || v != nil {
			lines = append(lines, "  Last bot reply: "+jsStr(v, ok)+"min ago")
		} else {
			lines = append(lines, "  Bot hasn't replied in this group yet")
		}
		if v, ok := g.Get("minutesSinceLastMessage"); !ok || v != nil {
			lines = append(lines, "  Last message: "+jsStr(v, ok)+"min ago")
		}
		recent := g.Val("recentMessages").([]any)
		if len(recent) > 0 {
			lines = append(lines, "  Recent messages:")
			for _, mv := range recent[len(recent)-min(15, len(recent)):] {
				m, ok := jsonx.AsObject(mv)
				if !ok {
					return "", errNode
				}
				text, ok := m.Val("text").(string)
				if !ok {
					return "", errNode
				}
				who := "[Alma]"
				if !jsonx.Truthy(m.Val("isBot")) {
					from, present := m.Get("from")
					who = "[" + jsStr(from, present) + "]"
				}
				lines = append(lines, "    "+who+": "+chanops.Cut16Lossy(text, 300))
			}
		}
		parts = append(parts, strings.Join(lines, "\n"))
		key, _ := chatKey(chatID)
		out.patrolled = append(out.patrolled, patrolled{key: key, chatID: chatID})
	}
	return "\n\n---\nGROUP CHAT PATROL (proactive scan — use Bash tool to respond):\n" + strings.Join(parts, "\n\n") +
		"\n\nCommands (pick the right one based on group platform tag [telegram/discord/feishu]):\n  alma group send <chatId> \"<message>\"            — Telegram group\n  alma discord send <channelId> \"<message>\"       — Discord channel\n  alma feishu send <chatId> \"<message>\"            — Feishu group\n  alma group history <chatId> 20                   — view more context\n\nRULES:\n1. ALWAYS use `alma group send` / `alma discord send` / `alma feishu send` to reply — NEVER write text directly (that goes to owner's private chat!)\n2. Read chat history (`alma group history <chatId> 30`) BEFORE responding — never ask \"你们聊的啥\"\n3. Send AT MOST ONE message per group — never multiple messages in a row\n4. If unsure whether your reply adds value, DON'T SEND IT — silence > spam\n5. Double-check chatId matches the group you're responding to", nil
}

// readJSONFile is JSON.parse(fs.readFileSync(p, 'utf-8')); ok=false: it
// throws (tick()'s catch drops the hint).
func readJSONFile(p string) (any, bool) {
	b, err := os.ReadFile(p)
	if err != nil {
		return nil, false
	}
	v, err := jsonx.Parse([]byte(jsonx.DecodeUTF8(b)))
	return v, err == nil
}

func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// travelText is the travel progression / suggestion.
func travelText(in *tickIn) (string, error) {
	status := filepath.Join(in.travels, "status.json")
	if !exists(status) {
		return "\n\n---\n✈️ TRAVEL SUGGESTION — You've never traveled before! Consider going on your first trip to explore the world and grow. Pick somewhere that interests you and use `alma travel go <destination>` to depart.", nil
	}
	tsv, ok := readJSONFile(status)
	if !ok || tsv == nil {
		return "", nil
	}
	if ts, ok := jsonx.AsObject(tsv); ok && jsonx.Truthy(ts.Val("traveling")) && jsonx.Truthy(ts.Val("destination")) {
		f := func(k string) string { v, ok := ts.Get(k); return jsStr(v, ok) }
		dest := f("destination")
		return "\n\n---\n✈️ TRAVEL PROGRESSION — You are in " + dest + ", Day " + f("day") + ". Budget: ¥" + f("budget") + ". Mood: " + f("mood") +
			".\nUse the travel skill to progress your journey:\n1. Web search for real info about " + dest +
			" (attractions, food, weather today)\n2. Experience something specific based on real results\n3. Record with `alma travel event \"description\"`\n4. Advance day with `alma travel advance`\n5. Write a diary entry\n6. Consider: should you stay another day or head home?\nIf budget < ¥100 or you've been traveling 7+ days, it's time to go home (`alma travel home`).", nil
	}
	days := float64(999)
	hist := filepath.Join(in.travels, "history.json")
	if exists(hist) {
		hv, ok := readJSONFile(hist)
		if !ok || hv == nil {
			return "", nil
		}
		if h, ok := jsonx.AsObject(hv); ok {
			if trips, ok := h.Val("trips").([]any); ok && len(trips) > 0 {
				if last, ok := jsonx.AsObject(trips[len(trips)-1]); ok {
					if r, present := last.Get("returnedAt"); present && jsonx.Truthy(r) {
						ms, err := dateMs(r, true)
						if err != nil {
							return "", err
						}
						days = math.Floor((in.now - ms) / 86400000)
					}
				}
			} else if _, isStr := h.Val("trips").(string); isStr {
				return "", errNode // a string's last character
			}
		}
	}
	if days > 14 {
		return "\n\n---\n✈️ TRAVEL SUGGESTION — It's been " + jsonx.FormatNumber(days) + " days since your last trip. Consider traveling somewhere! Pick a destination that interests you based on recent conversations, your mood, or pure curiosity. Use `alma travel go <destination>` to depart. Or skip if you're not in the mood.", nil
	}
	return "", nil
}

// taskText is the task review.
func taskText(in *tickIn) (string, error) {
	if in.tasks == nil {
		return "", errNode
	}
	text, ok := in.tasks()
	if !ok {
		return "", errNode
	}
	v, err := jsonx.Parse([]byte(text))
	list, isList := v.([]any)
	if err != nil || !isList {
		return "", errNode
	}
	var done, running []*jsonx.Object
	for _, tv := range list {
		t, ok := jsonx.AsObject(tv)
		if !ok {
			return "", errNode
		}
		switch t.Val("status") {
		case "completed", "failed":
			res, isObj := jsonx.AsObject(t.Val("result"))
			if !isObj {
				if r := t.Val("result"); r != nil {
					return "", errNode
				}
				continue
			}
			at, present := res.Get("completedAt")
			if !jsonx.Truthy(at) {
				continue
			}
			ms, err := dateMs(at, present)
			if err != nil {
				return "", err
			}
			if in.now-ms < 30*60*1000 {
				done = append(done, t)
			}
		case "running":
			running = append(running, t)
		}
	}
	last5 := func(l []*jsonx.Object) []*jsonx.Object { return l[len(l)-min(5, len(l)):] }
	field := func(t *jsonx.Object, k string) string { v, ok := t.Get(k); return jsStr(v, ok) }
	var parts []string
	if len(done) > 0 {
		parts = append(parts, "RECENTLY COMPLETED TASKS (report results to user if not already done):")
		for _, t := range last5(done) {
			res := t.Val("result").(*jsonx.Object)
			status := "❌"
			if jsonx.Truthy(res.Val("success")) {
				status = "✅"
			}
			summary := ""
			for _, k := range []string{"result", "error"} {
				v := res.Val(k)
				if v == nil {
					continue
				}
				s, ok := v.(string)
				if !ok {
					return "", errNode // .substring of a non-string throws
				}
				if summary = chanops.Cut16Lossy(s, 200); summary != "" {
					break
				}
			}
			if summary == "" {
				summary = "no details"
			}
			parts = append(parts, "  "+status+" ["+field(t, "subagentType")+"] \""+field(t, "description")+"\" — "+summary)
		}
	}
	if len(running) > 0 {
		parts = append(parts, "STILL RUNNING TASKS (check on these using TaskOutput):")
		for _, t := range last5(running) {
			c, present := t.Get("createdAt")
			ms, err := dateMs(c, present)
			if err != nil {
				return "", err
			}
			mins := jsRound((in.now - ms) / 60000)
			parts = append(parts, "  ⏳ ["+field(t, "subagentType")+"] \""+field(t, "description")+"\" — running for "+jsonx.ToString(mins)+"min")
		}
	}
	if len(parts) == 0 {
		return "", nil
	}
	return "\n\n---\nTASK REVIEW:\n" + strings.Join(parts, "\n") + "\n\nIMPORTANT: If any completed task results have NOT been communicated to the user yet, tell them NOW. Use the appropriate channel (alma group send / alma discord send / alma dm) based on which chat the task originated from. For failed tasks, explain what went wrong and suggest next steps. For running tasks that seem stuck (>10 min), investigate with TaskOutput.", nil
}

// compose is tick()'s message, from HEARTBEAT.md to the task review.
func compose(in *tickIn) (*tickOut, error) {
	out := &tickOut{}
	md := ""
	if b, err := os.ReadFile(filepath.Join(in.dir, "HEARTBEAT.md")); err == nil {
		md = jsonx.DecodeUTF8(b)
	}
	prompt := defaultPrompt
	if p := in.cfg.Val("prompt"); jsonx.Truthy(p) {
		s, ok := p.(string)
		if !ok {
			return nil, errNode
		}
		prompt = s
	}
	hour := hourAt(in.now, in.loc, in.intl)
	group, err := patrolText(in, out, hour)
	if err != nil {
		return nil, err
	}

	emotion := ""
	hours := float64(3)
	if v := in.cfg.Val("baseEmotionRefreshHours"); v != nil {
		f, ok := num(v)
		if !ok {
			return nil, errNode
		}
		hours = f
	}
	if in.now-in.emotion >= hours*60*60*1000 {
		out.emotion = true
		emotion = "\n\n---\nBASE EMOTION REFRESH: It's been a while since your last base emotion update. Check your current state with `alma emotion status`, reflect on how you're feeling right now overall, and update with `alma emotion set-base <mood> <energy> <valence> \"<reason>\"`. Consider: what have you been doing? How are conversations going? Are you tired, energized, bored, content?"
	}

	today := dateStr(in.now, 0, in.loc)
	var refl []string
	if key := "daily:" + today; hour == 23 && !diaryRecorded(in.dir, today) && mayHint(in.hints, key, in.now) {
		out.hints = append(out.hints, key)
		refl = append(refl, "DAILY DIARY TIME: It's time to write today's ("+today+") diary. Use the self-reflection skill — follow EVERY step, especially Step 1 (gather ALL chat logs including private chats). The skill has all the instructions you need.")
	}
	var missed []string
	if hour >= 10 {
		for i := 1; i <= 3; i++ {
			if d := dateStr(in.now, i, in.loc); !diaryRecorded(in.dir, d) {
				missed = append(missed, d)
			}
		}
	}
	if key := "catchup:" + today; len(missed) > 0 && mayHint(in.hints, key, in.now) {
		out.hints = append(out.hints, key)
		when := " NOW"
		if len(refl) > 0 {
			when = " after tonight's"
		}
		refl = append(refl, "MISSED DIARY CATCH-UP: No diary is recorded for: "+strings.Join(missed, ", ")+". Write a brief catch-up diary for each of these dates"+when+". Use the self-reflection skill for each date — pass the date explicitly. Prioritize the most recent missed date. For older dates, a shorter entry is fine since memories fade.")
	}
	reflection := ""
	for _, p := range refl {
		reflection += "\n\n---\n" + p
	}
	out.reflection = reflection != ""

	travel, err := travelText(in)
	if err != nil {
		return nil, err
	}
	task, err := taskText(in)
	if err != nil {
		return nil, err
	}

	if group == "" && reflection == "" && travel == "" && emotion == "" && task == "" {
		meaningful := false
		for _, line := range strings.Split(md, "\n") {
			t := jsonx.TrimJS(line)
			if t != "" && !strings.HasPrefix(t, "#") && !strings.HasPrefix(t, "<!--") && !strings.HasSuffix(t, "-->") {
				meaningful = true
				break
			}
		}
		if !meaningful {
			return out, nil
		}
	}
	if md != "" {
		out.text = prompt + "\n\n---\nHEARTBEAT.md content:\n" + md + group + emotion + reflection + travel + task
	} else {
		out.text = prompt + group + emotion + reflection + travel + task
	}
	return out, nil
}

// goTick runs a tick in Go; false leaves it to Node (nothing changed).
func (s *Service) goTick() bool {
	g := s.Go
	if !g.on() || g.DB == nil || g.StartTurn == nil {
		return false
	}
	s.mu.Lock()
	cfg := s.config
	if cfg != nil {
		cfg = cfg.Clone()
	}
	s.mu.Unlock()
	if cfg == nil {
		return false
	}
	nowT := g.now()
	now := float64(nowT.UnixMilli())

	s.gmu.Lock()
	defer s.gmu.Unlock()
	st := &s.g
	if st.active != "" && !g.threadExists(st.active) {
		// Deleted under it: no reply will come.
		log.Printf("[Heartbeat] Thread %s of the pending heartbeat is gone; ticking again", st.active)
		st.active = ""
	}
	if st.active != "" {
		if nowT.Sub(st.activeAt) < activeStale {
			log.Printf("[Heartbeat] Previous heartbeat still pending, skipping")
			st.lastTick = now
			return true
		}
		log.Printf("[Heartbeat] The reply of thread %s never came; ticking again", st.active)
		st.active = ""
	}
	if st.hints == nil {
		st.hints = map[string][]float64{}
		st.patrol = map[string]float64{}
	}
	loc, intl, err := g.clock(cfg)
	if err != nil {
		log.Printf("[Heartbeat] tick goes to Node (timezone %s)", jsonx.MarshalString(cfg.Val("timezone")))
		return false
	}
	dir := g.configDir()
	in := &tickIn{now: now, cfg: cfg, loc: loc, intl: intl, dir: dir, travels: filepath.Join(dir, "travels"), groups: g.GroupStatus,
		tasks: g.Tasks, patrol: st.patrol, emotion: st.lastEmotion, hints: st.hints, hasGroup: g.GroupStatus != nil}
	out, err := compose(in)
	if err != nil {
		log.Printf("[Heartbeat] tick goes to Node: %v", err)
		return false
	}
	c, cancel := ctx()
	defer cancel()
	db := g.DB()
	settings, err := s.Settings.Stored(c)
	if err != nil || db == nil {
		return false
	}
	threadID, threadModel, err := heartbeatThread(c, db, g.DataDir, settings, s.Settings)
	if err != nil {
		if errors.Is(err, errNode) {
			return false
		}
		log.Printf("[Heartbeat] Failed to get/create thread: %v", err)
		st.lastTick = now
		return true
	}
	model, err := pickModel(out.reflection, threadModel, settings, cfg, g.ToolModel)
	if err != nil {
		log.Printf("[Heartbeat] tick goes to Node (model: %v)", err)
		return false
	}

	// From here on the tick is Go's (Node sets these before its sends).
	st.lastTick = now
	for _, p := range out.patrolled {
		st.patrol[p.key] = now
		if g.ClearSkipped != nil {
			g.ClearSkipped(p.chatID)
		}
	}
	if out.emotion {
		st.lastEmotion = now
	}
	if out.text == "" {
		log.Printf("[Heartbeat] Empty HEARTBEAT.md and no extras, skipping")
		return true
	}
	if model == "" {
		log.Printf("[Heartbeat] No model configured, skipping")
		return true
	}
	// The turn's end may be broadcast before StartTurn returns (Observe
	// takes gmu): active is set first, and gmu let go while it starts.
	st.active, st.activeAt = threadID, nowT
	st.usedToolModel = !out.reflection
	st.lastMessage = out.text
	s.gmu.Unlock()
	sent, busy := g.StartTurn(threadID, turnFrame(threadID, model, out.text))
	s.gmu.Lock()
	if !sent && st.active == threadID {
		st.active = ""
	}
	switch {
	case sent:
		for _, k := range out.hints {
			recordHint(st.hints, k, now)
		}
		which := "tool"
		if out.reflection {
			which = "main"
		}
		log.Printf("[Heartbeat] Triggered agent turn in thread %s (model: %s)", threadID, which)
	case busy:
		log.Printf("[Heartbeat] Thread %s is busy, skipping", threadID)
	default:
		log.Printf("[Heartbeat] Failed to trigger agent turn in thread %s: no Go turn", threadID)
	}
	return true
}

func turnFrame(threadID, model, text string) []byte {
	part := jsonx.NewObject()
	part.Set("type", "text")
	part.Set("text", text)
	user := jsonx.NewObject()
	user.Set("role", "user")
	user.Set("parts", []any{part})
	data := jsonx.NewObject()
	data.Set("threadId", threadID)
	data.Set("model", model)
	data.Set("userMessage", user)
	data.Set("source", "heartbeat")
	f := jsonx.NewObject()
	f.Set("type", "generate_response")
	f.Set("data", data)
	return jsonx.Marshal(f)
}

// str is a string setting ("" for a falsy one); errNode for another type.
func str(v any) (string, error) {
	if !jsonx.Truthy(v) {
		return "", nil
	}
	s, ok := v.(string)
	if !ok {
		return "", errNode
	}
	return s, nil
}

func dig(o *jsonx.Object, keys ...string) any {
	var v any = o
	for _, k := range keys {
		x, ok := jsonx.AsObject(v)
		if !ok {
			return nil
		}
		v = x.Val(k)
	}
	return v
}

// pickModel is tick()'s model: the thread's or the default one for a
// diary, else config.model, else the tool model.
func pickModel(reflection bool, threadModel string, settings, cfg *jsonx.Object, tool func() (any, error)) (string, error) {
	if reflection {
		if threadModel != "" {
			return threadModel, nil
		}
		m, err := str(dig(settings, "chat", "defaultModel"))
		if err != nil || m != "" {
			return m, err
		}
	}
	m, err := str(cfg.Val("model"))
	if err != nil || m != "" {
		return m, err
	}
	if tool == nil {
		return "", errNode
	}
	v, err := tool()
	if err != nil {
		if errors.Is(err, httpx.ErrDefer) {
			return "", errNode
		}
		return "", err
	}
	return str(v)
}

func workspaceExists(ctx context.Context, db *sql.DB, id string) (bool, error) {
	var one int
	err := db.QueryRowContext(ctx, `SELECT 1 FROM "workspaces" WHERE "id" = ?`, id).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// heartbeatThread is getOrCreateHeartbeatThread(): its id and model.
func heartbeatThread(ctx context.Context, db *sql.DB, dataDir string, settings *jsonx.Object, store Settings) (string, string, error) {
	// getDefaultWorkspaceId
	wsID, err := str(dig(settings, "general", "defaultWorkspaceId"))
	if err != nil {
		return "", "", err
	}
	if wsID != "" {
		ok, err := workspaceExists(ctx, db, wsID)
		if err != nil {
			return "", "", errNode
		}
		if !ok {
			wsID = ""
		}
	}
	if wsID == "" {
		if wsID, err = chanops.DefaultWorkspace(ctx, db, dataDir); err != nil {
			return "", "", errNode
		}
	}
	hb := settings.Val("heartbeat")
	tid, err := str(dig(settings, "heartbeat", "threadId"))
	if err != nil {
		return "", "", err
	}
	if tid != "" {
		var ws, model sql.NullString
		err := db.QueryRowContext(ctx, `SELECT "workspace_id", "model" FROM "chat_threads" WHERE "id" = ?`, tid).Scan(&ws, &model)
		switch {
		case err == nil:
			if ws.String != wsID || !ws.Valid {
				if _, err := db.ExecContext(ctx, `UPDATE "chat_threads" SET "workspace_id" = ? WHERE "id" = ?`, wsID, tid); err != nil {
					log.Printf("[Heartbeat] Failed to migrate thread workspace: %v", err)
				} else {
					log.Printf("[Heartbeat] Migrated thread to default workspace: %s", wsID)
				}
			}
			return tid, model.String, nil
		case !errors.Is(err, sql.ErrNoRows):
			return "", "", err
		}
	}
	if jsonx.Truthy(hb) {
		if _, ok := jsonx.AsObject(hb); !ok {
			return "", "", errNode
		}
	}
	defModel := dig(settings, "chat", "defaultModel")
	id, err := chanops.CreateThread(ctx, db, "💓 Heartbeat", defModel, wsID, nil)
	if err != nil {
		if errors.Is(err, chanops.ErrNode) {
			return "", "", errNode
		}
		return "", "", err
	}
	if _, err := store.Mutate(ctx, func(st *jsonx.Object) error {
		var o *jsonx.Object
		if cur, ok := jsonx.AsObject(st.Val("heartbeat")); ok {
			o = cur.Clone()
		} else {
			o = jsonx.NewObject()
		}
		o.Set("threadId", id)
		st.Set("heartbeat", o)
		return nil
	}); err != nil {
		return "", "", err
	}
	m, _ := defModel.(string)
	return id, m, nil
}

// Observe sees every thread broadcast (Threads.OnBroadcast): the end of
// the heartbeat's turn. generation_error and generation_stopped end it too
// (Node's never cleared it on those, so a failed turn stopped its ticks).
func (s *Service) Observe(frame []byte) {
	if s.Go == nil || !bytes.Contains(frame, []byte(`"generation_`)) {
		return
	}
	v, err := jsonx.Parse(frame)
	if err != nil {
		return
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	typ, _ := o.Val("type").(string)
	if typ != "generation_completed" && typ != "generation_error" && typ != "generation_stopped" {
		return
	}
	tid, _ := dig(o, "data", "threadId").(string)
	s.gmu.Lock()
	if tid == "" || tid != s.g.active {
		s.gmu.Unlock()
		return
	}
	s.g.active = ""
	used, msg := s.g.usedToolModel, s.g.lastMessage
	s.gmu.Unlock()
	if typ == "generation_completed" {
		go s.handleResponse(tid, used, msg)
	}
}

// isHeartbeatOK is heartbeatReply.ts isHeartbeatOkText.
func isHeartbeatOK(text string) bool {
	var b strings.Builder
	space := false
	for _, r := range jsonx.TrimJS(text) {
		if jsonx.IsJSSpace(r) {
			space = true
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	t := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' {
			return r - 'a' + 'A'
		}
		return r
	}, b.String())
	return strings.HasPrefix(t, "HEARTBEAT_OK") || strings.HasSuffix(t, "HEARTBEAT_OK")
}

// retryBusy is how long a retry waits for the finished turn's thread to
// come free, and how often it asks.
var (
	retryBusy  = 30 * time.Second
	retryEvery = time.Second
)

// handleResponse is handleHeartbeatResponse(threadId).
func (s *Service) handleResponse(threadID string, usedToolModel bool, lastMessage string) {
	g := s.Go
	c, cancel := ctx()
	defer cancel()
	msg, err := chanops.LastAssistant(c, g.DB(), threadID)
	if err != nil {
		log.Printf("[Heartbeat] Failed to process response: %v", err)
		return
	}
	if msg == nil {
		return
	}
	var texts []string
	if parts, ok := msg.Val("parts").([]any); ok {
		for _, p := range parts {
			if po, ok := jsonx.AsObject(p); ok && !jsonx.Truthy(po.Val("parentToolCallId")) && po.Val("type") == "text" {
				texts = append(texts, jsStr(po.Get("text")))
			}
		}
	}
	text := jsonx.TrimJS(strings.Join(texts, "\n"))
	if isHeartbeatOK(text) {
		log.Printf("[Heartbeat] OK - nothing needs attention")
		return
	}
	failed := usedToolModel && (text == "" || strings.Contains(text, "I cannot") || strings.Contains(text, "I'm not able") ||
		strings.Contains(text, "error") || strings.Contains(text, "Error") ||
		(strings.Contains(lastMessage, "GROUP CHAT PATROL") && !strings.Contains(text, "alma group") &&
			!strings.Contains(text, "alma discord") && !strings.Contains(text, "alma feishu") && !strings.Contains(text, "HEARTBEAT_OK")))
	if failed {
		log.Printf("[Heartbeat] Tool model may have failed, retrying with main model...")
		if s.retryMain(c, threadID, lastMessage) {
			return
		}
	}
	key := chanops.Cut16Lossy(text, 200)
	s.gmu.Lock()
	if s.g.lastAlert != nil && *s.g.lastAlert == key {
		s.g.alertCount++
		if s.g.alertCount >= 3 {
			n := s.g.alertCount
			s.gmu.Unlock()
			log.Printf("[Heartbeat] Suppressing duplicate alert (%dx): %s", n, chanops.Cut16Lossy(key, 80))
			return
		}
	} else {
		s.g.lastAlert, s.g.alertCount = &key, 1
	}
	s.gmu.Unlock()
	s.deliver(c, text)
}

// retryMain resends the tick's message on the thread's or the default
// model; false: no model, or Go could not start the turn.
func (s *Service) retryMain(c context.Context, threadID, message string) bool {
	g := s.Go
	var model sql.NullString
	if err := g.DB().QueryRowContext(c, `SELECT "model" FROM "chat_threads" WHERE "id" = ?`, threadID).Scan(&model); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false
	}
	main := model.String
	if main == "" {
		st, err := s.Settings.Stored(c)
		if err != nil {
			return false
		}
		if main, err = str(dig(st, "chat", "defaultModel")); err != nil || main == "" {
			return false
		}
	}
	frame := turnFrame(threadID, main, message)
	s.gmu.Lock()
	s.g.usedToolModel = false
	s.g.active, s.g.activeAt = threadID, g.now()
	s.gmu.Unlock()
	end := time.Now().Add(retryBusy)
	for {
		sent, busy := g.StartTurn(threadID, frame)
		if sent {
			log.Printf("[Heartbeat] Retrying with main model: %s", main)
			return true
		}
		if !busy || time.Now().After(end) {
			break
		}
		time.Sleep(retryEvery)
	}
	s.gmu.Lock()
	if s.g.active == threadID {
		s.g.active = ""
	}
	s.gmu.Unlock()
	return false
}

// deliver is the alert's Telegram delivery.
func (s *Service) deliver(c context.Context, text string) {
	g := s.Go
	s.mu.Lock()
	var target any
	if s.config != nil {
		target = s.config.Val("targetChatId")
	}
	s.mu.Unlock()
	st, err := s.Settings.Stored(c)
	if err != nil {
		log.Printf("[Heartbeat] Failed to process response: %v", err)
		return
	}
	token, _ := dig(st, "telegram", "botToken").(string)
	if token == "" || !jsonx.Truthy(target) || g.Telegram == nil {
		log.Printf("[Heartbeat] Alert (no Telegram target configured): %s", chanops.Cut16Lossy(text, 100))
		return
	}
	alert := "💓 Heartbeat Alert:\n\n" + text
	if len16(alert) > 4000 {
		alert = chanops.Cut16Lossy(alert, 4000) + "\n\n... (truncated)"
	}
	body := jsonx.NewObject()
	body.Set("chat_id", target)
	body.Set("text", alert)
	if err := g.Telegram(c, "https://api.telegram.org/bot"+token+"/sendMessage", jsonx.Marshal(body)); err != nil {
		log.Printf("[Heartbeat] Telegram delivery error: %v", err)
		return
	}
	log.Printf("[Heartbeat] Alert delivered to Telegram")
}

// lastGoTick is getLastHeartbeatTime() of the ticks Go ran (nil: none).
func (s *Service) lastGoTick() any {
	s.gmu.Lock()
	defer s.gmu.Unlock()
	if s.g.lastTick == 0 {
		return nil
	}
	return s.g.lastTick
}
