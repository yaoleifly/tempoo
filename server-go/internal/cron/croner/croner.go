// Package croner is a faithful Go port of the JavaScript library croner
// 10.0.1 (https://github.com/hexagon/croner) as Alma's Node CronService uses
// it: new Cron(pattern, { protect: true, timezone }, fn) followed by
// nextRun(after) calls.
//
// Everything here mirrors croner's dist/croner.js line by line, including
// its quirks: day-of-month and day-of-week are OR-ed unless one is "*"
// (a "?" counts as neither), "?" is a plain wildcard, a year step "*/n" is
// rejected, and next-run search walks wall-clock fields and converts the
// result back to an instant with croner's minitz algorithm (fromTZ), or
// with JavaScript's local Date constructor when no timezone is given.
// A search that recurses past V8's stack limit fails as it does in Node
// ("Maximum call stack size exceeded"); see maxRecurseDepth.
package croner

import (
	"archive/zip"
	"errors"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Cron is a parsed croner job: either a pattern or a one-shot date (croner
// treats a string containing ':' after its first character as an ISO 8601
// date).
type Cron struct {
	pattern *cronPattern
	once    *cronDate
	tz      tzCtx
}

// Parse mirrors `new Cron(pattern, { protect: true, timezone }, fn)`: it
// fails iff that constructor throws, with croner's message. An empty
// timezone means croner's local mode (the process time zone, time.Local).
func Parse(pattern string, timezone string) (*Cron, error) {
	return parseAt(pattern, timezone, time.Local, time.Now())
}

// Next mirrors croner's nextRun(after): the first run strictly after
// `after` (at second granularity), or false when croner returns null (or
// throws).
func (c *Cron) Next(after time.Time) (time.Time, bool) {
	ms, ok, _ := c.next(after.UnixMilli())
	if !ok {
		return time.Time{}, false
	}
	return time.UnixMilli(ms).In(c.tz.loc), true
}

// Pattern returns the pattern as croner stores it (nicknames expanded); empty
// for a one-shot date.
func (c *Cron) Pattern() string {
	if c.pattern == nil {
		return ""
	}
	return c.pattern.pattern
}

// ---------------------------------------------------------------- errors

var errStack = errors.New("Maximum call stack size exceeded")

// maxRecurseDepth is the depth of CronDate.recurse at which Node 22's
// default stack overflows: croner recurses about once per skipped month, so
// a pattern that never matches (e.g. "0 0 31 4,6,9,11 *") throws from the
// constructor. Calibrated with testdata/gen.mjs on Node 22.22 (calib in
// golden.json: overflow at depth >= 6102, none at <= 6094; stable across
// JIT warm-up). V8's real limit depends on frame sizes and the caller's
// stack, so a search within a few frames of it may differ.
const maxRecurseDepth = 6100

// depthLimit is maxRecurseDepth; tests raise it to measure search depth.
var depthLimit = maxRecurseDepth

// ---------------------------------------------------------------- time zones

// tzCtx is croner's `timezone` option: a named zone (Intl semantics) or,
// when local, JavaScript's local time (no timezone option).
type tzCtx struct {
	loc   *time.Location
	local bool
	name  string
}

func invalidTZMessage(name string) string {
	return "toTZ: Invalid timezone '" + name + "' or date. Please provide a valid IANA timezone (e.g., 'America/New_York', 'Europe/Stockholm'). Original error: Invalid time zone specified: " + name
}

func cronDateTZMessage(name, inner string) string {
	return "CronDate: Failed to convert date to timezone '" + name + "'. This may happen with invalid timezone names or dates. Original error: " + inner
}

var offsetTZRe = lazyre.New(`^([+-])([01]\d|2[0-3])(?::?([0-5]\d))?$`)

// resolveTZ accepts the names V8's Intl.DateTimeFormat accepts: IANA names
// and links, case-insensitively, and UTC offsets (+05:30, +0530, +05).
func resolveTZ(name string) (*time.Location, bool) {
	if m := offsetTZRe.FindStringSubmatch(name); m != nil {
		h, _ := strconv.Atoi(m[2])
		mi := 0
		if m[3] != "" {
			mi, _ = strconv.Atoi(m[3])
		}
		off := h*3600 + mi*60
		if m[1] == "-" {
			off = -off
		}
		return time.FixedZone(name, off), true
	}
	if !plausibleZoneName(name) {
		return nil, false
	}
	if loc, err := time.LoadLocation(name); err == nil {
		return loc, true
	}
	if canon, ok := zoneIndex()[strings.ToLower(name)]; ok {
		if loc, err := time.LoadLocation(canon); err == nil {
			return loc, true
		}
	}
	return nil, false
}

func plausibleZoneName(name string) bool {
	if name == "" || strings.EqualFold(name, "local") || strings.Contains(name, "..") ||
		strings.HasPrefix(name, "/") || strings.HasSuffix(name, "/") {
		return false
	}
	l := strings.ToLower(name)
	switch l {
	case "posixrules", "localtime", "factory":
		return false
	}
	if strings.HasPrefix(l, "posix/") || strings.HasPrefix(l, "right/") || strings.Contains(l, ".") {
		return false
	}
	return true
}

var (
	zoneIdxOnce sync.Once
	zoneIdx     map[string]string
)

// zoneIndex maps lower-cased zone names to their spelling in the system
// zoneinfo tree, for Intl's case-insensitive lookup on case-sensitive file
// systems.
func zoneIndex() map[string]string {
	zoneIdxOnce.Do(func() {
		zoneIdx = map[string]string{}
		roots := []string{"/usr/share/zoneinfo/", "/usr/share/lib/zoneinfo/", "/usr/lib/locale/TZ/", "/etc/zoneinfo/"}
		// time.LoadLocation also reads a zip: $ZONEINFO may name one, and
		// GOROOT's zoneinfo.zip is where Windows (no zoneinfo tree) finds
		// its zones.
		zips := []string{filepath.Join(runtime.GOROOT(), "lib", "time", "zoneinfo.zip")}
		if z := os.Getenv("ZONEINFO"); z != "" {
			roots = append([]string{z + "/"}, roots...)
			zips = append([]string{z}, zips...)
		}
		for _, z := range zips {
			if zr, err := zip.OpenReader(z); err == nil {
				for _, f := range zr.File {
					if _, ok := zoneIdx[strings.ToLower(f.Name)]; !ok && !strings.HasSuffix(f.Name, "/") {
						zoneIdx[strings.ToLower(f.Name)] = f.Name
					}
				}
				zr.Close()
			}
		}
		for _, root := range roots {
			_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
				if err != nil || d.IsDir() {
					return nil
				}
				rel, err := filepath.Rel(root, p)
				if err != nil {
					return nil
				}
				rel = filepath.ToSlash(rel)
				if _, ok := zoneIdx[strings.ToLower(rel)]; !ok {
					zoneIdx[strings.ToLower(rel)] = rel
				}
				return nil
			})
		}
	})
	return zoneIdx
}

