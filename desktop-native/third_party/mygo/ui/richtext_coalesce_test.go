package ui

import "testing"

func TestSpanCacheCoalescesColorOnlyFadeSpans(t *testing.T) {
	var sc spanCache
	settled := []Span{{Text: "hello world", Color: Hex("#111111")}}
	sc.update(settled)
	settledKey := sc.key
	if len(sc.styles) != 1 {
		t.Fatalf("expected 1 style span, got %d", len(sc.styles))
	}

	// Same text split into 3 fading alpha spans with identical shaping metrics.
	fading := []Span{
		{Text: "hello ", Color: Hex("#111111")},
		{Text: "wor", Color: Hex("#111111").Alpha(0.6)},
		{Text: "ld", Color: Hex("#111111").Alpha(0.2)},
	}
	sc.update(fading)
	if sc.key != settledKey {
		t.Fatalf("color-only fade spans changed layout key: %q != %q", sc.key, settledKey)
	}
	if len(sc.styles) != 1 {
		t.Fatalf("expected fading spans to coalesce to 1 layout span, got %d", len(sc.styles))
	}

	// A genuine shaping change (weight) must still split and change the layout key.
	bold := []Span{
		{Text: "hello ", Color: Hex("#111111")},
		{Text: "world", Weight: 600, Color: Hex("#111111")},
	}
	sc.update(bold)
	if sc.key == settledKey || len(sc.styles) != 2 {
		t.Fatalf("weight change must produce distinct 2-span key, got len=%d key=%q", len(sc.styles), sc.key)
	}
}
