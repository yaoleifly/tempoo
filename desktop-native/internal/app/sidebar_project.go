package app

import (
	"bytes"
	"encoding/json"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Project mode is ProjectSidebar: threads grouped by their root project,
// a pinned section of three slots over it.

const (
	sbUncat        = "__uncategorized__"
	sbRecentLimit  = 5 // PROJECT_RECENT_THREAD_LIMIT, ui.projectRecentLimit's default
	sbProjStrip    = 29.75
	sbProjCountW   = 39.25 // the trailing slot: the two hover buttons
	sbProjBarRoom  = 8.125 // sbBarGutter: the list column's px, where the start bar runs
	sbProjChevDur  = 250 * time.Millisecond
	sbPinChevDur   = 200 * time.Millisecond
	sbProjTitleFs  = 12.5 // Magpie's .nav-sub
	sbProjSubFs    = 10.5
	sbProjSubLh    = 14.29
	sbProjHeaderFs = 13 // Magpie's side-nav row

	// Magpie's .nav-sub: margin-left 16 with its rule there, under the
	// project's tile, rows 8 in from it. 6 under a project's last row, as
	// Magpie: at 14, then 10, the list read as too airy (Discord: sukkk,
	// 2026-12-02, twice); the header's tile and 600 weight mark the group.
	sbNavSubRuleX = 16
	sbNavSubInset = 24
	sbNavSubGap   = 6
)

var (
	sbIChevronUp  = lucide(`<path d="m18 15-6-6-6 6"/>`)
	sbIPuzzle     = lucide(`<path d="M15.39 4.39a1 1 0 0 0 1.68-.474 2.5 2.5 0 1 1 3.014 3.015 1 1 0 0 0-.474 1.68l1.683 1.682a2.414 2.414 0 0 1 0 3.414L19.61 15.39a1 1 0 0 1-1.68-.474 2.5 2.5 0 1 0-3.014 3.015 1 1 0 0 1 .474 1.68l-1.683 1.682a2.414 2.414 0 0 1-3.414 0L8.61 19.61a1 1 0 0 0-1.68.474 2.5 2.5 0 1 1-3.014-3.015 1 1 0 0 0 .474-1.68l-1.683-1.682a2.414 2.414 0 0 1 0-3.414L4.39 8.61a1 1 0 0 1 1.68.474 2.5 2.5 0 1 0 3.014-3.015 1 1 0 0 1-.474-1.68l1.683-1.682a2.414 2.414 0 0 1 3.414 0z"/>`)
	sbVioletLight = ui.Hex("#857daa") // violet-500
	sbVioletDark  = ui.Hex("#a098c1") // violet-400
	// sbIMerged is MergedThreadBadge's glyph (a 16-unit box).
	sbIMerged = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 16 16" fill="none" stroke="currentColor" stroke-width="1.3"><circle cx="8" cy="3.5" r="1.6"/><circle cx="8" cy="12.5" r="1.6"/><path d="M8 5.1V10.9"/><path d="M12.5 5.1C12.5 7.5 10 8 8 8" stroke-linecap="round"/><circle cx="12.5" cy="3.5" r="1.6"/></svg>`)
)

type sbProjKind uint8

const (
	sbPKHeader sbProjKind = iota
	sbPKRow
	sbPKFold
	sbPKEmpty
	sbPKIdleFold    // ux25_idleproj.go
	sbPKAdd         // the Add Project row at the list's end
	sbPKThreadGroup // sb_groups.go: collapsible thread group header inside a project
	sbPKLgRow       // legion_nest.go: virtual commander, Level-1 agent, or Level-2 herdr session
)

// sbProjItem is one row of the flattened, virtualized list.
type sbProjItem struct {
	key       any
	kind      sbProjKind
	g         int        // the group
	ti        int        // sbPKRow: the index into a.threads
	hidden    int        // sbPKFold: how many the fold hides
	sub       string     // sbPKRow: "Last activity: …"
	tip       string     // sbPKRow: the subtitle's title, the conversation times
	merged    bool       // sbPKRow: a merged worktree's thread
	idx       int        // sbPKRow: its place in the group, for the stagger
	ago       string     // sbPKRow: the short time at the line's end (sbShortAgo)
	last      bool       // the project's last item: .nav-sub's margin under it
	nest      sbNestMark // sbPKRow: under its source, or the source of rows under it (fork_nest.go)
	lgRow     lgFlatRow  // sbPKLgRow: 2-level Legion row
	tg        *sbThreadGroup
	tgCount   int
	tgMembers []int
	inTG      bool
	tgFirst   bool
	tgLast    bool
}

type sbProjItemKey struct {
	kind sbProjKind
	id   string
}

// sbProjGroup is one project: its root workspace and its threads, newest
// first.
type sbProjGroup struct {
	id       string // the workspace id, or sbUncat
	ws       *api.Workspace
	name     string
	glyph    string
	emoji    bool
	remote   bool
	proposal bool
	threads  []int
	shown    []int // sb_filter.go: the chats the filter keeps
	filtered bool
	chats    bool // the built-in Default project, shown as the plain chats (sbProjChats)
}

// sbProjState holds what the project list builds and draws from.
type sbProjState struct {
	groups       []sbProjGroup
	rev          int // collapse / reveal toggles
	projects     int
	total        int
	pinH         float32
	pinMenu      *sbMenuState
	pinMenuLast  sbMenuState
	pinMenuPres  presence
	pluginN      int
	pluginAsked  bool
	statusH      float32         // sb_status.go: the status group's measured height
	statusLast   []sbStatusRow   // and its rows, kept while it glides shut
	statusListed map[string]bool // the chats the group lists: one opened from it stays
	statusFold   sbStatusFold    // its parts folded away
}

// sbParseISOFast parses the common UTC ISO-8601 / SQLite timestamps
// ("2026-12-07T10:06:28.853Z", "2026-12-07T10:06:28Z", "2026-12-07 10:06:28")
// without time.Parse layout interpretation or allocation.
func sbParseISOFast(s string) (time.Time, bool) {
	n := len(s)
	if n < 19 || s[4] != '-' || s[7] != '-' || s[13] != ':' || s[16] != ':' {
		return time.Time{}, false
	}
	sep := s[10]
	if sep != 'T' && sep != ' ' {
		return time.Time{}, false
	}
	d2 := func(i int) (int, bool) {
		a, b := s[i]-'0', s[i+1]-'0'
		if a > 9 || b > 9 {
			return 0, false
		}
		return int(a)*10 + int(b), true
	}
	yHi, ok1 := d2(0)
	yLo, ok2 := d2(2)
	mon, ok3 := d2(5)
	day, ok4 := d2(8)
	hr, ok5 := d2(11)
	mn, ok6 := d2(14)
	sc, ok7 := d2(17)
	if !(ok1 && ok2 && ok3 && ok4 && ok5 && ok6 && ok7) ||
		mon < 1 || mon > 12 || day < 1 || day > 31 || hr > 23 || mn > 59 || sc > 59 {
		return time.Time{}, false
	}
	var ns int
	if sep == ' ' {
		if n != 19 {
			return time.Time{}, false
		}
	} else {
		if n == 20 && s[19] == 'Z' {
			// exact second UTC
		} else if n >= 22 && n <= 30 && s[19] == '.' && s[n-1] == 'Z' {
			mult := 100_000_000
			for i := 20; i < n-1; i++ {
				c := s[i] - '0'
				if c > 9 {
					return time.Time{}, false
				}
				ns += int(c) * mult
				mult /= 10
			}
		} else {
			return time.Time{}, false
		}
	}
	yr := yHi*100 + yLo
	t := time.Date(yr, time.Month(mon), day, hr, mn, sc, ns, time.UTC)
	// Reject invalid calendar dates like 2026-02-30 that time.Date normalizes.
	if int(t.Month()) != mon || t.Day() != day {
		return time.Time{}, false
	}
	return t, true
}

func sbParseTime(s string) time.Time {
	if t, ok := sbParseISOFast(s); ok {
		return t
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t
	}
	if t, err := time.Parse("2006-01-02 15:04:05", s); err == nil {
		return t
	}
	if ms, err := strconv.ParseInt(s, 10, 64); err == nil {
		return time.UnixMilli(ms)
	}
	return time.Time{}
}

// sbFormatDistance is date-fns formatDistance(date, now) without a
// suffix, in the renderer's locale (enUS, zhCN or ja, as
// ProjectSidebar's formatRelativeTime picks).
func sbFormatDistance(from, now time.Time) string {
	return sbmoFormatDistance(from, now) // sidebar_sbmo.go: date-fns 4 to the letter
}

// sbDistLocale is date-fns 4's formatDistanceLocale for the tokens
// formatDistance uses: {one, other}, N standing for {{count}}.
var sbDistLocale = map[string]map[string][2]string{
	"en": {
		"lessThanXMinutes": {"less than a minute", "less than N minutes"},
		"xMinutes":         {"1 minute", "N minutes"},
		"aboutXHours":      {"about 1 hour", "about N hours"},
		"xDays":            {"1 day", "N days"},
		"aboutXMonths":     {"about 1 month", "about N months"},
		"xMonths":          {"1 month", "N months"},
		"aboutXYears":      {"about 1 year", "about N years"},
		"overXYears":       {"over 1 year", "over N years"},
		"almostXYears":     {"almost 1 year", "almost N years"},
	},
	"zh": {
		"lessThanXMinutes": {"不到 1 分钟", "不到 N 分钟"},
		"xMinutes":         {"1 分钟", "N 分钟"},
		"aboutXHours":      {"大约 1 小时", "大约 N 小时"},
		"xDays":            {"1 天", "N 天"},
		"aboutXMonths":     {"大约 1 个月", "大约 N 个月"},
		"xMonths":          {"1 个月", "N 个月"},
		"aboutXYears":      {"大约 1 年", "大约 N 年"},
		"overXYears":       {"超过 1 年", "超过 N 年"},
		"almostXYears":     {"将近 1 年", "将近 N 年"},
	},
	"zh-TW": {
		"lessThanXMinutes": {"不到 1 分鐘", "不到 N 分鐘"},
		"xMinutes":         {"1 分鐘", "N 分鐘"},
		"aboutXHours":      {"大約 1 小時", "大約 N 小時"},
		"xDays":            {"1 天", "N 天"},
		"aboutXMonths":     {"大約 1 個月", "大約 N 個月"},
		"xMonths":          {"1 個月", "N 個月"},
		"aboutXYears":      {"大約 1 年", "大約 N 年"},
		"overXYears":       {"超過 1 年", "超過 N 年"},
		"almostXYears":     {"將近 1 年", "將近 N 年"},
	},
	"ja": {
		"lessThanXMinutes": {"1分未満", "N分未満"},
		"xMinutes":         {"1分", "N分"},
		"aboutXHours":      {"約1時間", "約N時間"},
		"xDays":            {"1日", "N日"},
		"aboutXMonths":     {"約1か月", "約Nか月"},
		"xMonths":          {"1か月", "Nか月"},
		"aboutXYears":      {"約1年", "約N年"},
		"overXYears":       {"1年以上", "N年以上"},
		"almostXYears":     {"1年近く", "N年近く"},
	},
	"ko": {
		"lessThanXMinutes": {"1분 미만", "N분 미만"},
		"xMinutes":         {"1분", "N분"},
		"aboutXHours":      {"약 1시간", "약 N시간"},
		"xDays":            {"1일", "N일"},
		"aboutXMonths":     {"약 1개월", "약 N개월"},
		"xMonths":          {"1개월", "N개월"},
		"aboutXYears":      {"약 1년", "약 N년"},
		"overXYears":       {"1년 이상", "N년 이상"},
		"almostXYears":     {"거의 1년", "거의 N년"},
	},
}

// sbShortAgo is a row's time at its line's end, Magpie's .nav-sub em:
// 5m, 2h, 3d, 4w, 2mo, 1y.
func sbShortAgo(from, now time.Time) string {
	if from.IsZero() {
		return ""
	}
	d := now.Sub(from)
	switch {
	case d < time.Hour:
		return strconv.Itoa(max(1, int(d/time.Minute))) + "m"
	case d < 24*time.Hour:
		return strconv.Itoa(int(d/time.Hour)) + "h"
	case d < 7*24*time.Hour:
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	case d < 30*24*time.Hour:
		return strconv.Itoa(int(d/(7*24*time.Hour))) + "w"
	case d < 365*24*time.Hour:
		return strconv.Itoa(int(d/(30*24*time.Hour))) + "mo"
	}
	return strconv.Itoa(int(d/(365*24*time.Hour))) + "y"
}

func sbDistTok(tok string, n int) string {
	l, ok := sbDistLocale[i18n.Catalog()]
	if !ok {
		l = sbDistLocale["en"]
	}
	f := l[tok]
	if n == 1 {
		return f[0]
	}
	return strings.Replace(f[1], "N", strconv.Itoa(n), 1)
}

// sbWorkspace finds a workspace by id.
func (a *App) sbWorkspace(id string) *api.Workspace {
	for i := range a.sb.workspaces {
		if a.sb.workspaces[i].ID == id {
			return &a.sb.workspaces[i]
		}
	}
	return nil
}

// sbWsArchived is whether a project is archived: the sidebar leaves it
// out, and so does every list of projects to pick from.
func sbWsArchived(ws *api.Workspace) bool {
	return ws != nil && ws.ArchivedAt != nil && *ws.ArchivedAt != ""
}

// sbWsLive is whether project id is one the sidebar lists: Uncategorized,
// or a project that is there and not archived.
func (a *App) sbWsLive(id string) bool {
	if id == sbUncat {
		return true
	}
	ws := a.sbWorkspace(id)
	return ws != nil && !sbWsArchived(ws)
}

// sbWsThreadCount is how many listed threads a project's delete would
// move to Uncategorized (its own and its worktrees').
func (a *App) sbWsThreadCount(id string) int {
	a.sbProjBuild()
	for _, g := range a.sb.proj.groups {
		if g.id == id {
			return len(g.threads)
		}
	}
	return 0
}

// sbProjChats is whether ws is the built-in Default project, still under
// its own name: the folder every chat started without a project goes to,
// not one anybody made. The project list showed it as a folder named
// "Default" beside the real ones, a folder nobody had chosen (Discord:
// WuSix); it now reads as the plain chats, as ChatGPT's and Claude's chats
// outside a project do, with a chat icon, after the projects. Hiding it
// would hide every new chat with it. A name given to it is kept.
func sbProjChats(ws *api.Workspace) bool {
	return ws != nil && ws.IsDefault && ws.RemoteHostID == nil && (ws.Name == "" || ws.Name == "Default")
}

func sbWsName(ws *api.Workspace) string {
	if ws.Name != "" {
		return ws.Name
	}
	return filepath.Base(ws.Path)
}

// sbGlyph is the project tile's text: a picked emoji, else the name's
// first letter.
func sbGlyph(ws *api.Workspace, name string) (string, bool) {
	if ws != nil && ws.Icon != nil && *ws.Icon != "" && !strings.Contains(*ws.Icon, ":") && !strings.Contains(*ws.Icon, "/") {
		return *ws.Icon, true
	}
	r, _ := utf8.DecodeRuneInString(name)
	if r == utf8.RuneError {
		return "?", false
	}
	return string(unicode.ToUpper(r)), false
}

func sbHasProposal(ws *api.Workspace) bool {
	if ws == nil || ws.ProjectCard == nil || *ws.ProjectCard == "" || !strings.Contains(*ws.ProjectCard, "proposal") {
		return false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal([]byte(*ws.ProjectCard), &m) != nil {
		return false
	}
	v, ok := m["proposal"]
	return ok && string(v) != "null" && string(v) != "false" && string(v) != `""`
}

var (
	sbChronologyKey   = []byte(`"chronology"`)
	sbLastUserMsgKey  = []byte(`lastUserMessageAt`)
	sbFirstUserMsgKey = []byte(`firstUserMessageAt`)
	sbCoverageKey     = []byte(`coverage`)
)

type sbChronology struct {
	Chronology struct {
		LastUserMessageAt  string `json:"lastUserMessageAt"`
		FirstUserMessageAt string `json:"firstUserMessageAt"`
		Coverage           string `json:"coverage"`
	} `json:"chronology"`
}

// sbParseChronology extracts top-level "chronology".{lastUserMessageAt,
// firstUserMessageAt,coverage} from thread metadata without reflection
// json.Unmarshal on the common unescaped JSON path; falls back to
// json.Unmarshal whenever escapes or nested ambiguities appear.
func sbParseChronology(meta []byte, out *sbChronology) {
	if len(meta) == 0 || !bytes.Contains(meta, sbChronologyKey) {
		return
	}
	if sbParseChronologyFast(meta, out) {
		return
	}
	*out = sbChronology{}
	_ = json.Unmarshal(meta, out)
}

func sbSkipWS(b []byte, i int) int {
	for i < len(b) {
		switch b[i] {
		case ' ', '\t', '\r', '\n':
			i++
		default:
			return i
		}
	}
	return i
}

func sbScanSimpleString(b []byte, i int) (val []byte, next int, ok bool) {
	if i >= len(b) || b[i] != '"' {
		return nil, i, false
	}
	start := i + 1
	for p := start; p < len(b); p++ {
		if b[p] == '\\' {
			return nil, i, false // defer escaped strings to encoding/json
		}
		if b[p] == '"' {
			return b[start:p], p + 1, true
		}
	}
	return nil, i, false
}

func sbSkipJSONValue(b []byte, i int) (int, bool) {
	i = sbSkipWS(b, i)
	if i >= len(b) {
		return i, false
	}
	switch b[i] {
	case '"':
		i++
		for i < len(b) {
			if b[i] == '\\' {
				i += 2
				continue
			}
			if b[i] == '"' {
				return i + 1, true
			}
			i++
		}
		return i, false
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				i++
				for i < len(b) {
					if b[i] == '\\' {
						i += 2
						continue
					}
					if b[i] == '"' {
						i++
						break
					}
					i++
				}
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1, true
				}
			}
			i++
		}
		return i, false
	default:
		start := i
		for i < len(b) {
			switch b[i] {
			case ',', '}', ']', ' ', '\t', '\r', '\n':
				return i, i > start
			}
			i++
		}
		return i, i > start
	}
}

