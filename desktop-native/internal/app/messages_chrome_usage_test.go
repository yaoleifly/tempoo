package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func usagePtr(v float64) *float64 { return &v }

func usageTestMsg(t *testing.T, id, role string, usage map[string]any) api.Message {
	t.Helper()
	meta := map[string]any{}
	if role == "assistant" {
		meta["turnEndReason"] = "stop"
	}
	if usage != nil {
		meta["usage"] = usage
	}
	metaJSON, err := json.Marshal(meta)
	if err != nil {
		t.Fatal(err)
	}
	var m api.Message
	raw := `{"id":"` + id + `","threadId":"t-usage","createdAt":"2026-12-15T10:00:00Z","metadata":` + string(metaJSON) +
		`,"message":{"id":"` + id + `","role":"` + role + `","parts":[{"type":"text","text":"Hello from ` + id + `","state":"done"}]}}`
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func TestMsgUsageTotalMs(t *testing.T) {
	cases := []struct {
		name   string
		u      msgUsageStats
		wantMs float64
		wantOK bool
	}{
		{
			name:   "ttft plus streaming",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(1200), StreamingDurationMs: usagePtr(14800)},
			wantMs: 16000,
			wantOK: true,
		},
		{
			name:   "streaming only",
			u:      msgUsageStats{StreamingDurationMs: usagePtr(4600)},
			wantMs: 4600,
			wantOK: true,
		},
		{
			name:   "ttft only",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(850)},
			wantMs: 850,
			wantOK: true,
		},
		{
			name:   "sub-second combined",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(250), StreamingDurationMs: usagePtr(600)},
			wantMs: 850,
			wantOK: true,
		},
		{
			name:   "over 60 seconds",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(2000), StreamingDurationMs: usagePtr(70000)},
			wantMs: 72000,
			wantOK: true,
		},
		{
			name:   "zero ttft plus positive streaming",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(0), StreamingDurationMs: usagePtr(1500)},
			wantMs: 1500,
			wantOK: true,
		},
		{
			name:   "positive ttft plus zero streaming",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(700), StreamingDurationMs: usagePtr(0)},
			wantMs: 700,
			wantOK: true,
		},
		{
			name:   "both zero",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(0), StreamingDurationMs: usagePtr(0)},
			wantOK: false,
		},
		{
			name:   "zero only streaming",
			u:      msgUsageStats{StreamingDurationMs: usagePtr(0)},
			wantOK: false,
		},
		{
			name:   "zero only ttft",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(0)},
			wantOK: false,
		},
		{
			name:   "negative ttft falls back to streaming",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(-50), StreamingDurationMs: usagePtr(3200)},
			wantMs: 3200,
			wantOK: true,
		},
		{
			name:   "negative streaming falls back to ttft",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(850), StreamingDurationMs: usagePtr(-10)},
			wantMs: 850,
			wantOK: true,
		},
		{
			name:   "NaN ttft falls back to streaming",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(math.NaN()), StreamingDurationMs: usagePtr(2400)},
			wantMs: 2400,
			wantOK: true,
		},
		{
			name:   "Inf streaming falls back to ttft",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(900), StreamingDurationMs: usagePtr(math.Inf(1))},
			wantMs: 900,
			wantOK: true,
		},
		{
			name:   "both negative or NaN",
			u:      msgUsageStats{TimeToFirstTokenMs: usagePtr(-1), StreamingDurationMs: usagePtr(math.NaN())},
			wantOK: false,
		},
		{
			name:   "both nil",
			u:      msgUsageStats{},
			wantOK: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := msgUsageTotalMs(tc.u)
			if ok != tc.wantOK {
				t.Fatalf("msgUsageTotalMs() ok = %v, want %v (got=%v)", ok, tc.wantOK, got)
			}
			if ok && got != tc.wantMs {
				t.Fatalf("msgUsageTotalMs() = %v, want %v", got, tc.wantMs)
			}
		})
	}
}

