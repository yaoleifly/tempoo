package herdr

// G55 (PLAN.md): core-status.ts in Go, an agent's turn as its transcript
// tells it (ClaudeTurn, CodexTurn, PiTurn, AgyTurn, PiTurnRuns,
// TranscriptBusy, TailLines) and what its screen says (PickerOpen,
// WaitsOnPerson, ShowsChoice, ClaudeComposer, ComposerHoldsPaste), for
// terminals herdr-core reports no status for. testdata/coreturn-
// golden.jsonl, written by electron/herdr/coreturn.golden.test.ts from the
// TypeScript code, holds them to Node's answers.

import (
	"io"
	"os"
	"strings"
	"unicode/utf8"
	"unsafe"

	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Turn is core-status.ts Turn.
type Turn struct {
	// State is working, done or idle.
	State string
	// ToolPending: a tool call has been made and its result hasn't come.
	ToolPending bool
	// Asks: the pending call is a question for the person.
	Asks bool
	// At is when the line that settled it was written (ms); HasAt false
	// where the transcript doesn't say.
	At    float64
	HasAt bool
}

// JSON is the turn as Node's object.
func (t *Turn) JSON() any {
	if t == nil {
		return nil
	}
	o := jsonx.NewRecord(4)
	o.Set("state", t.State)
	o.Set("toolPending", t.ToolPending)
	if t.Asks {
		o.Set("asks", true)
	}
	if t.HasAt {
		o.Set("at", t.At)
	}
	return o
}

// parseLine is core-status.ts parse: a line's JSON when it is an object
// (an array is one to JS, and has none of the fields asked for).
func parseLine(line string) *jsonx.Object {
	v, err := jsonx.ParseString(line)
	if err != nil {
		return nil
	}
	if o, ok := v.(*jsonx.Object); ok {
		return o
	}
	if _, ok := v.([]any); ok {
		return jsonx.NewObject()
	}
	return nil
}

// objOrEmpty is `x ?? {}` read for fields: anything not an object has none.
func objOrEmpty(v any) *jsonx.Object {
	if o, ok := v.(*jsonx.Object); ok {
		return o
	}
	return jsonx.NewObject()
}

// blockList is core-status.ts blocks: the content's blocks, objects only
// (a null block makes Node throw; none is written).
func blockList(content any) []*jsonx.Object {
	l, _ := content.([]any)
	out := make([]*jsonx.Object, 0, len(l))
	for _, b := range l {
		out = append(out, objOrEmpty(b))
	}
	return out
}

// orBlank is JS `v ?? ""` as a string.
func orBlank(v any) string {
	if v == nil {
		return ""
	}
	return jsonx.ToString(v)
}

var (
	localOutput   = lazyre.New(`^<(?:local-command-stdout|local-command-stderr|bash-stdout|bash-stderr)>`)
	localCommand  = lazyre.New(`^<(?:command-name|bash-input)>`)
	interruptedRe = lazyre.New(`^\[Request interrupted by user`)
	callEnd       = lazyre.New(`_call$`)
)

// ClaudeTurn is core-status.ts claudeTurn: Claude Code's turn from its
// transcript's lines, nil when they say nothing of one.
func ClaudeTurn(lines []string) *Turn {
	local, ranLocal := false, false
	for i := len(lines) - 1; i >= 0; i-- {
		j := parseLine(lines[i])
		if j == nil || j.Val("isSidechain") == true {
			continue
		}
		turn := func(state string, pending bool) *Turn {
			t := &Turn{State: state, ToolPending: pending}
			if s, ok := j.Val("timestamp").(string); ok {
				t.At, t.HasAt = cron.DateParseISO(s)
			}
			return t
		}
		switch j.Val("type") {
		case "system":
			sub := j.Val("subtype")
			if sub == "turn_duration" || sub == "stop_hook_summary" || (sub == "compact_boundary" && ranLocal) {
				return turn("done", false)
			}
			continue
		case "user":
			message := objOrEmpty(j.Val("message"))
			var text string
			if s, ok := message.Val("content").(string); ok {
				text = s
			} else {
				var b strings.Builder
				for _, blk := range blockList(message.Val("content")) {
					b.WriteString(orBlank(blk.Val("text")))
				}
				text = b.String()
			}
			text = jsonx.TrimJS(text)
			if interruptedRe.MatchString(text) {
				return turn("done", false)
			}
			if j.Val("isMeta") == true || j.Val("isCompactSummary") == true {
				continue
			}
			if localOutput.MatchString(text) {
				local, ranLocal = true, true
				continue
			}
			if local && localCommand.MatchString(text) {
				local = false
				continue
			}
			return turn("working", false)
		case "assistant":
			message := objOrEmpty(j.Val("message"))
			blocks := blockList(message.Val("content"))
			toolUse, asks, text := false, false, false
			for _, b := range blocks {
				switch b.Val("type") {
				case "tool_use":
					toolUse = true
					if b.Val("name") == "AskUserQuestion" {
						asks = true
					}
				case "text":
					text = true
				}
			}
			if toolUse {
				t := turn("working", true)
				t.Asks = asks
				return t
			}
			if message.Val("stop_reason") == "end_turn" && text {
				return turn("done", false)
			}
			return turn("working", false)
		}
	}
	return nil
}

// CodexTurn is core-status.ts codexTurn: task_started and task_complete /
// turn_aborted bracket each turn; a call with no output after it is a tool
// at work.
func CodexTurn(lines []string) *Turn {
	var newest *string
	for i := len(lines) - 1; i >= 0; i-- {
		j := parseLine(lines[i])
		if j == nil {
			continue
		}
		typ := orBlank(objOrEmpty(j.Val("payload")).Val("type"))
		switch j.Val("type") {
		case "event_msg":
			if typ == "task_complete" || typ == "turn_aborted" {
				return &Turn{State: "done"}
			}
			if typ == "task_started" {
				return &Turn{State: "working", ToolPending: newest != nil && callEnd.MatchString(*newest)}
			}
		case "response_item":
			if newest == nil {
				newest = &typ
			}
		}
	}
	return nil
}

// PiTurn is core-status.ts piTurn: an assistant message that stopped (not
// for a tool) ends the turn.
func PiTurn(lines []string) *Turn {
	for i := len(lines) - 1; i >= 0; i-- {
		j := parseLine(lines[i])
		if j == nil || j.Val("type") != "message" {
			continue
		}
		m := objOrEmpty(j.Val("message"))
		switch m.Val("role") {
		case "assistant":
			switch m.Val("stopReason") {
			case "toolUse":
				asks := false
				for _, b := range blockList(m.Val("content")) {
					if b.Val("type") == "toolCall" {
						if n, _ := b.Val("name").(string); n == "ask" || n == "ask_user_question" || n == "AskUserQuestion" {
							asks = true
							break
						}
					}
				}
				return &Turn{State: "working", ToolPending: true, Asks: asks}
			case "stop", "aborted", "error", "length":
				return &Turn{State: "done"}
			}
			return &Turn{State: "working"}
		case "user", "toolResult":
			return &Turn{State: "working"}
		}
	}
	return nil
}

// PiTurnRuns is core-status.ts piTurnRuns: whether a pi or omp turn the
// transcript leaves open still runs, while it is written to (or longer
// while a tool it called hasn't answered).
func PiTurnRuns(turn *Turn, writtenAt, now float64) bool {
	if turn == nil || turn.State != "working" {
		return false
	}
	limit := 3 * 60_000.0
	if turn.ToolPending {
		limit = 30 * 60_000.0
	}
	return now-writtenAt < limit
}

// AgyAsks is core-status.ts agyAsks.
func AgyAsks(lines []string) bool {
	t := AgyTurn(lines)
	return t != nil && t.Asks
}

// AgyTurn is core-status.ts agyTurn: agy's turn from its steps, a call
// waiting while the latest response has more calls than results after it.
func AgyTurn(lines []string) *Turn {
	results := 0
	floor, hasFloor := 0.0, false
	for i := len(lines) - 1; i >= 0; i-- {
		e := parseLine(lines[i])
		if e == nil {
			continue
		}
		step, ok := e.Val("step_index").(float64)
		if !ok || step < 0 || (hasFloor && step >= floor) {
			continue
		}
		floor, hasFloor = step, true
		switch e.Val("type") {
		case "GENERIC":
			results++
		case "USER_INPUT", "CHECKPOINT":
			return &Turn{State: "working"}
		case "ERROR_MESSAGE":
			return &Turn{State: "done"}
		case "PLANNER_RESPONSE":
			calls, _ := e.Val("tool_calls").([]any)
			if len(calls) == 0 {
				return &Turn{State: "done"}
			}
			if results >= len(calls) {
				return &Turn{State: "working"}
			}
			at := -1
			for k, c := range calls {
				if o, ok := c.(*jsonx.Object); ok && o.Val("name") == "ask_question" {
					at = k
					break
				}
			}
			return &Turn{State: "working", ToolPending: true, Asks: at >= 0 && results <= at}
		}
	}
	return nil
}

// TranscriptBusy is core-status.ts transcriptBusy: a transcript written to
// in the last ten minutes says its agent works on its next step, with no
// call of its waiting.
func TranscriptBusy(turn *Turn, writtenAt, now float64) bool {
	return turn != nil && turn.State == "working" && !turn.ToolPending && now-writtenAt < 10*60_000
}

// TurnReaders is core-status.ts TURN_READERS.
var TurnReaders = map[string]func([]string) *Turn{"claude": ClaudeTurn, "codex": CodexTurn, "pi": PiTurn, "omp": PiTurn, "codebuddy": CodeBuddyTurn}

// TailLines is core-status.ts tailLines: the last whole lines of a file
// that aren't blank, from its final bytes (256 KiB for bytes <= 0).
func TailLines(file string, bytes int64) []string {
	if bytes <= 0 {
		bytes = 256 * 1024
	}
	f, err := os.Open(file)
	if err != nil {
		return []string{}
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return []string{}
	}
	start := max(0, st.Size()-bytes)
	buf := make([]byte, st.Size()-start)
	if _, err := f.ReadAt(buf, start); err != nil && err != io.EOF {
		return []string{}
	}
	// buf is this call's own and never written again: the lines may stand in it.
	text := unsafe.String(unsafe.SliceData(buf), len(buf))
	lines := strings.Split(strings.ToValidUTF8(text, "�"), "\n")
	if start > 0 {
		lines = lines[1:]
	}
	out := []string{}
	for _, l := range lines {
		if jsonx.TrimJS(l) != "" {
			out = append(out, l)
		}
	}
	return out
}

var (
	crlf             = lazyre.New(`\r?\n`)
	pickerHint       = lazyre.New(`(?i)(?:⎋|\besc)[` + jsSpace + `]+close\b`)
	pickerEdge       = lazyre.New(`^╰─.*╯$`)
	pickerKeys       = lazyre.New(`^[│` + jsSpace + `]*↑/↓ models\b`)
	pickerSetDefault = lazyre.New(`(?i)\bto[` + jsSpace + `]+set[` + jsSpace + `]+as[` + jsSpace + `]+default\b`)
	pickerActHint    = lazyre.New(`(?i)\bto[` + jsSpace + `]+(?:select|cancel)\b`)
)

func trimEndJS(s string) string { return strings.TrimRightFunc(s, jsonx.IsJSSpace) }

// PickerOpen is core-status.ts pickerOpen: whether oh-my-pi or pi has a
// model/thinking picker open over its composer ("⎋ close", "↑/↓ models", or
// pi's "Enter to select · Ctrl+S to set as default · Escape/Ctrl+C to cancel").
func PickerOpen(screen string) bool {
	var rows []string
	for _, l := range crlf.Split(screen, -1) {
		if jsonx.TrimJS(l) != "" {
			rows = append(rows, l)
		}
	}
	for _, r := range rows[max(0, len(rows)-3):] {
		if pickerHint.MatchString(r) {
			return true
		}
	}
	// pi's ModelSelectorComponent / ThinkingSelectorComponent sit above the
	// 3-line status footer (border + cwd + context/model) and advertise
	// "to set as default" alongside "to select" / "to cancel" (Discord: Taichi94).
	for _, r := range rows[max(0, len(rows)-6):] {
		if pickerSetDefault.MatchString(r) && pickerActHint.MatchString(r) {
			return true
		}
	}
	// A narrow pane (the phone's) cuts the keys short of "⎋ close": the
	// /switch sheet is still known by its keys over its bottom edge.
	n := len(rows)
	return n >= 2 && pickerEdge.MatchString(jsonx.TrimJS(rows[n-1])) && pickerKeys.MatchString(rows[n-2])
}

var (
	optionRow = lazyre.New(`^[` + jsSpace + `]*(?:[│|][` + jsSpace + `]*)?(?:[❯›>][` + jsSpace + `]*)?(\d+)\.[` + jsSpace + `]+([^\n\r\x{2028}\x{2029}]*?)[` + jsSpace + `]*(?:│[^\n\r\x{2028}\x{2029}]*)?$`)
	yesWord   = lazyre.New(`(?i)^(Yes|Allow|Approve|Proceed)\b`)
	noWord    = lazyre.New(`(?i)^(No|Deny|Reject|Cancel)\b`)
)

// WaitsOnPerson is core-status.ts waitsOnPerson: whether the bottom of a
// screen asks the person to allow something, numbered or not.
func WaitsOnPerson(screen string) bool {
	own := strings.Join(BlankHcNotes(crlf.Split(screen, -1)), "\n")
	return numberedApproval(own) || ShowsChoice(own) || signingIn(own)
}

// The steps of Claude Code's sign-in that name no key to press or draw no
// choice: "Select login method:" over numbered rows, the page's code asked
// for, and what is only read ("Press Enter to continue…").
var (
	signInMenu = lazyre.New(`(?i)^[ \t]*select login method:[ \t]*$`)
	signInCode = lazyre.New(`(?i)^[ \t]*paste code here if prompted\b`)
	pressEnter = lazyre.New(`(?i)^[ \t]*(?:login successful\. )?press (?:enter|return) to continue(?:…|\.{3})?[ \t]*$`)
)

// signingIn is whether the bottom of a screen is a step of a sign-in: a
// message sent then answers it, and is lost.
func signingIn(screen string) bool {
	rows := crlf.Split(screen, -1)
	for i, seen := len(rows)-1, 0; i >= 0 && seen < 10; i-- {
		if jsonx.TrimJS(rows[i]) == "" {
			continue
		}
		seen++
		if pressEnter.MatchString(rows[i]) && seen == 1 {
			return true
		}
		if signInMenu.MatchString(rows[i]) || signInCode.MatchString(rows[i]) {
			return !InputBoxBelow(rows, i)
		}
	}
	return false
}

// limitMenuRow is a choice of Claude Code's usage-limit menu: "1. Stop and
// wait for limit to reset".
var limitMenuRow = lazyre.New(`(?im)^[ \t]*(?:[❯›>][ \t]*)?[0-9]{1,2}[.)][ \t]+stop and wait\b.*\blimit\b`)

// LimitMenuOpen is core-status.ts limitMenuOpen: Claude Code's menu after a
// usage limit ("What do you want to do? 1. Stop and wait for limit to reset
// 2. Wait here, then continue automatically… 3. Switch to usage credits") is
// open. It stays open once the turn has ended, and hc refuses every message
// while it does.
func LimitMenuOpen(screen string) bool {
	own := strings.Join(BlankHcNotes(crlf.Split(screen, -1)), "\n")
	return WaitsOnPerson(screen) && limitMenuRow.MatchString(own)
}

// The rows of Codex's popup over a session resumed with its goal paused.
// The title may share its line with what the popup is drawn over.
var (
	goalPromptTitle  = lazyre.New(`\bResume paused goal\?[ \t]*$`)
	goalPromptResume = lazyre.New(`^[ \t]*(?:([❯›>])[ \t]*)?1[.)][ \t]+Resume goal\b`)
	goalPromptLeave  = lazyre.New(`^[ \t]*(?:([❯›>])[ \t]*)?2[.)][ \t]+Leave paused\b`)
	turnRuns         = lazyre.New(`(?i)\besc to interrupt\b`)
)

// GoalPromptOpen is core-status.ts goalPromptOpen: Codex's "Resume paused
// goal? 1. Resume goal 2. Leave paused" is open. Codex asks it whenever a
// session whose goal is paused, blocked or out of usage is resumed, "Resume
// goal" picked: a message sent then is lost and its Enter starts the goal
// again (X: @Tomyu_2034). It has the input box under it, so ShowsChoice
// doesn't see it. Never while a turn runs: Esc would stop that one.
func GoalPromptOpen(screen string) bool {
	rows := BlankHcNotes(crlf.Split(screen, -1))
	for i := len(rows) - 1; i >= 0; i-- {
		leave := goalPromptLeave.FindStringSubmatch(rows[i])
		if leave == nil {
			continue
		}
		// A narrow pane wraps each choice's words, and the goal's.
		for j := i - 1; j >= max(0, i-4); j-- {
			resume := goalPromptResume.FindStringSubmatch(rows[j])
			if resume == nil {
				continue
			}
			if (resume[1] == "") == (leave[1] == "") {
				return false
			}
			for k := j - 1; k >= max(0, j-16); k-- {
				if goalPromptTitle.MatchString(rows[k]) {
					return !turnRuns.MatchString(strings.Join(rows[i:], "\n"))
				}
			}
			return false
		}
		return false
	}
	return false
}

// agyGoBack: agy's keys row under its /model list, which the person opened.
var agyGoBack = lazyre.New(`(?im)^Keyboard:.*\besc\s+Go Back\b`)

// AgyDialogAsks is core-status.ts agyDialogAsks: whether agy's screen is a
// dialog of its own after its turn (the quota limit's "Add AI credits /
// Switch model / Not now"). hc calls the pane done, and the transcript ends
// in the person's message, so nothing else tells. agy's /model list asks
// nothing of them.
func AgyDialogAsks(screen string) bool {
	return WaitsOnPerson(screen) && !agyGoBack.MatchString(screen)
}

var (
	// hermesRule is the line Hermes draws over its message box, and under it
	// from 64 columns on.
	hermesRule = lazyre.New(`^─{20,}$`)
	// hermesSpinner is its box's mark while a slash command runs.
	hermesSpinner = lazyre.New(`^[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏] `)
)

// hermesBoxMin is the width from which Hermes closes its box with a line
// (_use_minimal_tui_chrome).
const hermesBoxMin = 64

// HermesScreen is core-status.ts hermesScreen: what Hermes does, from the
// mark its message box begins with: "working", "blocked" at a command to
// allow, "ask" at a question or a password, "idle", "" when no box is seen.
// Hermes tells hc nothing (no OSC 7501), and what it writes beside the marks
// is in the person's language, so only the marks are read
// (_get_tui_prompt_fragments).
func HermesScreen(screen string) string {
	var rows []string
	for _, l := range crlf.Split(screen, -1) {
		if l = jsonx.TrimJS(l); l != "" {
			rows = append(rows, l)
		}
	}
	rows = rows[max(0, len(rows)-20):]
	lineAbove := func(from int, same string) int {
		for i := from; i >= 0; i-- {
			if hermesRule.MatchString(rows[i]) && (same == "" || rows[i] == same) {
				return i
			}
		}
		return -1
	}
	top := lineAbove(len(rows)-1, "")
	if top < 0 {
		return ""
	}
	if utf8.RuneCountInString(rows[top]) >= hermesBoxMin {
		top = lineAbove(top-1, rows[top])
	} else if top == 0 || !strings.HasPrefix(rows[top-1], "☤ ") {
		// A narrow box has one line, as the conversation's own have; the
		// status bar over it tells them apart.
		return ""
	}
	if top < 0 || top+1 >= len(rows) {
		return ""
	}
	box := rows[top+1]
	starts := func(marks ...string) bool {
		for _, m := range marks {
			if strings.HasPrefix(box, m) {
				return true
			}
		}
		return false
	}
	switch {
	case starts("⚠"):
		return "blocked"
	case starts("🔐", "🔑", "⚙", "✎", "? ") || box == "?":
		return "ask"
	case starts("☤") || hermesSpinner.MatchString(box + " "):
		return "working"
	case starts("●", "◉"):
		// Listening to the person, over whatever it does.
		return ""
	}
	return "idle"
}

func numberedApproval(screen string) bool {
	var rows []string
	for _, l := range crlf.Split(screen, -1) {
		l = trimEndJS(l)
		if jsonx.TrimJS(l) != "" {
			rows = append(rows, l)
		}
	}
	bottom := rows[max(0, len(rows)-30):]
	yes := -1
	for i, r := range bottom {
		if m := optionRow.FindStringSubmatch(r); m != nil && m[1] == "1" && yesWord.MatchString(m[2]) {
			yes = i
			break
		}
	}
	if yes < 0 {
		return false
	}
	no := -1
	for i := yes + 1; i < len(bottom); i++ {
		if m := optionRow.FindStringSubmatch(bottom[i]); m != nil && noWord.MatchString(m[2]) {
			no = i
			break
		}
	}
	return no > yes && !InputBoxBelow(bottom, no)
}

var (
	choiceHint   = lazyre.New(`(?i)(\b(enter|return)\b|⏎|↵)[` + jsSpace + `]*(to[` + jsSpace + `]+)?(select|confirm|continue|submit|choose|toggle)\b|\besc(ape)?\b[` + jsSpace + `]*(to[` + jsSpace + `]+)?(cancel|go back|back|close|dismiss|exit|skip)\b`)
	choiceCursor = lazyre.New(`^([` + jsSpace + `]*)(?:[❯›→▶]|>)[` + jsSpace + `]+[^` + jsSpace + `]`)
	choiceMark   = lazyre.New(`^[✓✔][` + jsSpace + `]+`)
	leadSpace    = lazyre.New(`^[` + jsSpace + `]*`)
)

// stripFrameLeft is core-status.ts stripFrameLeft: a row without its
// box's left side.
func stripFrameLeft(s string) string {
	t := strings.TrimLeft(s, " ")
	for _, e := range []string{"│", "┃", "║"} {
		if strings.HasPrefix(t, e) {
			return t[len(e):]
		}
	}
	return s
}

// runeLen is a length in UTF-16 units, as JS counts it.
func runeLen(s string) int {
	n := 0
	for _, r := range s {
		if r > 0xFFFF {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// ShowsChoice is core-status.ts showsChoice: whether the bottom of a
// screen is a choice drawn without numbers, waiting for a key.
func ShowsChoice(screen string) bool {
	raw := crlf.Split(screen, -1)
	if OmpApprovalRow(raw) >= 0 {
		return true
	}
	hint := -1
	for i, seen := len(raw)-1, 0; i >= 0 && seen < 6; i-- {
		t := strings.TrimFunc(raw[i], isFrame)
		if t == "" {
			continue
		}
		seen++
		if choiceHint.MatchString(t) {
			hint = i
			break
		}
	}
	if hint < 0 || UnderInputBox(raw, hint) || InputBoxBelow(raw, hint) {
		return false
	}
	for i := hint - 1; i >= 0 && hint-i <= 24; i-- {
		line := stripFrameLeft(raw[i])
		m := choiceCursor.FindString(line)
		if m == "" {
			continue
		}
		if InputBoxBelow(raw, i) {
			return false
		}
		// m ends in the label's first character: the label begins there.
		_, last := lastRune(m)
		prefix := m[:len(m)-last]
		col := runeLen(prefix)
		if k := choiceMark.FindString(line[len(prefix):]); k != "" {
			col += runeLen(k)
		}
		lead := func(j int) int { return runeLen(leadSpace.FindString(stripFrameLeft(raw[j]))) }
		levelWith := func(j int) bool {
			l := strings.TrimRightFunc(stripFrameLeft(raw[j]), isFrame)
			if jsonx.TrimJS(l) == "" {
				return false
			}
			n := lead(j)
			if n == col {
				return true
			}
			rest := l[len(leadSpace.FindString(l)):]
			k := choiceMark.FindString(rest)
			return k != "" && n+runeLen(k) == col
		}
		wrapped := func(j int) bool { return col >= 2 && lead(j) == 0 && !levelWith(j) }
		for j := i + 1; j < hint; j++ {
			if strings.TrimFunc(raw[j], isFrame) == "" {
				continue
			}
			if levelWith(j) {
				return true
			}
			if wrapped(j) && strings.TrimFunc(raw[j-1], isFrame) != "" {
				continue
			}
			break
		}
		for j := i - 1; j >= 0; j-- {
			if strings.TrimFunc(raw[j], isFrame) == "" {
				continue
			}
			if levelWith(j) {
				return true
			}
			break
		}
		return false
	}
	return false
}

func lastRune(s string) (rune, int) {
	for i := len(s) - 1; i >= 0; i-- {
		if s[i] < 0x80 || s[i] >= 0xC0 {
			r := []rune(s[i:])
			return r[0], len(s) - i
		}
	}
	return 0, 0
}

var (
	ruleRow     = lazyre.New(`^[` + jsSpace + `]*─{3,}`)
	composerRow = lazyre.New(`^[` + jsSpace + `]*❯[` + jsSpace + `]?([^\n\r\x{2028}\x{2029}]*)$`)
	pastedRe    = lazyre.New(`\[(?:Image|Pasted text) #\d+`)
	codexRow    = lazyre.New(`^›[` + jsSpace + `]?([^\n\r\x{2028}\x{2029}]*)$`)
	codexLead   = lazyre.New(`^[` + jsSpace + `]`)
)

// ClaudeComposer is core-status.ts claudeComposer: what waits in Claude's
// composer, the ❯ box between the last two rules at the bottom of its
// screen; ok false when the screen shows no such box.
func ClaudeComposer(screen string) (string, bool) {
	split := crlf.Split(screen, -1)
	rows := make([]string, len(split))
	for i, l := range split {
		rows[i] = trimEndJS(l)
	}
	for end := len(rows) - 1; end > 0; end-- {
		if !ruleRow.MatchString(rows[end]) {
			continue
		}
		start := end - 1
		for start >= 0 && !ruleRow.MatchString(rows[start]) {
			start--
		}
		if start < 0 {
			return "", false
		}
		box := rows[start+1 : end]
		var first []string
		if len(box) > 0 {
			first = composerRow.FindStringSubmatch(box[0])
		}
		if first == nil {
			end = start + 1 // the rule above may close an earlier box
			continue
		}
		parts := []string{first[1]}
		for _, l := range box[1:] {
			parts = append(parts, jsonx.TrimJS(l))
		}
		return jsonx.TrimJS(strings.Join(parts, "\n")), true
	}
	return "", false
}

var (
	grokBottom = lazyre.New(`^[` + jsSpace + `]*╰─`)
	grokTop    = lazyre.New(`^[` + jsSpace + `]*╭─`)
	grokSide   = lazyre.New(`^[` + jsSpace + `]*│`)
	grokLeft   = lazyre.New(`^[` + jsSpace + `]*│ ?`)
	grokRight  = lazyre.New(`[` + jsSpace + `]*│$`)
	grokFirst  = lazyre.New(`^❯[` + jsSpace + `]?([^\n\r\x{2028}\x{2029}]*)$`)
)

// GrokComposer is core-status.ts grokComposer: what waits in Grok Build's
// composer, the rounded box nearest the bottom of its screen, its first row
// starting at ❯; ok false when the screen shows none.
func GrokComposer(screen string) (string, bool) {
	split := crlf.Split(screen, -1)
	rows := make([]string, len(split))
	for i, l := range split {
		rows[i] = trimEndJS(l)
	}
	for end := len(rows) - 1; end > 0; end-- {
		if !grokBottom.MatchString(rows[end]) {
			continue
		}
		start := end - 1
		for start >= 0 && grokSide.MatchString(rows[start]) {
			start--
		}
		if start < 0 || !grokTop.MatchString(rows[start]) {
			return "", false
		}
		box := make([]string, 0, end-start-1)
		for _, l := range rows[start+1 : end] {
			box = append(box, grokRight.ReplaceAllString(grokLeft.ReplaceAllString(l, ""), ""))
		}
		var first []string
		if len(box) > 0 {
			first = grokFirst.FindStringSubmatch(box[0])
		}
		if first == nil {
			return "", false
		}
		parts := []string{first[1]}
		for _, l := range box[1:] {
			parts = append(parts, jsonx.TrimJS(l))
		}
		return jsonx.TrimJS(strings.Join(parts, "\n")), true
	}
	return "", false
}

// CodexComposer is core-status.ts codexComposer: what waits in Codex's
// composer, the › row nearest the bottom of its screen with the rows
// wrapped under it, down to the blank row over its footer; ok false when
// the screen shows none. A › in the talk above, a sent message, has
// Codex's answer (•) under it, which the footer never has.
func CodexComposer(screen string) (string, bool) {
	split := crlf.Split(screen, -1)
	rows := make([]string, len(split))
	for i, l := range split {
		rows[i] = trimEndJS(l)
	}
	for i := len(rows) - 1; i >= 0; i-- {
		first := codexRow.FindStringSubmatch(rows[i])
		if first == nil {
			continue
		}
		end := i + 1
		for end < len(rows) && rows[end] != "" {
			end++
		}
		for _, l := range rows[end:] {
			if l != "" && !codexLead.MatchString(l) {
				return "", false
			}
		}
		parts := []string{first[1]}
		for _, l := range rows[i+1 : end] {
			parts = append(parts, jsonx.TrimJS(l))
		}
		return jsonx.TrimJS(strings.Join(parts, "\n")), true
	}
	return "", false
}

// PiComposer is core-status.ts piComposer: what waits in pi/omp's input box,
// between the last two horizontal rules at the bottom of its screen (without
// Claude's ❯ prefix); ok false when the screen shows no such box or a selector.
func PiComposer(screen string) (string, bool) {
	if PickerOpen(screen) || WaitsOnPerson(screen) {
		return "", false
	}
	split := crlf.Split(screen, -1)
	rows := make([]string, len(split))
	for i, l := range split {
		rows[i] = trimEndJS(l)
	}
	for end := len(rows) - 1; end > 0; end-- {
		if !piRuleRow.MatchString(rows[end]) {
			continue
		}
		start := end - 1
		for start >= 0 && !piRuleRow.MatchString(rows[start]) {
			start--
		}
		if start < 0 || end-start > 16 {
			return "", false
		}
		parts := make([]string, 0, end-start-1)
		for _, l := range rows[start+1 : end] {
			parts = append(parts, jsonx.TrimJS(l))
		}
		return jsonx.TrimJS(strings.Join(parts, "\n")), true
	}
	return "", false
}

// ComposerHoldsPaste is core-status.ts composerHoldsPaste: Claude's
// composer holds a paste it turned into [Image #1] or [Pasted text #1].
func ComposerHoldsPaste(screen string) bool {
	c, _ := ClaudeComposer(screen)
	return pastedRe.MatchString(c)
}