func sbParseChronologyFast(b []byte, out *sbChronology) bool {
	i := sbSkipWS(b, 0)
	if i >= len(b) || b[i] != '{' {
		return false
	}
	i = sbSkipWS(b, i+1)
	if i < len(b) && b[i] == '}' {
		return true
	}
	found := false
	for i < len(b) {
		key, next, ok := sbScanSimpleString(b, i)
		if !ok {
			return false
		}
		i = sbSkipWS(b, next)
		if i >= len(b) || b[i] != ':' {
			return false
		}
		i = sbSkipWS(b, i+1)
		if string(key) == "chronology" {
			if found {
				return false // duplicate key: defer to encoding/json
			}
			found = true
			if i+4 <= len(b) && string(b[i:i+4]) == "null" {
				i += 4
			} else if i < len(b) && b[i] == '{' {
				i = sbSkipWS(b, i+1)
				if i < len(b) && b[i] == '}' {
					i++
				} else {
					for i < len(b) {
						fk, fnext, fok := sbScanSimpleString(b, i)
						if !fok {
							return false
						}
						i = sbSkipWS(b, fnext)
						if i >= len(b) || b[i] != ':' {
							return false
						}
						i = sbSkipWS(b, i+1)
						isLast := bytes.Equal(fk, sbLastUserMsgKey)
						isFirst := !isLast && bytes.Equal(fk, sbFirstUserMsgKey)
						isCov := !isLast && !isFirst && bytes.Equal(fk, sbCoverageKey)
						if isLast || isFirst || isCov {
							if i+4 <= len(b) && string(b[i:i+4]) == "null" {
								i += 4
							} else {
								sv, snext, sok := sbScanSimpleString(b, i)
								if !sok {
									return false
								}
								switch {
								case isLast:
									out.Chronology.LastUserMessageAt = string(sv)
								case isFirst:
									out.Chronology.FirstUserMessageAt = string(sv)
								case isCov:
									out.Chronology.Coverage = string(sv)
								}
								i = snext
							}
						} else {
							i, fok = sbSkipJSONValue(b, i)
							if !fok {
								return false
							}
						}
						i = sbSkipWS(b, i)
						if i >= len(b) {
							return false
						}
						if b[i] == ',' {
							i = sbSkipWS(b, i+1)
							continue
						}
						if b[i] == '}' {
							i++
							break
						}
						return false
					}
				}
			} else {
				return false
			}
		} else {
			var sok bool
			i, sok = sbSkipJSONValue(b, i)
			if !sok {
				return false
			}
		}
		i = sbSkipWS(b, i)
		if i >= len(b) {
			return false
		}
		if b[i] == ',' {
			i = sbSkipWS(b, i+1)
			continue
		}
		if b[i] == '}' {
			return true
		}
		return false
	}
	return false
}

