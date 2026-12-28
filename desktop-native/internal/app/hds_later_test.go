package app

import (
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestHdsSplitLaterOrderUnitsAndExpiry(t *testing.T) {
	now := time.Date(2026, 12, 25, 19, 0, 0, 0, time.UTC)
	nowMs := now.UnixMilli()
	uSoon := now.Add(1 * time.Hour).UnixMilli()
	uLater := now.Add(14 * time.Hour).UnixMilli()
	uExpired := now.Add(-1 * time.Minute).UnixMilli()

	list := []herdr.Conversation{
		{Tab: herdr.Tab{ID: "t-work"}, Pane: herdr.Pane{ID: "p-work", TabID: "t-work", Agent: "claude", AgentStatus: herdr.StatusWorking}},
		{Tab: herdr.Tab{ID: "t-later"}, Pane: herdr.Pane{ID: "p-later", TabID: "t-later", Agent: "claude", AgentStatus: herdr.StatusWorking}},
		{Tab: herdr.Tab{ID: "t-soon"}, Pane: herdr.Pane{ID: "p-soon", TabID: "t-soon", Agent: "claude", AgentStatus: herdr.StatusBlocked}},
		{Key: "t-soon/p-soon-kid", Tab: herdr.Tab{ID: "t-soon"}, Pane: herdr.Pane{ID: "p-soon-kid", TabID: "t-soon", Agent: "codex", AgentStatus: herdr.StatusIdle}},
		{Tab: herdr.Tab{ID: "t-exp"}, Pane: herdr.Pane{ID: "p-exp", TabID: "t-exp", Agent: "claude", AgentStatus: herdr.StatusIdle}},
	}
	laterMap := map[string]int64{
		"t-later": uLater,
		"t-soon":  uSoon,
		"t-exp":   uExpired,
	}

	laterRows, rest := hdsSplitLater(laterMap, list, nowMs)
	// t-soon (lead + kid) comes before t-later (running tab stays in Later!), while t-exp expired back to rest.
	if len(laterRows) != 3 {
		t.Fatalf("laterRows len = %d, want 3 (t-soon lead+kid, t-later)", len(laterRows))
	}
	if laterRows[0].Pane.ID != "p-soon" || laterRows[1].Pane.ID != "p-soon-kid" || laterRows[2].Pane.ID != "p-later" {
		t.Fatalf("laterRows order = [%s, %s, %s]", laterRows[0].Pane.ID, laterRows[1].Pane.ID, laterRows[2].Pane.ID)
	}
	if len(rest) != 2 || rest[0].Tab.ID != "t-work" || rest[1].Tab.ID != "t-exp" {
		t.Fatalf("rest = %+v, want [t-work, t-exp]", rest)
	}

	// Span bounds cover expiry transitions accurately.
	from, until := hdsLaterSpan(laterMap, nowMs)
	if from != uExpired || until != uSoon {
		t.Fatalf("span = [%d, %d), want [%d, %d)", from, until, uExpired, uSoon)
	}

	// Once clock advances past uSoon, t-soon automatically returns to rest.
	laterRows2, rest2 := hdsSplitLater(laterMap, list, uSoon)
	if len(laterRows2) != 1 || laterRows2[0].Tab.ID != "t-later" {
		t.Fatalf("after uSoon expiry: laterRows = %+v, want [t-later]", laterRows2)
	}
	if len(rest2) != 4 {
		t.Fatalf("after uSoon expiry: rest len = %d, want 4", len(rest2))
	}
}
