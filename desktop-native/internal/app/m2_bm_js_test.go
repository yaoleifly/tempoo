package app

import (
	"fmt"
	"syscall/js"
	"testing"
	"time"
)

// The diagrams of a chat are laid out beside the page, which goes on: it
// stood still until the last was there (Discord: alex). In a browser only.
func TestM2BmLeavesThePageFree(t *testing.T) {
	if js.Global().Get("Worker").Type() != js.TypeFunction || js.Global().Get("almaFiles").Type() != js.TypeObject {
		t.Skip("not in a page")
	}
	start := time.Now()
	last, longest := start, time.Duration(0)
	tick := func() {
		now := time.Now()
		longest, last = max(longest, now.Sub(last)), now
	}
	var es []*m2BmEntry
	for i := range 6 {
		es = append(es, m2BmRequest(fmt.Sprintf("graph TD\n  A%d[Start] --> B{Is it?}\n  B -->|Yes| C[OK]\n  C --> D[Rethink]\n  D --> B\n  B -->|No| E[End]\n", i), false, nil))
	}
	bad := m2BmRequest("graph TD\n  A[[[ --> \n %%{", false, nil)
	es = append(es, m2BmRequest("sequenceDiagram\n  Alice->>Bob: Hello\n  Bob-->>Alice: Hi\n", false, nil))
	for _, e := range append(es, bad) {
		for done := false; !done; {
			select {
			case <-e.done:
				done = true
			case <-time.After(4 * time.Millisecond):
			}
			tick()
			if time.Since(start) > 30*time.Second {
				t.Fatal("not done", m2BmErr)
			}
		}
	}
	for i, e := range es {
		if e.doc == nil {
			t.Errorf("diagram %d: no SVG: %v", i, m2BmErr)
		}
	}
	t.Logf("%d diagrams in %v, the page held for %v at most", len(es), time.Since(start).Round(time.Millisecond), longest.Round(time.Millisecond))
	if longest > 400*time.Millisecond {
		t.Errorf("the page stood still for %v", longest)
	}
}