// sbProjBuild rebuilds the groups and the flattened items when the
// threads, projects, settings, the open thread, a toggle or the minute
// change.
func (a *App) sbProjBuild() {
	s := &a.sb
	k := sbProjKey{vis: a.sbVisKeyNow(), ws: len(s.workspaces), current: a.current, settings: s.settingsVer, rev: s.proj.rev, leadVer: a.leadHub().allVer, minute: time.Now().Unix() / 60, filt: a.sbFilterSig()}
	if k == s.projKey && s.projItems != nil {
		return
	}
	baseKey := k
	baseKey.current = ""
	now := time.Now()
	// Fast path: when only a.current changed (active chat switch) and no
	// reveal/scope is pending, reuse Stage-A project grouping & sorting and
	// only re-emit the 0–2 project groups whose folded/collapsed slice could
	// be affected by oldCurrent or a.current.
	if s.projHasBase && s.projBaseKey == baseKey && k.filt == 0 && s.revealID == "" && s.projItems != nil {
		oldCur := s.projLastCurrent
		newCur := a.current
		s.projKey = k
		s.projLastCurrent = newCur
		gOld, hasOld := s.projGroupOfThread[oldCur]
		gNew, hasNew := s.projGroupOfThread[newCur]
		needRebuild := false
		affected := [2]int{-1, -1}
		addAffected := func(gi int) {
			if gi < 0 || gi >= len(s.projBaseGroups) {
				return
			}
			g := &s.projBaseGroups[gi]
			if s.projBaseIdleN > 0 && gi >= s.projBaseIdleFrom && !s.projIdleShown {
				return
			}
			// A group's emitted items depend on a.current only when collapsed
			// or folded (len(threads) > recentN and not revealed, and not filtered).
			if s.projCollapsed[g.id] || (!g.filtered && !s.projRevealed[g.id] && len(g.threads) > s.projBaseRecentN) {
				if affected[0] == -1 {
					affected[0] = gi
					needRebuild = true
				} else if affected[0] != gi && affected[1] == -1 {
					affected[1] = gi
					needRebuild = true
				}
			}
		}
		if hasOld {
			addAffected(gOld)
		}
		if hasNew {
			addAffected(gNew)
		}
		if !needRebuild {
			return
		}
		lastConv := i18n.T("conversationTime.lastConversation", "Last conversation") + ": "
		lastAct := i18n.T("conversationTime.lastActivity", "Last activity") + ": "
		row := func(gi, ti, idx int) sbProjItem {
			t := a.sbThread(ti)
			it := sbProjItem{key: sbProjItemKey{sbPKRow, t.ID}, kind: sbPKRow, g: gi, ti: ti, idx: idx}
			var ch sbChronology
			sbParseChronology(t.Metadata, &ch)
			if at := ch.Chronology.LastUserMessageAt; at != "" {
				parsed := sbParseTime(at)
				if rel := sbFormatDistance(parsed, now); rel != "" {
					it.sub = lastConv + rel
				}
				it.ago = sbShortAgo(parsed, now)
			} else if t.UpdatedAt != "" {
				parsed := time.UnixMilli(s.projBaseUpdated[ti])
				if s.projBaseUpdated[ti] == 0 {
					parsed = sbParseTime(t.UpdatedAt)
				}
				if rel := sbFormatDistance(parsed, now); rel != "" {
					it.sub = lastAct + rel
				}
				it.ago = sbShortAgo(parsed, now)
			}
			if it.sub != "" {
				it.tip = sbTimeDetails(t, &ch)
			}
			it.merged = t.WorkspaceID != nil && s.projBaseMerged[*t.WorkspaceID]
			return it
		}
		marks := map[string]sbNestMark{}
		for _, gi := range affected {
			if gi < 0 {
				continue
			}
			s.projGroupItems[gi] = a.sbProjEmitOneGroup(gi, &s.projBaseGroups[gi], s.projBaseRecentN, row, marks)
		}
		items := s.projItems[:0]
		for gi := range s.projBaseGroups {
			if s.projBaseIdleN > 0 && gi == s.projBaseIdleFrom {
				items = append(items, sbProjItem{key: sbProjItemKey{sbPKIdleFold, ""}, kind: sbPKIdleFold, g: gi, hidden: s.projBaseIdleN})
			}
			if s.projBaseIdleN > 0 && gi >= s.projBaseIdleFrom && !s.projIdleShown {
				continue
			}
			items = append(items, s.projGroupItems[gi]...)
		}
		if !w3On() {
			items = append(items, sbProjItem{key: sbProjItemKey{sbPKAdd, ""}, kind: sbPKAdd, g: len(s.projBaseGroups)})
		}
		for i := range items {
			if items[i].kind == sbPKIdleFold || items[i].kind == sbPKAdd {
				continue
			}
			next := sbPKAdd
			if i+1 < len(items) {
				next = items[i+1].kind
			}
			items[i].last = next == sbPKHeader || next == sbPKIdleFold || next == sbPKAdd
		}
		s.proj.groups = s.projBaseGroups
		s.proj.projects = s.projBaseProjects
		s.proj.total = s.projBaseTotal
		s.projItems = items
		return
	}
	s.projKey = k

	byID := make(map[string]*api.Workspace, len(s.workspaces))
	for i := range s.workspaces {
		byID[s.workspaces[i].ID] = &s.workspaces[i]
	}
	root := func(id string) string {
		for n := 0; n < 16; n++ {
			ws := byID[id]
			if ws == nil || ws.ParentWorkspaceID == nil || byID[*ws.ParentWorkspaceID] == nil {
				return id
			}
			id = *ws.ParentWorkspaceID
		}
		return id
	}
	hidden := func(id string) bool {
		for n := 0; n < 16 && id != ""; n++ {
			ws := byID[id]
			if ws == nil {
				return false
			}
			if ws.ArchivedAt != nil {
				return true
			}
			if ws.ParentWorkspaceID == nil {
				return false
			}
			id = *ws.ParentWorkspaceID
		}
		return false
	}

	idx := map[string]int{}
	groups := []sbProjGroup{}
	group := func(id string, ws *api.Workspace) int {
		if i, ok := idx[id]; ok {
			return i
		}
		g := sbProjGroup{id: id, ws: ws}
		if ws != nil {
			g.name = sbWsName(ws)
			g.remote = ws.RemoteHostID != nil
			g.proposal = sbHasProposal(ws)
			if sbProjChats(ws) {
				g.name, g.chats = i18n.T("sidebar.project.chats", "Chats"), true
			}
		} else {
			g.name = i18n.T("sidebar.project.uncategorized", "Uncategorized")
		}
		g.glyph, g.emoji = sbGlyph(ws, g.name)
		idx[id] = len(groups)
		groups = append(groups, g)
		return len(groups) - 1
	}
	var uncat []int
	src := a.sbProjSources()
	// Keep nested lead/legion/fork threads in their commander's workspace group
	// so a squad member never splits into Uncategorized or another project.
	nestParent := a.sbNestParents()
	var lgGroup map[string]string
	if lgIdx := a.lgNestIndex(src); lgIdx != nil {
		lgGroup = lgIdx.groupOf
	}
	inSrc := map[string]bool{}
	threadByID := map[string]*api.Thread{}
	if len(nestParent) > 0 || len(lgGroup) > 0 {
		inSrc = make(map[string]bool, len(src))
		threadByID = make(map[string]*api.Thread, len(src))
		for _, ti := range src {
			if t := a.sbThread(ti); t != nil {
				inSrc[t.ID] = true
				threadByID[t.ID] = t
			}
		}
	}
	// For Herdr-commanded Legion ops, keep all Alma members in the first member's workspace.
	lgGroupWs := map[string]*string{}
	if len(lgGroup) > 0 {
		for _, ti := range src {
			t := a.sbThread(ti)
			if t == nil {
				continue
			}
			if g := lgGroup[t.ID]; g != "" && strings.HasPrefix(g, "lgcmd:") {
				if _, ok := lgGroupWs[g]; !ok && t.WorkspaceID != nil {
					lgGroupWs[g] = t.WorkspaceID
				}
			}
		}
	}
	updated := make([]int64, len(a.threads)+len(s.mo.ghosts))
	for _, ti := range src {
		t := a.sbThread(ti)
		if t == nil {
			continue
		}
		updated[ti] = sbParseTime(t.UpdatedAt).UnixMilli()
		wsIDPtr := t.WorkspaceID
		if len(inSrc) > 0 {
			rk := a.sbTreeRoot(t.ID, nestParent, inSrc, lgGroup)
			if rt := threadByID[rk]; rt != nil && rt != t {
				wsIDPtr = rt.WorkspaceID
			} else if w, ok := lgGroupWs[rk]; ok {
				wsIDPtr = w
			}
		}
		if wsIDPtr != nil && hidden(*wsIDPtr) {
			continue
		}
		var ws *api.Workspace
		if wsIDPtr != nil {
			ws = byID[*wsIDPtr]
		}
		if ws == nil {
			uncat = append(uncat, ti)
			continue
		}
		rid := root(ws.ID)
		rws := byID[rid]
		if rws == nil {
			rws = ws
		}
		gi := group(rid, rws)
		groups[gi].threads = append(groups[gi].threads, ti)
	}
	// While the list keeps to some projects (ux39), the others' threads are
	// left out above; a group for each of them would read as an empty
	// project, so only the projects in scope get one.
	scoped := a.ux39ScopeKey() != ""
	for i := range s.workspaces {
		ws := &s.workspaces[i]
		if ws.IsTemporary || ws.IsWorktree || hidden(ws.ID) || root(ws.ID) != ws.ID {
			continue
		}
		if scoped && !a.ux39In(ws.ID) {
			continue
		}
		group(ws.ID, ws)
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i].chats != groups[j].chats {
			return groups[j].chats // the plain chats after the projects
		}
		return strings.Compare(strings.ToLower(groups[i].name), strings.ToLower(groups[j].name)) < 0
	})
	if len(uncat) > 0 {
		g := sbProjGroup{id: sbUncat, name: i18n.T("sidebar.project.uncategorized", "Uncategorized"), threads: uncat}
		g.glyph = "U" // getWorkspaceGlyph(null), in every language
		groups = append(groups, g)
	}
	for gi := range groups {
		th := groups[gi].threads
		if groups[gi].ws != nil { // n1: starred threads lead their project
			a.n1SortProjectThreads(th, updated)
			a.z9Apply(groups[gi].id, th) // z9_threadorder.go: the order dragged to
			continue
		}
		sort.SliceStable(th, func(i, j int) bool { return updated[th[i]] > updated[th[j]] })
	}
	if order := a.sbProjOrder(); len(order) > 0 {
		rank := make(map[string]int, len(order))
		for i, id := range order {
			rank[id] = i
		}
		sort.SliceStable(groups, func(i, j int) bool {
			ri, oki := rank[groups[i].id]
			rj, okj := rank[groups[j].id]
			switch {
			case oki && okj:
				return ri < rj
			case oki:
				return true
			}
			return false
		})
	}

	recentN := a.sbRecentN()
	idleN := a.ux25IdleGroups(groups, now) // ux25_idleproj.go: the empty ones go last
	idleFrom := len(groups) - idleN
	revealing := s.revealID != "" && a.sbRevealPrep(groups, idleFrom) // sb_reveal.go
	a.sbRevealProjPrep(groups, idleFrom)

	merged := map[string]bool{}
	for i := range s.workspaces {
		ws := &s.workspaces[i]
		if ws.IsWorktree && ws.PRState != nil && strings.EqualFold(*ws.PRState, "MERGED") {
			merged[ws.ID] = true
		}
	}
	lastConv := i18n.T("conversationTime.lastConversation", "Last conversation") + ": "
	lastAct := i18n.T("conversationTime.lastActivity", "Last activity") + ": "
	row := func(gi, ti, idx int) sbProjItem {
		t := a.sbThread(ti)
		it := sbProjItem{key: sbProjItemKey{sbPKRow, t.ID}, kind: sbPKRow, g: gi, ti: ti, idx: idx}
		var ch sbChronology
		sbParseChronology(t.Metadata, &ch)
		// relativeTime && <span>: an empty distance drops the prefix too.
		if at := ch.Chronology.LastUserMessageAt; at != "" {
			parsed := sbParseTime(at)
			if rel := sbFormatDistance(parsed, now); rel != "" {
				it.sub = lastConv + rel
			}
			it.ago = sbShortAgo(parsed, now)
		} else if t.UpdatedAt != "" {
			parsed := time.UnixMilli(updated[ti])
			if updated[ti] == 0 {
				parsed = sbParseTime(t.UpdatedAt)
			}
			if rel := sbFormatDistance(parsed, now); rel != "" {
				it.sub = lastAct + rel
			}
			it.ago = sbShortAgo(parsed, now)
		}
		if it.sub != "" {
			it.tip = sbTimeDetails(t, &ch)
		}
		it.merged = t.WorkspaceID != nil && merged[*t.WorkspaceID]
		return it
	}

	items := s.projItems[:0]
	marks := map[string]sbNestMark{}
	groupItems := make([][]sbProjItem, len(groups))
	groupOfThread := make(map[string]int, len(src))
	updatedMap := make(map[int]int64, len(src))
	for _, ti := range src {
		if ti >= 0 && ti < len(updated) {
			updatedMap[ti] = updated[ti]
		}
	}
	s.proj.projects, s.proj.total = 0, 0
	for gi := range groups {
		g := &groups[gi]
		if g.ws != nil {
			s.proj.projects++
		}
		s.proj.total += len(g.threads)
		for _, ti := range g.threads {
			if t := a.sbThread(ti); t != nil {
				groupOfThread[t.ID] = gi
			}
		}
		if idleN > 0 && gi == idleFrom {
			items = append(items, sbProjItem{key: sbProjItemKey{sbPKIdleFold, ""}, kind: sbPKIdleFold, g: gi, hidden: idleN})
		}
		if idleN > 0 && gi >= idleFrom && !s.projIdleShown {
			continue
		}
		g.shown, g.filtered = a.sbFilterApply(g)
		giItems := a.sbProjEmitOneGroup(gi, g, recentN, row, marks)
		groupItems[gi] = giItems
		items = append(items, giItems...)
	}
	if !w3On() { // the retro tree keeps its PROJECTS header and its button
		// g past the groups: no project's sticky header or motion is its.
		items = append(items, sbProjItem{key: sbProjItemKey{sbPKAdd, ""}, kind: sbPKAdd, g: len(groups)})
	}
	for i := range items { // .nav-sub's margin under each project
		if items[i].kind == sbPKIdleFold || items[i].kind == sbPKAdd {
			continue
		}
		next := sbPKAdd
		if i+1 < len(items) {
			next = items[i+1].kind
		}
		items[i].last = next == sbPKHeader || next == sbPKIdleFold || next == sbPKAdd
	}
	s.proj.groups = groups
	s.projItems = items
	s.projBaseKey = baseKey
	s.projBaseGroups = groups
	s.projBaseUpdated = updatedMap
	s.projBaseMerged = merged
	s.projBaseIdleN = idleN
	s.projBaseIdleFrom = idleFrom
	s.projBaseRecentN = recentN
	s.projBaseTotal = s.proj.total
	s.projBaseProjects = s.proj.projects
	s.projGroupItems = groupItems
	s.projGroupOfThread = groupOfThread
	s.projLastCurrent = a.current
	s.projHasBase = !revealing
	if revealing {
		a.sbRevealScroll()
	}
	a.sbRevealProjScroll()
}

