package app

import (
	"image/png"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestHdcNoticeEventCard(t *testing.T) {
	a := New()
	end1 := time.Date(2026, 12, 16, 10, 2, 31, 0, time.UTC)
	end2 := time.Date(2026, 12, 16, 9, 30, 47, 0, time.UTC)
	end3 := time.Date(2026, 12, 16, 10, 30, 17, 0, time.UTC)
	end4 := time.Date(2026, 12, 16, 10, 42, 0, 0, time.UTC)

	items := []herdr.ChatItem{
		{
			ID:   "n1",
			Kind: herdr.KindNotice,
			Time: end1,
			Text: `Agent "Wave1Systemd" finished`,
			Tool: &herdr.ToolCall{
				ID:        "Wave1Systemd",
				Name:      "Agent",
				Input:     map[string]any{"agent": "task", "model": "magpie/auto/gemini-4-neon:high"},
				Result:    "### Root Cause\nIn `daemon.go:529`, `RenderSystemdUnit` rendered `WorkingDirectory=` with quotes.\n\n- Removed extra quotes\n- Added regression test `TestRenderSystemdUnit`",
				Done:      true,
				StartedAt: end1.Add(-(26*time.Minute + 57*time.Second)),
			},
		},
		{
			ID:   "n2",
			Kind: herdr.KindNotice,
			Time: end2,
			Text: `Background command "Checking remaining Swift compile errors on Xcode 26.2" completed`,
			Tool: &herdr.ToolCall{
				ID:        "xcodebuild-build",
				Name:      "Bash",
				Input:     map[string]any{"command": `xcodebuild build-for-testing -project Alma.xcodeproj -scheme Alma 2>&1 | grep -n "error:"`},
				Result:    "(no output, exit code 0)",
				Done:      true,
				StartedAt: end2.Add(-(2*time.Minute + 3*time.Second)),
			},
		},
		{
			ID:   "n3",
			Kind: herdr.KindNotice,
			Time: end3,
			Text: `Background task "Send real-time Discord ack replies in #bug-report" failed`,
			Tool: &herdr.ToolCall{
				ID:        "send-real",
				Name:      "Eval",
				Result:    "[timed out after 180s; kernel interrupted, state kept]\nSENT reply to Fu Hsi: OK\nKeyboardInterrupt: Execution interrupted",
				IsError:   true,
				Done:      true,
				StartedAt: end3.Add(-3 * time.Minute),
			},
		},
		{
			ID:   "n4",
			Kind: herdr.KindNotice,
			Time: end4,
			Text: `Monitor "Late diagnostics: ChatCollectionView.swift (1 error(s))" failed`,
			Tool: &herdr.ToolCall{
				ID:      "n4",
				Name:    "Diagnostics",
				Result:  "ChatCollectionView.swift:12:8 [error] [SourceKit] No such module 'UIKit'",
				IsError: true,
				Done:    true,
			},
		},
		{
			ID:   "n5",
			Kind: herdr.KindNotice,
			Time: end4,
			Text: "Context compacted",
		},
	}

	ps := &hdcPaneSt{open: map[string]bool{}}

	render := func(dark bool) *ui.Tester {
		p := theme.Light()
		if dark {
			p = theme.Dark()
		}
		return ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(p.Background).Padding(24).Gap(12).Children(func() {
				for i := range items {
					it := &items[i]
					ui.Column(c.Key(it.ID)).FillWidth().Children(func() {
						a.hdcNotice(c, p, ps, it)
					})
				}
			})
		}, 760, 760)
	}

	// Collapsed state in dark mode.
	ttDark := render(true)
	ttDark.Frame()
	for _, want := range []string{
		"Wave1Systemd", "task", "gemini-4-neon:high", "26m 57s",
		"Checking remaining Swift compile errors on Xcode 26.2", "2m 03s",
		"Send real-time Discord ack replies in #bug-report", "3m 00s",
		"Late diagnostics: ChatCollectionView.swift (1 error(s))",
		"Context compacted",
	} {
		if !ttDark.HasText(want) {
			t.Fatalf("missing collapsed text %q; got %v", want, ttDark.Texts())
		}
	}
	if ttDark.HasText("Root Cause") {
		t.Fatalf("expected agent report to start collapsed, got %v", ttDark.Texts())
	}
	hdcNoticeShot(t, ttDark, "dark-collapsed")

	// Expand agent + bash + failed eval cards in a fresh tester so reveal starts open.
	ps.open["event:n1"] = true
	ps.open["event:n2"] = true
	ps.open["event:n3"] = true
	ttDarkOpen := render(true)
	ttDarkOpen.Frame()
	for _, want := range []string{"Root Cause", "(no output, exit code 0)", "KeyboardInterrupt: Execution interrupted"} {
		if !ttDarkOpen.HasText(want) {
			t.Fatalf("missing expanded text %q; got %v", want, ttDarkOpen.Texts())
		}
	}
	hdcNoticeShot(t, ttDarkOpen, "dark-expanded")

	// Light mode with n1 expanded and rest collapsed.
	ps.open = map[string]bool{"event:n1": true}
	ttLight := render(false)
	for range 20 {
		ttLight.Frame()
	}
	hdcNoticeShot(t, ttLight, "light-mixed")
}