// parts is minitz's { y, m (1-12), d, h, i, s } wall time.
type parts struct{ y, m, d, h, i, s int }

// dateUTC is JavaScript's Date.UTC(y, mon0, d, h, mi, s, ms): out-of-range
// fields roll over, and years 0..99 mean 1900..1999.
func dateUTC(y, mon0, d, h, mi, s, ms int) int64 {
	if y >= 0 && y <= 99 {
		y += 1900
	}
	return time.Date(y, time.Month(mon0+1), d, h, mi, s, ms*1e6, time.UTC).UnixMilli()
}

func (p parts) utc() int64 { return dateUTC(p.y, p.m-1, p.d, p.h, p.i, p.s, 0) }

// toTZ is minitz's toTZ: the wall time of instant ms in loc (seconds
// precision, as Intl.DateTimeFormat formats it).
func toTZ(ms int64, loc *time.Location) parts {
	t := time.UnixMilli(ms).In(loc)
	return parts{t.Year(), int(t.Month()), t.Day(), t.Hour(), t.Minute(), t.Second()}
}

// fromTZ is minitz's fromTZ: the instant of wall time w in loc. For a wall
// time that occurs twice it prefers the one an hour earlier when that also
// matches; for one that does not exist it returns the later of its two
// guesses.
func fromTZ(w parts, loc *time.Location, throwOnInvalid bool) (int64, error) {
	t := w.utc()
	r := toTZ(t, loc)
	n := w.utc()
	a := n - r.utc()
	o := t + a
	h := toTZ(o, loc)
	if h == w {
		u := o - 3600000
		if toTZ(u, loc) == w {
			return u, nil
		}
		return o, nil
	}
	l := o + w.utc() - h.utc()
	if toTZ(l, loc) == w {
		return l, nil
	}
	if throwOnInvalid {
		return 0, errors.New("Invalid date passed to fromTZ()")
	}
	if o > l {
		return o, nil
	}
	return l, nil
}

func offsetAt(ms int64, loc *time.Location) int64 {
	_, off := time.UnixMilli(ms).In(loc).Zone()
	return int64(off) * 1000
}

// jsLocal is JavaScript's `new Date(y, mon0, d, h, mi, s, ms)` with loc as
// the process time zone: a repeated wall time maps to its earlier instant, a
// skipped one is read with the offset in force before the transition.
func jsLocal(y, mon0, d, h, mi, s, ms int, loc *time.Location) int64 {
	w := dateUTC(y, mon0, d, h, mi, s, ms)
	offs := []int64{offsetAt(w-86400000, loc), offsetAt(w, loc), offsetAt(w+86400000, loc)}
	best := int64(math.MaxInt64)
	maxOff := int64(math.MinInt64)
	for _, off := range offs {
		if off > maxOff {
			maxOff = off
		}
		c := w - off
		if offsetAt(c, loc) == off && c < best {
			best = c
		}
	}
	if best != math.MaxInt64 {
		return best
	}
	return w - offsetAt(w-maxOff, loc)
}

// ---------------------------------------------------------------- pattern

var nthBits = [5]int{1, 2, 4, 8, 16}

