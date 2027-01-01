//go:build e2e

package app

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// w6Lines is n numbered lines of Go-ish code.
func w6Lines(n int, tag string) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		fmt.Fprintf(&b, "\tx%d := compute(%d, %q) // %s step %d\n", i, i, tag, tag, i)
	}
	return b.String()
}

func w6Seed() string {
	var threads []any
	big := strings.Repeat("line of a long build log: compiling package internal/app ok\n", 340)    // ~20 KB
	huge := strings.Repeat("match: src/components/Chat.tsx:120: const value = compute(x)\n", 1000) // ~62 KB
	for _, s := range []string{"light", "dark"} {
		threads = append(threads,
			msgToolsThread("w6-big-"+s, "Show me the log.", []map[string]any{
				{"type": "tool-Read", "toolCallId": "w6-big-" + s, "state": "output-available",
					"input": map[string]any{"file_path": "build.log"}, "output": big},
			}),
			msgToolsThread("w6-huge-"+s, "Grep it.", []map[string]any{
				{"type": "tool-Grep", "toolCallId": "w6-huge-" + s, "state": "output-available",
					"input": map[string]any{"pattern": "compute"}, "output": huge},
			}),
			msgToolsThread("w6-skill-"+s, "Use the skill.", []map[string]any{
				{"type": "tool-Skill", "toolCallId": "w6-skill-" + s, "state": "output-available",
					"input":  map[string]any{"skill": "header-typography"},
					"output": "# Header typography\n\nUse **font-semibold** for `h1`.\n\n- Audit every heading\n- Keep the rest unchanged"},
			}),
			msgToolsThread("w6-edit-"+s, "Edit the file.", []map[string]any{
				{"type": "tool-Edit", "toolCallId": "w6-edit-" + s, "state": "output-available",
					"input": map[string]any{"file_path": "src/app.go", "old_string": w6Lines(3, "old"),
						"new_string": w6Lines(36, "new")},
					"output": map[string]any{"file_path": "src/app.go", "replacements": 1, "start_line": 120}},
			}),
			msgToolsThread("w6-acp-"+s, "Patch it.", []map[string]any{
				{"type": "dynamic-tool", "toolName": "edit_file", "toolCallId": "w6-acp-" + s, "state": "output-available",
					"input": map[string]any{"path": "src/main.go"},
					"output": []any{map[string]any{"type": "diff", "path": "src/main.go",
						"oldText": "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n",
						"newText": "package main\n\nimport \"fmt\"\n\n// main greets.\nfunc main() {\n\tfmt.Println(\"hello\", 42)\n}\n"}}},
			}),
			msgToolsThread("w6-ask-"+s, "Ask me.", []map[string]any{
				{"type": "tool-ask_followup_question", "toolCallId": "w6-ask-" + s, "state": "output-available",
					"input": map[string]any{"questions": []any{map[string]any{"question": "Which framework?", "header": "Stack",
						"options": []any{map[string]any{"label": "React"}, map[string]any{"label": "Vue"}}}}},
					"output": map[string]any{"answers": map[string]any{"Which framework?": "React"}}},
			}),
		)
		var long strings.Builder
		for i := 1; i <= 40; i++ {
			fmt.Fprintf(&long, "Paragraph %d of the plan, long enough to take a line of its own in the reply.\n\n", i)
		}
		threads = append(threads, msgToolsThread("w6-jump-"+s, "Plan, then delegate.", []map[string]any{
			{"type": "text", "state": "done", "text": long.String()},
			{"type": "tool-Task", "toolCallId": "w6-task-" + s, "state": "output-available",
				"input":  map[string]any{"description": "Audit the header styles", "agent_id": "explorer", "prompt": "look"},
				"output": map[string]any{"result": "Done.", "taskId": "w6t-" + s, "durationMs": 4200}},
			{"type": "text", "state": "done", "text": long.String() + "That is all."},
		}))
		id := "w6-img-" + s
		threads = append(threads, map[string]any{
			"id": id, "title": id, "model": "fake:fake-1",
			"metadata":  map[string]any{"activePath": []string{id + "-u"}},
			"createdAt": "2026-10-30T11:00:00.000Z", "updatedAt": "2026-10-30T11:00:20.000Z",
			"messages": []any{map[string]any{"id": id + "-u", "role": "user", "parts": []any{map[string]any{"type": "text", "text": "Draw a fox."}},
				"_parentId": nil, "_depth": 0, "_createdAt": "2026-10-30T11:00:00.000Z"}},
		})
	}
	b, _ := json.Marshal(map[string]any{"threads": threads})
	return string(b)
}

func w6Event(a *App, typ string, data any) {
	b, _ := json.Marshal(data)
	a.handleEvent(api.Event{Type: typ, Data: b})
}