func TestMsgUsageFormatDurationLocales(t *testing.T) {
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)

	cases := []struct {
		ms float64
		en string
		zh string
		ja string
		ru string
		ko string
	}{
		{850, "850 ms", "850 ms", "850 ms", "850 мс", "850ms"},
		{999.4, "999 ms", "999 ms", "999 ms", "999 мс", "999ms"},
		{999.6, "1.0 s", "1.0 秒", "1.0 秒", "1.0 с", "1.0초"},
		{3200, "3.2 s", "3.2 秒", "3.2 秒", "3.2 с", "3.2초"},
		{9950, "10 s", "10 秒", "10 秒", "10 с", "10초"},
		{16000, "16 s", "16 秒", "16 秒", "16 с", "16초"},
		{59600, "1m", "1 分", "1 分", "1 мин", "1분"},
		{60000, "1m", "1 分", "1 分", "1 мин", "1분"},
		{72000, "1m 12s", "1 分 12 秒", "1 分 12 秒", "1 мин 12 с", "1분 12초"},
		{3600000, "1h", "1 小时", "1 時間", "1 ч", "1시간"},
		{3660000, "1h 1m", "1 小时 1 分", "1 時間 1 分", "1 ч 1 мин", "1시간 1분"},
	}

	for _, lang := range []string{"en", "zh", "ja", "ru", "ko"} {
		i18n.SetLanguage(lang)
		for _, tc := range cases {
			want := map[string]string{"en": tc.en, "zh": tc.zh, "ja": tc.ja, "ru": tc.ru, "ko": tc.ko}[lang]
			if got := msgFormatDuration(tc.ms); got != want {
				t.Errorf("lang=%s ms=%v: got %q, want %q", lang, tc.ms, got, want)
			}
		}
	}
}

func TestMsgUsageSummaryLocales(t *testing.T) {
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)

	full := msgUsageStats{
		InputTokens:         usagePtr(1200),
		OutputTokens:        usagePtr(340),
		TotalTokens:         usagePtr(1540),
		TimeToFirstTokenMs:  usagePtr(1200),
		StreamingDurationMs: usagePtr(14800),
		TokensPerSecond:     usagePtr(129.9),
	}
	slow := msgUsageStats{
		TimeToFirstTokenMs:  usagePtr(400),
		StreamingDurationMs: usagePtr(2800),
		TokensPerSecond:     usagePtr(8.42),
	}
	durOnly := msgUsageStats{StreamingDurationMs: usagePtr(72000)}
	tpsOnly := msgUsageStats{TokensPerSecond: usagePtr(42.5)}
	tokensOnly := msgUsageStats{TotalTokens: usagePtr(1234)}
	inOutOnly := msgUsageStats{InputTokens: usagePtr(1000), OutputTokens: usagePtr(234)}
	empty := msgUsageStats{TimeToFirstTokenMs: usagePtr(0), StreamingDurationMs: usagePtr(0), TokensPerSecond: usagePtr(0), TotalTokens: usagePtr(0)}

	type wantSet struct{ full, slow, durOnly, tpsOnly, tokensOnly, inOutOnly string }
	wants := map[string]wantSet{
		"en": {"16 s · 129.9 tok/s", "3.2 s · 8.42 tok/s", "1m 12s", "42.5 tok/s", "1,234 tokens", "1,234 tokens"},
		"zh": {"16 秒 · 129.9 tok/s", "3.2 秒 · 8.42 tok/s", "1 分 12 秒", "42.5 tok/s", "1,234 tokens", "1,234 tokens"},
		"ja": {"16 秒 · 129.9 tok/s", "3.2 秒 · 8.42 tok/s", "1 分 12 秒", "42.5 tok/s", "1,234 トークン", "1,234 トークン"},
		"ru": {"16 с · 129.9 tok/s", "3.2 с · 8.42 tok/s", "1 мин 12 с", "42.5 tok/s", "1,234 токенов", "1,234 токенов"},
		"ko": {"16초 · 129.9 tok/s", "3.2초 · 8.42 tok/s", "1분 12초", "42.5 tok/s", "토큰 1,234개", "토큰 1,234개"},
	}

	for lang, w := range wants {
		i18n.SetLanguage(lang)
		if got := msgUsageSummaryFromStats(full); got != w.full {
			t.Errorf("%s full: got %q, want %q", lang, got, w.full)
		}
		if got := msgUsageSummaryFromStats(slow); got != w.slow {
			t.Errorf("%s slow: got %q, want %q", lang, got, w.slow)
		}
		if got := msgUsageSummaryFromStats(durOnly); got != w.durOnly {
			t.Errorf("%s durOnly: got %q, want %q", lang, got, w.durOnly)
		}
		if got := msgUsageSummaryFromStats(tpsOnly); got != w.tpsOnly {
			t.Errorf("%s tpsOnly: got %q, want %q", lang, got, w.tpsOnly)
		}
		if got := msgUsageSummaryFromStats(tokensOnly); got != w.tokensOnly {
			t.Errorf("%s tokensOnly: got %q, want %q", lang, got, w.tokensOnly)
		}
		if got := msgUsageSummaryFromStats(inOutOnly); got != w.inOutOnly {
			t.Errorf("%s inOutOnly: got %q, want %q", lang, got, w.inOutOnly)
		}
		if got := msgUsageSummaryFromStats(empty); got != "" {
			t.Errorf("%s empty: got %q, want empty", lang, got)
		}
	}
}

