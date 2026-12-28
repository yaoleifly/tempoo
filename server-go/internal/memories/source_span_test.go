package memories

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

func sourceAt(i int, tz string) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("messageId", fmt.Sprintf("msg-%d", i))
	o.Set("sentAt", time.Date(2026, 1, 1+i, 0, 0, 0, 0, time.UTC).Format("2006-01-02T15:04:05.000Z"))
	o.Set("timeZone", tz)
	return o
}

func memoryOf(sources ...any) *sleepMemory {
	meta := jsonx.NewObject()
	meta.Set("originAnchors", sources)
	return &sleepMemory{metadata: meta, createdAt: "2026-09-13T02:00:00Z"}
}

// The model reads when a memory's sources were sent in one short line, never
// their ids: some memories held hundreds (Discord: LagunAPaTa). The words are
// those of electron/memory-chronology.test.ts.
func TestTheModelReadsOneShortLineOfSources(t *testing.T) {
	const sh = "Asia/Shanghai"
	other := sourceAt(0, sh)
	other.Set("messageId", "other")
	for _, c := range []struct {
		m    *sleepMemory
		want string
	}{
		{memoryOf(), "original message time/timezone unknown"},
		{memoryOf(sourceAt(0, sh)), "source message sent-at: 2026-01-01T00:00:00.000Z, timezone: Asia/Shanghai"},
		{memoryOf(sourceAt(4, sh), sourceAt(0, sh), sourceAt(2, sh)), "3 source messages sent-at: 2026-01-01T00:00:00.000Z to 2026-01-05T00:00:00.000Z, timezone: Asia/Shanghai"},
		{memoryOf(sourceAt(0, sh), other), "2 source messages sent-at: 2026-01-01T00:00:00.000Z, timezone: Asia/Shanghai"},
		{memoryOf(sourceAt(0, "Asia/Tokyo"), sourceAt(1, sh), sourceAt(2, "Europe/Paris"), sourceAt(3, "America/New_York"), sourceAt(4, "America/Chicago")),
			"5 source messages sent-at: 2026-01-01T00:00:00.000Z to 2026-01-05T00:00:00.000Z, timezone: Asia/Tokyo, Asia/Shanghai, Europe/Paris and 2 more"},
	} {
		want := "[Memory saved-at: 2026-09-13T02:00:00.000Z; " + c.want + "; saved-at is NOT event/due/completion time.]"
		if got := memoryTemporalContext(c.m); got != want {
			t.Errorf("got  %s\nwant %s", got, want)
		}
	}
	var many []any
	for i := range 400 {
		many = append(many, sourceAt(i, sh))
	}
	if got := memoryTemporalContext(memoryOf(many...)); len(got) > 260 || strings.Contains(got, "msg-") {
		t.Errorf("400 sources read as %d characters: %.300s", len(got), got)
	}
}

// A merge keeps the earliest and the latest sources.
func TestAMergeKeepsAFewSources(t *testing.T) {
	merge := func(n int) []any {
		var rest []any
		for i := n - 1; i > 0; i-- {
			rest = append(rest, sourceAt(i, "UTC"))
		}
		a, b := memoryOf(rest...), memoryOf(sourceAt(0, "UTC"))
		meta, _, err := buildSynthesisMetadata([]*sleepMemory{a, b}, a, "temporary")
		if err != nil {
			t.Fatal(err)
		}
		return meta.Val("originAnchors").([]any)
	}
	id := func(v any) string { return v.(*jsonx.Object).Val("messageId").(string) }
	if few := merge(24); len(few) != 24 || id(few[0]) != "msg-23" || id(few[23]) != "msg-0" {
		t.Errorf("24 sources: %d kept", len(few))
	}
	got := merge(100)
	if len(got) != 24 {
		t.Fatalf("100 sources: %d kept", len(got))
	}
	for i, v := range got {
		want := i
		if i >= 12 {
			want = 88 + i - 12
		}
		if id(v) != fmt.Sprintf("msg-%d", want) {
			t.Errorf("source %d is %s, want msg-%d", i, id(v), want)
		}
	}
}