// A summary Codex wrote down when it compacted the context on the computer is
// closed under the marker until asked for (X: elespitter).
func TestHdcCompactedSummaryFolds(t *testing.T) {
	a := New()
	ps := &hdcPaneSt{open: map[string]bool{}}
	items := []herdr.ChatItem{
		{ID: "a1", Kind: herdr.KindNotice, Text: "Context compacted"},
		{ID: "a2", Kind: herdr.KindNotice, Text: "Context compacted", Summary: "## Handoff summary\n\n- Goal: rename the helper in `util.go`.\n- Done: the callers are changed.\n- Next: run the tests.\n\nThe user wants no other change."},
	}
	for _, dark := range []bool{true, false} {
		p, name := theme.Light(), "compacted-light"
		if dark {
			p, name = theme.Dark(), "compacted-dark"
		}
		clear(ps.open)
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Fill().Background(p.Background).Padding(24).Gap(18).Children(func() {
				for i := range items {
					ui.Column(c.Key(items[i].ID)).FillWidth().Children(func() { a.hdcNotice(c, p, ps, &items[i]) })
				}
			})
		}, 760, 320)
		settle := func() {
			for range 40 {
				tt.Advance(16 * time.Millisecond)
				tt.Frame()
			}
		}
		settle()
		if tt.HasText("Next: run the tests.") {
			t.Fatalf("the summary is open before anybody asked: %q", tt.Texts())
		}
		marks := tt.FindAll("Context compacted")
		if len(marks) < 2 {
			t.Fatalf("want both markers, got %q", tt.Texts())
		}
		hdcNoticeShot(t, tt, name+"-closed")
		last := marks[len(marks)-1]
		tt.ClickAt(last.X+last.W/2, last.Y+last.H/2)
		settle()
		if !tt.HasText("Next: run the tests.") {
			t.Fatalf("a click did not open the summary: %q", tt.Texts())
		}
		hdcNoticeShot(t, tt, name+"-open")
		// The marker without a summary has nothing to open.
		tt.ClickAt(marks[0].X+marks[0].W/2, marks[0].Y+marks[0].H/2)
		settle()
		if len(ps.open) != 1 {
			t.Fatalf("the plain marker opened something: %v", ps.open)
		}
		tt.ClickAt(last.X+last.W/2, last.Y+last.H/2)
		settle()
		if tt.HasText("Next: run the tests.") {
			t.Fatalf("a second click did not close it: %q", tt.Texts())
		}
	}
}

func hdcNoticeShot(t *testing.T, tt *ui.Tester, name string) {
	t.Helper()
	dir := os.Getenv("ALMA_HDC_NOTICE_SHOTS")
	if dir == "" {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	f, err := os.Create(filepath.Join(dir, name+".png"))
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if err := png.Encode(f, tt.Image()); err != nil {
		t.Fatal(err)
	}
}