func TestMsgUsageRowsIncludesTotalDuration(t *testing.T) {
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)
	i18n.SetLanguage("en")

	m := usageTestMsg(t, "a1", "assistant", map[string]any{
		"inputTokens":           12345,
		"outputTokens":          678,
		"cachedInputTokens":     9000,
		"cacheWriteInputTokens": 100,
		"totalTokens":           13023,
		"timeToFirstTokenMs":    850,
		"streamingDurationMs":   15150,
		"tokensPerSecond":       129.9,
	})
	rows := msgUsageRows(&m)
	want := []msgDetailRow{
		{"Input tokens", "12,345"},
		{"Output tokens", "678"},
		{"Cache read", "9,000"},
		{"Cache hit rate", "72.9%"},
		{"Cache write", "100"},
		{"Total tokens", "13,023"},
		{"Time to first token", "850 ms"},
		{"Total duration", "16 s"},
		{"Tokens / second", "129.9"},
	}
	if len(rows) != len(want) {
		t.Fatalf("rows len = %d (%v), want %d (%v)", len(rows), rows, len(want), want)
	}
	for i := range want {
		if rows[i] != want[i] {
			t.Errorf("row %d: got %+v, want %+v", i, rows[i], want[i])
		}
	}

	i18n.SetLanguage("zh")
	zhRows := msgUsageRows(&m)
	foundTotal := false
	for _, r := range zhRows {
		if r.label == "总耗时" && r.value == "16 秒" {
			foundTotal = true
		}
	}
	if !foundTotal {
		t.Fatalf("zh rows missing 总耗时=16 秒: %+v", zhRows)
	}
}

func TestMsgUsagePeakLocalesAndRows(t *testing.T) {
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)

	withPeak := msgUsageStats{
		TimeToFirstTokenMs:  usagePtr(1200),
		StreamingDurationMs: usagePtr(14800),
		TokensPerSecond:     usagePtr(129.9),
		PeakTokensPerSecond: usagePtr(185.2),
	}
	peakOnly := msgUsageStats{
		PeakTokensPerSecond: usagePtr(94.6),
	}

	wants := map[string][2]string{
		"en": {"16 s · 129.9 tok/s · peak 185.2", "peak 94.6 tok/s"},
		"zh": {"16 秒 · 129.9 tok/s · 峰值 185.2", "峰值 94.6 tok/s"},
		"ja": {"16 秒 · 129.9 tok/s · ピーク 185.2", "ピーク 94.6 tok/s"},
		"ru": {"16 с · 129.9 tok/s · пик 185.2", "пик 94.6 tok/s"},
		"ko": {"16초 · 129.9 tok/s · 최대 185.2", "최대 94.6 tok/s"},
	}
	for lang, w := range wants {
		i18n.SetLanguage(lang)
		if got := msgUsageSummaryFromStats(withPeak); got != w[0] {
			t.Errorf("%s withPeak: got %q, want %q", lang, got, w[0])
		}
		if got := msgUsageSummaryFromStats(peakOnly); got != w[1] {
			t.Errorf("%s peakOnly: got %q, want %q", lang, got, w[1])
		}
	}

	m := usageTestMsg(t, "a-peak", "assistant", map[string]any{
		"outputTokens":        678,
		"streamingDurationMs": 5000,
		"tokensPerSecond":     129.9,
		"peakTokensPerSecond": 185.2,
	})
	i18n.SetLanguage("en")
	enRows := msgUsageRows(&m)
	if len(enRows) < 2 || enRows[len(enRows)-1] != (msgDetailRow{"Peak tokens / second", "185.2"}) {
		t.Fatalf("en rows missing peak row: %+v", enRows)
	}
	i18n.SetLanguage("zh")
	zhRows := msgUsageRows(&m)
	if len(zhRows) < 2 || zhRows[len(zhRows)-1] != (msgDetailRow{"峰值 Token/秒", "185.2"}) {
		t.Fatalf("zh rows missing peak row: %+v", zhRows)
	}
}