type cronPattern struct {
	pattern         string
	second          []int
	minute          []int
	hour            []int
	day             []int
	month           []int
	dayOfWeek       []int
	year            []int
	nearestWeekdays []int
	lastDayOfMonth  bool
	lastWeekday     bool
	starDOM         bool
	starDOW         bool
	starYear        bool
	useAndLogic     bool
}

type patternError string

func (e patternError) Error() string { return string(e) }

func perr(s string) error { return patternError(s) }

// nthVal is croner's nth argument: the number 63 / 1 or a string from '#'/'L'.
type nthVal struct {
	str   string
	isStr bool
	num   int
}

func numNth(n int) nthVal { return nthVal{num: n} }

func (p *cronPattern) arr(name string) []int {
	switch name {
	case "second":
		return p.second
	case "minute":
		return p.minute
	case "hour":
		return p.hour
	case "day":
		return p.day
	case "month":
		return p.month
	case "dayOfWeek":
		return p.dayOfWeek
	case "year":
		return p.year
	case "nearestWeekdays":
		return p.nearestWeekdays
	}
	return nil
}

// isJSSpace is JavaScript's \s (WhiteSpace + LineTerminator).
func isJSSpace(r rune) bool {
	switch r {
	case '\t', '\n', '\v', '\f', '\r', ' ', 0xa0, 0x1680, 0x2028, 0x2029, 0x202f, 0x205f, 0x3000, 0xfeff:
		return true
	}
	return r >= 0x2000 && r <= 0x200a
}

func jsTrim(s string) string { return strings.TrimFunc(s, isJSSpace) }

func jsLower(s string) string {
	return strings.ToLower(strings.ReplaceAll(s, "İ", "i̇"))
}

// asciiUpper is toUpperCase for the cases croner compares (ASCII letters).
func asciiUpper(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'a' && c <= 'z' {
			b[i] = c - 32
		}
	}
	return string(b)
}

// replaceCI replaces every ASCII-case-insensitive occurrence of old (ASCII).
func replaceCI(s, old, repl string) string {
	if len(old) == 0 {
		return s
	}
	var b strings.Builder
	ls, lo := strings.ToLower(s), strings.ToLower(old)
	// ToLower on non-ASCII may change byte lengths; fall back to byte scan.
	if len(ls) != len(s) {
		ls = asciiLower(s)
	}
	i := 0
	for {
		j := strings.Index(ls[i:], lo)
		if j < 0 {
			b.WriteString(s[i:])
			return b.String()
		}
		b.WriteString(s[i : i+j])
		b.WriteString(repl)
		i += j + len(old)
	}
}

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if c >= 'A' && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func newPattern(src string) (*cronPattern, error) {
	p := &cronPattern{
		pattern:         src,
		second:          make([]int, 60),
		minute:          make([]int, 60),
		hour:            make([]int, 24),
		day:             make([]int, 31),
		month:           make([]int, 12),
		dayOfWeek:       make([]int, 7),
		year:            make([]int, 10000),
		nearestWeekdays: make([]int, 31),
	}
	return p, p.parse()
}

func handleNicknames(s string) (string, error) {
	t := jsLower(jsTrim(s))
	switch t {
	case "@yearly", "@annually":
		return "0 0 1 1 *", nil
	case "@monthly":
		return "0 0 1 * *", nil
	case "@weekly":
		return "0 0 * * 0", nil
	case "@daily", "@midnight":
		return "0 0 * * *", nil
	case "@hourly":
		return "0 * * * *", nil
	case "@reboot":
		return "", perr("CronPattern: @reboot is not supported in this environment. This is an event-based trigger that requires system startup detection.")
	}
	return s, nil
}

func (p *cronPattern) parse() error {
	if strings.Contains(p.pattern, "@") {
		s, err := handleNicknames(p.pattern)
		if err != nil {
			return err
		}
		p.pattern = jsTrim(s)
	}
	e := strings.FieldsFunc(p.pattern, isJSSpace)
	if len(e) == 0 {
		e = []string{""}
	}
	if len(e) < 5 || len(e) > 7 {
		return perr("CronPattern: invalid configuration format ('" + p.pattern + "'), exactly five, six, or seven space separated parts are required.")
	}
	if len(e) == 5 {
		e = append([]string{"0"}, e...)
	}
	if len(e) == 6 {
		e = append(e, "*")
	}
	if asciiUpper(e[3]) == "LW" {
		p.lastWeekday = true
		e[3] = ""
	} else if strings.Contains(asciiUpper(e[3]), "L") {
		e[3] = strings.NewReplacer("L", "", "l", "").Replace(e[3])
		p.lastDayOfMonth = true
	}
	if e[3] == "*" {
		p.starDOM = true
	}
	if e[6] == "*" {
		p.starYear = true
	}
	if len(e[4]) >= 3 {
		e[4] = replaceAlphaMonths(e[4])
	}
	if len(e[5]) >= 3 {
		e[5] = replaceAlphaDays(e[5])
	}
	if strings.HasPrefix(e[5], "+") {
		p.useAndLogic = true
		e[5] = e[5][1:]
		if e[5] == "" {
			return perr("CronPattern: Day-of-week field cannot be empty after '+' modifier.")
		}
	}
	if e[5] == "*" {
		p.starDOW = true
	}
	if strings.Contains(p.pattern, "?") {
		for i := range e {
			e[i] = strings.ReplaceAll(e[i], "?", "*")
		}
	}
	if err := throwAtIllegalCharacters(e); err != nil {
		return err
	}
	steps := []struct {
		name string
		val  string
		off  int
		n    int
	}{
		{"second", e[0], 0, 1}, {"minute", e[1], 0, 1}, {"hour", e[2], 0, 1}, {"day", e[3], -1, 1},
		{"month", e[4], -1, 1}, {"dayOfWeek", e[5], 0, 63}, {"year", e[6], 0, 1},
	}
	for _, s := range steps {
		if err := p.partToArray(s.name, s.val, s.off, numNth(s.n)); err != nil {
			return err
		}
	}
	return nil
}

