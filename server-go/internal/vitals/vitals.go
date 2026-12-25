// Package vitals is the Go port of GET /api/alma/vitals
// (electron/services/vitalsService.ts over fatigueService.ts): Alma's
// fatigue from ~/.config/alma/fatigue.json and the time of day, plus the
// base emotion in ~/.config/alma/emotions/base.md.
//
// Both files are written by the CLI routes and turns in Node; the read is
// pure except for fatigueService's auto-wake, which rewrites fatigue.json
// (manual sleep, 08:00-21:59 local, slept 2h+). That case defers, so Node
// stays the file's only writer.
//
// Defers, where Node's answer is not reproduced:
//   - an empty HOME (Node's STATE_PATH and os.homedir() fall back
//     differently), or a Windows home Homes does not take (homes.go);
//   - the auto-wake write;
//   - a fatigue.json that is not a JSON object with numeric fatigue and
//     lastMessageTime, is not valid UTF-8, holds a \u escape, or that
//     JSON.parse would read where this parser does not;
//   - a base.md that is not valid UTF-8, or whose updated is not a
//     strict ISO date or date-time (Date's other formats are V8's own).
package vitals

import (
	"encoding/json"
	"errors"
	"io/fs"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

// Group is the kill-switch name.
const Group = "alma"

var errDefer = httpx.ErrDefer

// Service serves the route.
type Service struct {
	// Home is $HOME (os.Getenv when nil).
	Home func() string
	// Now is the clock (time.Now when nil).
	Now func() time.Time
}

// Register adds the group's Go routes.
func (s *Service) Register(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/alma/vitals", Group, false, s.vitals)
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

const hourMs = 60 * 60 * 1000

// readText is readFileSync(p, 'utf-8'); ok is false for a missing or
// unreadable file (existsSync false, or the read throws into the catch).
func readText(p string) (string, bool, error) {
	b, err := os.ReadFile(p)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", false, nil
		}
		return "", false, nil
	}
	if !utf8.Valid(b) {
		return "", false, errDefer
	}
	return string(b), true, nil
}

type fatigue struct {
	value   float64
	level   string
	isNight bool
}

func timeFatigue(h int) float64 {
	switch {
	case h >= 1 && h < 6:
		return 30
	case h >= 23 || h < 8:
		return 15
	case h >= 13 && h <= 14:
		return 8
	}
	return 0
}

func jsRound(x float64) float64 {
	f := math.Floor(x)
	if x-f >= 0.5 {
		f++
	}
	return f
}

// fatigueStatus is getFatigueStatus() for the fields getVitals reads.
func fatigueStatus(home string, now time.Time) (fatigue, error) {
	nowMs := float64(now.UnixMilli())
	h := now.Hour()
	fat, lastMsg := 0.0, nowMs
	manualSleep, manualWake := false, false
	text, ok, err := readText(filepath.Join(home, ".config", "alma", "fatigue.json"))
	if err != nil {
		return fatigue{}, err
	}
	if ok {
		if strings.Contains(text, `\u`) {
			return fatigue{}, errDefer
		}
		v, perr := jsonx.Parse([]byte(text))
		switch {
		case perr != nil && json.Valid([]byte(text)):
			return fatigue{}, errDefer
		case perr != nil:
			// JSON.parse threw: loadState's defaults
		default:
			o, isObj := jsonx.AsObject(v)
			if !isObj {
				return fatigue{}, errDefer // getVitals' catch, or array fields
			}
			var ok1, ok2 bool
			fat, ok1 = o.Val("fatigue").(float64)
			lastMsg, ok2 = o.Val("lastMessageTime").(float64)
			if !ok1 || !ok2 {
				return fatigue{}, errDefer
			}
			manualSleep = jsonx.Truthy(o.Val("manualSleep"))
			manualWake = jsonx.Truthy(o.Val("manualWake"))
			if manualSleep && h >= 8 && h < 22 {
				// autoWakeCheck: Date.now() - (lastRestTime || 0) > 2h writes.
				rest, isNum := o.Val("lastRestTime").(float64)
				if !jsonx.Truthy(o.Val("lastRestTime")) {
					rest, isNum = 0, true
				}
				if !isNum || nowMs-rest > 2*hourMs {
					return fatigue{}, errDefer
				}
			}
		}
	}
	recovery := (nowMs - lastMsg) / 60000 * 0.8
	base := math.Max(0, fat-recovery)
	eff := jsRound(math.Min(100, base+timeFatigue(h)))
	if math.IsNaN(eff) || math.IsInf(eff, 0) {
		return fatigue{}, errDefer
	}
	level := "awake"
	switch {
	case manualSleep:
		level = "sleeping"
	case manualWake && !(h >= 1 && h < 6):
	case eff >= 75:
		level = "sleeping"
	case eff >= 50:
		level = "sleepy"
	case eff >= 30:
		level = "tired"
	}
	return fatigue{value: eff, level: level, isNight: h >= 23 || h < 8}, nil
}

var (
	isoDate     = lazyre.New(`^(\d{4})-(\d{2})-(\d{2})$`)
	isoDateTime = lazyre.New(`^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2})(?::(\d{2})(?:\.(\d{3}))?)?(Z|[+-]\d{2}:\d{2})?$`)
)