func TestMsgInlineUsagePos(t *testing.T) {
	const (
		w    = float32(msgDetailW)
		h    = float32(180)
		edge = float32(msgDetailEdge)
		gap  = float32(msgInlineUsageGap)
	)

	// 1. Plenty of room above: placed cleanly above, left-aligned.
	l, top := msgInlineUsagePos(ui.Rect{X: 120, Y: 500, W: 110, H: 26}, 1280, 820, w, h)
	if l != 120 || top != 500-gap-h {
		t.Fatalf("above: got (%v, %v), want (120, %v)", l, top, 500-gap-h)
	}

	// 2. Near top edge: flips below without clipping.
	l, top = msgInlineUsagePos(ui.Rect{X: 120, Y: 40, W: 110, H: 26}, 1280, 820, w, h)
	if l != 120 || top != 40+26+gap {
		t.Fatalf("below: got (%v, %v), want (120, %v)", l, top, 40+26+gap)
	}

	// 3. Near right edge: clamped inside right margin.
	l, top = msgInlineUsagePos(ui.Rect{X: 350, Y: 500, W: 110, H: 26}, 420, 820, w, h)
	if l+w > 420-edge+0.01 || l < edge {
		t.Fatalf("right clamp: left=%v w=%v ww=420 edge=%v", l, w, edge)
	}
	if top != 500-gap-h {
		t.Fatalf("right clamp top: got %v, want %v", top, 500-gap-h)
	}

	// 4. Short viewport (neither above nor below fits): goes beside to the right.
	l, top = msgInlineUsagePos(ui.Rect{X: 80, Y: 110, W: 110, H: 26}, 800, 240, w, h)
	if l < 80+110+msgDetailGap-0.01 {
		t.Fatalf("beside right: expected left >= %v, got %v", 80+110+msgDetailGap, l)
	}
	if top < edge || top+h > 240-edge+0.01 {
		t.Fatalf("beside right vertical clip: top=%v h=%v wh=240", top, h)
	}

	// 5. Short viewport with anchor near right: goes beside to the left.
	l, top = msgInlineUsagePos(ui.Rect{X: 600, Y: 110, W: 110, H: 26}, 800, 240, w, h)
	if l+w > 600-msgDetailGap+0.01 || l < edge {
		t.Fatalf("beside left: expected left+w <= %v, got left=%v", 600-msgDetailGap, l)
	}
	if top < edge || top+h > 240-edge+0.01 {
		t.Fatalf("beside left vertical clip: top=%v h=%v wh=240", top, h)
	}

	// 6. Tiny viewport: stays strictly clamped within margins.
	l, top = msgInlineUsagePos(ui.Rect{X: 40, Y: 100, W: 110, H: 26}, 230, 220, w, h)
	if l < edge || l+w > 230-edge+0.01 || top < edge || top+h > 220-edge+0.01 {
		t.Fatalf("tiny viewport clipped: (%v, %v) size (%v, %v)", l, top, w, h)
	}
}