// sbProjEmitOneGroup builds the flattened sidebar rows for one project group.
func (a *App) sbProjEmitOneGroup(gi int, g *sbProjGroup, recentN int, row func(gi, ti, idx int) sbProjItem, marks map[string]sbNestMark) []sbProjItem {
	s := &a.sb
	items := make([]sbProjItem, 0, min(len(g.threads), recentN+3)+2)
	items = append(items, sbProjItem{key: sbProjItemKey{sbPKHeader, g.id}, kind: sbPKHeader, g: gi})
	if s.projCollapsed[g.id] {
		// The open chat stays in sight under its shut project, so the
		// sidebar always shows where you are.
		for k, ti := range g.threads {
			if a.sbThread(ti).ID == a.current {
				items = append(items, row(gi, ti, k))
				break
			}
		}
		return items
	}
	if g.filtered { // sb_filter.go: every match, unfolded
		if len(g.shown) == 0 {
			items = append(items, sbProjItem{key: sbProjItemKey{sbPKEmpty, g.id}, kind: sbPKEmpty, g: gi})
		}
		for k, ti := range g.shown {
			items = append(items, row(gi, ti, k))
		}
		return items
	}
	if len(g.threads) == 0 {
		items = append(items, sbProjItem{key: sbProjItemKey{sbPKEmpty, g.id}, kind: sbPKEmpty, g: gi})
		return items
	}
	revealed := s.projRevealed[g.id]
	clear(marks)
	flat := a.sbExpandTree(g.threads, true, false)
	hasLg := false
	for _, fr := range flat {
		if fr.kind != lgFlatThread {
			hasLg = true
			break
		}
	}
	if !hasLg {
		list := make([]int, 0, len(flat))
		for _, fr := range flat {
			list = append(list, fr.rowIdx)
			if fr.depth > 0 || fr.kids > 0 {
				if t := a.sbThread(fr.rowIdx); t != nil {
					marks[t.ID] = sbNestMark{depth: fr.depth, kids: fr.kids, isLgLeaf: fr.isLeaf, lgLeaf: fr.leaf}
				}
			}
		}
		nrow := func(ti, k int) sbProjItem {
			it := row(gi, ti, k)
			it.nest = marks[a.sbThread(ti).ID]
			return it
		}
		wsID := ""
		if g.ws != nil {
			wsID = g.ws.ID
		}
		return a.sbProjEmitGrouped(items, gi, g.id, wsID, list, recentN, revealed, nrow)
	}
	// Emit 2-level Legion rows alongside regular project threads.
	topCount := 0
	for _, fr := range flat {
		if fr.depth == 0 {
			topCount++
		}
	}
	folds := topCount > recentN
	emitFlat := func(fr lgFlatRow, k int) {
		if fr.kind == lgFlatThread {
			it := row(gi, fr.rowIdx, k)
			it.nest = sbNestMark{depth: fr.depth, kids: fr.kids, isLgLeaf: fr.isLeaf, lgLeaf: fr.leaf}
			items = append(items, it)
			return
		}
		var keyID string
		switch fr.kind {
		case lgFlatCmd:
			keyID = "lgcmd:" + fr.tree.LeadRef
		case lgFlatAgent:
			keyID = "lgag:" + fr.agent.Key
		case lgFlatHerdr:
			keyID = "lgh:" + fr.session.Ref
		}
		items = append(items, sbProjItem{
			key:   sbProjItemKey{sbPKLgRow, keyID},
			kind:  sbPKLgRow,
			g:     gi,
			idx:   k,
			lgRow: fr,
		})
	}
	if folds && !revealed {
		seenTop := 0
		hiddenTop := 0
		inHidden := false
		for k, fr := range flat {
			if fr.depth == 0 {
				seenTop++
				inHidden = seenTop > recentN
				if inHidden {
					hiddenTop++
				}
			}
			if !inHidden || (fr.kind == lgFlatThread && a.sbThread(fr.rowIdx).ID == a.current) {
				emitFlat(fr, k)
			}
		}
		items = append(items, sbProjItem{key: sbProjItemKey{sbPKFold, g.id}, kind: sbPKFold, g: gi, hidden: hiddenTop})
		return items
	}
	for k, fr := range flat {
		emitFlat(fr, k)
	}
	if folds {
		items = append(items, sbProjItem{key: sbProjItemKey{sbPKFold, g.id}, kind: sbPKFold, g: gi, hidden: -1})
	}
	return items
}

