package herdrtranscript

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// settingsTranscript is a transcript of 3 MB whose settings stand near its
// end, or (far) only at its start.
func settingsTranscript(tb testing.TB, format string) string {
	tb.Helper()
	first, other, last := "", "", ""
	text := strings.Repeat(`some output of a tool\n`, 90)
	switch format {
	case "pi":
		first = `{"type":"session","cwd":"/work"}`
		other = `{"type":"message","message":{"role":"toolResult","content":"` + text + `"}}`
		last = `{"type":"thinking_level_change","thinkingLevel":"high"}` + "\n" +
			`{"type":"message","message":{"role":"assistant","model":"m-1","usage":{"input":5}}}`
	case "agy":
		first = `{"type":"USER_INPUT","content":"hello"}`
		other = `{"type":"RUN_COMMAND","content":"` + text + `"}`
		last = `{"type":"PLANNER_RESPONSE","model":"gemini-3-pro","input_tokens":5}`
	default:
		first = `{"type":"user","cwd":"/work","permissionMode":"plan","message":{"content":"hello"}}`
		other = `{"type":"progress","content":"` + text + `"}`
		last = `{"type":"assistant","cwd":"/work","effort":"high","message":{"model":"m-1","usage":{"input_tokens":5}}}`
	}
	var b strings.Builder
	b.WriteString(first + "\n")
	for b.Len() < 3*mb {
		b.WriteString(other + "\n")
	}
	b.WriteString(last + "\n")
	p := filepath.Join(tb.TempDir(), "session.jsonl")
	if err := os.WriteFile(p, []byte(b.String()), 0o600); err != nil {
		tb.Fatal(err)
	}
	return p
}

func benchAgentSettings(b *testing.B, format string) {
	tr := &Transcript{Path: settingsTranscript(b, format), Format: format}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		s, err := tr.AgentSettings()
		if err != nil || s.ContextTokens == nil || *s.ContextTokens != 5 {
			b.Fatal(s, err)
		}
	}
}

func BenchmarkAgentSettingsPi(b *testing.B)     { benchAgentSettings(b, "pi") }
func BenchmarkAgentSettingsAgy(b *testing.B)    { benchAgentSettings(b, "agy") }
func BenchmarkAgentSettingsClaude(b *testing.B) { benchAgentSettings(b, "claude") }

// TestAgentSettingsReadIsKept: an open chat asks on every growth of its
// transcript, so the 2 MB it looks through are read into a kept buffer, and
// lines that say nothing of the settings are neither copied nor parsed.
func TestAgentSettingsReadIsKept(t *testing.T) {
	for _, format := range []string{"pi", "agy", "claude"} {
		r := testing.Benchmark(func(b *testing.B) { benchAgentSettings(b, format) })
		if r.N == 0 {
			t.Fatalf("%s: the settings were not read", format)
		}
		if n := r.AllocedBytesPerOp(); n > 400*1024 {
			t.Errorf("%s: %d bytes for one look, the end of the transcript is %d", format, n, settingsTail)
		}
	}
}