func TestShowTokenUsageToggleAndStreamingSuppression(t *testing.T) {
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)
	i18n.SetLanguage("en")

	a := New()
	p := theme.Light()
	ts := &threadState{id: "t-usage"}
	msgs := []api.Message{
		usageTestMsg(t, "u1", "user", map[string]any{
			"timeToFirstTokenMs":  500,
			"streamingDurationMs": 1500,
			"tokensPerSecond":     50.0,
		}),
		usageTestMsg(t, "a1", "assistant", map[string]any{
			"inputTokens":         1000,
			"outputTokens":        200,
			"totalTokens":         1200,
			"timeToFirstTokenMs":  1200,
			"streamingDurationMs": 14800,
			"tokensPerSecond":     129.9,
		}),
		usageTestMsg(t, "a2", "assistant", nil),
	}

	streaming := false
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(20).Children(func() {
			for i := range msgs {
				isStream := streaming && i == 1
				ui.Column(c.Key(msgs[i].ID)).Children(func() {
					a.msgRow(c, p, ts, msgs, i, isStream, false)
				})
			}
			a.msgChromeOverlay(c, p, ts)
		})
	}, 960, 720)
	tt.Frame()

	// Default chat.showTokenUsage is true: finished assistant reply shows summary,
	// user message and usage-less assistant reply do not.
	if !tt.HasText("16 s · 129.9 tok/s") {
		t.Fatalf("expected inline usage footer by default; texts=%q", tt.Texts())
	}
	if tt.HasText("2.0 s · 50.0 tok/s") {
		t.Fatalf("user message must not render inline usage footer; texts=%q", tt.Texts())
	}
	if n := len(tt.FindAll("16 s · 129.9 tok/s")); n != 1 {
		t.Fatalf("expected exactly 1 inline usage label, got %d", n)
	}

	// Streaming suppresses the inline usage footer.
	streaming = true
	tt.Frame()
	if tt.HasText("16 s · 129.9 tok/s") {
		t.Fatalf("streaming assistant message must suppress inline usage; texts=%q", tt.Texts())
	}

	// Finishing streaming restores it immediately.
	streaming = false
	tt.Frame()
	if !tt.HasText("16 s · 129.9 tok/s") {
		t.Fatalf("completed assistant message should show inline usage; texts=%q", tt.Texts())
	}

	// Open the popover, move cursor away (as when toggling from Settings/Palette),
	// then toggle chat.showTokenUsage off: hides footer and clears popover.
	if err := tt.Click("16 s · 129.9 tok/s"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("Total duration") {
		t.Fatalf("expected Usage popover after click; texts=%q", tt.Texts())
	}
	tt.Move(900, 20)
	tt.Frame()
	a.settingsTree = map[string]any{"chat": map[string]any{"showTokenUsage": false}}
	tt.Frame()
	if tt.HasText("16 s · 129.9 tok/s") || tt.HasText("Total duration") {
		t.Fatalf("disabling chat.showTokenUsage must hide footer and close popover; texts=%q", tt.Texts())
	}
	if a.msgChrome().inlineUsage.msgID != "" {
		t.Fatalf("expected inlineUsage state cleared when setting disabled, got %q", a.msgChrome().inlineUsage.msgID)
	}
	// Right-click / More menu Usage rows stay available even when inline footer is off.
	if len(msgUsageRows(&msgs[1])) == 0 {
		t.Fatal("msgUsageRows must remain populated when chat.showTokenUsage is false")
	}

	// Toggling back on restores the inline footer without resurrecting the closed popover.
	a.settingsTree = map[string]any{"chat": map[string]any{"showTokenUsage": true}}
	tt.Frame()
	if !tt.HasText("16 s · 129.9 tok/s") {
		t.Fatalf("re-enabling chat.showTokenUsage should restore inline footer; texts=%q", tt.Texts())
	}
	if tt.HasText("Total duration") {
		t.Fatalf("closed popover should stay closed after re-enabling setting; texts=%q", tt.Texts())
	}
}

