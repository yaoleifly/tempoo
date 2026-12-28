package herdr

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Codex 0.180's own screens, with ChatGPT's app holding the conversation
// and after it was closed and r pressed.
const heldScreen = "› first from the tui\n" +
	"\n" +
	"• answer 1\n" +
	"\n" +
	"\n" +
	"🔒  This conversation is open in another app                                      r to retry\n" +
	"\n" +
	"    Close it there and press R to continue here.\n" +
	"\n" +
	"  GPT-6.3 Astra default · ~/proj · first from the tui"

const heldNarrow = "• answer 1\n" +
	"\n" +
	"🔒  This conversation is open in\n" +
	"    another app\n" +
	"    Close it there and press R to\n" +
	"    continue here.\n"

const heldOver = "› first from the tui\n" +
	"\n" +
	"• answer 1\n" +
	"\n" +
	"› Ask Codex to do anything\n" +
	"\n" +
	"  GPT-6.3 Astra default · ~/proj · first from the tui"

// The words in a conversation Codex can write to.
const heldQuoted = "• Codex then shows:\n" +
	"\n" +
	"  🔒  This conversation is open in another app      r to retry\n" +
	"  Close it there and press R to continue here.\n" +
	"\n" +
	"› Ask Codex to do anything\n" +
	"\n" +
	"  GPT-6.3 Astra default · ~/proj"

func TestHeldElsewhere(t *testing.T) {
	for name, c := range map[string]struct {
		screen string
		want   bool
	}{
		"held": {heldScreen, true}, "narrow": {heldNarrow, true}, "crlf": {strings.ReplaceAll(heldScreen, "\n", "\r\n"), true},
		"free": {heldOver, false}, "quoted": {heldQuoted, false}, "empty": {"", false},
		"archived": {"🔒  This thread was archived\n    Press U to unarchive this thread and continue here.", false},
	} {
		if got := HeldElsewhere(c.screen); got != c.want {
			t.Errorf("%s: %v", name, got)
		}
	}
}

// A message to a conversation another app had presses R and goes in once
// Codex opened it; while that app still has it nothing but R is typed.
func TestAgentPromptTakesOver(t *testing.T) {
	prompt := func(text, screen string, after ...any) map[string]any {
		return map[string]any{"call": []any{"agent.prompt", map[string]any{"target": "hc:t1", "text": text}},
			"send": map[string]any{"started": true}, "screens": map[string]any{"t1": []any{screen}},
			"onType": map[string]any{"t1": map[string]any{"screens": after}}}
	}
	out := goalRun(t, t.TempDir(), map[string]any{"terminals": []any{codexTerm()}, "steps": []any{
		prompt("fix it", heldScreen, heldOver),
		prompt("/status", heldScreen, heldOver),
		prompt("fix it", heldScreen, heldScreen),
		prompt("/status", heldScreen, heldScreen),
		prompt("fix it", heldQuoted, heldQuoted),
	}})
	const r, msg = `["type","t1","r"`, `["send",7000,"t1","fix it"]`
	if s := out[0]; strings.Contains(s, `"error"`) || strings.Count(s, r) != 1 || strings.Index(s, msg) < strings.Index(s, r) {
		t.Errorf("closed there: want R, then the message: %s", s)
	}
	if s := out[1]; strings.Count(s, r) != 1 || strings.Index(s, `["type","t1","/status"`) < strings.Index(s, r) {
		t.Errorf("a slash command: %s", s)
	}
	for _, s := range out[2:4] {
		if !strings.Contains(s, HeldElsewhereCode) || strings.Count(s, `["type"`) != 1 || strings.Contains(s, `["send"`) {
			t.Errorf("still open there: want R, an error and nothing else typed: %s", s)
		}
	}
	if s := out[4]; strings.Contains(s, r) || !strings.Contains(s, msg) {
		t.Errorf("the words in the conversation: %s", s)
	}
}

func TestOldHerdrTakesOver(t *testing.T) {
	for _, c := range []struct {
		screens []string
		want    string
	}{
		{[]string{heldScreen, "", heldOver}, "read r read read prompt"},
		{[]string{heldScreen, goalPromptWide}, "read r read esc prompt"},
		{[]string{heldOver}, "read prompt"},
		{[]string{heldScreen}, ""},
	} {
		var did []string
		reads := 0
		r := &CallRouter{
			Old: func(method string, params any, _ time.Duration) (any, error) {
				switch method {
				case "agent.read":
					did = append(did, "read")
					s := c.screens[min(reads, len(c.screens)-1)]
					reads++
					return obj("read", obj("text", s)), nil
				case "agent.send_keys":
					did = append(did, params.(*jsonx.Object).Val("keys").([]any)[0].(string))
				default:
					did = append(did, strings.TrimPrefix(method, "agent."))
				}
				return jsonx.NewObject(), nil
			},
			Snapshot: func() *jsonx.Object { return obj("panes", []any{obj("pane_id", "1-1", "agent", "codex")}) },
			Sleep:    func(int) {},
		}
		_, err := r.toBackend("agent.prompt", obj("target", "1-1", "text", "hi"), time.Second)
		got := strings.Join(did, " ")
		if c.want == "" {
			var re *RPCError
			if !errors.As(err, &re) || re.Code != HeldElsewhereCode || strings.Contains(got, "prompt") || strings.Count(got+" ", " r ") != 1 {
				t.Errorf("still open there: %v, %s", err, got)
			}
		} else if err != nil || got != c.want {
			t.Errorf("%v, %s; want %s", err, got, c.want)
		}
	}
}