// TestE2EW6Tools shoots the tools-and-approvals gaps: large outputs,
// Skill Markdown, Edit and ACP diffs (start_line, cap, highlight,
// follow-the-end, preview off), the ask_followup_question card, the
// image placeholder, the translated tool-model reminder and a crew jump
// landing on its Task card.
func TestE2EW6Tools(t *testing.T) {
	a, p, tt, _ := msgE2EStart(t, w6Seed())
	defer a.Close()
	ctx := context.Background()
	for _, scheme := range []string{"light", "dark"} {
		a.themeSetting = scheme
		tt.SetDark(scheme == "dark")
		sh := func(name string) { shot(t, tt, "w6-"+scheme+"-"+name) }
		rest := func() {
			tt.Move(640, 20)
			tt.Advance(700 * time.Millisecond)
		}
		open := func(id string, n int) {
			a.msgUI = msgUIState{}
			a.openThread(id)
			p.until(t, id, 10*time.Second, tt, func() bool {
				ts := a.states[id]
				return ts != nil && ts.data != nil && len(ts.data.Messages) == n
			})
		}
		expand := func(id string) {
			seg := id + "-a-activity-1"
			a.msgState().segs[seg] = &msgSegState{selected: 0, hoverPhase: -1}
			a.msgState().rows[seg+"-row-1"] = true
		}
		find := func(s string) bool {
			_, ok := tt.Find(s)
			if !ok {
				t.Errorf("%s: no %q", scheme, s)
			}
			return ok
		}
		a.toolModelDismissed = true

		// Large output: preview + size + toggle, then full.
		id := "w6-big-" + scheme
		open(id, 2)
		expand(id)
		rest()
		find("Show full output")
		sh("big")
		if err := tt.Click("Show full output"); err != nil {
			t.Error(err)
		}
		rest()
		find("Collapse output")
		sh("big-full")

		id = "w6-huge-" + scheme
		open(id, 2)
		expand(id)
		rest()
		find("Show full output (may be slow)")
		sh("huge")

		// Skill result as Markdown: the heading's # is gone.
		id = "w6-skill-" + scheme
		open(id, 2)
		expand(id)
		rest()
		find("Header typography")
		if _, ok := tt.Find("# Header typography"); ok {
			t.Errorf("%s: skill result shown raw", scheme)
		}
		sh("skill")

		// Edit diff in the rail: numbered from start_line, capped, at its end.
		id = "w6-edit-" + scheme
		open(id, 2)
		expand(id)
		rest()
		sh("edit")
		if st := w6Diffs["w6-edit-"+scheme+"|bare"]; st == nil {
			t.Errorf("%s: no diff state", scheme)
		} else {
			if len(st.lines) == 0 || st.lines[0].num != 120 {
				t.Errorf("%s: diff not numbered from 120: %+v", scheme, st.lines[:min(1, len(st.lines))])
			}
			if st.scroll.MaxY <= 0 || st.scroll.MaxY-st.scroll.Y > 1 {
				t.Errorf("%s: diff not capped/at end: %+v", scheme, st.scroll)
			}
			// A streamed edit grows: the view follows it.
			for i, pt := range a.states[id].data.Messages[1].Message.Parts {
				if pt.ToolCallID == "w6-edit-"+scheme {
					q := &a.states[id].data.Messages[1].Message.Parts[i]
					q.Input, _ = json.Marshal(map[string]any{"file_path": "src/app.go", "old_string": w6Lines(3, "old"), "new_string": w6Lines(50, "new")})
				}
			}
			a.update(func() {})
			rest()
			if st.scroll.MaxY-st.scroll.Y > 1 || len(st.lines) < 50 {
				t.Errorf("%s: grown diff not followed: %+v n=%d", scheme, st.scroll, len(st.lines))
			}
		}

		// Preview off: the summary.
		if err := a.client.UpdateSettings(ctx, map[string]any{"ui": map[string]any{"showEditDiffPreview": false}}); err != nil {
			t.Fatal(err)
		}
		p.until(t, "setting off", 10*time.Second, tt, func() bool { return !a.w6DiffSetting() })
		rest()
		find("+37 −4 lines — diff preview disabled in Settings")
		sh("edit-off")
		if err := a.client.UpdateSettings(ctx, map[string]any{"ui": map[string]any{"showEditDiffPreview": true}}); err != nil {
			t.Fatal(err)
		}
		p.until(t, "setting on", 10*time.Second, tt, func() bool { return a.w6DiffSetting() })

		// ACP diff: path bar + highlighted Go.
		id = "w6-acp-" + scheme
		open(id, 2)
		expand(id)
		rest()
		tt.Advance(400 * time.Millisecond)
		rest()
		find("File Changes")
		sh("acp")
		if st := w6Diffs["w6-acp-"+scheme+"|acp0"]; st == nil || st.hl == nil || st.lang == nil {
			t.Errorf("%s: acp diff not highlighted", scheme)
		}

		// ask_followup_question: the question card, not the tool row.
		id = "w6-ask-" + scheme
		open(id, 2)
		rest()
		find("React")
		sh("ask")

		// Image placeholder instead of Thinking….
		id = "w6-img-" + scheme
		open(id, 1)
		a.generating[id] = true
		rest()
		if _, ok := tt.Find("Thinking..."); !ok {
			t.Errorf("%s: no typing indicator before image_generating", scheme)
		}
		w6Event(a, "image_generating", map[string]any{"threadId": id, "model": "fake:img"})
		rest()
		if _, ok := tt.Find("Thinking..."); ok {
			t.Errorf("%s: typing indicator beside the placeholder", scheme)
		}
		if _, ok := tt.Find("Generating image"); !ok {
			t.Errorf("%s: no image placeholder", scheme)
		}
		sh("imagegen")
		w6Event(a, "thread_generating", map[string]any{"id": id, "isGenerating": false, "reason": "reset"})
		if w6ImageGen[a] != id {
			t.Errorf("%s: reset cleared the placeholder", scheme)
		}
		w6Event(a, "thread_generating", map[string]any{"id": id, "isGenerating": false})
		if w6ImageGen[a] != "" {
			t.Errorf("%s: completion kept the placeholder", scheme)
		}
		a.generating[id] = false

		// Tool model reminder in Chinese.
		i18n.SetLanguage("zh")
		a.toolModelKnown, a.toolModel, a.toolModelDismissed = true, "", false
		a.update(func() {})
		rest()
		find("工具模型未配置")
		sh("toolmodel-zh")
		i18n.SetLanguage("en")
		a.toolModelDismissed = true

		// Crew jump: the Task card, 40 paragraphs into the reply, lands at
		// the top of the list.
		id = "w6-jump-" + scheme
		open(id, 2)
		ts := a.states[id]
		ts.list.ScrollToEnd()
		rest()
		a.crew.jump = &cvCrewJumpReq{thread: id, task: "w6t-" + scheme, parent: id + "-a", resolved: true, deadline: time.Now().Add(5 * time.Second)}
		a.update(func() {})
		for i := 0; i < 40; i++ {
			tt.Advance(50 * time.Millisecond)
		}
		rest()
		sh("jump")
		if r, ok := tt.Find("Audit the header styles"); !ok || r.Y > 200 {
			t.Errorf("%s: task card not at the top: %+v %v", scheme, r, ok)
		}
	}
}

