// Package persona reads a turn's persona context: USER.md, SOUL.md,
// SECURITY.md, the file memory (MEMORY.md and the daily notes), the selfie
// album, the active tasks and the travel status, the way
// electron/persona-context.ts loadPersonaContextInNode does, for
// prepareTurnRequest's system prompt.
//
// go-bridge(persona): Node POSTs {workspacePath, today, yesterday} to
// BridgePath and gets {"result": Context}, or {"fallback": reason} when a
// file holds something whose JS reading Go does not reproduce.
package persona

import (
	"encoding/json"
	"errors"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	BridgePath = "/__alma_go/turn/persona"
	Env        = "ALMA_GO_PERSONA_URL"
)

// ChildEnv points the Node child at BridgePath; ALMA_NODE_PERSONA=1 keeps
// the reads in Node.
func ChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, Env+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_PERSONA") != "1" {
		out = append(out, Env+"="+url)
	}
	return out
}

// Request is the bridge's body: the dates are Node's local ones.
type Request struct {
	WorkspacePath string `json:"workspacePath"`
	Today         string `json:"today"`
	Yesterday     string `json:"yesterday"`
	SoulPath      string `json:"soulPath,omitempty"`
	// MemoryDir is a bot's own memory folder (MEMORY.md, memory/); empty
	// for the default Alma agent, whose memory is the config folder.
	MemoryDir string `json:"memoryDir,omitempty"`
}

// Context is persona-context.ts PersonaContext.
type Context struct {
	UserContext       string `json:"userContext"`
	OwnerName         string `json:"ownerName"`
	UserMdMissing     bool   `json:"userMdMissing"`
	SoulContext       string `json:"soulContext"`
	SecurityContext   string `json:"securityContext"`
	FileMemoryContext string `json:"fileMemoryContext"`
	SelfiePrompt      string `json:"selfiePrompt"`
	ActiveTasksPrompt string `json:"activeTasksPrompt"`
	TravelPrompt      string `json:"travelPrompt"`
}

// errNode means "let Node read it": a value whose JS reading Go does not
// reproduce.
var errNode = errors.New("persona: node")

var (
	homeDir = os.UserHomeDir
	nowFn   = time.Now
)

func fill(text string, kv ...string) string { return strings.NewReplacer(kv...).Replace(text) }

// exists is fs.existsSync: stat follows links, any error is false.
func exists(p string) bool { _, err := os.Stat(p); return err == nil }

// readText is fs.readFileSync(p, 'utf-8').
func readText(p string) (string, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		return "", err
	}
	return jsonx.DecodeUTF8(b), nil
}

// readJSON is JSON.parse(fs.readFileSync(p, 'utf-8')).
func readJSON(p string) (any, error) {
	s, err := readText(p)
	if err != nil {
		return nil, err
	}
	return jsonx.Parse([]byte(s))
}

// undefined stands for a property JS finds missing.
type undefinedT struct{}

var undefined = undefinedT{}

// field is v[k] for a named field no prototype carries: a JSON object's own
// property, otherwise undefined. A null base throws in JS (errThrow).
var errThrow = errors.New("persona: throws")

func field(v any, k string) (any, error) {
	switch x := v.(type) {
	case nil, undefinedT:
		return nil, errThrow
	case *jsonx.Object:
		if x == nil {
			return nil, errThrow
		}
		if f, ok := x.Get(k); ok {
			return f, nil
		}
	}
	return undefined, nil
}

func truthy(v any) bool { _, u := v.(undefinedT); return !u && jsonx.Truthy(v) }

// str is `${v}`. An object with its own toString (JSON's is never
// callable), or one nested in an array, throws.
func str(v any) (string, error) {
	switch x := v.(type) {
	case undefinedT:
		return "undefined", nil
	case *jsonx.Object:
		if x != nil && x.Has("toString") {
			return "", errThrow
		}
	case []any:
		for _, e := range x {
			if _, err := str(e); err != nil {
				return "", err
			}
		}
	}
	return jsonx.ToString(v), nil
}

