//go:build e2e

package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

const msgChromePara = "The quick brown fox jumps over the lazy dog near the river bank at dawn."

// msgChromeSeed is a reply that used, created and deleted memories, with
// usage, selected tools and skills, and two English paragraphs.
const msgChromeSeed = `{"id": "msg-c-{S}", "title": "Chrome", "model": "fake:fake-1", "metadata": {"activePath": ["msg-c1-{S}", "msg-c2-{S}"]}, "createdAt": "2026-10-30T11:00:00.000Z", "updatedAt": "2026-10-30T11:00:20.000Z", "messages": [` +
	`{"id": "msg-c1-{S}", "role": "user", "parts": [{"type": "text", "text": "Tell me a pangram, please."}], "_parentId": null, "_depth": 0, "_metadata": {}, "_createdAt": "2026-10-30T11:00:00.000Z"}, ` +
	`{"id": "msg-c2-{S}", "role": "assistant", "parts": [{"type": "step-start"}, {"type": "text", "text": "` + msgChromePara + `\n\nA second paragraph explains how the selection toolbar works in this chat window.", "state": "done"}], "_parentId": "msg-c1-{S}", "_depth": 1, ` +
	`"_metadata": {"model": "fake:fake-1", "usage": {"inputTokens": 12345, "outputTokens": 678, "cachedInputTokens": 9000, "cacheWriteInputTokens": 100, "totalTokens": 13023, "timeToFirstTokenMs": 850, "tokensPerSecond": 42.5}, ` +
	`"usedMemories": [{"id": "m1", "content": "The user likes short, concrete answers."}, {"id": "m2", "content": "Prefers examples in English."}], ` +
	`"createdMemories": [{"id": "m3", "content": "Asked for a pangram on 30 Oct."}], "deletedMemories": [{"id": "m4", "content": "Old note about long answers."}], ` +
	`"autoSelectedTools": ["Bash", "Read"], "autoSelectedSkillNames": ["web-search"], ` +
	`"autoSelection": {"tools": {"model": "fake:fake-mini", "ms": 840, "waitMs": 2000, "outcome": "picked"}, "skills": {"model": "fake:fake-mini", "ms": 2003, "waitMs": 2000, "outcome": "timeout"}}}, "_createdAt": "2026-10-30T11:00:02.000Z"}]}`