// sbProjOrder is settings.ui.projectSidebarOrder.
func (a *App) sbProjOrder() []string {
	if o := a.w8ProjOrder(); o != nil { // w8_dnd.go: the live order while a header drags
		return o
	}
	u := a.sbUI()
	if u == nil {
		return nil
	}
	l, _ := u["projectSidebarOrder"].([]any)
	out := make([]string, 0, len(l))
	for _, v := range l {
		if s, ok := v.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// sbNewThreadIn is handleNewThreadInWorkspace: create the thread inside
// the project (the server seeds its run defaults) and open it.
func (a *App) sbNewThreadIn(wsID string) {
	s := &a.sb
	gid := wsID
	if gid == "" {
		gid = sbUncat
	}
	if s.projCollapsed[gid] {
		a.sbProjToggle(gid)
	}
	c := a.client
	if c == nil {
		return
	}
	go func() {
		body := map[string]any{"title": api.NewThreadTitle}
		if wsID != "" {
			body["workspaceId"] = wsID
		}
		t, err := c.CreateThread(a.ctx, body)
		a.update(func() {
			if err != nil {
				a.showError("Couldn't create chat: " + err.Error())
				return
			}
			a.mergeThreadMeta(*t)
			a.sbTouch()
			ts := a.state(t.ID)
			ts.data = &api.ThreadWithMessages{Thread: *t}
			a.pushNav(t.ID)
			a.sbLeaveFresh(a.current, t.ID)
			a.sbMarkFresh(t.ID)
			a.current = t.ID
			ts.entryFence = nowMs()
			// focusThread once the row is in: its highlight sweeps.
			a.sbFocusThread(t.ID)
		})
	}()
}

// sbAddProject is handleAddProject: pick a folder, create the project
// named after it.
func (a *App) sbAddProject() {
	c := a.client
	if c == nil {
		return
	}
	a.rcPickDir(func(path string) { // rc_browse.go: the chat's computer's folders
		name := rcBase(path)
		if name == "" || name == "." {
			name = path
		}
		ws, err := c.CreateWorkspace(a.ctx, path, name)
		if err != nil && !strings.Contains(err.Error(), "already exists") {
			a.update(func() { a.showError(err.Error()) })
			return
		}
		if err != nil {
			ws = nil
		}
		a.update(func() { a.sbProjectAdded(path, ws) })
	}, nil)
}

// sbProjectCard is the Project-mode card: the drag strip with its
// divider, the pinned section, the Projects header, the grouped list and
// the footer.
func (a *App) sbProjectCard(c *ui.Context, p *theme.Palette, op float32) {
	s := &a.sb
	collapsed := !a.sidebarShown
	a.sbProjBuild()
	divider := p.Border.Alpha(0.25)
	foot := p.Border.Alpha(0.2)
	if p.Dark {
		divider, foot = ui.RGBA(255, 255, 255, 0.06), ui.RGBA(255, 255, 255, 0.06)
	}
	if !w3On() { // Magpie's side-nav: no rule under the toolbar, as Simple and GTD
		divider = ui.Transparent
	}
	card := ui.Column(c.Key("sbCard")).Absolute().Left(sidebarMargin).Top(sidebarMargin).Bottom(sidebarMargin).Width(s.width).
		Background(p.Card).Border(1, p.CardEdge).Radius(n1WindowCardRadius()).
		Clip()
	sbCardShadow(card, p)
	w3ProjCard(card) // w3_retro.go: the flush Explorer pane
	sbFlat(card, p, a.sb.width)
	if op < 1 {
		card.Opacity(op)
	}
	dropOver := !collapsed && a.w8ProjFolderDrop(card) // w8_dnd.go: folders dropped add projects
	card.Children(func() {
		ui.Box(c).Height(sbProjStrip).Shrink(0).BorderWidth(0, 0, 1, 0).BorderColor(divider).DragWindow()
		if !collapsed {
			a.rcHostBar(c, p, 9.25) // whose chat: this computer or another (rc_host.go); m3: pt-[calc(1.25rem-7px)]
			a.hdsToggle(c, p, 0)    // Alma/Herdr (hds_toggle.go)
		}
		if !collapsed {
			// 3.25 on top: the first row sits as far under the tabs as
			// Simple's first chat (13.4 from the tab box), not 19.9.
			// 6.5 at the start, as GTD's list: its rows, and the folder and
			// name in them, line up under the computer picker and the
			// Alma/Herdr toggle as GTD's do (Discord: WuSix).
			ui.Column(c).Grow(1).Padding(w3Num(3.25, 6.5), 8.125, 8.125, w3Num(6.5, 8.125)).Children(func() {
				lead := 0
				if a.selectMode {
					a.sbProjSelectBand(c, p)
				} else if a.sbProjHasTop() {
					lead = 1
				}
				s.projLead = lead
				g := &s.projGlide
				g.wash = true              // .nav-hl under .nav-sub rows
				g.begin(p, mgNavSubRadius) // the sliding selection (mg_glide.go)
				s.glideIn = g
				list := a.sbmoProjList(ui.List(c, &s.projList, lead+len(s.projItems), func(i int) {
					if i < lead {
						ui.Column(c.Key("sb-proj-top")).Shrink(0).Children(func() {
							a.sb.pers.small = len(a.sbStatusRows()) > 0
							if a.persCardShown() {
								a.sbPersonalCard(c, p) // sidebar_personal.go
							}
							a.sb.pers.small = false
							if a.client != nil {
								a.sbBotsGroups(c, p) // bots_chat.go: scrolls with the list
							}
							a.sbStatusSection(c, p) // sb_status.go: Needs you, Running
							a.hdsMergeSection(c, p)
							a.sbPinnedSection(c, p)
							if w3On() { // the Explorer tree's root; elsewhere Add Project ends the list
								a.sbProjHeader(c, p)
							}
						})
						return
					}
					if idx := i - lead; idx < len(s.projItems) {
						a.sbProjItemView(c, p, &s.projItems[idx])
					}
				}).Grow(1).TrackScroll(&s.mo.projScroll).ScrollbarStart(). // sbBarAtLeft; pr-1 -mr-0.5: the scrollbar's gutter (1.625 at the end)
					// pt-1 -mt-1 pb-1 -mb-1: the scroller reaches 3.25 above the
					// rows (the header's mb takes it back) and pads its content
					// by 3.25 at both ends.
					Padding(3.25, 0, w3TreeListPad(3.25), sbProjBarRoom).Margin(0, w3Num(0, 1.625), 3.25, -sbProjBarRoom)) // sbBarGutter
				s.glideIn = nil
				g.end(list)
				sbScrollFades(c, p, &s.mo.projScroll, sbProjFadeH, 0.8, sbProjFadeDur)
				a.sbmoProjSticky(c, p) // the pinned project header
				a.sbFlushFreshGone(c)
				a.w3TreeStatus(c, p) // w3_tree.go: the Explorer status bar
			})
			// px-2.5 py-2.5 border-t, with the 1.625 more at the top: the ···
			// button sits where Simple's and GTD's p-2 footers put it, so the
			// open More menu stays still as its mode switch changes sidebars.
			a.sbFooterPad(c, p, foot, 9.75, 8.125, 6.5, 6.5)
		} else {
			ui.Box(c).Grow(1)
		}
		a.sbResizeHandle(c, p)
		a.w8ProjDropOverlay(c, p, dropOver)
	})
}

// sbSectionTitle is Pinned / Projects: Magpie's .nav-gl, 11px at 500,
// .04em, --muted, in the words' own case.
func sbSectionTitle(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(mgTextLabel).FontWeight(500).LetterSpacing(0.44).LineHeight(1.43).
		TextColor(p.MutedForeground).NoWrap()
}

func sbCountBadge(c *ui.Context, p *theme.Palette, s string, fg ui.Color) ui.Element {
	// A count is bare --faint figures (Magpie has no count chips).
	return ui.Box(c).Radius(4).Background(z6rChip(ui.Transparent)).Padding(1, 4.875).Children(func() {
		ui.Text(c, s).FontSize(10).FontWeight(500).LineHeight(1.43).FontFeatures("tnum").TextColor(fg).NoWrap()
	})
}

// sbPinnedSection is the PINNED header (n/3) over the three slots; the
// content glides open and shut on its measured height.
func (a *App) sbPinnedSection(c *ui.Context, p *theme.Palette) {
	s := &a.sb
	pinned := a.sbPinned()
	n := 0
	for _, t := range pinned {
		if t != nil {
			n++
		}
	}
	if n == 0 && !w3On() { // Magpie lists no empty section: Pin is in a thread's menu
		return
	}
	sec := ui.Column(c.Key("sbPinned")).Shrink(0)
	if w3On() {
		sec.Margin(0, 0, 6.5, 0).Padding(0, 0, 6.5, 0).BorderWidth(0, 0, 1, 0).BorderColor(p.Border.Alpha(0.2))
	} else {
		sec.Margin(0, 0, 4, 0)
	}
	sec.Children(func() {
		// .nav-gl: the words, a chevron that shows the pointer it folds.
		hdr := ui.ButtonBase(c.Key("sbPinHdr")).Height(w3Num(22, 19.3)).PaddingX(w3Num(8, 6.5)).Gap(w3Num(4, 3.25)).AlignItems(ui.Center).Label(i18n.T("sidebar.pinned.title", "Pinned"))
		hov := hdr.Hovered()
		hdr.Children(func() {
			rot := float32(90)
			if s.pinnedClosed {
				rot = 0
			}
			chev := func(size float32) ui.Element {
				ch := ui.Icon(c.Key("sbPinChev"), sbIChevronRight).Size(size, size).TextColor(p.MutedForeground.Alpha(0.7)).Shrink(0)
				return ch.Rotate(ch.AnimateWith(sbPinChevKey{}, rot, sbPinChevDur, twEaseOut))
			}
			if w3On() {
				chev(11)
			}
			sbSectionTitle(c, p, i18n.T("sidebar.pinned.title", "Pinned"))
			if !w3On() {
				o := float32(0)
				if hov || s.pinnedClosed {
					o = 1
				}
				ch := chev(10)
				ch.Opacity(fadeValue(ch, sbHoverKey{}, o, hoverDuration))
			}
			ui.Spacer(c)
			if w3On() {
				sbCountBadge(c, p, strconv.Itoa(n)+"/3", p.MutedForeground.Alpha(0.7))
			}
		})
		if hdr.Clicked() {
			s.pinnedClosed = !s.pinnedClosed
		}
		wrap := ui.Box(c.Key("sbPinWrap")).Clip().Shrink(0)
		target := s.proj.pinH
		if s.pinnedClosed {
			target = 0
		}
		var h float32
		if s.proj.pinH == 0 {
			h = wrap.Jump(sbPinHKey{}, target)
		} else {
			h = wrap.AnimateWith(sbPinHKey{}, target, sbPinChevDur, twEaseOut)
		}
		if s.proj.pinH > 0 {
			wrap.Height(h)
		}
		wrap.Children(func() {
			inner := ui.Column(c.Key("sbPinInner")).Shrink(0).Padding(w3Num(1, 3.25), 0, 0, 0).Gap(w3Num(1, 3.25))
			inner.Children(func() {
				if n == 0 {
					ui.MarkBlock(ui.Text(c, i18n.T("sidebar.pinned.empty", "Pin up to three threads from their menu.")).Padding(3.25, 6.5).
						FontSize(10.5).LineHeight(1.375).TextColor(p.MutedForeground.Alpha(0.55)), false) // z6: a <p>, a capture candidate
				}
				for _, t := range pinned {
					if t != nil {
						a.sbPinnedRow(c, p, t)
					}
				}
			})
			if b := inner.LayoutBounds(); b.H > 0 {
				s.proj.pinH = b.H
			}
		})
	})
}

type (
	sbPinChevKey struct{}
	sbPinHKey    struct{}
	sbChevKey    struct{}
	sbHoverKey   struct{}
)

func (a *App) sbWsDisplayName(id *string) string {
	if id != nil {
		if ws := a.sbWorkspace(*id); ws != nil {
			return sbWsName(ws)
		}
	}
	return i18n.T("sidebar.project.uncategorized", "Uncategorized")
}

// sbPinnedRow is a pinned thread: the title over its project's name.
func (a *App) sbPinnedRow(c *ui.Context, p *theme.Palette, t *api.Thread) {
	id := t.ID
	active := a.current == id
	if !w3On() {
		a.sbPinnedNavRow(c, p, t)
		return
	}
	sideActive := !active && a.ux34IsOpenSide(id)
	row := ui.ButtonBase(c.Key("pin"+id)).MinHeight(44.8).Radius(8.125).Border(1, ui.Color{}).PaddingStart(11.6).PaddingEnd(11.6).AlignItems(ui.Center).Gap(6.5).Label(sbTitle(t))
	a.w8ThreadDrag(row, id, sbTitle(t)) // w8_dnd.go: threadDragProps
	hovered := row.Hovered()
	switch {
	case active:
		row.Background(p.Muted.Alpha(0.6))
	case sideActive:
		sbSideOnLook(row, p)
	case hovered:
		row.Background(p.Muted.Alpha(0.5))
	}
	row.Transition(colorFade(rowDuration))
	fg := p.SidebarForeground.Alpha(0.8)
	if active || sideActive {
		fg = p.Foreground
	}
	row.Children(func() {
		ui.Column(c).Grow(1).Children(func() {
			a.gwcRedact(ui.Text(c, sbTitle(t)).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(sbProjHeaderFs).LineHeight(1.375).FontWeight(500).TextColor(fg), fg, gwcBar)
			a.gwcRedact(ui.Text(c, a.sbWsDisplayName(t.WorkspaceID)).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").Margin(1, 0, 0, 0).
				FontSize(sbProjSubFs).LineHeight(1.429).FontWeight(500).TextColor(p.MutedForeground.Alpha(0.6)), p.MutedForeground.Alpha(0.6), gwcBar)
		})
		a.sbDraftPen(c, p, id, 12)
		if a.sbBusy(id) {
			p3ClockSpinner(c).FontSize(textXs).LineHeight(lhXs).Shrink(0)
		} else if hovered {
			a.sbArchiveButton(c, p, t) // ux38_archive.go
		}
	})
	slid := a.ux21Shifted(c, row, nil, "pin:"+id) // ux21_shift.go
	if row.Clicked() && !slid && !a.sbClickSelects(c, row, id, id) && !active {
		a.ux21OpenRow(id)
	}
	if row.RightClicked() {
		b := row.Bounds()
		x, y, _ := row.PointerPosition()
		a.sb.proj.pinMenu = &sbMenuState{threadID: id, x: b.X + x, y: b.Y + y}
	}
}

// sbPinnedNavRow is a pinned thread as Magpie's side-nav row: the title,
// its project's name quiet at the end; open, .nav-hl's ground.
func (a *App) sbPinnedNavRow(c *ui.Context, p *theme.Palette, t *api.Thread) {
	id := t.ID
	active := a.current == id
	sideActive := !active && a.ux34IsOpenSide(id)
	row := ui.ButtonBase(c.Key("pin" + id)).Height(mgNavSubH).Radius(mgNavSubRadius).PaddingX(8).Gap(8).AlignItems(ui.Center).Label(sbTitle(t))
	a.w8ThreadDrag(row, id, sbTitle(t)) // w8_dnd.go: threadDragProps
	hovered := row.Hovered()
	switch {
	case active:
		row.Background(mgNavHl(p))
	case sideActive:
		sbSideOnLook(row, p)
	}
	row.Transition(colorFade(rowDuration))
	fg := mgCtlFg(p)
	if active || sideActive || hovered && !a.sbLampOn(c) {
		fg = p.Foreground
	}
	fg = fadeColor(row, fgKey{}, fg, hoverDuration)
	unpinned := false
	row.Children(func() {
		var pin sbInk // sb_marks.go: a click unpins
		pin, unpinned = sbMarkButton(c, "sb-unpin", sbIPin, 12, p.MutedForeground.Alpha(0.8), p.Foreground, i18n.T("sidebar.pinned.unpin", "Unpin from sidebar"))
		tt := ui.Text(c, sbTitle(t)).Grow(1).Shrink(1).MinWidth(0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(sbProjTitleFs).LineHeight(1.3).
			FontWeight(sbRowWeight(active || sideActive)).TextColor(fg)
		lit := a.sbLamp(c, p, row, tt, id, fg, active || sideActive) // sidebar_lamp.go: the pin and the pen take the light too
		lit.lightAll(pin)
		a.gwcRedact(tt, fg, gwcBar)
		lit.lightAll(a.sbDraftPen(c, p, id, 12))
		if a.sbBusy(id) {
			p3ClockSpinner(c).FontSize(textXs).LineHeight(lhXs).Shrink(0)
		} else if hovered && a.ux38CanArchive(t) {
			a.sbArchiveButton(c, p, t) // ux38_archive.go
		} else {
			a.gwcRedact(ui.Text(c, a.sbWsDisplayName(t.WorkspaceID)).MaxLines(1).Ellipsis("…").Shrink(2).MinWidth(0).MaxWidth(90).
				FontSize(mgTextLabel).LineHeight(1.43).TextColor(p.MutedForeground), p.MutedForeground, gwcBar)
		}
	})
	if unpinned {
		a.sbSetPin(id, 0)
		return
	}
	slid := a.ux21Shifted(c, row, nil, "pin:"+id) // ux21_shift.go
	if row.Clicked() && !slid && !a.sbClickSelects(c, row, id, id) && !active {
		a.ux21OpenRow(id)
	}
	if row.RightClicked() {
		b := row.Bounds()
		x, y, _ := row.PointerPosition()
		a.sb.proj.pinMenu = &sbMenuState{threadID: id, x: b.X + x, y: b.Y + y}
	}
}

// sbPinMenu is a pinned row's menu: Unpin.
func (a *App) sbPinMenu(c *ui.Context, p *theme.Palette) {
	ps := &a.sb.proj
	open := ps.pinMenu != nil
	if open {
		ps.pinMenuLast = *ps.pinMenu
	}
	if !ps.pinMenuPres.shown(open) {
		return
	}
	ui.Overlay(c, func() {
		panel := ctxMenuPanel(c, "sb-pin-menu", p, 156)
		x, y, dx := mrCtxPosC(c, ps.pinMenuLast.x, ps.pinMenuLast.y, 156, panel.LayoutBounds().H) // mr_ctxmenu.go: Radix flip
		panel.Absolute().Left(x).Top(y)
		ps.pinMenuPres.radix(panel, open, dx, 0, .5, .5)
		panel.Children(func() {
			if sbMenuItem(c, p, "unpin", sbIPinFill, p.Primary, i18n.T("sidebar.pinned.unpin", "Unpin"), p.Foreground, nil).Margin(0).Clicked() && open {
				a.sbSetPin(ps.pinMenuLast.threadID, 0)
				ps.pinMenu = nil
			}
		})
		if open && (panel.PressedOutside() || panel.OverlayShortcut(0, ui.KeyEscape)) {
			ps.pinMenu = nil
		}
	})
}

// sbProjHeader is PROJECTS with the hover Add Project button, and the
// project / thread counts: the retro Explorer tree's root only; the other
// themes end the list with sbProjAddView instead.
func (a *App) sbProjHeader(c *ui.Context, p *theme.Palette) {
	s := &a.sb
	hdr := ui.Row(c.Key("sbProjHdr")).Height(w3Num(24, 26)).Shrink(0).Margin(0, 0, w3Num(2, 3.25), 0).PaddingX(w3Num(8, 6.5)).AlignItems(ui.Center)
	hov := hdr.Hovered()
	hdr.Children(func() {
		ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
			// The column Pinned's chevron takes holds the Projects mode's
			// icon, so the header doesn't start with a gap. The folder
			// fills 19 of lucide's 24 units: at 9.5 it stands as tall as
			// the 10.5px caps (7.5); at 11 it overhung them above and
			// below and read as sitting off the text's line. The slot
			// stays 11 wide so PROJECTS starts where PINNED does.
			ui.Box(c).Size(11, 11).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Hidden(!w3On()).Children(func() { // .nav-gl is the words alone
				ui.Icon(c.Key("sbProjIcon"), luFolderKanban).Size(9.5, 9.5).TextColor(p.MutedForeground.Alpha(0.7)).Shrink(0)
			})
			sbSectionTitle(c, p, i18n.T("settings.appearance.sidebarProject", "Projects"))
			label := i18n.T("workspace.selectDirectory", "Add Project")
			b := ui.ButtonBase(c.Key("sbAddProj")).Size(18, 18).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label)
			if b.Hovered() {
				b.Background(p.Foreground.Alpha(0.06))
			}
			o := float32(0)
			if hov {
				o = 1
			}
			b.Opacity(fadeValue(b, sbHoverKey{}, o, 200*time.Millisecond))
			b.Children(func() {
				ui.Icon(c, sbIFolderPlus).Size(11, 11).TextColor(p.Foreground)
			})
			if b.Clicked() {
				a.sbAddProject()
			}
		})
		ui.Spacer(c)
		// The projects / chats counts came back (Discord: Lifesign): the
		// Magpie side-nav had dropped them, and people read their totals
		// here. They wait under the pointer, as Add Project does, so the
		// header reads as one quiet word at a glance. win98.css still
		// hides .project-top-counts.
		cnt := ui.Row(c.Key("sbProjCounts")).Gap(3.25).AlignItems(ui.Center).Hidden(w3On())
		co := float32(0)
		if hov {
			co = 1
		}
		cnt.Opacity(fadeValue(cnt, sbHoverKey{}, co, 200*time.Millisecond))
		cnt.Children(func() {
			sbCountBadge(c, p, strconv.Itoa(s.proj.projects), p.MutedForeground)
			ui.Text(c, "/").FontSize(10).LineHeight(1.43).TextColor(p.MutedForeground)
			sbCountBadge(c, p, strconv.Itoa(s.proj.total), p.MutedForeground)
		})
	})
}