// Load reads the persona context. errNode: Node's.
func Load(req Request) (*Context, error) {
	home, err := homeDir()
	if err != nil || (req.WorkspacePath != "" && !filepath.IsAbs(req.WorkspacePath)) {
		return nil, errNode // Node's home, or a path Node resolves against its own cwd
	}
	cfg := filepath.Join(home, ".config", "alma")
	c := &Context{}
	own := botUserPath(cfg, req.SoulPath)
	owner, err := c.loadUser(cfg, req.WorkspacePath, own)
	if err != nil {
		return nil, err
	}
	c.OwnerName = "the owner"
	if n := owner["name"]; n != "" {
		c.OwnerName = n
	}
	// A bot's own file needs no name in it: the setup text would have the
	// bot write the shared one.
	c.UserMdMissing = len(owner) == 0 && own == ""
	if err := c.loadSoul(cfg, req.SoulPath); err != nil {
		return nil, err
	}
	c.loadSecurity(cfg)
	if err := c.loadFileMemory(cfg, strings.TrimSpace(req.MemoryDir), req.Today, req.Yesterday); err != nil {
		return nil, err
	}
	c.loadSelfies(cfg)
	if err := c.loadTasks(cfg); err != nil {
		return nil, err
	}
	if err := c.loadTravel(cfg); err != nil {
		return nil, err
	}
	return c, nil
}

// jsS is JS `\s` as a class body, jsNS its complement.
const jsS = `\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}`

var (
	frontRE     = lazyre.New(`(?s)\A---\n(.*?)\n---`)
	ownerLineRE = lazyre.New(`\A([A-Za-z0-9_]+):[` + jsS + `]*"?([^"]*)"?\z`)
	soulHomeRE  = lazyre.New(`我住在[` + jsS + `]*[^` + jsS + `]+[` + jsS + `]*的[` + jsS + `]*(?:Mac|电脑|Windows|Linux)[` + jsS + `]*里[。.]?`)
)

// botUserPath is the USER.md beside a bot's own SOUL.md, or "" when it has
// none (then it reads the shared one). A bot that answers somebody else's
// chat would otherwise take them for the owner (Discord: Grex).
func botUserPath(cfg, soulPath string) string {
	soulPath = strings.TrimSpace(soulPath)
	if soulPath == "" || filepath.Dir(soulPath) == filepath.Clean(cfg) {
		return ""
	}
	p := filepath.Join(filepath.Dir(soulPath), "USER.md")
	raw, err := readText(p)
	if err != nil || jsonx.TrimJS(raw) == "" {
		return ""
	}
	return p
}

func (c *Context) loadUser(cfg, ws, own string) (map[string]string, error) {
	owner := map[string]string{}
	userPath, text := filepath.Join(cfg, "USER.md"), userText
	if own != "" {
		userPath, text = own, botUserText
	} else if ws != "" {
		if p := filepath.Join(ws, "USER.md"); exists(p) {
			userPath = p
		}
	}
	if !exists(userPath) {
		return owner, nil
	}
	raw, err := readText(userPath)
	if err != nil {
		return owner, nil // logged and skipped in Node
	}
	content := jsonx.TrimJS(raw)
	if content == "" {
		return owner, nil
	}
	c.UserContext = fill(text, "${userContent}", content)
	if m := frontRE.FindStringSubmatch(content); m != nil {
		for _, line := range strings.Split(m[1], "\n") {
			if lm := ownerLineRE.FindStringSubmatch(line); lm != nil && lm[1] != "__proto__" {
				owner[lm[1]] = lm[2]
			}
		}
	}
	return owner, nil
}

func (c *Context) loadSoul(cfg, customSoulPath string) error {
	soulPath := filepath.Join(cfg, "SOUL.md")
	isCustom := strings.TrimSpace(customSoulPath) != ""
	if isCustom {
		soulPath = strings.TrimSpace(customSoulPath)
	}
	if !exists(soulPath) {
		return nil
	}
	raw, err := readText(soulPath)
	if err != nil {
		return nil
	}
	soul := jsonx.TrimJS(raw)
	if !isCustom {
		if p := filepath.Join(cfg, "travels", "status.json"); exists(p) {
			if ts, err := readJSON(p); err == nil {
				trav, err1 := field(ts, "traveling")
				dest, err2 := field(ts, "destination")
				if err1 == nil && truthy(trav) {
					if err2 == nil && truthy(dest) {
						d, err := str(dest)
						if errors.Is(err, errNode) || strings.Contains(d, "$") {
							return errNode // $ is a replacement pattern
						}
						if err == nil {
							soul = soulHomeRE.ReplaceAllLiteralString(soul, "我正在"+d+"旅行中！")
						}
					}
				}
			}
		}
	}
	if soul != "" {
		c.SoulContext = fill(soulHeadText, "${soulPath}", soulPath, "${soulContent}", soul) + evolutionText
	}
	return nil
}

