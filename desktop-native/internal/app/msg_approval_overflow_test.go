package app

import (
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestMsgApprovalActionAndBody(t *testing.T) {
	i18n.SetLanguage("en")
	longScript := strings.Repeat("Write-Output 'approval test'\n", 110) + "Write-Output 'END'"
	longOneLine := strings.Repeat("echo hello; ", 20)

	// Short single-line ACP toolName stays "Use <tool>" as before.
	shortACP := &api.ApprovalRequest{
		Source:   "acp",
		Title:    "Allow ACP Tool Permission?",
		Message:  "ACP requested permission for tool: Bash\nKind: execute",
		Metadata: map[string]any{"toolName": "Bash", "kind": "execute"},
	}
	if got := msgApprovalAction(shortACP); got != "Use Bash" {
		t.Fatalf("short ACP action = %q, want %q", got, "Use Bash")
	}
	if got := msgApprovalBody(shortACP, nil); got != shortACP.Message {
		t.Fatalf("short ACP body = %q, want original message", got)
	}

	// Multi-line ACP execute command becomes "Run a command" and keeps full message without duplication.
	execACP := &api.ApprovalRequest{
		Source:   "acp",
		Title:    "Allow ACP Tool Permission?",
		Message:  "ACP requested permission for tool: " + longScript + "\nKind: execute",
		Metadata: map[string]any{"toolName": longScript, "kind": "execute"},
	}
	if got := msgApprovalAction(execACP); got != "Run a command" {
		t.Fatalf("multiline ACP execute action = %q, want %q", got, "Run a command")
	}
	if got := msgApprovalBody(execACP, nil); got != execACP.Message || strings.Count(got, "Write-Output 'END'") != 1 {
		t.Fatalf("multiline ACP execute body should keep message without duplicating script (count=%d)", strings.Count(got, "Write-Output 'END'"))
	}

	// Multi-line ACP non-execute kind uses the short kind in the header.
	editACP := &api.ApprovalRequest{
		Source:   "acp",
		Metadata: map[string]any{"toolName": longScript, "kind": "edit"},
	}
	if got := msgApprovalAction(editACP); got != "Use edit" {
		t.Fatalf("multiline ACP edit action = %q, want %q", got, "Use edit")
	}
	if got := msgApprovalBody(editACP, nil); got != longScript {
		t.Fatalf("multiline ACP edit body missing full toolName script")
	}

	// Multi-line ACP without kind or message (synthetic #318 repro) falls back to concise header + full body.
	noKindACP := &api.ApprovalRequest{
		Source:   "acp",
		Metadata: map[string]any{"toolName": longScript},
	}
	if got := msgApprovalAction(noKindACP); got != "Tool permission required" {
		t.Fatalf("multiline ACP without kind action = %q, want %q", got, "Tool permission required")
	}
	if got := msgApprovalBody(noKindACP, nil); got != longScript {
		t.Fatalf("multiline ACP without message should expose full toolName in body")
	}

	// Single-line overly long ACP toolName is also kept out of the header.
	oneLineACP := &api.ApprovalRequest{
		Source:   "acp",
		Metadata: map[string]any{"toolName": longOneLine, "kind": "execute"},
	}
	if got := msgApprovalAction(oneLineACP); got != "Run a command" {
		t.Fatalf("long single-line ACP action = %q, want %q", got, "Run a command")
	}
	if got := msgApprovalBody(oneLineACP, nil); got != strings.TrimSpace(longOneLine) {
		t.Fatalf("long single-line ACP body = %q", got)
	}

	// Non-ACP request with a huge multi-line Title keeps header short and puts Title in body.
	hugeTitle := &api.ApprovalRequest{
		Source: "mcp",
		Title:  longScript,
	}
	if got := msgApprovalAction(hugeTitle); got != "Tool permission required" {
		t.Fatalf("huge title action = %q, want %q", got, "Tool permission required")
	}
	if got := msgApprovalBody(hugeTitle, nil); got != longScript {
		t.Fatalf("huge title body missing full title")
	}
}

// Issue #318: when an ACP agent puts a multi-line command (~3,000 chars) into
// toolCall.title (stored as metadata.toolName), the approval card must keep a
// compact header, place the full command in a scrollable selectable detail
// box, and keep Deny / Allow visible above the composer at 100% zoom.
func TestACPApprovalMultilineToolNameKeepsActionsVisible(t *testing.T) {
	i18n.SetLanguage("en")
	script := strings.Repeat("Write-Output 'approval test'\n", 110) + "Write-Output 'FINAL_LINE_111'"

	cases := []struct {
		name       string
		req        api.ApprovalRequest
		wantAction string
		wantEnd    string
	}{
		{
			name: "synthetic ACP metadata toolName without message",
			req: api.ApprovalRequest{
				RequestID: "req-1",
				Source:    "acp",
				ThreadID:  "t1",
				Title:     "Allow ACP Tool Permission?",
				Metadata:  map[string]any{"toolName": script},
			},
			wantAction: "Tool permission required",
			wantEnd:    "FINAL_LINE_111",
		},
		{
			name: "real ACP execute request with kind and message",
			req: api.ApprovalRequest{
				RequestID:    "req-2",
				Source:       "acp",
				ThreadID:     "t1",
				Title:        "Allow ACP Tool Permission?",
				Message:      "ACP requested permission for tool: " + script + "\nKind: execute",
				ConfirmLabel: "Allow",
				CancelLabel:  "Deny",
				Metadata:     map[string]any{"toolName": script, "kind": "execute"},
			},
			wantAction: "Run a command",
			wantEnd:    "FINAL_LINE_111",
		},
		{
			name: "single-line very long ACP toolName",
			req: api.ApprovalRequest{
				RequestID: "req-3",
				Source:    "acp",
				ThreadID:  "t1",
				Title:     "Allow ACP Tool Permission?",
				Metadata:  map[string]any{"toolName": strings.Repeat("echo hello; ", 80) + "echo END_TOKEN", "kind": "execute"},
			},
			wantAction: "Run a command",
			wantEnd:    "END_TOKEN",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			a, ts := liveApp()
			ts.data.Messages = []api.Message{mustMsg("u1", "user", "Run the PowerShell check", 0)}
			s := a.msgPending()
			s.approvals = []api.ApprovalRequest{tc.req}

			const W, H, composerH = 900, 640, 110
			view := func(c *ui.Context) {
				pl := a.palette(c)
				ui.Column(c).Fill().Background(pl.Background).Children(func() {
					a.chat(c, pl, ts)
					ui.Column(c).Height(composerH).Shrink(0) // composer
				})
			}
			tt := ui.NewTester(view, W, H)
			for i := 0; i < 4; i++ {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}

			allow, okAllow := tt.Find("Allow")
			deny, okDeny := tt.Find("Deny")
			if !okAllow || !okDeny {
				t.Fatalf("missing buttons (allow=%v deny=%v); texts=%q", okAllow, okDeny, strings.Join(tt.Texts(), " | "))
			}
			if allow.W <= 0 || allow.H <= 0 || allow.Y < 0 || allow.Y+allow.H > H-composerH {
				t.Fatalf("Allow button %+v runs off viewport or under composer (limit %.0f)", allow, float32(H-composerH))
			}
			if deny.W <= 0 || deny.H <= 0 || deny.Y < 0 || deny.Y+deny.H > H-composerH {
				t.Fatalf("Deny button %+v runs off viewport or under composer (limit %.0f)", deny, float32(H-composerH))
			}

			who, okWho := tt.Find("Alma wants to")
			if !okWho {
				t.Fatalf("missing header 'Alma wants to'; texts=%q", strings.Join(tt.Texts(), " | "))
			}
			if who.Y < 0 {
				t.Fatalf("approval card header %+v scrolled off the top (card too tall)", who)
			}
			act, okAct := tt.Find(tc.wantAction)
			if !okAct {
				t.Fatalf("missing concise header %q; texts=%q", tc.wantAction, strings.Join(tt.Texts(), " | "))
			}
			if act.H > 45 {
				t.Fatalf("header %q too tall: %+v", tc.wantAction, act)
			}
			if cardH := (allow.Y + allow.H) - who.Y; cardH > 360 {
				t.Fatalf("approval card too tall: %.0f px (who=%+v allow=%+v)", cardH, who, allow)
			}

			// Full command must be present inside the scrollable detail box.
			fullTexts := strings.Join(tt.Texts(), "\n")
			if !strings.Contains(fullTexts, tc.wantEnd) {
				t.Fatalf("end of command (%q) missing from approval card detail body", tc.wantEnd)
			}

			// Scrolling inside the command detail box keeps Deny / Allow pinned in view and clickable.
			midX := act.X + 40
			midY := (act.Y + act.H + allow.Y) / 2
			for i := 0; i < 6; i++ {
				tt.Scroll(midX, midY, 0, -240)
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
			allowAfter, ok := tt.Find("Allow")
			if !ok || allowAfter.W <= 0 || allowAfter.Y+allowAfter.H > H-composerH {
				t.Fatalf("Allow after scrolling detail box: ok=%v rect=%+v", ok, allowAfter)
			}
			if err := tt.Click("Allow"); err != nil {
				t.Fatalf("click Allow: %v", err)
			}
		})
	}
}

// Standalone msgPendingFooter (at Issue #318's 1340x1130 viewport) and
// botIMApprovals with multiple stacked multi-line ACP cards must keep Deny /
// Allow visible above the composer.
func TestPendingFooterStandaloneAndBotIMKeepActionsVisible(t *testing.T) {
	i18n.SetLanguage("en")
	script := strings.Repeat("Write-Output 'approval test'\n", 110)

	t.Run("standalone msgPendingFooter at 1340x1130", func(t *testing.T) {
		a, ts := liveApp()
		ts.data.Messages = []api.Message{mustMsg("u1", "user", "hi", 0)}
		a.msgPending().approvals = []api.ApprovalRequest{{
			RequestID: "req-standalone",
			Source:    "acp",
			ThreadID:  ts.id,
			Metadata:  map[string]any{"toolName": script},
		}}

		const W, H, composerH = 1340, 1130, 110
		view := func(c *ui.Context) {
			pl := a.palette(c)
			ui.Column(c).Fill().Background(pl.Background).Children(func() {
				ui.Column(c).Grow(1).MinHeight(0)
				ui.Column(c).Shrink(0).Children(func() {
					a.msgPendingFooter(c, pl, ts)
					ui.Column(c).Height(composerH)
				})
			})
		}
		tt := ui.NewTester(view, W, H)
		for i := 0; i < 3; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}

		allow, okAllow := tt.Find("Allow")
		deny, okDeny := tt.Find("Deny")
		if !okAllow || !okDeny {
			t.Fatalf("missing Deny/Allow (deny=%v allow=%v)", okDeny, okAllow)
		}
		if allow.W <= 0 || allow.H <= 0 || allow.Y < 0 || allow.Y+allow.H > H-composerH {
			t.Fatalf("standalone footer Allow %+v runs under composer (limit %.0f)", allow, float32(H-composerH))
		}
		if deny.W <= 0 || deny.H <= 0 || deny.Y < 0 || deny.Y+deny.H > H-composerH {
			t.Fatalf("standalone footer Deny %+v runs under composer (limit %.0f)", deny, float32(H-composerH))
		}
		if err := tt.Click("Allow"); err != nil {
			t.Fatalf("click Allow: %v", err)
		}
	})

	t.Run("botIMApprovals bounded with multiple long ACP approvals", func(t *testing.T) {
		a, ts := liveApp()
		ts.data.Messages = []api.Message{mustMsg("u1", "user", "hi", 0)}
		a.msgPending().approvals = []api.ApprovalRequest{
			{RequestID: "req-b1", Source: "acp", ThreadID: ts.id, Metadata: map[string]any{"toolName": script, "kind": "execute"}},
			{RequestID: "req-b2", Source: "acp", ThreadID: ts.id, Metadata: map[string]any{"toolName": script, "kind": "execute"}},
			{RequestID: "req-b3", Source: "acp", ThreadID: ts.id, Metadata: map[string]any{"toolName": script, "kind": "execute"}},
		}

		const W, H, composerH = 900, 640, 110
		view := func(c *ui.Context) {
			pl := a.palette(c)
			ui.Column(c).Fill().Background(pl.Background).Children(func() {
				ui.Column(c).Grow(1).MinHeight(0)
				a.botIMApprovals(c, pl, ts)
				ui.Column(c).Height(composerH).Shrink(0)
			})
		}
		tt := ui.NewTester(view, W, H)
		for i := 0; i < 3; i++ {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}

		allow, ok := tt.Find("Allow")
		if !ok || allow.W <= 0 || allow.H <= 0 || allow.Y < 0 || allow.Y+allow.H > H-composerH {
			t.Fatalf("botIMApprovals first card Allow %+v out of bounds (limit %.0f)", allow, float32(H-composerH))
		}
		if err := tt.Click("Allow"); err != nil {
			t.Fatalf("click Allow in botIMApprovals: %v", err)
		}
	})
}
