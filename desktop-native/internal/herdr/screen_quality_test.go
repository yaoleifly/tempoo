package herdr

import (
	"testing"
	"time"
)

// The viewer's preset rides on rtc_start; a display list in a status
// becomes the picker's, and a status without one keeps the last.
func TestScreenLiveQualityAndDisplays(t *testing.T) {
	k := &rtcLink{timers: map[*time.Timer]struct{}{}}
	if _, ok := k.startMsg()["quality"]; ok {
		t.Fatal("quality without a preset")
	}
	k.quality = ScreenQuality{MaxShort: 720, FPS: 24, Kbps: 1200}.msg()
	q, _ := k.startMsg()["quality"].(map[string]any)
	if q["maxShort"] != 720 || q["fps"] != 24 || q["kbps"] != 1200 {
		t.Fatalf("quality %v", q)
	}
	if _, held := q["hold"]; held {
		t.Fatalf("a preset left to the link is held: %v", q)
	}
	k.quality = ScreenQuality{MaxShort: 1440, FPS: 60, Kbps: 16000, Hold: true}.msg()
	if q, _ = k.startMsg()["quality"].(map[string]any); q["hold"] != true {
		t.Fatalf("a held preset doesn't say so: %v", q)
	}

	l := &ScreenLive{rtc: &rtcLink{timers: map[*time.Timer]struct{}{}}}
	l.receive(map[string]any{"type": "status", "bound": false, "displayId": 2.0, "displays": []any{
		map[string]any{"id": 1.0, "name": "Built-in", "width": 1512.0, "height": 982.0, "primary": true},
		map[string]any{"id": 2.0, "name": "LG", "width": 2560.0, "height": 1440.0},
	}})
	st := l.State()
	if len(st.Displays) != 2 || st.DisplayID != 2 || st.Displays[1].Name != "LG" || !st.Displays[0].Primary {
		t.Fatalf("displays %+v id %d", st.Displays, st.DisplayID)
	}
	l.receive(map[string]any{"type": "status", "bound": false})
	if len(l.State().Displays) != 2 {
		t.Fatal("a status without displays dropped them")
	}
}