func TestMsgUsageInlineHoverClickAndDismiss(t *testing.T) {
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)
	i18n.SetLanguage("en")

	a := New()
	p := theme.Light()
	ts := &threadState{id: "t-usage"}
	msgs := []api.Message{
		usageTestMsg(t, "a1", "assistant", map[string]any{
			"inputTokens":         12345,
			"outputTokens":        678,
			"cachedInputTokens":   9000,
			"totalTokens":         13023,
			"timeToFirstTokenMs":  850,
			"streamingDurationMs": 15150,
			"tokensPerSecond":     129.9,
		}),
		usageTestMsg(t, "a2", "assistant", map[string]any{
			"inputTokens":         500,
			"outputTokens":        100,
			"totalTokens":         600,
			"timeToFirstTokenMs":  400,
			"streamingDurationMs": 2800,
			"tokensPerSecond":     42.5,
		}),
	}

	padTop := float32(220)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).Fill().Padding(padTop, 20, 20, 20).Gap(230).Children(func() {
			for i := range msgs {
				ui.Column(c.Key(msgs[i].ID)).Children(func() {
					a.msgRow(c, p, ts, msgs, i, false, false)
				})
			}
			a.msgChromeOverlay(c, p, ts)
		})
	}, 960, 820)
	tt.Frame()

	chip1, ok := tt.Find("16 s · 129.9 tok/s")
	if !ok {
		t.Fatalf("chip1 not found; texts=%q", tt.Texts())
	}
	chip2, ok := tt.Find("3.2 s · 42.5 tok/s")
	if !ok {
		t.Fatalf("chip2 not found; texts=%q", tt.Texts())
	}

	// 1. Hover opens the full Usage popover and shows pointer cursor.
	tt.Move(chip1.X+chip1.W/2, chip1.Y+chip1.H/2)
	tt.Frame()
	if tt.Cursor() != ui.CursorPointer {
		t.Errorf("expected CursorPointer over inline usage chip, got %v", tt.Cursor())
	}
	if !tt.HasText("Input tokens") || !tt.HasText("12,345") || !tt.HasText("Total duration") {
		t.Fatalf("hover did not open full Usage popover; texts=%q", tt.Texts())
	}
	if a.msgChrome().inlineUsage.pinned {
		t.Fatal("hover-opened popover must not be pinned")
	}

	// Popover stays open during the 80ms grace delay while pointer crosses the gap.
	tt.Move(chip1.X+chip1.W/2, chip1.Y-3)
	tt.Advance(40 * time.Millisecond)
	if !tt.HasText("Input tokens") {
		t.Fatalf("popover closed before 80ms grace delay; texts=%q", tt.Texts())
	}

	// Moving onto the popover keeps it alive indefinitely past the grace delay.
	popRow, ok := tt.Find("Input tokens")
	if !ok {
		t.Fatalf("Input tokens row not found in popover; texts=%q", tt.Texts())
	}
	tt.Move(popRow.X+popRow.W/2, popRow.Y+popRow.H/2)
	tt.Advance(200 * time.Millisecond)
	if !tt.HasText("Input tokens") {
		t.Fatalf("hovering inside popover should keep it open; texts=%q", tt.Texts())
	}

	// Moving directly from hover-opened chip1 to chip2 switches popover to chip2.
	tt.Move(chip1.X+chip1.W/2, chip1.Y+chip1.H/2)
	tt.Frame()
	if a.msgChrome().inlineUsage.msgID != "a1" || a.msgChrome().inlineUsage.pinned {
		t.Fatalf("expected hover-opened a1; state=%+v", a.msgChrome().inlineUsage)
	}
	tt.Move(chip2.X+chip2.W/2, chip2.Y+chip2.H/2)
	tt.Frame()
	if a.msgChrome().inlineUsage.msgID != "a2" || a.msgChrome().inlineUsage.pinned || !tt.HasText("500") {
		t.Fatalf("hovering chip2 from hover-opened chip1 should switch to a2; state=%+v texts=%q", a.msgChrome().inlineUsage, tt.Texts())
	}

	// Clicking a hover-opened chip pins it open so it survives pointer leaving.
	tt.ClickAt(chip2.X+chip2.W/2, chip2.Y+chip2.H/2)
	tt.Frame()
	if a.msgChrome().inlineUsage.msgID != "a2" || !a.msgChrome().inlineUsage.pinned {
		t.Fatalf("clicking hover-opened chip2 should pin it; state=%+v", a.msgChrome().inlineUsage)
	}
	tt.Move(900, 20)
	tt.Advance(200 * time.Millisecond)
	if !tt.HasText("500") || a.msgChrome().inlineUsage.msgID != "a2" {
		t.Fatalf("hover-to-pinned popover should remain open when pointer leaves; state=%+v texts=%q", a.msgChrome().inlineUsage, tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()

	// Moving away hides a hover-opened popover after the grace delay.
	tt.Move(chip1.X+chip1.W/2, chip1.Y+chip1.H/2)
	tt.Frame()
	tt.Move(900, 20)
	tt.Advance(150 * time.Millisecond)
	if tt.HasText("Input tokens") {
		t.Fatalf("hover popover should close after grace delay; texts=%q", tt.Texts())
	}

	// 2. Clicking toggles/pins the popover open so it survives pointer leaving.
	if err := tt.Click("16 s · 129.9 tok/s"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !a.msgChrome().inlineUsage.pinned || !tt.HasText("12,345") {
		t.Fatalf("click should pin popover open; pinned=%v texts=%q", a.msgChrome().inlineUsage.pinned, tt.Texts())
	}
	tt.Move(900, 20)
	tt.Advance(400 * time.Millisecond)
	if !tt.HasText("12,345") {
		t.Fatalf("pinned popover should remain open when pointer leaves; texts=%q", tt.Texts())
	}

	// Clicking inside the pinned popover keeps it open.
	if inRow, ok := tt.Find("12,345"); !ok {
		t.Fatalf("expected 12,345 inside pinned popover; texts=%q", tt.Texts())
	} else {
		tt.ClickAt(inRow.X+inRow.W/2, inRow.Y+inRow.H/2)
		tt.Frame()
		if !a.msgChrome().inlineUsage.pinned || a.msgChrome().inlineUsage.msgID != "a1" || !tt.HasText("12,345") {
			t.Fatalf("clicking inside pinned popover must keep it open; state=%+v texts=%q", a.msgChrome().inlineUsage, tt.Texts())
		}
	}

	// Hovering chip2 while chip1 is pinned does not hijack chip1's pinned popover.
	tt.Move(chip2.X+chip2.W/2, chip2.Y+chip2.H/2)
	tt.Advance(100 * time.Millisecond)
	if a.msgChrome().inlineUsage.msgID != "a1" || !tt.HasText("12,345") {
		t.Fatalf("hovering another chip should not hijack pinned popover; msgID=%q texts=%q", a.msgChrome().inlineUsage.msgID, tt.Texts())
	}

	// Clicking chip2 switches the pinned popover to chip2.
	if err := tt.Click("3.2 s · 42.5 tok/s"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.msgChrome().inlineUsage.msgID != "a2" || !a.msgChrome().inlineUsage.pinned || !tt.HasText("500") {
		t.Fatalf("clicking chip2 should switch pinned popover to a2; state=%+v texts=%q", a.msgChrome().inlineUsage, tt.Texts())
	}

	// Clicking chip1 (built earlier in the frame) while chip2 is pinned switches back to chip1.
	if err := tt.Click("16 s · 129.9 tok/s"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.msgChrome().inlineUsage.msgID != "a1" || !a.msgChrome().inlineUsage.pinned || !tt.HasText("12,345") {
		t.Fatalf("clicking chip1 while chip2 is pinned should switch to a1; state=%+v texts=%q", a.msgChrome().inlineUsage, tt.Texts())
	}

	// Clicking chip1 again toggles it closed and does not immediately re-open on hover.
	if err := tt.Click("16 s · 129.9 tok/s"); err != nil {
		t.Fatal(err)
	}
	tt.Advance(50 * time.Millisecond)
	if tt.HasText("Input tokens") || a.msgChrome().inlineUsage.msgID != "" {
		t.Fatalf("second click should toggle popover closed; state=%+v texts=%q", a.msgChrome().inlineUsage, tt.Texts())
	}

	// 3. Clicking outside dismisses a pinned popover.
	tt.Move(900, 20)
	tt.Frame()
	if err := tt.Click("16 s · 129.9 tok/s"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("12,345") {
		t.Fatalf("expected chip1 popover open; texts=%q", tt.Texts())
	}
	tt.ClickAt(900, 20)
	tt.Frame()
	if tt.HasText("12,345") || a.msgChrome().inlineUsage.msgID != "" {
		t.Fatalf("outside click should dismiss pinned popover; state=%+v texts=%q", a.msgChrome().inlineUsage, tt.Texts())
	}

	// 4. Escape dismisses a pinned popover.
	if err := tt.Click("16 s · 129.9 tok/s"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("12,345") {
		t.Fatalf("expected chip1 popover open before Escape; texts=%q", tt.Texts())
	}
	tt.Key(0, ui.KeyEscape)
	tt.Frame()
	if tt.HasText("12,345") || a.msgChrome().inlineUsage.msgID != "" {
		t.Fatalf("Escape should dismiss pinned popover; state=%+v texts=%q", a.msgChrome().inlineUsage, tt.Texts())
	}

	// 5. Scrolling (vertical anchor movement) dismisses a pinned popover.
	tt.Move(900, 20)
	tt.Frame()
	if err := tt.Click("16 s · 129.9 tok/s"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if !tt.HasText("12,345") {
		t.Fatalf("expected chip1 popover open before scroll; texts=%q", tt.Texts())
	}
	padTop = 180
	tt.Frame()
	if tt.HasText("12,345") || a.msgChrome().inlineUsage.msgID != "" {
		t.Fatalf("scrolling should dismiss open inline usage popover; state=%+v texts=%q", a.msgChrome().inlineUsage, tt.Texts())
	}

	// 6. Opening More menu does not conflict with inline usage chip or tt.Find("Usage").
	padTop = 220
	tt.Move(900, 20)
	tt.Frame()
	if err := tt.Click("16 s · 129.9 tok/s"); err != nil {
		t.Fatal(err)
	}
	tt.Frame()
	if a.msgChrome().inlineUsage.msgID != "a1" {
		t.Fatalf("expected inline usage open before opening More menu")
	}
	a.msgMenu = "a1"
	tt.Advance(400 * time.Millisecond)
	if a.msgChrome().inlineUsage.msgID != "" {
		t.Fatalf("opening More menu must close inline usage popover; state=%+v", a.msgChrome().inlineUsage)
	}
	menuUsage, ok := tt.Find("Usage")
	if !ok {
		t.Fatalf("More menu Usage row not found; texts=%q", tt.Texts())
	}
	if menuUsage.X == chip1.X && menuUsage.Y == chip1.Y {
		t.Fatalf("tt.Find(\"Usage\") must target the More menu row, not the inline usage chip")
	}
	tt.Move(menuUsage.X+menuUsage.W/2, menuUsage.Y+menuUsage.H/2)
	tt.Advance(200 * time.Millisecond)
	if !tt.HasText("12,345") || a.msgChrome().detailKind != "usage" {
		t.Fatalf("More menu Usage hover popover broken; detailKind=%q texts=%q", a.msgChrome().detailKind, tt.Texts())
	}
	if strings.Count(strings.Join(tt.Texts(), "\n"), "12,345") != 1 {
		t.Fatalf("expected only one Usage popover open; texts=%q", tt.Texts())
	}
}

func TestMsgUsageInlineListScrollDismiss(t *testing.T) {
	prev := i18n.Language()
	defer i18n.SetLanguage(prev)
	i18n.SetLanguage("zh")

	a, ts := liveApp()
	var msgs []api.Message
	for i := range 12 {
		id := "m" + string(rune('a'+i))
		msgs = append(msgs, usageTestMsg(t, id+"-u", "user", nil))
		msgs = append(msgs, usageTestMsg(t, id+"-a", "assistant", map[string]any{
			"inputTokens":           12345,
			"outputTokens":          678,
			"cachedInputTokens":     9000,
			"cacheWriteInputTokens": 100,
			"totalTokens":           13023,
			"timeToFirstTokenMs":    1200,
			"streamingDurationMs":   14800,
			"tokensPerSecond":       129.9,
		}))
	}
	ts.data.Messages = msgs

	tt := ui.NewTester(a.View, 1100, 720)
	ctFrames(tt, 10)

	chips := tt.FindAll("16 秒 · 129.9 tok/s")
	if len(chips) == 0 {
		t.Fatalf("no localized zh inline usage chip found; texts=%q", tt.Texts())
	}
	target := chips[len(chips)-1]
	tt.ClickAt(target.X+target.W/2, target.Y+target.H/2)
	ctFrames(tt, 4)
	if !tt.HasText("总耗时") || !tt.HasText("12,345") {
		t.Fatalf("clicking zh inline usage chip did not open Usage popover; texts=%q", tt.Texts())
	}

	if dir := os.Getenv("ALMA_USAGE_SHOTS"); dir != "" {
		_ = os.MkdirAll(dir, 0o755)
		writeShot := func(name string) {
			var buf bytes.Buffer
			if err := png.Encode(&buf, tt.Image()); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, name), buf.Bytes(), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		writeShot("usage-zh-light-open.png")
		a.themeSetting = "dark"
		tt.SetDark(true)
		ctFrames(tt, 4)
		writeShot("usage-zh-dark-open.png")
		a.themeSetting = "light"
		tt.SetDark(false)
		ctFrames(tt, 4)
	}

	// Scrolling the real chat list dismisses the pinned Usage popover.
	tt.Scroll(target.X+target.W/2, target.Y, 0, -180)
	ctFrames(tt, 4)
	if tt.HasText("总耗时") || a.msgChrome().inlineUsage.msgID != "" {
		t.Fatalf("scrolling chat list should dismiss inline usage popover; state=%+v", a.msgChrome().inlineUsage)
	}
}

// A reply a backup model wrote (chat.fallbackModels) names it in its footer.
func TestMsgUsageSummaryNamesTheBackupModel(t *testing.T) {
	msg := func(meta string) *api.Message {
		m := &api.Message{ID: "a"}
		m.Message.Role = "assistant"
		m.Message.Metadata = json.RawMessage(meta)
		return m
	}
	for meta, want := range map[string]string{
		`{"usage":{"tokensPerSecond":42.5},"fallbackModel":"p1:claude:thinking"}`: "claude:thinking · 42.5 tok/s",
		`{"usage":{"tokensPerSecond":42.5}}`:                                      "42.5 tok/s",
		`{"fallbackModel":"p1:claude"}`:                                           "",
	} {
		if got := msgUsageSummary(msg(meta)); got != want {
			t.Errorf("%s: %q, want %q", meta, got, want)
		}
	}
}
