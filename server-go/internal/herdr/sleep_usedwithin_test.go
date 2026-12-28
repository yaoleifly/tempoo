package herdr

import (
	"fmt"
	"math/rand/v2"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// TestPickSleepableLooksOnce: what a pane's transcript says already keeps it
// awake without the look at its subagents' files, and the picks are the same
// ones with and without that short way.
func TestPickSleepableLooksOnce(t *testing.T) {
	const minute, now = 60_000.0, 1_800_000_000_000.0
	rnd := rand.New(rand.NewPCG(1, 2))
	for round := range 200 {
		written, beside := map[string]float64{}, map[string]float64{}
		panes := []any{}
		for i := range 12 {
			id := fmt.Sprint("p", i)
			panes = append(panes, obj("pane_id", id, "tab_id", id, "agent", "claude", "agent_status", "idle",
				"agent_session", obj("agent", "claude", "kind", "id", "value", id)))
			written[id], beside[id] = now-minute*float64(rnd.IntN(60)), now-minute*float64(rnd.IntN(60))
		}
		idOf := func(p *jsonx.Object) string { return p.Val("pane_id").(string) }
		looks := map[string]bool{}
		pol := SleepPolicy{IdleMS: 30 * minute, Now: now, PerSweep: 4,
			IdleMSOf: func(p *jsonx.Object) (float64, bool) {
				if idOf(p) == "p3" { // a task's chat has its own, shorter time
					return 10 * minute, true
				}
				return 30 * minute, true
			},
			LastActive: func(p *jsonx.Object) (float64, bool) {
				looks[idOf(p)] = true
				return max(written[idOf(p)], beside[idOf(p)]), true
			},
			Keep: func(*jsonx.Object) bool { return false },
		}
		snap := obj("panes", panes)
		want := PickSleepable(snap, pol)
		if len(looks) != len(panes) {
			t.Fatalf("round %d: looked at %d of %d", round, len(looks), len(panes))
		}
		clear(looks)
		pol.UsedWithin = func(p *jsonx.Object, idle float64) bool { return now-written[idOf(p)] < idle }
		got := PickSleepable(snap, pol)
		if fmt.Sprint(idsOfPicks(got)) != fmt.Sprint(idsOfPicks(want)) {
			t.Fatalf("round %d: picked %v, want %v", round, idsOfPicks(got), idsOfPicks(want))
		}
		for id := range looks {
			idle, _ := pol.IdleMSOf(obj("pane_id", id))
			if now-written[id] < idle {
				t.Fatalf("round %d: looked beside %s, written %v minutes ago", round, id, (now-written[id])/minute)
			}
		}
	}
}

func idsOfPicks(s []Sleepable) []string {
	out := []string{}
	for _, x := range s {
		out = append(out, fmt.Sprint(x.Pane.Val("pane_id"), "@", x.LastActive))
	}
	return out
}