func (c *Context) loadSecurity(cfg string) {
	p := filepath.Join(cfg, "SECURITY.md")
	if !exists(p) {
		return
	}
	if raw, err := readText(p); err == nil {
		if s := jsonx.TrimJS(raw); s != "" {
			c.SecurityContext = fill(securityText, "${securityContent}", s)
		}
	}
}

// botFileMemoryText is fileMemoryText for a bot: its memory is its own
// folder, not the default agent's ~/.config/alma.
const botFileMemoryText = "\n\nFILE-BASED MEMORY — Your own persistent memory across sessions, kept apart from the default Alma agent's. Read these to remember context. Write to ${dir}/memory/${today}.md for today's notes, and update ${dir}/MEMORY.md for long-term memories.\n\n${parts}"

// dailyMax is dailyNotes.ts DAILY_NOTE_MAX_CHARS.
var dailyMax = map[string]int{"Today": 12000, "Yesterday": 6000}

// tailOfDailyNote is dailyNotes.ts tailOfDailyNote, in UTF-16 units; a cut
// through a surrogate pair is Node's.
func tailOfDailyNote(content string, max int, path string) (string, error) {
	u := utf16.Encode([]rune(content))
	if len(u) <= max {
		return content, nil
	}
	start := len(u) - max
	tail := u[start:]
	for i, x := range tail {
		if x == '\n' {
			if i < len(tail)-1 {
				start += i + 1
				tail = tail[i+1:]
			}
			break
		}
	}
	if utf16.IsSurrogate(rune(tail[0])) && tail[0] >= 0xdc00 {
		return "", errNode
	}
	dropped := len(u) - len(tail)
	return "[Earlier entries (" + strconv.Itoa(dropped) + " characters) are left out; read " + path +
		" if you need them, and move anything worth keeping into MEMORY.md.]\n" + string(utf16.Decode(tail)), nil
}

func (c *Context) loadFileMemory(cfg, botDir, today, yesterday string) error {
	if botDir != "" {
		cfg = botDir
	}
	memoryPath := filepath.Join(cfg, "MEMORY.md")
	var parts []string
	if exists(memoryPath) {
		raw, err := readText(memoryPath)
		if err != nil {
			return nil // the whole block is skipped in Node
		}
		content := jsonx.TrimJS(raw)
		if (content != "" && !strings.HasPrefix(content, "# MEMORY.md")) || strings.Count(content, "\n")+1 > 4 {
			parts = append(parts, "## Long-term Memory ("+memoryPath+")\n"+content)
		}
	}
	for _, d := range [][2]string{{"Today", today}, {"Yesterday", yesterday}} {
		p := filepath.Join(cfg, "memory", d[1]+".md")
		if !exists(p) {
			continue
		}
		raw, err := readText(p)
		if err != nil {
			return nil
		}
		if content := jsonx.TrimJS(raw); content != "" {
			tail, err := tailOfDailyNote(content, dailyMax[d[0]], p)
			if err != nil {
				return err
			}
			parts = append(parts, "## "+d[0]+"'s Notes ("+d[1]+")\n"+tail)
		}
	}
	if len(parts) > 0 && botDir != "" {
		c.FileMemoryContext = fill(botFileMemoryText, "${dir}", botDir, "${today}", today, "${parts}", strings.Join(parts, "\n\n"))
	} else if len(parts) > 0 {
		c.FileMemoryContext = fill(fileMemoryText, "${today}", today, "${parts.join('\\n\\n')}", strings.Join(parts, "\n\n"))
	}
	return nil
}

func isSelfie(name string) bool {
	low := []byte(name)
	for i, b := range low {
		if 'A' <= b && b <= 'Z' {
			low[i] = b + 32
		}
	}
	n := string(low)
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".gif"} {
		if strings.HasSuffix(n, ext) {
			return true
		}
	}
	return false
}

