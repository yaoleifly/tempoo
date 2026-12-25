package herdr

// submit.ts in Go. A message from the chat is pasted into the agent and
// Enter pressed a moment later. When the paste is still being taken in (a
// long one, image paths Claude turns into `[Image #N]`, an `@` that opened
// completions, a slow ConPTY), that Enter is lost or lands inside it as a
// newline: the message sits in the agent's input box, herdr says it was
// sent, and the chat shows it a while and then drops it, as if it was never
// sent (X: @Lemo369). So after a prompt the input box is looked at: while
// it still holds the message, Enter is pressed again, a few times, and if
// it never goes the send fails, so the client keeps the message and says
// so.

import (
	"strings"
	"unicode/utf16"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

const (
	// SubmitSettleMS is how long the box is given to let go of the message
	// by itself before Enter is pressed again, when nothing said whether the
	// agent started.
	SubmitSettleMS = 1_500
	// SubmitTries is how many more times Enter is pressed.
	SubmitTries = 3
	// enterWatchMS is how long each Enter is given to send the message.
	enterWatchMS = 1_200
	enterPollMS  = 150
)

var (
	pastedContentTag = lazyre.New(`</?pasted_content[^>]*>`)
	slashCommandHead = lazyre.New(`^/[\w:-]+`)
	// Codex's `[Pasted Content 1288 chars]`.
	codexPasted = lazyre.New(`\[Pasted Content \d+ chars\]`)
	// Dimmed placeholder hints rendered inside an otherwise empty composer.
	claudePlaceholder = lazyre.New(`(?i)^(?:try\s+["'“]|press up to edit queued messages)`)
	codexPlaceholder  = lazyre.New(`(?i)^(?:ask codex to do anything|explain this codebase|find and fix a bug in @|summarize recent commits|implement \{feature\}|write tests for @|improve documentation in @|use /skills to\b)`)
)

// submitCompact is compact(): all whitespace out, as the box wraps lines
// (and CJK text has no spaces to wrap at), as UTF-16 code units. PlainPrompt's
// mark too: a screen may not show it.
func submitCompact(s string) []uint16 {
	s = pastedContentTag.ReplaceAllString(s, "")
	s = strings.Map(func(r rune) rune {
		if jsonx.IsJSSpace(r) || r == herdrtranscript.PlainMark {
			return -1
		}
		return r
	}, s)
	return utf16.Encode([]rune(s))
}

// u16Contains reports whether needle is in hay, code unit by code unit.
func u16Contains(hay, needle []uint16) bool {
	for i := 0; i+len(needle) <= len(hay); i++ {
		match := true
		for j, c := range needle {
			if hay[i+j] != c {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// ComposerHolds is composerHolds: whether the agent's input box (Claude's
// ❯ box at the bottom of its screen, Codex's › row over its footer, or Grok
// Build's rounded ❯ box) still holds text, or the placeholder it turned the
// paste into.
func ComposerHolds(screen, text string) bool {
	box, ok := ClaudeComposer(screen)
	if !ok {
		box, ok = CodexComposer(screen)
	}
	if !ok {
		box, ok = GrokComposer(screen)
	}
	if !ok || box == "" {
		return false
	}
	if pastedRe.MatchString(box) || codexPasted.MatchString(box) {
		return true
	}
	held := submitCompact(box)
	sent := submitCompact(text)
	if len(held) == 0 || len(sent) == 0 {
		return false
	}
	// Its start, or (a box scrolled to its end) a good part of it.
	head := sent
	if len(head) > 40 {
		head = head[:40]
	}
	return u16Contains(held, head) || (len(held) >= min(len(sent), 12) && u16Contains(sent, held))
}

// SubmitIO is SubmitIo: the agent's terminal as ensureSubmitted sees it.
type SubmitIO struct {
	// Read is the agent's screen now, as text; ok false when it can't be
	// read.
	Read func() (screen string, ok bool)
	// Enter presses Enter in the agent's terminal.
	Enter func() error
	Sleep func(ms int)
	// Holds is whether the agent's input box still holds the message; nil:
	// ComposerHolds. PiComposerHolds for pi and omp, whose box it can't read.
	Holds func(screen, text string) bool
}

// isSlashCommand: `/model`, `/compact keep the tests`; not a path like
// `/u/a.png`.
func isSlashCommand(text string) bool {
	t := strings.TrimLeftFunc(text, jsonx.IsJSSpace)
	head := slashCommandHead.FindString(t)
	if head == "" {
		return false
	}
	rest := t[len(head):]
	if rest == "" {
		return true
	}
	r, _ := utf8.DecodeRuneInString(rest)
	return jsonx.IsJSSpace(r)
}

// piPasted is what pi and omp fold a long paste into: "[paste #1 +123
// lines]", "[paste #2 1234 chars]".
var piPasted = lazyre.New(`\[paste #\d+(?: (?:\+\d+ lines|\d+ chars))?\]`)

// PiComposerHolds reports whether pi's input box still holds text (for example
// a slash command with arguments whose Enter was swallowed by autocomplete),
// or the placeholder pi turned the paste into.
func PiComposerHolds(screen, text string) bool {
	box, ok := PiComposer(screen)
	if !ok || box == "" {
		return false
	}
	if piPasted.MatchString(box) {
		return true
	}
	held := submitCompact(box)
	sent := submitCompact(text)
	if len(held) == 0 || len(sent) == 0 {
		return false
	}
	head := sent
	if len(head) > 40 {
		head = head[:40]
	}
	return u16Contains(held, head) || (len(held) >= min(len(sent), 12) && u16Contains(sent, held))
}

// ComposerDraft returns any partial user-typed draft sitting in the agent's
// CLI input box, or "" when the box is empty, shows a dimmed placeholder, or
// a dialog/picker is on screen. Used before GUI sends so CLI draft text is not
// concatenated with the incoming GUI message (Discord: inaction).
func ComposerDraft(agent, screen string) string {
	if screen == "" || WaitsOnPerson(screen) || PickerOpen(screen) {
		return ""
	}
	var box string
	var ok bool
	switch agent {
	case "claude":
		box, ok = ClaudeComposer(screen)
		if !ok || box == "" || claudePlaceholder.MatchString(box) {
			return ""
		}
		return box
	case "codex":
		box, ok = CodexComposer(screen)
		if !ok || box == "" || codexPlaceholder.MatchString(box) {
			return ""
		}
		return box
	case "pi", "omp":
		box, ok = PiComposer(screen)
		if !ok || box == "" || box == ">" || box == "❯" || box == "›" {
			return ""
		}
		return box
	default:
		return ""
	}
}

// ClearDraftBytes returns the terminal control bytes to clear an existing CLI
// draft without sending Esc (unless piSlash is true to dismiss pi's slash
// autocomplete) or Ctrl+C (which would interrupt a running turn).
func ClearDraftBytes(draft string, piSlash bool) string {
	lines := strings.Count(draft, "\n") + 1
	if lines > 12 {
		lines = 12
	}
	prefix := ""
	if piSlash {
		prefix = "\x1b"
	}
	if lines <= 1 {
		return prefix + "\x15\x0b"
	}
	return prefix + strings.Repeat("\x15\x0b\x7f\x0b", lines-1) + "\x15\x0b"
}

// HasSlashArg reports whether text is a one-line slash command carrying a
// non-empty argument (e.g. `/model foo`, `/thinking high`), as opposed to a
// bare `/model` that opens an interactive selector.
func HasSlashArg(text string) bool {
	if !TypedSlashCommand(text) {
		return false
	}
	t := strings.TrimFunc(text, jsonx.IsJSSpace)
	head := slashCommandHead.FindString(t)
	return head != "" && strings.TrimFunc(t[len(head):], jsonx.IsJSSpace) != ""
}

// TypedSlashCommand is typedSlashCommand: a one-line slash command, typed
// into the agent rather than pasted. Claude Code takes a bracketed paste as
// pasted text and wraps it in <pasted_content>, so a pasted `/skill …`
// reached the model as words instead of running the skill (Discord: humorce).
func TypedSlashCommand(text string) bool {
	return len([]rune(text)) <= 500 && !strings.ContainsAny(text, "\r\n") && isSlashCommand(text)
}

// TypedSlashGapMS is the pause between a typed slash command and its Enter.
const TypedSlashGapMS = 200

// ConsoleLines is submit.ts consoleLines: text for Grok Build on a Windows
// console, which reads keys, not a terminal's bytes: a paste's line breaks
// reach it as Enter, so a message of several lines went in as one message a
// line (X: @lingran7031). Its own line break is Alt+Enter (ESC CR, which
// ConPTY hands it as Enter with Alt held): the text is typed with that
// between its lines, and Enter pressed after.
func ConsoleLines(text string) string {
	text = strings.ReplaceAll(text, "\x1b", "")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	return strings.ReplaceAll(text, "\n", "\x1b\r")
}

// BreaksLine is submit.ts breaksLine: whether text breaks a line.
func BreaksLine(text string) bool {
	return strings.ContainsAny(text, "\r\n")
}

var bracketedPaste = lazyre.New(`\x1b\[200~([\s\S]*?)\x1b\[201~`)

// ConsolePastes is submit.ts consolePastes: data for Grok Build on a Windows
// console, each bracketed paste in it that breaks a line typed as
// ConsoleLines instead; anything else as it is.
func ConsolePastes(data string) string {
	return bracketedPaste.ReplaceAllStringFunc(data, func(whole string) string {
		inner := whole[len("\x1b[200~") : len(whole)-len("\x1b[201~")]
		if !BreaksLine(inner) {
			return whole
		}
		return ConsoleLines(inner)
	})
}

// NotSubmittedMessage is the not_submitted error's message.
const NotSubmittedMessage = "The message reached the agent's input box, but Enter didn't send it. It is still there: press Enter in the agent's terminal to send it."

// EnsureSubmitted is ensureSubmitted: makes sure the Enter after text went.
// It waits up to settleMS for the input box to let go of it on its own,
// then presses Enter while it still holds it, up to SubmitTries times. True
// when Enter was pressed again and the message went; a not_submitted
// RPCError when it never did. A slash command is left alone: its Enter may
// have opened a menu, which another Enter would answer.
func EnsureSubmitted(io SubmitIO, text string, settleMS int) (bool, error) {
	if jsonx.TrimJS(text) == "" || isSlashCommand(text) {
		return false, nil
	}
	held := io.Holds
	if held == nil {
		held = ComposerHolds
	}
	holds := func() bool {
		screen, ok := io.Read()
		return ok && held(screen, text)
	}
	// Whether the box let go of the message within ms.
	goes := func(ms int) bool {
		for waited := 0; ; waited += enterPollMS {
			if !holds() {
				return true
			}
			if waited >= ms {
				return false
			}
			io.Sleep(enterPollMS)
		}
	}
	if goes(settleMS) {
		return false, nil
	}
	for attempt := 0; attempt < SubmitTries; attempt++ {
		if err := io.Enter(); err != nil {
			return false, err
		}
		io.Sleep(enterPollMS)
		if goes(enterWatchMS) {
			return true, nil
		}
	}
	return false, &RPCError{Code: "not_submitted", Message: NotSubmittedMessage}
}