// TestE2EW6PendingRemote decides an approval from another client (as
// another window or iOS would): the card turns into the decision row
// from the handoff socket's resolved frame.
func TestE2EW6PendingRemote(t *testing.T) {
	a, p, tt, has := msgE2EStart(t, w6Seed())
	defer a.Close()
	for _, scheme := range []string{"light", "dark"} {
		a.themeSetting = scheme
		tt.SetDark(scheme == "dark")
		a.toolModelDismissed = true
		a.msgUI = msgUIState{}
		a.newChat()
		tt.Advance(100 * time.Millisecond)
		a.send("Clean the build output")
		p.until(t, "thread", 10*time.Second, tt, func() bool { return a.current != "" })
		id := a.current
		p.until(t, "approval", 20*time.Second, tt, func() bool { return a.msgPend != nil && len(a.msgPend.approvals) > 0 })
		tt.Advance(700 * time.Millisecond)
		shot(t, tt, "w6-"+scheme+"-remote-pending")
		req := a.msgPend.approvals[0]
		other := api.NewClient(os.Getenv("ALMA_E2E_URL"))
		if err := other.RespondApproval(context.Background(), req.RequestID, api.ApprovalResponse{Action: "allow_once"}); err != nil {
			t.Fatal(err)
		}
		p.until(t, "resolved frame", 10*time.Second, tt, func() bool {
			_, ok := a.msgPend.optimistic[req.ToolCallID()]
			return ok && len(a.msgPend.approvals) == 0
		})
		tt.Advance(100 * time.Millisecond)
		shot(t, tt, "w6-"+scheme+"-remote-decided")
		p.until(t, "approved reply", 20*time.Second, tt, func() bool { return has(id, "All set.") && !a.generating[id] })
		tt.Move(640, 20)
		tt.Advance(1500 * time.Millisecond)
		shot(t, tt, "w6-"+scheme+"-remote-done")
	}
}