// parseISO is new Date(s).getTime() for the ISO forms V8 reads by the
// spec: a date alone is UTC, a date-time without an offset is local.
// ok is false for anything else (V8's fallback parser).
func parseISO(s string, loc *time.Location) (float64, bool) {
	atoi := func(x string) int { n, _ := strconv.Atoi(x); return n }
	valid := func(y, mo, d, hh, mm, ss int) bool {
		if mo < 1 || mo > 12 || d < 1 || hh > 24 || mm > 59 || ss > 59 {
			return false
		}
		if hh == 24 && (mm != 0 || ss != 0) {
			return false
		}
		return d <= time.Date(y, time.Month(mo)+1, 0, 0, 0, 0, 0, time.UTC).Day()
	}
	if m := isoDate.FindStringSubmatch(s); m != nil {
		y, mo, d := atoi(m[1]), atoi(m[2]), atoi(m[3])
		if !valid(y, mo, d, 0, 0, 0) {
			return 0, false
		}
		return float64(time.Date(y, time.Month(mo), d, 0, 0, 0, 0, time.UTC).UnixMilli()), true
	}
	m := isoDateTime.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	y, mo, d, hh, mm := atoi(m[1]), atoi(m[2]), atoi(m[3]), atoi(m[4]), atoi(m[5])
	ss, ms := 0, 0
	if m[6] != "" {
		ss = atoi(m[6])
	}
	if m[7] != "" {
		ms = atoi(m[7])
	}
	if !valid(y, mo, d, hh, mm, ss) || (hh == 24 && ms != 0) {
		return 0, false
	}
	switch tz := m[8]; tz {
	case "":
		if hh == 24 {
			return 0, false // local 24:00 across a DST change: not worth reproducing
		}
		return float64(time.Date(y, time.Month(mo), d, hh, mm, ss, ms*1e6, loc).UnixMilli()), true
	case "Z":
		return float64(time.Date(y, time.Month(mo), d, hh, mm, ss, ms*1e6, time.UTC).UnixMilli()), true
	default:
		oh, om := atoi(tz[1:3]), atoi(tz[4:6])
		if oh > 23 || om > 59 {
			return 0, false
		}
		off := (oh*60 + om) * 60
		if tz[0] == '-' {
			off = -off
		}
		return float64(time.Date(y, time.Month(mo), d, hh, mm, ss, ms*1e6, time.FixedZone("", off)).UnixMilli()), true
	}
}

// baseEmotion is readBaseEmotion().
func baseEmotion(home string, now time.Time) (*jsonx.Object, error) {
	fallback := func() *jsonx.Object {
		o := jsonx.NewObject()
		o.Set("mood", nil)
		o.Set("energy", 7.0)
		o.Set("valence", 7.0)
		o.Set("updated", nil)
		return o
	}
	text, ok, err := readText(filepath.Join(home, ".config", "alma", "emotions", "base.md"))
	if err != nil {
		return nil, err
	}
	if !ok || !strings.HasPrefix(text, "---\n") {
		return fallback(), nil
	}
	rest := text[4:]
	end := strings.Index(rest, "\n---")
	if end < 0 {
		return fallback(), nil
	}
	meta := map[string]string{}
	for _, line := range strings.Split(rest[:end], "\n") {
		if i := strings.IndexByte(line, ':'); i > 0 {
			k := jsonx.TrimJS(line[:i])
			if k == "__proto__" {
				continue // assigning a string to __proto__ is ignored
			}
			meta[k] = jsonx.TrimJS(line[i+1:])
		}
	}
	updated := meta["updated"]
	if updated != "" {
		t, ok := parseISO(updated, now.Location())
		if !ok {
			return nil, errDefer
		}
		age := float64(now.UnixMilli()) - t
		if !(age >= 0) || age > 6*hourMs {
			return fallback(), nil
		}
	}
	number := func(k string) float64 {
		v, ok := meta[k]
		if !ok {
			return 7
		}
		n := jsonx.StringToNumber(v)
		if math.IsNaN(n) || n == 0 {
			return 0
		}
		return n
	}
	o := jsonx.NewObject()
	if m := meta["mood"]; m != "" {
		o.Set("mood", m)
	} else {
		o.Set("mood", nil)
	}
	o.Set("energy", number("energy"))
	o.Set("valence", number("valence"))
	if updated != "" {
		o.Set("updated", updated)
	} else {
		o.Set("updated", nil)
	}
	return o, nil
}

func (s *Service) vitals(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	emo, fat, ok := s.homes()
	if !ok {
		return errDefer
	}
	now := s.now()
	f, err := fatigueStatus(fat, now)
	if err != nil {
		return err
	}
	base, err := baseEmotion(emo, now)
	if err != nil {
		return err
	}
	o := jsonx.NewObject()
	o.Set("fatigue", f.value)
	o.Set("level", f.level)
	o.Set("isNight", f.isNight)
	for _, k := range base.Keys() {
		o.Set(k, base.Val(k))
	}
	httpx.JSON(w, r, http.StatusOK, o)
	return nil
}

// Fatigue is getFatigueStatus()'s fatigue and level for a turn's prompt;
// errDefer where getVitals would defer (the auto-wake write included).
// home is fatigueService's (Homes' fat).
func Fatigue(home string, now time.Time) (float64, string, error) {
	if home == "" {
		return 0, "", errDefer
	}
	f, err := fatigueStatus(home, now)
	return f.value, f.level, err
}

// ParseISO is new Date(s).getTime() for the ISO forms; ok false for the rest.
func ParseISO(s string, loc *time.Location) (float64, bool) { return parseISO(s, loc) }
