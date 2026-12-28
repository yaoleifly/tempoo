//go:build e2e

package app

// An agent's thinking reads as Markdown, as Alma's own does: its **bold**
// headings bold, no asterisks ("Reasoning 内容没有Markdown渲染").

import (
	"encoding/json"
	"strings"
	"testing"
)

const hdcThinkMDText = "**Measuring Prompt Cache**\n\nI'm analyzing the latest `prometheus` metrics.\n\n**Assessing Cache Effectiveness**\n\nThe hit rate is 98.3%."

func TestE2EHdcThinkingMarkdown(t *testing.T) {
	hdcE2EFixture = func(fx *hdcFixture) {
		items := []any{
			map[string]any{"id": "u1", "kind": "user", "text": "How is the cache?", "time": "2026-11-02T09:00:00Z"},
			map[string]any{"id": "k1", "kind": "thinking", "text": hdcThinkMDText, "time": "2026-11-02T09:00:36Z"},
			map[string]any{"id": "a1", "kind": "assistant", "text": "Done.", "time": "2026-11-02T09:00:40Z"},
		}
		var chat map[string]any
		json.Unmarshal(fx.Chats["p2"], &chat)
		chat["page"] = map[string]any{"start": 0, "end": len(items), "items": items}
		fx.Chats["p2"], _ = json.Marshal(chat)
	}
	t.Cleanup(func() { hdcE2EFixture = nil })
	for _, dark := range []bool{false, true} {
		t.Run(map[bool]string{false: "light", true: "dark"}[dark], func(t *testing.T) { hdcThinkMDCase(t, dark) })
	}
}

func hdcThinkMDCase(t *testing.T, dark bool) {
	{
		e := hdcE2ESetup(t, dark)
		tt := e.tt
		e.cur = "p2"
		tt.Frame()
		e.until(t, "p2 transcript", func() bool { return tt.HasText("Done.") })
		for _, ps := range e.a.hdcSt().panes {
			for _, k := range hdcStepRunKeys(ps) {
				ps.open[k] = true
			}
			ps.open["think:k1"] = true
		}
		e.idle(600 * 1e6)
		texts := strings.Join(tt.Texts(), "\n")
		if !strings.Contains(texts, "Measuring Prompt Cache") || !strings.Contains(texts, "98.3%") {
			t.Fatalf("the thinking is not open: %v", tt.Texts())
		}
		if strings.Contains(texts, "**") || strings.Contains(texts, "`prometheus`") {
			t.Fatalf("the thinking shows its Markdown marks: %v", tt.Texts())
		}
		shot(t, tt, map[bool]string{false: "hdc-thinkmd-light", true: "hdc-thinkmd-dark"}[dark])
	}
}