// TestE2EMsgChrome shoots the memory popover, the Usage and Context
// popovers off the more menu, the selection toolbar, its translating pill,
// an inline translation and the snippet dialog.
func TestE2EMsgChrome(t *testing.T) {
	seed := `{"threads": [` + strings.ReplaceAll(msgChromeSeed, "{S}", "light") + `, ` + strings.ReplaceAll(msgChromeSeed, "{S}", "dark") + `]}`
	a, p, tt, _ := msgE2EStart(t, seed)
	defer a.Close()
	if a.settingsTree == nil {
		a.settingsTree = map[string]any{}
	}
	gen, _ := a.settingsTree["general"].(map[string]any)
	if gen == nil {
		gen = map[string]any{}
		a.settingsTree["general"] = gen
	}
	gen["translateTo"] = "zh"
	chat, _ := a.settingsTree["chat"].(map[string]any)
	if chat == nil {
		chat = map[string]any{}
		a.settingsTree["chat"] = chat
	}
	chat["selectionActions"] = []any{map[string]any{"label": "Explain", "prompt": "Explain this"}}
	for _, scheme := range []string{"light", "dark"} {
		a.themeSetting = scheme
		tt.SetDark(scheme == "dark")
		sh := func(name string) { shot(t, tt, scheme+"-"+name) }
		rest := func() {
			tt.Move(640, 20)
			tt.Advance(700 * time.Millisecond)
		}
		id, mid := "msg-c-"+scheme, "msg-c2-"+scheme
		a.msgUI = msgUIState{}
		a.openThread(id)
		p.until(t, id, 10*time.Second, tt, func() bool {
			ts := a.states[id]
			return ts != nil && ts.data != nil && len(ts.data.Messages) == 2
		})
		rest()
		para, ok := tt.Find(msgChromePara)
		if !ok {
			t.Fatalf("%s: paragraph not found; texts %q", scheme, tt.Texts())
		}

		// The memory popover, off the Brain button.
		tt.Move(para.X+20, para.Y+para.H/2)
		tt.Advance(400 * time.Millisecond)
		mem, ok := tt.Find("Memory")
		if !ok {
			t.Fatalf("%s: no memory button", scheme)
		}
		tt.Move(mem.X+mem.W/2, mem.Y+mem.H/2)
		tt.Advance(400 * time.Millisecond)
		if !tt.HasText("Used Memories") {
			t.Errorf("%s: memory popover not shown", scheme)
		}
		sh("chrome-memory")
		rest()
		tt.Advance(400 * time.Millisecond)
		if tt.HasText("Used Memories") {
			t.Errorf("%s: memory popover did not close (focused %v, memMsg %q)", scheme, tt.Focused("Memory"), a.msgChrome().memMsg)
		}

		// Usage and Context off the more menu.
		for _, row := range []string{"Usage", "Context"} {
			tt.Move(para.X+20, para.Y+para.H/2)
			tt.Advance(300 * time.Millisecond)
			if mores := tt.FindAll("More"); len(mores) > 0 {
				m := mores[len(mores)-1] // the reply's
				tt.ClickAt(m.X+m.W/2, m.Y+m.H/2)
			} else {
				a.msgMenu = mid
			}
			if row == "Usage" {
				// The menu shows where it rests from its first visible
				// frame: it is placed by its measured height, not the
				// fallback, and only rides the reveal's small offset.
				tt.Advance(16 * time.Millisecond)
				tt.Advance(16 * time.Millisecond)
				if early, ok := tt.Find("Copy as Markdown"); ok {
					tt.Advance(400 * time.Millisecond)
					if late, ok := tt.Find("Copy as Markdown"); ok {
						if d := late.Y - early.Y; d > msgMenuOffset+2 || d < -msgMenuOffset-2 {
							t.Errorf("%s: the menu moved %.0fpx after it showed (%.0f → %.0f)", scheme, d, early.Y, late.Y)
						}
					}
				}
			}
			tt.Advance(400 * time.Millisecond)
			for i := 0; i < 20; i++ {
				if _, ok := tt.Find(row); ok {
					break
				}
				tt.Advance(100 * time.Millisecond)
			}
			r, ok := tt.Find(row)
			if !ok {
				t.Errorf("%s: no %s row (menu %q; texts %q)", scheme, row, a.msgMenu, tt.Texts())
				continue
			}
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
			tt.Advance(400 * time.Millisecond)
			if row == "Context" && (!tt.HasText("fake-mini · 0.8s") || !tt.HasText("fake-mini · No answer in 2s")) {
				t.Errorf("%s: no auto selection rows in the Context popover (texts %q)", scheme, tt.Texts())
			}
			sh("chrome-" + strings.ToLower(row))
			a.msgMenu = ""
			rest()
		}

		// The selection toolbar over a dragged selection.
		sel := func() {
			para, _ = tt.Find(msgChromePara)
			y := para.Y + para.H/2
			tt.Press(para.X+1, y)
			tt.Move(para.X+para.W/2, y)
			tt.Move(para.X+para.W-1, y)
			tt.Release(para.X+para.W-1, y)
			tt.Advance(300 * time.Millisecond)
		}
		sel()
		if !a.msgChrome().sel.open {
			t.Errorf("%s: toolbar not open", scheme)
		}
		sh("chrome-toolbar")

		// Translate: the busy pill, then the reply or its error.
		if err := tt.Click("Translate"); err != nil {
			t.Errorf("%s: %v", scheme, err)
		}
		tt.Frame()
		sh("chrome-translating")
		p.until(t, "translate", 70*time.Second, tt, func() bool { return !a.msgChrome().sel.busy })
		tt.Advance(300 * time.Millisecond)
		sh("chrome-translate-result")
		if len(a.msgChrome().trans) == 0 {
			// No tool model in the sandbox: show the in-place render.
			a.msgAddTranslation(mid, msgChromePara, 0, len([]rune(msgChromePara)), "敏捷的棕色狐狸在黎明时分跳过了河岸边的懒狗。")
		}
		rest()
		sh("chrome-translated")
		r, ok := tt.Find(a.msgChrome().trans[0].text)
		r.W = 40 // the paragraph's box: aim at the translated run's start
		if ok {
			tt.Move(r.X+r.W/2, r.Y+r.H/2)
			tt.Advance(700 * time.Millisecond)
			sh("chrome-translated-hover")
			if tt.Cursor() != ui.CursorPointer {
				t.Logf("%s: cursor over translation %v", scheme, tt.Cursor())
			}
			tt.ClickAt(r.X+r.W/2, r.Y+r.H/2)
			tt.Advance(300 * time.Millisecond)
			if len(a.msgChrome().trans) != 0 {
				t.Errorf("%s: click did not revert (at %v; texts %q)", scheme, r, tt.Texts())
			}
		} else {
			t.Errorf("%s: translated text not found", scheme)
		}
		a.msgChrome().trans = nil
		rest()

		// Mention selection: the snippet dialog.
		sel()
		if err := tt.Click("Mention selection"); err != nil {
			t.Errorf("%s: %v", scheme, err)
		}
		tt.Advance(400 * time.Millisecond)
		if !a.msgChrome().snip.open {
			t.Errorf("%s: snippet dialog not open", scheme)
		}
		sh("chrome-snippet")
		a.msgChrome().snip.open = false
		rest()
	}
}