// sbProjAddView is the list's last row, where the next project would go:
// Add Project, laid out as a project's header (the folder-plus where a
// project's folder is, the name's place and size), quieter until the
// pointer comes. It took over from the PROJECTS header, a label over a
// list whose folders already say what it is (the user: "这一行有点丑").
// The project and chat counts the header showed stay at its end, quiet
// until the pointer comes (Discord: Lifesign). Dropping a folder on the
// sidebar adds one too (w8_dnd.go).
func (a *App) sbProjHasTop() bool {
	if a.persCardShown() || a.sbBotsShown() || w3On() || a.hdsMergeShows() {
		return true
	}
	if len(a.sbStatusRows()) > 0 || len(a.sb.proj.statusLast) > 0 {
		return true
	}
	for _, t := range a.sbPinned() {
		if t != nil {
			return true
		}
	}
	return false
}

func (a *App) sbProjAddView(c *ui.Context, p *theme.Palette) {
	s := &a.sb
	label := i18n.T("workspace.addWorkspace", "Add Project")
	box := ui.Box(c.Key(sbProjItemKey{sbPKAdd, ""})).Padding(0, 0, 3.25, 0)
	a.sbmoNoteRow("__add__", box)
	box.Children(func() {
		b := ui.ButtonBase(c.Key("sbAddProj")).Height(mgRowH).Radius(mgRowRadius).PaddingStart(5.4).PaddingEnd(6.5).Gap(8).AlignItems(ui.Center).Label(label)
		hov := b.Hovered()
		b.Border(1, ui.Color{})
		if hov {
			b.Background(sbHoverFill(p))
		}
		b.Transition(colorFade(200 * time.Millisecond))
		fg := p.MutedForeground.Alpha(0.75)
		if hov {
			fg = p.Foreground
		}
		fg = fadeColor(b, fgKey{}, fg, hoverDuration)
		b.Children(func() {
			ui.Box(c).Size(18, 18).Shrink(0).Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ui.Icon(c, luFolderPlus).Size(13, 13).TextColor(fg)
			})
			ui.Text(c, label).Shrink(1).MinWidth(0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(sbProjHeaderFs).LineHeight(1.4).TextColor(fg)
			ui.Spacer(c)
			// Always there, quieter until the pointer comes: hidden under
			// it, people took the totals for gone (Discord: Lifesign).
			cnt := ui.Row(c.Key("sbProjCounts")).Gap(3.25).AlignItems(ui.Center).Shrink(0)
			o := float32(0.6)
			if hov {
				o = 1
			}
			cnt.Opacity(fadeValue(cnt, sbHoverKey{}, o, 200*time.Millisecond))
			cnt.Children(func() {
				sbCountBadge(c, p, strconv.Itoa(s.proj.projects), p.MutedForeground)
				ui.Text(c, "/").FontSize(10).LineHeight(1.43).TextColor(p.MutedForeground)
				sbCountBadge(c, p, strconv.Itoa(s.proj.total), p.MutedForeground)
			})
		})
		if b.Clicked() {
			a.sbAddProject()
		}
	})
}

// sbProjSelectBand is the selection toolbar: N selected, Delete, X.
func (a *App) sbProjSelectBand(c *ui.Context, p *theme.Palette) {
	n := 0
	for _, v := range a.selected {
		if v {
			n++
		}
	}
	ui.Row(c.Key("sbSelBand")).Shrink(0).Margin(0, 0, 3.25, 0).Padding(4.875, 9.75).Radius(8.125).Border(1, p.Border.Alpha(0.35)).Background(p.Muted.Alpha(0.3)).AlignItems(ui.Center).Children(func() {
		ui.Text(c, i18n.T("sidebar.selectionMode.selected", "{{count}} selected", "count", n)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).
			MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
		ui.Row(c).Width(6.5).Shrink(0)
		a.sbSelFavButton(c, p)
		if a.sbSelDelButton(c, p, n) {
			a.sb.batch = true
		}
		ui.Spacer(c)
		x := ghostIcon{w: 19.5, radius: radiusMd, icon: 14, fg: p.Foreground}.build(c, p, sbIX, i18n.T("common.cancel", "Cancel"))
		if x.Clicked() {
			a.sbLeaveSelect()
		}
	})
}

func (a *App) sbProjItemView(c *ui.Context, p *theme.Palette, it *sbProjItem) {
	s := &a.sb
	if it.kind == sbPKAdd {
		a.sbProjAddView(c, p)
		return
	}
	if it.g >= len(s.proj.groups) {
		return
	}
	g := &s.proj.groups[it.g]
	switch it.kind {
	case sbPKHeader:
		a.sbGroupHeader(c, p, g)
	case sbPKThreadGroup:
		if it.tg == nil {
			return
		}
		wsID := ""
		if g.ws != nil {
			wsID = g.ws.ID
		}
		box := ui.Box(c.Key(it.key)).Padding(0, 0, 1, w3Num(sbNavSubInset, 26))
		a.sbProjMotion(c, box, it, g.id)
		box.Children(func() {
			sbNavSubRule(c, p, it)
			a.sbThreadGroupHeader(c, p, "ptg:"+g.id+":"+it.tg.ID, *it.tg, it.tgMembers, wsID)
		})
	case sbPKLgRow:
		leftPad := w3Num(sbNavSubInset, 26)
		box := ui.Box(c.Key(it.key)).Padding(0, 0, sbLastGap(it), leftPad)
		a.sbProjMotion(c, box, it, g.id)
		box.Children(func() {
			sbNavSubRule(c, p, it)
			rowGap := w3Num(6, 4.875)
			ind := leadNestIndent(it.lgRow.depth, rowGap)
			switch it.lgRow.kind {
			case lgFlatCmd:
				a.lgCmdRow(c, p, it.lgRow.tree, ind)
			case lgFlatAgent:
				a.lgAgentRow(c, p, it.lgRow.agent, ind)
			case lgFlatHerdr:
				ind = lgLeafIndent(it.lgRow.leaf.baseDepth, it.lgRow.leaf.sessDepth, rowGap)
				guideX := lgLeafGuideX(it.lgRow.leaf.baseDepth, rowGap)
				a.lgHerdrSessionRow(c, p, it.lgRow.session, ind, guideX, it.lgRow.leaf.last)
			}
		})
	case sbPKRow:
		t := a.sbThread(it.ti)
		if t == nil {
			return
		}
		// pb-1 under a row the virtualizer measures by offsetHeight: the
		// rows sit at whole-pixel pitches (47 for two lines, 62 for three).
		h := a.sbExtraOf(t.ID).projRowH(it.sub != "")
		pitch := float32(math.Round(float64(h + w3Num(1, 3.25)))) // .nav-sub's gap: 1px
		if it.last && !w3On() {
			pitch += sbNavSubGap
		}
		leftPad := w3Num(sbNavSubInset, 26)
		box := ui.Box(c.Key(it.key)).Padding(0, 0, pitch-h, leftPad)
		a.sbProjMotion(c, box, it, g.id)
		a.sbmoRowMotion(c, box, t.ID, a.sbGhostAt(it.ti), pitch)
		box.Children(func() {
			sbNavSubRule(c, p, it)
			if it.nest.isLgLeaf && !it.inTG {
				lgLeafGuidePad(c, p, leftPad+lgLeafGuideX(it.nest.lgLeaf.baseDepth, w3Num(6, 4.875)), sbLastGap(it), it.nest.lgLeaf.last)
			}
			renderInner := func() {
				switch g := a.sbGhostAt(it.ti); {
				case a.selectMode:
					a.sbProjSelectRow(c, p, t)
				case g != nil:
					a.sbGhostRow(c, g, func() { a.sbProjRow(c, p, it, t) })
				default:
					a.sbProjRow(c, p, it, t)
				}
			}
			if it.inTG {
				wrap := ui.Column(c.Key("ptg-row:"+t.ID)).Shrink(0).Padding(0, 0, 0, hdsKidIndent)
				if it.tg != nil {
					a.sbGroupDropTarget(p, wrap, *it.tg)
				}
				wrap.Children(func() {
					above := float32(0)
					if it.tgFirst {
						above = 8
					}
					hdsKidLink(c, p, above, it.tgLast)
					renderInner()
				})
				return
			}
			renderInner()
		})
		w3TreeRail(c, box, it.idx == len(g.threads)-1) // w3_tree.go
	case sbPKFold:
		box := ui.Box(c.Key(it.key)).Height(24+sbLastGap(it)).Shrink(0).Padding(0, 0, sbLastGap(it), w3Num(sbNavSubInset, 18))
		a.sbProjMotion(c, box, it, g.id)
		box.Children(func() {
			revealed := it.hidden < 0
			label := i18n.T("sidebar.project.showRecent", "Show recent only")
			icon := sbIChevronUp
			if !revealed {
				label = i18n.T("sidebar.project.showAll", "Show all · {{count}} more", "count", it.hidden)
				icon = sbIChevronDown
			}
			b := ui.ButtonBase(c.Key("fold")).MinHeight(21.9).Radius(radiusMd).Padding(3.25, w3Num(9, 8.125)).Gap(4.875).AlignItems(ui.Center).Label(label)
			sbNavSubRule(c, p, it)
			fg := p.MutedForeground.Alpha(0.8)
			if b.Hovered() {
				fg = p.Foreground
			}
			b.Transition(colorFade(hoverDuration))
			fg = fadeColor(b, fgKey{}, fg, hoverDuration)
			b.Children(func() {
				ui.Icon(c, icon).Size(9.75, 9.75).TextColor(fg).Opacity(0.7).Shrink(0)
				ui.Text(c, label).Grow(1).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(11).LineHeight(1.43).TextColor(fg)
			})
			if b.Clicked() {
				s.projRevealed[g.id] = !s.projRevealed[g.id]
				s.proj.rev++
			}
		})
	case sbPKIdleFold:
		a.ux25IdleFoldView(c, p, it)
	case sbPKEmpty:
		box := ui.Box(c.Key(it.key)).Height(24+sbLastGap(it)).Shrink(0).Padding(0, 0, sbLastGap(it), w3Num(sbNavSubInset, 18))
		a.sbProjMotion(c, box, it, g.id)
		box.Children(func() {
			sbNavSubRule(c, p, it)
			empty := i18n.T("sidebar.project.noThreads", "No threads yet")
			if g.filtered {
				empty = i18n.T("sidebar.project.filterEmpty", "No matching chats")
			}
			e := ui.Text(c, empty).Padding(3.25, w3Num(9, 8.125)).MinHeight(21.9).
				FontSize(11).LineHeight(1.43).TextColor(p.MutedForeground.Alpha(0.8))
			if w3On() {
				e.Italic()
			}
		})
	}
}

// sbProjHeaderFg is a project name's color: the page's foreground, a step
// above its chats' --ctl-fg. Retro themes keep their sidebar ink.
func sbProjHeaderFg(p *theme.Palette) ui.Color {
	if w3On() {
		return p.SidebarForeground
	}
	return p.Foreground
}

// sbProjHeaderWeight is a project name's weight: regular, as its chats';
// the folder glyph, the ink a step above --ctl-fg and the chats' indent
// set it apart, not a heavier face (500 under a retro theme).
func sbProjHeaderWeight() int {
	if w3On() {
		return 500
	}
	return 400
}

// sbLastGap is .nav-sub's margin under a project's last item.
func sbLastGap(it *sbProjItem) float32 {
	if it.last && !w3On() {
		return sbNavSubGap
	}
	return 0
}

// sbNavSubRule is Magpie's .nav-sub edge: a 1px --line-2 rule down the
// left of a project's threads, under its header's chevron. Retro themes
// draw their own tree rail.
func sbNavSubRule(c *ui.Context, p *theme.Palette, it *sbProjItem) {
	if w3On() {
		return
	}
	bottom := float32(0)
	if it.last { // ends 3 short of the last row's foot, as .nav-sub::before
		bottom = sbLastGap(it) + 3
	}
	ui.Box(c.Key("navsub")).Absolute().Left(sbNavSubRuleX).Top(0).Bottom(bottom).Width(1).Background(lineSoft(p)).PassThrough()
}