func replaceAlphaDays(s string) string {
	s = replaceCI(s, "-sun", "-7")
	for i, d := range []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"} {
		s = replaceCI(s, d, strconv.Itoa(i))
	}
	return s
}

func replaceAlphaMonths(s string) string {
	for i, m := range []string{"jan", "feb", "mar", "apr", "may", "jun", "jul", "aug", "sep", "oct", "nov", "dec"} {
		s = replaceCI(s, m, strconv.Itoa(i+1))
	}
	return s
}

func throwAtIllegalCharacters(e []string) error {
	for t, s := range e {
		for _, r := range s {
			ok := r == '/' || r == '*' || (r >= '0' && r <= '9') || r == ',' || r == '-'
			if t == 3 && (r == 'W' || r == 'w' || r == 'L' || r == 'l') {
				ok = true
			}
			if t == 5 && (r == '#' || r == 'L' || r == 'l') {
				ok = true
			}
			if !ok {
				return perr("CronPattern: configuration entry " + strconv.Itoa(t) + " (" + s + ") contains illegal characters.")
			}
		}
	}
	return nil
}

func (p *cronPattern) partToArray(name, t string, off int, n nthVal) error {
	isLDOM := name == "day" && p.lastDayOfMonth
	isLW := name == "day" && p.lastWeekday
	if t == "" && !isLDOM && !isLW {
		return perr("CronPattern: configuration entry " + name + " (" + t + ") is empty, check for trailing spaces.")
	}
	if t == "*" {
		a := p.arr(name)
		for i := range a {
			a[i] = n.num
		}
		return nil
	}
	h := strings.Split(t, ",")
	if len(h) > 1 {
		for _, s := range h {
			if err := p.partToArray(name, s, off, n); err != nil {
				return err
			}
		}
		return nil
	}
	hasDash, hasSlash := strings.Contains(t, "-"), strings.Contains(t, "/")
	switch {
	case hasDash && hasSlash:
		return p.handleRangeWithStepping(t, name, off, n)
	case hasDash:
		return p.handleRange(t, name, off, n)
	case hasSlash:
		return p.handleStepping(t, name, off, n)
	case t != "":
		return p.handleNumber(t, name, off, n)
	}
	return nil
}

// jsParseInt is parseInt(s, 10); NaN when there are no leading digits.
func jsParseInt(s string) float64 {
	s = strings.TrimLeftFunc(s, isJSSpace)
	sign := ""
	if s != "" && (s[0] == '+' || s[0] == '-') {
		if s[0] == '-' {
			sign = "-"
		}
		s = s[1:]
	}
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	if i == 0 {
		return math.NaN()
	}
	f, _ := strconv.ParseFloat(sign+s[:i], 64)
	return f
}

// jsNumber is Number(s) for the characters a cron field can hold.
func jsNumber(s string) float64 {
	t := strings.TrimFunc(s, isJSSpace)
	if t == "" {
		return 0
	}
	body := t
	if body[0] == '+' || body[0] == '-' {
		body = body[1:]
	}
	if body == "" {
		return math.NaN()
	}
	for _, c := range body {
		if c < '0' || c > '9' {
			return math.NaN()
		}
	}
	f, _ := strconv.ParseFloat(t, 64)
	return f
}

