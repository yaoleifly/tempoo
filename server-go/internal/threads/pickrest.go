package threads

// A tool model that keeps running over the picks' head start is given a rest
// (#878: with a slow tool model every message waited the full 2 s for tool
// and skill picks it then went without, 1,140 turns of 1,140, and each turn
// also paid for two requests cut off half way). After pickRestAfter overruns
// in a row a section answers at once, as it does when its time is up; after
// pickRestFor one pick is tried again, and an answer in time ends the rest.
// The memory rewrite has had the same rule since G404
// (memories/g404_rewriterest.go).

import (
	"log"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	pickRestAfter = 3
	pickRestFor   = 30 * time.Minute
)

// pickNow is the rest's clock; tests swap it.
var pickNow = time.Now

// pickKey is what a streak belongs to. A new tool model or a longer wait
// (Settings → Chat → Advanced) starts from nothing.
type pickKey struct {
	section, model string
	wait           time.Duration
}

type pickStreak struct {
	overruns int
	until    time.Time
}

type pickRests struct {
	mu sync.Mutex
	m  map[pickKey]*pickStreak
}

// pickRestKey is the streak body's section counts for; ok is false for a
// section that never rests: the memory search has its own rule, and a body
// that names no model asks none.
func pickRestKey(section string, body any, wait time.Duration) (pickKey, bool) {
	if section != "tools" && section != "skills" {
		return pickKey{}, false
	}
	o, _ := jsonx.AsObject(body)
	if o == nil {
		return pickKey{}, false
	}
	model, _ := o.Val("model").(string)
	return pickKey{section, model, wait}, model != ""
}

func (p *pickRests) resting(k pickKey) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	st := p.m[k]
	return st != nil && pickNow().Before(st.until)
}

// outcome records whether a pick ran over its time.
func (p *pickRests) outcome(k pickKey, late bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !late {
		delete(p.m, k)
		return
	}
	st := p.m[k]
	if st == nil {
		if p.m == nil {
			p.m = map[pickKey]*pickStreak{}
		}
		st = &pickStreak{}
		p.m[k] = st
	}
	st.overruns++
	if st.overruns >= pickRestAfter {
		st.until = pickNow().Add(pickRestFor)
		log.Printf("[turn-analyses] %s ran over %s %d times in a row with %s; replies go without it for %s", k.section, k.wait, st.overruns, k.model, pickRestFor)
	}
}