// sbGroupHeader is a project's header: chevron, tile, name, the count
// that turns into the card and new-thread buttons on hover.
func (a *App) sbGroupHeader(c *ui.Context, p *theme.Palette, g *sbProjGroup) {
	s := &a.sb
	closed := s.projCollapsed[g.id] || s.mo.closeID == g.id
	unread, failed, working := false, false, false
	if closed {
		for _, ti := range g.threads {
			t := a.sbThread(ti)
			if t == nil {
				continue
			}
			id := t.ID
			if id == a.current && !a.selectMode {
				// The open chat stays visible under its shut project and draws
				// its own working / unread mark there; counting it again on the
				// header puts a duplicate mark right above it.
				continue
			}
			unread = unread || a.threadUnread(id)
			failed = failed || a.ux26Failed(id)
			working = working || a.sbBusy(id)
		}
	}
	a.sbmoHeaderBox(c, g, ui.Box(c.Key(sbProjItemKey{sbPKHeader, g.id})).Padding(0, 0, w3Num(2, 3.25), 0)).Children(func() {
		// In modern mode h carries a 1px transparent border, so PaddingEnd(7)
		// (and Right(7) inside the padding box) lands at R - 8, lining up its
		// spinner, unread dot and hover buttons with the thread rows below.
		h := ui.ButtonBase(c.Key("hdr")).Height(w3Num(mgRowH, 23.5)).Radius(mgRowRadius).PaddingStart(6.5).PaddingEnd(w3Num(7, 6.5)).Gap(4.875).AlignItems(ui.Center).Label(g.name)
		hov := h.Hovered() // z6: Height 23.5 under retro: borderless 3+17.5+3
		// Magpie's side-nav row: no edge and no ground, --pill under the
		// pointer, open or shut alike.
		h.Border(1, ui.Color{})
		if a.sb.mo.hlProj == g.id && g.id != "" {
			h.Background(p.Foreground.Alpha(.09)) // just added: sb_reveal.go
		} else if hov {
			h.Background(sbHoverFill(p))
		}
		a.sbmoStickyStyle(h, p)
		a.w8ProjHeaderDrag(h, g) // w8_dnd.go: project reorder
		h.Transition(colorFade(200 * time.Millisecond))
		w3TreeHeader(h) // w3_tree.go
		ho := float32(0)
		if hov || a.w8PlusLive(c, g) { // w8_dnd.go: the "+" stays while it drags
			ho = 1
		}
		ho = fadeValue(h, sbHoverKey{}, ho, 200*time.Millisecond)
		newClicked, cardClicked := false, false
		drawUnreadDot := func() {
			dot := sbSky.Alpha(0.7)
			if failed {
				dot = p.Destructive.Alpha(0.85)
			}
			ui.Box(c).Size(6, 6).Radius(3).Background(dot).Shrink(0)
		}
		drawProposal := func() {
			dot := sbAmber.Alpha(0.85)
			if p.Dark {
				dot = ui.Hex("#d3bf95").Alpha(0.85)
			}
			pb := ui.ButtonBase(c.Key("prop")).Size(9.75, 18).Justify(ui.Center).AlignItems(ui.Center).Label(i18n.T("projectCard.proposalWaiting", "A proposal is waiting")).Shrink(0)
			pb.Children(func() { ui.Box(c).Size(6, 6).Radius(3).Background(dot) })
			cardClicked = cardClicked || pb.Clicked()
		}
		drawHoverBtns := func() {
			btn := func(key string, icon *ui.SVG, label string) bool {
				b := ui.ButtonBase(c.Key(key)).Size(18, 18).Radius(radiusMd).Justify(ui.Center).AlignItems(ui.Center).Label(label).Tooltip(label)
				fg := p.MutedForeground.Alpha(0.7)
				if b.Hovered() {
					fg = p.Foreground
				}
				b.Children(func() {
					ic := ui.Icon(c, icon).Size(12, 12).TextColor(fg)
					a.w8PlusChip(c, p, b, ic, key, g) // w8_dnd.go: newThreadDragProps
				})
				a.w8PlusStay(c, b, key, icon, fg) // w8_dnd.go
				return b.Clicked()
			}
			if g.ws != nil {
				lbl := i18n.T("projectCard.open", "Project card")
				if g.proposal {
					lbl = i18n.T("projectCard.proposalWaiting", "A proposal is waiting")
				}
				cardClicked = btn("card", sbIIdCard, lbl) || cardClicked
			}
			newClicked = btn("new", sbIPlus, i18n.T("chat.newChatDragHint", "New chat (drag onto a chat to split)"))
		}
		h.Children(func() {
			// MinWidth 0: a long name ellipsizes instead of pushing the
			// count and New chat past the sidebar's edge (Discord: Sloan).
			left := ui.Row(c).Grow(1).Shrink(1).MinWidth(0).Gap(w3Num(9, 6.5)).AlignItems(ui.Center)
			var restW float32
			if !w3On() {
				addRest := func(w float32) {
					if restW > 0 {
						restW += 6
					}
					restW += w
				}
				if g.remote {
					addRest(10)
				}
				if g.proposal {
					addRest(9.75)
				}
				if unread {
					addRest(6)
				}
				if working {
					addRest(mrBrailleSize)
				}
				if g.filtered {
					digits := len(strconv.Itoa(len(g.shown)))
					addRest(11 + 3.25 + float32(digits)*7)
				}
				reserve := float32(0)
				if restW > 0 {
					reserve = restW + 6
				}
				if hov || a.w8PlusLive(c, g) || ho > 0 {
					btnW := float32(18)
					if g.ws != nil {
						btnW = sbProjCountW
					}
					reserve = max(reserve, btnW+6)
				}
				if reserve > 0 {
					left.PaddingEnd(reserve)
				}
			}
			left.Children(func() {
				// Magpie's side-nav row: the tile where its icon is, the name 9
				// after it; a project shut shows its chevron after the name.
				ch := ui.Icon(c.Key("chev"), sbIChevronRight).Size(11, 11).TextColor(p.MutedForeground.Alpha(0.5)).Shrink(0).Hidden(!w3On())
				rot := float32(90)
				if closed {
					rot = 0
				}
				ch.Rotate(ch.AnimateWith(sbChevKey{}, rot, sbProjChevDur, twEaseOut))
				tile := ui.Box(c).Size(w3Num(16, 18), w3Num(16, 18)).Radius(6).Shrink(0).Justify(ui.Center).AlignItems(ui.Center)
				w3TreeGlyphs(c, ch, tile, closed) // w3_tree.go: [+] box and Folder98
				tfg := p.MutedForeground
				img := a.ux55Image(g.ws) // ux55_project_favicon.go: a picture goes without the tile
				if img == nil && w3On() {
					tile.Radius(4.5).Background(p.Muted) // --pill: a quiet chip, no edge
				}
				tile.Children(func() {
					switch {
					case img != nil:
						ui.Image(c, img).Size(16, 16).Fit(ui.Contain).Radius(3.25)
					case g.emoji:
						ui.Text(c, g.glyph).FontSize(11).LineHeight(1)
					case g.chats:
						ui.Icon(c.Key("chats"), luMessageSquare).Size(13, 13).TextColor(tfg.Alpha(0.75))
					case w3On():
						ui.Text(c, g.glyph).FontSize(9).FontWeight(600).LineHeight(1).TextColor(tfg)
					default:
						// A plain folder, not the name's first letter again:
						// the letter said nothing the name beside it didn't.
						ui.Icon(c.Key("fold"), luFolder).Size(13, 13).TextColor(tfg.Alpha(0.75))
					}
				})
				ui.Text(c, g.name).Shrink(1).MinWidth(0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(sbProjHeaderFs).LineHeight(1.4).
					FontWeight(sbProjHeaderWeight()).TextColor(sbProjHeaderFg(p)) // a heading over its chats, not one more of them
				if closed && !w3On() {
					ui.Icon(c.Key("shut"), sbIChevronRight).Size(10, 10).TextColor(p.MutedForeground.Alpha(0.7)).Shrink(0).MarginStart(-4)
				}
				if w3On() {
					ui.Spacer(c)
					if g.remote {
						ui.Icon(c, sbIServer).Size(10, 10).TextColor(p.MutedForeground.Alpha(0.6)).Shrink(0)
					}
					if unread {
						drawUnreadDot()
					}
					if working {
						p3ClockSpinner(c).FontSize(textXs).LineHeight(lhXs).Shrink(0)
					}
					if g.proposal {
						drawProposal()
					}
				}
			})
			if w3On() {
				slot := ui.Row(c).Width(sbProjCountW).Height(18).Shrink(0).Justify(ui.End).AlignItems(ui.Center)
				slot.Children(func() {
					if ho < 1 {
						n := len(g.threads)
						if g.filtered { // sb_filter.go: what the filter keeps, marked
							n = len(g.shown)
						}
						ui.Row(c).Opacity(1 - ho).Gap(3.25).AlignItems(ui.Center).Children(func() {
							if g.filtered {
								ui.Icon(c.Key("filt"), luListFilter).Size(11, 11).TextColor(p.Primary).Shrink(0)
							}
							sbCountBadge(c, p, strconv.Itoa(n), p.MutedForeground.Alpha(0.7)).Padding(0, 4.875)
						})
					}
					if ho > 0 {
						ui.Row(c).Absolute().Right(0).Top(0).Bottom(0).Gap(3.25).AlignItems(ui.Center).Opacity(ho).Children(drawHoverBtns)
					}
				})
				return
			}
			// Modern mode has no bare thread count at rest, so trailing marks
			// sit flush at the row's right edge (aligned with thread rows'
			// spinners and unread dots) and crossfade with the hover buttons.
			if ho < 1 && restW > 0 {
				rest := ui.Row(c).Absolute().Right(7).Top(0).Bottom(0).Gap(6).AlignItems(ui.Center).Opacity(1 - ho).PassThrough()
				if ho > 0 {
					rest.IgnoreInput(true)
				}
				rest.Children(func() {
					if g.remote {
						ui.Icon(c, sbIServer).Size(10, 10).TextColor(p.MutedForeground.Alpha(0.6)).Shrink(0)
					}
					if g.proposal {
						drawProposal()
					}
					if unread {
						drawUnreadDot()
					}
					if working {
						p3ClockSpinner(c).FontSize(textXs).LineHeight(lhXs).Shrink(0)
					}
					if g.filtered {
						ui.Row(c).Gap(3.25).AlignItems(ui.Center).Children(func() {
							ui.Icon(c.Key("filt"), luListFilter).Size(11, 11).TextColor(p.Primary).Shrink(0)
							ui.Text(c, strconv.Itoa(len(g.shown))).FontSize(mgTextLabel).LineHeight(1.43).FontFeatures("tnum").
								TextColor(p.MutedForeground.Alpha(0.8)).NoWrap()
						})
					}
				})
			}
			if ho > 0 {
				ui.Row(c).Absolute().Right(7).Top(0).Bottom(0).AlignItems(ui.Center).Opacity(ho).Children(func() {
					ui.Row(c).Height(18).Gap(3.25).AlignItems(ui.Center).Children(drawHoverBtns)
				})
			}
		})
		switch {
		case newClicked:
			id := ""
			if g.ws != nil {
				id = g.ws.ID
			}
			a.sbNewThreadIn(id)
		case cardClicked:
			if g.ws != nil {
				a.pjOpenProjectCard(g.ws.ID)
			}
		case h.Clicked() && c.Modifiers()&ui.Alt != 0: // pa_projall.go: Option-click folds or opens them all
			a.paSetAll(!s.projCollapsed[g.id])
		case h.Clicked():
			a.sbProjToggle(g.id)
		}
		if h.RightClicked() && (g.ws != nil || g.id == sbUncat) { // Uncategorized: its spaces and the filters
			b := h.Bounds()
			x, y, _ := h.PointerPosition()
			s.wsMenu = &sbWsMenuState{wsID: g.id, x: b.X + x, y: b.Y + y}
		}
	})
}

// sbProjRow is a project's thread: the title line over "Last activity",
// the delete button, unread dot or working indicator at the end.
func (a *App) sbProjRow(c *ui.Context, p *theme.Palette, it *sbProjItem, t *api.Thread) {
	id := t.ID
	title := sbTitle(t)
	renaming := a.renaming == id
	active := a.current == id
	sideActive := !active && a.ux34IsOpenSide(id)
	menuOpen := a.sb.menu != nil && a.sb.menu.threadID == id
	row := ui.ButtonBase(c.Key("row")).Label(title)
	if w3On() {
		row.MinHeight(43.9).Radius(mgRowRadius).Border(1, ui.Color{}).PaddingY(5.2).PaddingStart(11.6).PaddingEnd(11.6).AlignItems(ui.Center)
	} else { // Magpie's .nav-sub > button: 26 high, 0 10 in, 6 round
		row.MinHeight(mgNavSubH).Radius(mgNavSubRadius).PaddingY((mgNavSubH - 16.25) / 2).PaddingStart(9).PaddingEnd(8).AlignItems(ui.Center)
	}
	rowGap := w3Num(6, 4.875)
	if it.nest.isLgLeaf {
		row.MarginStart(lgLeafIndent(it.nest.lgLeaf.baseDepth, it.nest.lgLeaf.sessDepth, rowGap)) // legion_nest.go
	} else if it.nest.depth > 0 {
		row.MarginStart(leadNestIndent(it.nest.depth, rowGap)) // fork_nest.go
	}
	a.sbFleeting(c, row, id)
	if !renaming {
		a.w8ThreadDrag(row, id, title) // w8_dnd.go: threadDragProps
		a.z9RowDrag(row, it.g, id)     // z9_threadorder.go: dragged within its project
	}
	hovered := row.Hovered()
	glide, under := a.sbGlideRow(row, active)
	switch { // Magpie: .nav-hl is the only shape; a row hovered has no ground of its own
	case under: // the list's sliding selection (mg_glide.go)
	case active && !glide:
		row.Background(mgNavHl(p))
	case active:
	case sideActive:
		sbSideOnLook(row, p)
	case w3On() && (hovered || menuOpen):
		row.Background(sbHoverFill(p))
	case menuOpen:
		row.Background(mgNavHl(p))
	}
	row.Transition(colorFade(200 * time.Millisecond))
	fg := p.SidebarForeground
	if !w3On() { // .nav-sub > button: --ctl-fg, --fg under the pointer
		fg = mgCtlFg(p)
		if hovered && !a.sbLampOn(c) || menuOpen {
			fg = p.Foreground
		}
	}
	if active || sideActive {
		fg = p.Foreground
	}
	fg = w3SideRow(c, row, active, fg) // w3_retro.go
	fg = fadeColor(row, fgKey{}, fg, 200*time.Millisecond)
	delClicked, starClicked, foldClicked := false, false, false
	x := a.sbExtraOf(id)
	show := hovered || menuOpen || a.armedDelete == id
	split := !a.sbBusy(id) && a.sbInSplit(id)
	// What stands at the line's end over the time: it gives way to them.
	over := renaming || show || split || a.sbBusy(id) || a.threadUnread(id)
	// The hover × and the armed Delete stand in the row's flow, at its end:
	// laid over it they covered the title's end (the armed Delete half of
	// it), and the title, no shorter for them, ran on under them.
	inflow := show && !renaming && !split && !a.sbBusy(id)
	if inflow {
		row.PaddingEnd(4.875)
	}
	row.Children(func() {
		col := ui.Column(c).Grow(1).MinWidth(0)
		switch {
		case inflow:
		case w3On():
			col.PaddingEnd(9.75)
		case over:
			col.PaddingEnd(16)
		}
		col.Children(func() {
			ui.Row(c).Gap(rowGap).AlignItems(ui.Center).Children(func() {
				foldClicked = a.sbNestChevron(c, p, id, it.nest.kids, fg) // fork_nest.go: a source folds its forks
				var star sbInk
				if t.IsFavorited {
					star, starClicked = a.sbStarMark(c, id, 13) // sb_marks.go: a click unfavourites
				}
				var lit *sbLit // the torch lights the row's icons with its title
				if renaming {
					a.sbRenameInput(c, p, id, title, fg)
				} else {
					tt := ui.Text(c, title).Grow(1).MinWidth(0).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(sbProjTitleFs).LineHeight(16.25 / sbProjTitleFs).
						FontWeight(sbRowWeight(active || sideActive)).TextColor(fg)
					lit = a.sbLamp(c, p, row, tt, id, fg, active || sideActive || menuOpen) // sidebar_lamp.go
					lit.lightAll(star)
					a.gwcRedact(tt, fg, gwcBar)
					lit.lightAll(a.sbDraftPen(c, p, id, 12))
				}
				if it.merged {
					col := sbVioletLight.Alpha(0.6)
					if p.Dark {
						col = sbVioletDark.Alpha(0.55)
					}
					lit.lightAll(sbInk{ui.Icon(c, sbIMerged).Size(14, 14).TextColor(col).Shrink(0).Tooltip(i18n.T("github.pr.merged", "Merged")), col})
				}
				// No +N/-M line counts here: they cluttered the list, and the
				// Git panel is where a thread's edits are read (Discord: sukkk).
				if !w3On() && !over { // .nav-sub > button > em: the time
					if it.ago != "" {
						ui.Text(c, it.ago).FontSize(mgTextLabel).LineHeight(1.43).FontFeatures("tnum").TextColor(p.MutedForeground).
							NoWrap().Shrink(0).Tooltip(it.tip)
					}
				}
			})
			if it.sub != "" && w3On() {
				ui.Text(c, it.sub).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").
					FontSize(sbProjSubFs).LineHeight(sbProjSubLh/sbProjSubFs).FontWeight(z6rActiveWeight(active || sideActive)).TextColor(p.MutedForeground.Alpha(0.8)).
					Tooltip(it.tip).Margin(1, 0, 0, 0)
			}
			a.sbPartnerLine(c, p, id, x, 13)
			sbWaitingLines(c, p, x, 1, 0.1)
		})
		switch {
		case renaming:
		case split:
			if a.threadUnread(id) && !hovered {
				ui.Row(c).Absolute().Right(w3Num(8, 8.125)).Top(0).Bottom(0).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(6, 6).Radius(3).Background(a.ux26DotColor(p, id))
				})
			}
			_, delClicked = a.sbUngroupButton(c, p, id, hovered, 13)
		case a.sbBusy(id): // ProjectSidebar.tsx: WorkingIndicator, hovered or not
			ui.Row(c).Absolute().Right(w3Num(8, 8.125)).Top(0).Bottom(0).AlignItems(ui.Center).Children(func() {
				p3ClockSpinner(c).FontSize(textXs).LineHeight(lhXs)
			})
		case show:
			// As tall as the title's line, the button centred over it: the
			// × (22) and the armed Delete would make the row taller under
			// the pointer and push the rows below down.
			ui.Row(c).Shrink(0).Height(16.25).MarginStart(4.875).AlignItems(ui.Center).Children(func() {
				if a.armedDelete != id { // armed, Delete holds the row's end alone (threadRow)
					delClicked = a.sbArchiveButton(c, p, t) // ux38_archive.go
				}
				delClicked = a.deleteButton(c, p, id) || delClicked
			})
		case a.threadUnread(id):
			ui.Row(c).Absolute().Right(w3Num(8, 8.125)).Top(0).Bottom(0).AlignItems(ui.Center).Children(func() {
				ui.Box(c).Size(6, 6).Radius(3).Background(a.ux26DotColor(p, id)).Tooltip(a.ux26DotTip(id))
			})
		}
	})
	if delClicked || starClicked || foldClicked || renaming {
		return
	}
	if row.RightClicked() {
		b := row.Bounds()
		x, y, _ := row.PointerPosition()
		a.sbOpenMenu(id, b.X+x, b.Y+y)
	}
	slid := a.ux21Shifted(c, row, &a.sb.projList, id) // ux21_shift.go
	if row.Clicked() && !slid && !a.sbClickSelects(c, row, id, id) && !active {
		a.ux21OpenRow(id)
	}
	if row.DoubleClicked() && !slid {
		a.renaming, a.renameText = id, title
	}
}