// jsNumStr is String(number).
func jsNumStr(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	a := math.Abs(f)
	if a >= 1e21 || a < 1e-6 {
		s := strconv.FormatFloat(f, 'e', -1, 64)
		mant, exp, _ := strings.Cut(s, "e")
		if exp[0] == '+' || exp[0] == '-' {
			sign := exp[:1]
			exp = strings.TrimLeft(exp[1:], "0")
			if exp == "" {
				exp = "0"
			}
			return mant + "e" + sign + exp
		}
		return s
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}

func (p *cronPattern) extractNth(e, name string) (string, nthVal, bool, error) {
	if strings.Contains(e, "#") {
		if name != "dayOfWeek" {
			return "", nthVal{}, false, perr("CronPattern: nth (#) only allowed in day-of-week field")
		}
		parts := strings.Split(e, "#")
		return parts[0], nthVal{str: parts[1], isStr: true}, true, nil
	}
	if strings.HasSuffix(asciiUpper(e), "L") {
		if name != "dayOfWeek" {
			return "", nthVal{}, false, perr("CronPattern: L modifier only allowed in day-of-week field (use L alone for day-of-month)")
		}
		return e[:len(e)-1], nthVal{str: "L", isStr: true}, true, nil
	}
	return e, nthVal{}, false, nil
}

// pick is `i[1] || n`: an empty nth string is falsy.
func pick(nth nthVal, has bool, n nthVal) nthVal {
	if has && nth.str != "" {
		return nth
	}
	return n
}

func (p *cronPattern) handleNumber(e, name string, off int, n nthVal) error {
	base, nth, has, err := p.extractNth(e, name)
	if err != nil {
		return err
	}
	w := strings.Contains(asciiUpper(e), "W")
	if name != "day" && w {
		return perr("CronPattern: Nearest weekday modifier (W) only allowed in day-of-month.")
	}
	if w {
		name = "nearestWeekdays"
	}
	o := jsParseInt(base) + float64(off)
	if math.IsNaN(o) {
		return perr("CronPattern: " + name + " is not a number: '" + e + "'")
	}
	return p.setPart(name, o, pick(nth, has, n))
}

func (p *cronPattern) setPart(name string, t float64, r nthVal) error {
	if name == "dayOfWeek" {
		if t == 7 {
			t = 0
		}
		if t < 0 || t > 6 {
			return perr("CronPattern: Invalid value for dayOfWeek: " + jsNumStr(t))
		}
		return p.setNthWeekdayOfMonth(int(t), r)
	}
	bad := false
	switch name {
	case "second", "minute":
		bad = t < 0 || t >= 60
	case "hour":
		bad = t < 0 || t >= 24
	case "day", "nearestWeekdays":
		bad = t < 0 || t >= 31
	case "month":
		bad = t < 0 || t >= 12
	case "year":
		if t < 1 || t >= 10000 {
			return perr("CronPattern: Invalid value for year: " + jsNumStr(t) + " (supported range: 1-9999)")
		}
	}
	if bad {
		return perr("CronPattern: Invalid value for " + name + ": " + jsNumStr(t))
	}
	p.arr(name)[int(t)] = r.num
	return nil
}

func (p *cronPattern) validateRange(from, to float64, step *float64, name, e string) error {
	if from > to {
		return perr("CronPattern: From value is larger than to value: '" + e + "'")
	}
	if step != nil {
		if *step == 0 {
			return perr("CronPattern: Syntax error, illegal stepping: 0")
		}
		if l := len(p.arr(name)); *step > float64(l) {
			return perr("CronPattern: Syntax error, steps cannot be greater than maximum value of part (" + strconv.Itoa(l) + ")")
		}
	}
	return nil
}

var rangeStepRe = lazyre.New(`^(\d+)-(\d+)/(\d+)$`)

func (p *cronPattern) handleRangeWithStepping(e, name string, off int, n nthVal) error {
	if strings.Contains(asciiUpper(e), "W") {
		return perr("CronPattern: Syntax error, W is not allowed in ranges with stepping.")
	}
	base, nth, has, err := p.extractNth(e, name)
	if err != nil {
		return err
	}
	m := rangeStepRe.FindStringSubmatch(base)
	if m == nil {
		return perr("CronPattern: Syntax error, illegal range with stepping: '" + e + "'")
	}
	y := jsParseInt(m[1]) + float64(off)
	u := jsParseInt(m[2]) + float64(off)
	d := jsParseInt(m[3])
	if err := p.validateRange(y, u, &d, name, e); err != nil {
		return err
	}
	v := pick(nth, has, n)
	for c := y; c <= u; c += d {
		if err := p.setPart(name, c, v); err != nil {
			return err
		}
	}
	return nil
}

func (p *cronPattern) handleRange(e, name string, off int, n nthVal) error {
	if strings.Contains(asciiUpper(e), "W") {
		return perr("CronPattern: Syntax error, W is not allowed in a range.")
	}
	base, nth, has, err := p.extractNth(e, name)
	if err != nil {
		return err
	}
	a := strings.Split(base, "-")
	if len(a) != 2 {
		return perr("CronPattern: Syntax error, illegal range: '" + e + "'")
	}
	o := jsParseInt(a[0]) + float64(off)
	h := jsParseInt(a[1]) + float64(off)
	if math.IsNaN(o) {
		return perr("CronPattern: Syntax error, illegal lower range (NaN)")
	}
	if math.IsNaN(h) {
		return perr("CronPattern: Syntax error, illegal upper range (NaN)")
	}
	if err := p.validateRange(o, h, nil, name, e); err != nil {
		return err
	}
	v := pick(nth, has, n)
	for l := o; l <= h; l++ {
		if err := p.setPart(name, l, v); err != nil {
			return err
		}
	}
	return nil
}

func (p *cronPattern) handleStepping(e, name string, off int, n nthVal) error {
	if strings.Contains(asciiUpper(e), "W") {
		return perr("CronPattern: Syntax error, W is not allowed in parts with stepping.")
	}
	base, nth, has, err := p.extractNth(e, name)
	if err != nil {
		return err
	}
	a := strings.Split(base, "/")
	if len(a) != 2 {
		return perr("CronPattern: Syntax error, illegal stepping: '" + e + "'")
	}
	// sloppyRanges is false (croner's default).
	if a[0] == "" {
		return perr("CronPattern: Syntax error, stepping with missing prefix ('" + e + "') is not allowed. Use wildcard (*/step) or range (min-max/step) instead.")
	}
	if a[0] != "*" {
		return perr("CronPattern: Syntax error, stepping with numeric prefix ('" + e + "') is not allowed. Use wildcard (*/step) or range (min-max/step) instead.")
	}
	h := jsParseInt(a[1])
	if math.IsNaN(h) {
		return perr("CronPattern: Syntax error, illegal stepping: (NaN)")
	}
	l := len(p.arr(name))
	if err := p.validateRange(0, float64(l-1), &h, name, e); err != nil {
		return err
	}
	v := pick(nth, has, n)
	for i := 0.0; i < float64(l); i += h {
		if err := p.setPart(name, i, v); err != nil {
			return err
		}
	}
	return nil
}

func (p *cronPattern) setNthWeekdayOfMonth(e int, t nthVal) error {
	if t.isStr && asciiUpper(t.str) == "L" {
		p.dayOfWeek[e] |= 32
		return nil
	}
	if !t.isStr && t.num == 63 {
		p.dayOfWeek[e] = 63
		return nil
	}
	v := float64(t.num)
	if t.isStr {
		v = jsNumber(t.str)
	}
	if v < 6 && v > 0 {
		p.dayOfWeek[e] |= nthBits[int(v)-1]
		return nil
	}
	val, typ := jsNumStr(v), "number"
	if t.isStr {
		val, typ = t.str, "string"
	}
	return perr("CronPattern: nth weekday out of range, should be 1-5 or L. Value: " + val + ", Type: " + typ)
}

// ---------------------------------------------------------------- CronDate

var daysInMonth = [12]int{31, 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31}

const (
	fYear = iota
	fMonth
	fDay
	fHour
	fMinute
	fSecond
)

// level is one row of croner's f table: [target, parent, offset].
type level struct {
	target, parent int
	name           string
	off            int
}

var levels = [5]level{
	{fMonth, fYear, "month", 0},
	{fDay, fMonth, "day", -1},
	{fHour, fDay, "hour", 0},
	{fMinute, fHour, "minute", 0},
	{fSecond, fMinute, "second", 0},
}

type cronDate struct {
	v        [6]int // year, month (0-11), day, hour, minute, second
	ms       int
	tz       tzCtx
	maxDepth int // deepest recurse call of the last search
}

func newCronDate(ms int64, tz tzCtx) *cronDate {
	p := toTZ(ms, tz.loc)
	return &cronDate{
		v:  [6]int{p.y, p.m - 1, p.d, p.h, p.i, p.s},
		ms: int(((ms % 1000) + 1000) % 1000),
		tz: tz,
	}
}

func utcWeekday(y, mon0, d int) int {
	return int(time.UnixMilli(dateUTC(y, mon0, d, 0, 0, 0, 0)).UTC().Weekday())
}

const undefinedDay = math.MinInt32

func lastDayOfMonth(y, m int) int {
	if m != 1 {
		if m < 0 || m > 11 {
			return undefinedDay
		}
		return daysInMonth[m]
	}
	return time.UnixMilli(dateUTC(y, m+1, 0, 0, 0, 0, 0)).UTC().Day()
}

func lastWeekday(y, m int) int {
	r := lastDayOfMonth(y, m)
	if r == undefinedDay {
		return undefinedDay
	}
	switch utcWeekday(y, m, r) {
	case 0:
		return r - 2
	case 6:
		return r - 1
	}
	return r
}

func nearestWeekday(y, m, r int) int {
	n := lastDayOfMonth(y, m)
	if n != undefinedDay && r > n {
		return -1
	}
	switch utcWeekday(y, m, r) {
	case 0:
		if r == n {
			return r - 2
		}
		return r + 1
	case 6:
		if r == 1 {
			return r + 2
		}
		return r - 1
	}
	return r
}

func isNthWeekdayOfMonth(y, m, r, n int) bool {
	a := utcWeekday(y, m, r)
	o := 0
	for h := 1; h <= r; h++ {
		if utcWeekday(y, m, h) == a {
			o++
		}
	}
	if n&63 != 0 && o >= 1 && o <= 5 && nthBits[o-1]&n != 0 {
		return true
	}
	if n&32 != 0 {
		last := lastDayOfMonth(y, m)
		for l := r + 1; l <= last; l++ {
			if utcWeekday(y, m, l) == a {
				return false
			}
		}
		return true
	}
	return false
}

// apply normalises out-of-range fields like croner (note: Feb 29 always
// counts as out of range, and hours are only checked against 59).
func (d *cronDate) apply() bool {
	y, mo, dd, h, mi, s := d.v[0], d.v[1], d.v[2], d.v[3], d.v[4], d.v[5]
	if mo > 11 || mo < 0 || dd > daysInMonth[mo] || dd < 1 || h > 59 || mi > 59 || s > 59 || h < 0 || mi < 0 || s < 0 {
		t := time.UnixMilli(dateUTC(y, mo, dd, h, mi, s, d.ms)).UTC()
		d.ms = t.Nanosecond() / 1e6
		d.v = [6]int{t.Year(), int(t.Month()) - 1, t.Day(), t.Hour(), t.Minute(), t.Second()}
		return true
	}
	return false
}

func (d *cronDate) findNext(p *cronPattern, lv level) int {
	arr := p.arr(lv.name)
	a := d.v[lv.target]
	isDay := lv.target == fDay
	o := 0
	if p.lastDayOfMonth {
		o = lastDayOfMonth(d.v[0], d.v[1])
	}
	h := 0
	if !p.starDOW && isDay {
		h = utcWeekday(d.v[0], d.v[1], 1)
	}
	n := lv.off
	for u := d.v[lv.target] + n; u < len(arr); u++ {
		dd := 0
		if u >= 0 {
			dd = arr[u]
		}
		if isDay {
			if dd == 0 {
				for c := 0; c < len(p.nearestWeekdays); c++ {
					if p.nearestWeekdays[c] != 0 {
						m := nearestWeekday(d.v[0], d.v[1], c-n)
						if m == -1 {
							continue
						}
						if m == u-n {
							dd = 1
							break
						}
					}
				}
			}
			if p.lastWeekday && u-n == lastWeekday(d.v[0], d.v[1]) {
				dd = 1
			}
			if p.lastDayOfMonth && u-n == o {
				dd = 1
			}
			if !p.starDOW {
				c := p.dayOfWeek[((h+(u-n-1))%7+7)%7]
				if c != 0 && c&63 != 0 {
					if isNthWeekdayOfMonth(d.v[0], d.v[1], u-n, c) {
						c = 1
					} else {
						c = 0
					}
				}
				switch {
				case p.useAndLogic:
					dd = and(dd, c)
				case !p.starDOM: // domAndDow is false (croner's default, legacyMode)
					dd = or(dd, c)
				default:
					dd = and(dd, c)
				}
			}
		}
		if dd != 0 {
			d.v[lv.target] = u - n
			if a != d.v[lv.target] {
				return 2
			}
			return 1
		}
	}
	return 3
}

func and(a, b int) int {
	if a != 0 && b != 0 {
		return 1
	}
	return 0
}

func or(a, b int) int {
	if a != 0 || b != 0 {
		return 1
	}
	return 0
}

func (d *cronDate) recurse(p *cronPattern, r, depth int) (*cronDate, error) {
	if depth > d.maxDepth {
		d.maxDepth = depth
	}
	if depth >= depthLimit {
		return nil, errStack
	}
	if r == 0 && !p.starYear {
		y := d.v[0]
		if y >= 0 && y < len(p.year) && p.year[y] == 0 {
			i := -1
			for a := y + 1; a < len(p.year) && a < 10000; a++ {
				if p.year[a] == 1 {
					i = a
					break
				}
			}
			if i == -1 {
				return nil, nil
			}
			d.v = [6]int{i, 0, 1, 0, 0, 0}
			d.ms = 0
		}
		if d.v[0] >= 10000 {
			return nil, nil
		}
	}
	n := d.findNext(p, levels[r])
	if n > 1 {
		for i := r + 1; i < len(levels); i++ {
			d.v[levels[i].target] = -levels[i].off
		}
		if n == 3 {
			d.v[levels[r].parent]++
			d.v[levels[r].target] = -levels[r].off
			d.apply()
			if r == 0 && !p.starYear {
				for d.v[0] >= 0 && d.v[0] < len(p.year) && p.year[d.v[0]] == 0 && d.v[0] < 10000 {
					d.v[0]++
				}
				if d.v[0] >= 10000 || d.v[0] >= len(p.year) {
					return nil, nil
				}
			}
			return d.recurse(p, 0, depth+1)
		} else if d.apply() {
			return d.recurse(p, r-1, depth+1)
		}
	}
	r++
	if r >= len(levels) {
		return d, nil
	}
	if p.starYear {
		if d.v[0] >= 3000 {
			return nil, nil
		}
	} else if d.v[0] >= 10000 {
		return nil, nil
	}
	return d.recurse(p, r, depth+1)
}

// getTime is CronDate.getTime(): the instant of the wall time.
func (d *cronDate) getTime() int64 {
	if d.tz.local {
		return jsLocal(d.v[0], d.v[1], d.v[2], d.v[3], d.v[4], d.v[5], d.ms, d.tz.loc)
	}
	ms, _ := fromTZ(parts{d.v[0], d.v[1] + 1, d.v[2], d.v[3], d.v[4], d.v[5]}, d.tz.loc, false)
	return ms
}

// ---------------------------------------------------------------- Cron

func (c *Cron) next(afterMs int64) (int64, bool, error) {
	if c.once != nil {
		e := newCronDate(afterMs, c.tz)
		if c.once.getTime() <= e.getTime() {
			return 0, false, nil
		}
		return c.once.getTime(), true, nil
	}
	d := newCronDate(afterMs, c.tz)
	d.v[fSecond]++
	d.ms = 0
	d.apply()
	res, err := d.recurse(c.pattern, 0, 0)
	if err != nil || res == nil {
		return 0, false, err
	}
	return res.getTime(), true, nil
}

// isoRe is the subset of V8's Date.parse accepted here: ISO 8601 date-time
// (T, t or space separator, optional seconds and fraction) with an optional
// Z/z or ±HH:MM/±HHMM offset.
var isoRe = lazyre.New(`^([+-]\d{6}|\d{4})-(\d{2})-(\d{2})[Tt ](\d{2}):(\d{2})(?::(\d{2})(?:\.(\d+))?)?(Z|z|[+-]\d{2}:?\d{2})?$`)

// jsDateParse is Date.parse for date-time strings; ok=false is NaN.
func jsDateParse(s string, sys *time.Location) (int64, bool) {
	m := isoRe.FindStringSubmatch(s)
	if m == nil {
		return 0, false
	}
	atoi := func(x string) int { v, _ := strconv.Atoi(x); return v }
	y := atoi(strings.TrimPrefix(m[1], "+"))
	mo, d, h, mi, sec := atoi(m[2]), atoi(m[3]), atoi(m[4]), atoi(m[5]), 0
	if m[6] != "" {
		sec = atoi(m[6])
	}
	ms := 0
	if m[7] != "" {
		f := (m[7] + "00")[:3]
		ms = atoi(f)
	}
	if mo < 1 || mo > 12 || d < 1 || d > 31 || h > 24 || mi > 59 || sec > 59 {
		return 0, false
	}
	if h == 24 && (mi != 0 || sec != 0 || ms != 0) {
		return 0, false
	}
	if m[8] == "" {
		return jsLocal(y, mo-1, d, h, mi, sec, ms, sys), true
	}
	w := dateUTC(y, mo-1, d, h, mi, sec, ms)
	if m[8] == "Z" || m[8] == "z" {
		return w, true
	}
	off := strings.ReplaceAll(m[8][1:], ":", "")
	oh, om := atoi(off[:2]), atoi(off[2:])
	if oh > 23 || om > 59 {
		return 0, false
	}
	delta := int64(oh*3600+om*60) * 1000
	if m[8][0] == '+' {
		return w - delta, true
	}
	return w + delta, true
}

func floorDiv(a, b int64) int64 {
	q := a / b
	if (a%b != 0) && ((a < 0) != (b < 0)) {
		q--
	}
	return q
}

// parseOnce is `new CronDate(isoString, timezone)` (fromString → minitz's
// fromTZISO → fromDate).
func parseOnce(s string, tz tzCtx, tzOK bool, sys *time.Location) (*cronDate, error) {
	t, ok := jsDateParse(s, sys)
	if !ok {
		return nil, errors.New("Invalid ISO8601 passed to timezone parser.")
	}
	rest := ""
	if u := utf16Index(s, 9); u >= 0 {
		rest = s[u:]
	}
	var instant int64
	if strings.ContainsAny(rest, "Z+-") {
		p := toTZ(floorDiv(t, 1000)*1000, time.UTC)
		instant, _ = fromTZ(p, time.UTC, false)
	} else {
		if !tzOK {
			return nil, errors.New(invalidTZMessage(tz.name))
		}
		loc := tz.loc
		p := toTZ(t, sys)
		instant, _ = fromTZ(p, loc, false)
	}
	if !tzOK {
		return nil, errors.New(cronDateTZMessage(tz.name, invalidTZMessage(tz.name)))
	}
	return newCronDate(instant, tz), nil
}

// utf16Index returns the byte offset of UTF-16 index i in s, or -1 past end.
func utf16Index(s string, i int) int {
	n := 0
	for b, r := range s {
		if n >= i {
			return b
		}
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	if n >= i {
		return len(s)
	}
	return -1
}

func parseAt(pattern, timezone string, sys *time.Location, now time.Time) (*Cron, error) {
	tz := tzCtx{loc: sys, local: true}
	tzOK := true
	if timezone != "" {
		loc, ok := resolveTZ(timezone)
		tz = tzCtx{loc: loc, name: timezone}
		tzOK = ok
		if !ok {
			tz.loc = time.UTC
		}
	}
	c := &Cron{tz: tz}
	if pattern != "" && strings.Index(pattern, ":") > 0 {
		d, err := parseOnce(pattern, tz, tzOK, sys)
		if err != nil {
			return nil, err
		}
		c.once = d
	} else {
		p, err := newPattern(pattern)
		if err != nil {
			return nil, err
		}
		c.pattern = p
	}
	// schedule(): msToNext() builds a CronDate for now in the zone, then
	// searches for the next run.
	if !tzOK {
		return nil, errors.New(cronDateTZMessage(timezone, invalidTZMessage(timezone)))
	}
	if _, _, err := c.next(now.UnixMilli()); err != nil {
		return nil, err
	}
	return c, nil
}