func (c *Context) loadSelfies(cfg string) {
	dir := filepath.Join(cfg, "selfies")
	if err := os.MkdirAll(dir, 0o777); err != nil || !exists(dir) {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	n := 0
	for _, e := range entries {
		if isSelfie(e.Name()) {
			n++
		}
	}
	if n > 0 {
		c.SelfiePrompt = fill(selfieFullText, "${selfieFiles.length}", strconv.Itoa(n), "${ownerName}", c.OwnerName)
	} else {
		c.SelfiePrompt = selfieEmptyText
	}
}

// protoKeys are the keys an object literal inherits from Object.prototype.
var protoKeys = map[string]bool{
	"constructor": true, "hasOwnProperty": true, "isPrototypeOf": true, "propertyIsEnumerable": true,
	"toLocaleString": true, "toString": true, "valueOf": true, "__proto__": true,
	"__defineGetter__": true, "__defineSetter__": true, "__lookupGetter__": true, "__lookupSetter__": true,
}

var taskIcons = map[string]string{"pending": "⏳", "in_progress": "🔄", "blocked": "🚫"}

// taskLine is one active task's line; errThrow drops the whole block.
func taskLine(t any) (string, error) {
	steps, err := field(t, "steps")
	if err != nil {
		return "", err
	}
	stepInfo := ""
	switch s := steps.(type) {
	case []any:
		if len(s) > 0 {
			cur, _ := field(t, "currentStep")
			i := 0.0
			if truthy(cur) {
				f, ok := cur.(float64)
				if !ok {
					return "", errNode
				}
				i = f
			}
			step := any(undefined)
			if i == math.Trunc(i) && i >= 0 && i < float64(len(s)) {
				step = s[int(i)]
			}
			if !truthy(step) {
				step = "?"
			}
			ss, err := str(step)
			if err != nil {
				return "", err
			}
			stepInfo = " [step " + jsonx.FormatNumber(i+1) + "/" + strconv.Itoa(len(s)) + ": " + ss + "]"
		}
	case string, *jsonx.Object:
		if truthy(s) {
			return "", errNode // a string's or an object's length
		}
	}
	status, _ := field(t, "status")
	key, err := str(status)
	if err != nil {
		return "", err
	}
	icon, ok := taskIcons[key]
	if !ok {
		if protoKeys[key] {
			return "", errNode
		}
		icon = "❓"
	}
	id, _ := field(t, "id")
	title, _ := field(t, "title")
	var out [3]string
	for k, v := range []any{id, title, status} {
		if out[k], err = str(v); err != nil {
			return "", err
		}
	}
	return icon + " " + out[0] + ": " + out[1] + stepInfo + " (" + out[2] + ")", nil
}

func (c *Context) loadTasks(cfg string) error {
	p := filepath.Join(cfg, "tasks.json")
	if !exists(p) {
		return nil
	}
	data, err := readJSON(p)
	if err != nil {
		return nil
	}
	tasks, err := field(data, "tasks")
	if err != nil || !truthy(tasks) {
		return nil
	}
	list, ok := tasks.([]any)
	if !ok {
		return nil // .filter is not a function
	}
	var lines []string
	for _, t := range list {
		status, err := field(t, "status")
		if err != nil {
			return nil
		}
		if status == "done" {
			continue
		}
		line, err := taskLine(t)
		if errors.Is(err, errThrow) {
			return nil
		}
		if err != nil {
			return err
		}
		lines = append(lines, line)
	}
	if len(lines) > 0 {
		c.ActiveTasksPrompt = fill(tasksText, "${active.length}", strconv.Itoa(len(lines)), "${taskLines}", strings.Join(lines, "\n"))
	}
	return nil
}

// dateRE: the dates Go reads the way new Date(string) does.
var (
	dateOnlyRE = lazyre.New(`\A(\d{4})-(\d{2})-(\d{2})\z`)
	dateTimeRE = lazyre.New(`\A(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{1,3}))?)?(Z|[+-]\d{2}:\d{2})\z`)
)

// dateMs is new Date(v).getTime(); ok=false is NaN; errNode a string Go
// does not parse.
func dateMs(v any) (float64, bool, error) {
	switch x := v.(type) {
	case undefinedT:
		return 0, false, nil
	case nil:
		return 0, true, nil
	case bool:
		if x {
			return 1, true, nil
		}
		return 0, true, nil
	case float64:
		if math.Abs(x) > 8.64e15 {
			return 0, false, nil
		}
		return math.Trunc(x), true, nil
	case string:
		atoi := func(s string) int { n, _ := strconv.Atoi(s); return n }
		if m := dateOnlyRE.FindStringSubmatch(x); m != nil {
			mo, d := atoi(m[2]), atoi(m[3])
			t := time.Date(atoi(m[1]), time.Month(mo), d, 0, 0, 0, 0, time.UTC)
			if mo < 1 || mo > 12 || d < 1 || t.Day() != d {
				return 0, false, errNode
			}
			return float64(t.UnixMilli()), true, nil
		}
		if m := dateTimeRE.FindStringSubmatch(x); m != nil {
			mo, d, h, mi, sec := atoi(m[2]), atoi(m[3]), atoi(m[4]), atoi(m[5]), atoi(m[6])
			if mo < 1 || mo > 12 || d < 1 || h > 23 || mi > 59 || sec > 59 {
				return 0, false, errNode
			}
			f := m[7]
			for len(f) < 3 {
				f += "0"
			}
			t := time.Date(atoi(m[1]), time.Month(mo), d, h, mi, sec, atoi(f)*1e6, time.UTC)
			if t.Day() != d {
				return 0, false, errNode
			}
			off := 0
			if m[8] != "Z" {
				oh, om := atoi(m[8][1:3]), atoi(m[8][4:6])
				if oh > 23 || om > 59 {
					return 0, false, errNode
				}
				off = (oh*60 + om) * 60000
				if m[8][0] == '-' {
					off = -off
				}
			}
			return float64(t.UnixMilli() - int64(off)), true, nil
		}
	}
	return 0, false, errNode
}

func (c *Context) loadTravel(cfg string) error {
	p := filepath.Join(cfg, "travels", "status.json")
	if !exists(p) {
		return nil
	}
	ts, err := readJSON(p)
	if err != nil {
		return nil
	}
	trav, err := field(ts, "traveling")
	if err != nil {
		return nil
	}
	dest, _ := field(ts, "destination")
	if truthy(trav) && truthy(dest) {
		return skipThrow(c.trip(ts))
	}
	hp := filepath.Join(cfg, "travels", "history.json")
	if !exists(hp) {
		return nil
	}
	hist, err := readJSON(hp)
	if err != nil {
		return nil
	}
	trips, err := field(hist, "trips")
	if err != nil {
		return nil
	}
	var last any = undefined
	switch x := trips.(type) {
	case undefinedT, nil:
		return nil
	case []any:
		if len(x) > 0 {
			last = x[len(x)-1]
		}
	default:
		return errNode
	}
	if !truthy(last) {
		return nil
	}
	return skipThrow(c.back(last))
}

func (c *Context) back(last any) error {
	ret, _ := field(last, "returnedAt")
	ms, ok, err := dateMs(ret)
	if err != nil {
		return err
	}
	if !ok {
		return nil
	}
	days := math.Floor((float64(nowFn().UnixMilli()) - ms) / 86400000)
	if days > 3 {
		return nil
	}
	d, _ := field(last, "destination")
	n, _ := field(last, "days")
	ds, err := str(d)
	if err != nil {
		return err
	}
	ns, err := str(n)
	if err != nil {
		return err
	}
	c.TravelPrompt = fill(travelBackText, "${lastTrip.destination}", ds, "${daysSince}", jsonx.FormatNumber(days), "${lastTrip.days}", ns)
	return nil
}

func (c *Context) trip(ts any) error {
	events, _ := field(ts, "events")
	var recent []string
	if truthy(events) {
		list, ok := events.([]any)
		if !ok {
			return nil // .slice(...).map is not a function
		}
		if len(list) > 3 {
			list = list[len(list)-3:]
		}
		for _, e := range list {
			day, err := field(e, "day")
			if err != nil {
				return nil
			}
			sum, _ := field(e, "summary")
			ds, err := str(day)
			if err != nil {
				return err
			}
			ss, err := str(sum)
			if err != nil {
				return err
			}
			recent = append(recent, "  Day "+ds+": "+ss)
		}
	}
	vals := map[string]string{}
	for _, k := range []string{"destination", "day", "departedAt", "budget", "mood"} {
		v, _ := field(ts, k)
		s, err := str(v)
		if err != nil {
			return err
		}
		vals[k] = s
	}
	ev := ""
	if r := strings.Join(recent, "\n"); r != "" {
		ev = "\nRecent experiences:\n" + r
	}
	c.TravelPrompt = fill(travelTripText,
		"${ts.destination}", vals["destination"], "${ts.day}", vals["day"], "${ts.departedAt}", vals["departedAt"],
		"${ts.budget}", vals["budget"], "${ts.mood}", vals["mood"], "${EVENTS}", ev)
	return nil
}

// skipThrow: a JS throw inside a try block leaves its prompt empty.
func skipThrow(err error) error {
	if errors.Is(err, errThrow) {
		return nil
	}
	return err
}

// ServeHTTP is the bridge.
func ServeHTTP(w http.ResponseWriter, r *http.Request) {
	var req Request
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
	if err == nil {
		err = json.Unmarshal(raw, &req)
	}
	if err != nil {
		http.Error(w, `{"error":"bad persona request"}`, http.StatusBadRequest)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	c, err := Load(req)
	if err != nil {
		_ = json.NewEncoder(w).Encode(map[string]string{"fallback": err.Error()})
		return
	}
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(map[string]any{"result": c})
}