// sbProjSelectRow is a selection-mode row: checkbox, star, title.
func (a *App) sbProjSelectRow(c *ui.Context, p *theme.Palette, t *api.Thread) {
	id := t.ID
	on := a.selected[id]
	row := ui.ButtonBase(c.Key("sel")).MinHeight(29.3).Radius(radiusMd).Border(1, ui.Color{}).Padding(1.625, 8.125).Gap(6.5).AlignItems(ui.Center).Label(sbTitle(t))
	switch {
	case on:
		row.Border(1, p.Border.Alpha(0.35)).Background(p.Foreground.Alpha(0.05))
	case row.Hovered():
		row.Border(1, p.Border.Alpha(0.3)).Background(p.Foreground.Alpha(0.03))
	}
	row.Transition(colorFade(hoverDuration))
	row.Children(func() {
		box := ui.Box(c).Size(13, 13).Radius(4).Border(1, p.Foreground.Alpha(0.5)).Shrink(0).Justify(ui.Center).AlignItems(ui.Center)
		if on {
			box.Background(p.Primary).Border(1, p.Primary).Children(func() {
				ui.Icon(c, sbICheck).Size(11, 11).TextColor(p.PrimaryForeground)
			})
		}
		if t.IsFavorited {
			ui.Icon(c, sbIStarFill).Size(11, 11).TextColor(sbAmber.Alpha(0.5)).Shrink(0)
		}
		x := a.sbExtraOf(id)
		if !x.any() {
			a.gwcRedact(ui.Text(c, sbTitle(t)).Grow(1).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(sbProjHeaderFs).LineHeight(1.375).FontWeight(500).TextColor(p.Foreground), p.Foreground, gwcBar)
			return
		}
		ui.Column(c).Grow(1).MinWidth(0).Children(func() {
			a.gwcRedact(ui.Text(c, sbTitle(t)).TextAlign(ui.Start).MaxLines(1).Ellipsis("…").FontSize(sbProjHeaderFs).LineHeight(1.375).FontWeight(500).TextColor(p.Foreground), p.Foreground, gwcBar)
			a.sbPartnerLine(c, p, id, x, 10)
			sbWaitingLines(c, p, x, 1, 0)
		})
	})
	a.mvSelRowMenu(row, id) // sidebar_move.go
	if row.Clicked() {
		a.sbPick(c, row, id, id, func(yield func(any, string) bool) {
			for _, it := range a.sb.projItems {
				if it.kind == sbPKRow && it.ti < len(a.threads) && !yield(a.threads[it.ti].ID, a.threads[it.ti].ID) {
					return
				}
			}
		})
	}
}

// sbFetchPluginUpdates reads the known plugin updates for the badge.
func (a *App) sbFetchPluginUpdates() {
	c := a.client
	if c == nil {
		return
	}
	go func() {
		n, err := c.SBKnownPluginUpdates(a.ctx)
		if err != nil {
			return
		}
		a.update(func() { a.sb.proj.pluginN = n })
	}()
}

// sbPluginBadge is PluginUpdatesBadge: "Plugin updates (N)" opening
// Settings → Plugins.
func (a *App) sbPluginBadge(c *ui.Context, p *theme.Palette) {
	n := a.sb.proj.pluginN
	if n == 0 || !sbPluginBadgeOn() {
		return
	}
	label := i18n.T("settings.plugins.updatesBadge", "Plugin updates ({{count}})", "count", n)
	b := ui.ButtonBase(c.Key("sbPluginBadge")).Padding(3.25, 6.5).Radius(radiusMd).Gap(4.875).AlignItems(ui.Center).Shrink(0).
		Label(label).Tooltip(i18n.T("settings.plugins.updatesAvailable", "{{count}} plugin update(s) available", "count", n))
	bg := p.Primary.Alpha(0.15)
	if b.Hovered() {
		bg = p.Primary.Alpha(0.25)
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	b.Children(func() {
		ui.Icon(c, sbIPuzzle).Size(12, 12).TextColor(p.Primary).Shrink(0)
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary).NoWrap()
	})
	if b.Clicked() {
		a.openSettingsTab("plugins", "")
	}
}

// sbRecentN is how many of a project's chats show before "Show N more":
// Settings → User Interface → Advanced (ui.projectRecentLimit), 5 unset
// (Discord: Kayphoon).
func (a *App) sbRecentN() int {
	u := a.uiLocal()
	if v, ok := u["projectRecentLimit"].(float64); ok && v >= 1 {
		return int(min(v, sbRecentMax))
	}
	return sbRecentLimit
}

const sbRecentMax = 50
