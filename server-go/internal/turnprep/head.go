// Package turnprep is G7 (PLAN.md "G7"): a main turn's prepare
// (prepareTurnRequest) worked out by Go, one piece at a time, each shadowed
// first: Go computes the piece and hands it to Node with the frame answers
// Node already waits for, Node compares it with its own and logs
// "[GoPrepare] mismatch" when they differ. Only once the wide set shows no
// mismatch does Go's piece replace Node's.
//
// G7a, the system prompt's head and the dynamic context. prepareTurnRequest
// assembles them from the turn_prompt sections (R7b3) and, when the tools are
// framed (R7b2), the guide that rides in turn_tools:
//
//	systemPrompt = prompt.systemPrompt + guide.prompt
//	             + (skills.skillIds non-empty ? skills.prompt : "")
//	             + channel.system
//	             + (project != "" ? "\n\n" + project : "")
//	dynamicContext = prompt.dynamicContext + channel.dynamic + guide.clues
//	once = [...prompt.once, skills.picked, <time_clues>, ...referenceContextBlocks(refs)]
//
// Go composes the same from its own answers (ComposeHead). Node tags both
// frames with one prepareId; Go keeps the turn_prompt answer until the
// turn_tools answer brings the guide (Heads), or composes at once when the
// guide was in turn_prompt.
//
// Kill switch: ALMA_NODE_GEN_PREPARE=1 (and ALMA_NODE_GEN_OWNER /
// ALMA_NODE_GEN_REGISTRY): no head is composed, Node compares nothing.
package turnprep

import (
	"os"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Enabled reports whether Go works out prepare pieces (G7).
func Enabled() bool {
	return os.Getenv("ALMA_NODE_GEN_PREPARE") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// Head is the composed head of the system prompt and the dynamic context.
// Once are the blocks that grow as the thread goes on, which the turn's
// context carries only when the history does not (turnContext.ts).
type Head struct {
	SystemPrompt   string
	DynamicContext string
	Once           []string
}

// Answer is the head as it rides in a frame answer: {"result":
// {"systemPrompt","dynamicContext","once"}} or {"fallback": why}.
func (h *Head) Answer(why string) *jsonx.Object {
	o := jsonx.NewObject()
	if h == nil {
		o.Set("fallback", why)
		return o
	}
	r := jsonx.NewObject()
	r.Set("systemPrompt", h.SystemPrompt)
	r.Set("dynamicContext", h.DynamicContext)
	r.Set("once", jsonStrings(h.Once))
	o.Set("result", r)
	return o
}

// jsonStrings is l as a JSON array ([] for none).
func jsonStrings(l []string) []any {
	out := make([]any, len(l))
	for i, s := range l {
		out[i] = s
	}
	return out
}

// referenceContextBlocks is references/context.ts's: the block's rules, the
// same every time, and its cards, which change with the messages.
func referenceContextBlocks(block string) []string {
	const open = "<referenced_objects>\n"
	rules, cards, ok := strings.Cut(block, "\n\n")
	if !ok || !strings.HasPrefix(block, open) {
		return []string{block}
	}
	return []string{"<reference_rules>\n" + strings.TrimPrefix(rules, open) + "\n</reference_rules>", open + cards}
}

// sectionResult is a section answer's result, or nil (absent, a fallback).
func sectionResult(sections *jsonx.Object, k string) (any, bool) {
	if sections == nil {
		return nil, false
	}
	sec, ok := jsonx.AsObject(sections.Val(k))
	if !ok {
		return nil, false
	}
	return sec.Get("result")
}

// ComposeHead assembles the head from Go's turn_prompt answer (prompt) and
// the guide's answer (from turn_prompt, or from turn_tools when the tools are
// framed). It returns nil and why when a section Node reads is absent or was
// a fallback in Go: Node then read that section its own way, which Go cannot
// stand in for.
func ComposeHead(prompt, guide *jsonx.Object) (*Head, string) {
	var once []string
	base, ok := sectionResult(prompt, "prompt")
	bo, isObj := jsonx.AsObject(base)
	if !ok || !isObj {
		return nil, "prompt"
	}
	sys, ok1 := bo.Val("systemPrompt").(string)
	dyn, ok2 := bo.Val("dynamicContext").(string)
	if !ok1 || !ok2 {
		return nil, "prompt"
	}
	// The mood's rules (turnprompt.Prompt.Once).
	if l, _ := bo.Val("once").([]any); len(l) > 0 {
		for _, b := range l {
			if s, _ := b.(string); s != "" {
				once = append(once, s)
			}
		}
	}
	g, ok := jsonx.AsObject(guide)
	if !ok {
		return nil, "guide"
	}
	gr, _ := g.Get("result")
	gro, ok := jsonx.AsObject(gr)
	if !ok {
		return nil, "guide"
	}
	gp, isStr := gro.Val("prompt").(string)
	if !isStr {
		return nil, "guide"
	}
	sys += gp
	clues, _ := gro.Val("clues").(string)
	sk, ok := sectionResult(prompt, "skills")
	sko, isObj := jsonx.AsObject(sk)
	if !ok || !isObj {
		return nil, "skills"
	}
	if ids, _ := sko.Val("skillIds").([]any); len(ids) > 0 {
		p, isStr := sko.Val("prompt").(string)
		if !isStr {
			return nil, "skills"
		}
		sys += p
		if picked, _ := sko.Val("picked").(string); picked != "" {
			once = append(once, picked)
		}
	}
	// channel: asked only for a channel source; absent means no channel text.
	if prompt.Has("channel") {
		ch, ok := sectionResult(prompt, "channel")
		cho, isObj := jsonx.AsObject(ch)
		if !ok || !isObj {
			return nil, "channel"
		}
		cs, ok1 := cho.Val("system").(string)
		cd, ok2 := cho.Val("dynamic").(string)
		if !ok1 || !ok2 {
			return nil, "channel"
		}
		sys += cs
		dyn += cd
	}
	// Today's time clues change only when a date is written somewhere, so they
	// go in once, like the skills: in the dynamic context every message of the
	// user carried the same few thousand characters again (postmortem 613).
	if clues = strings.TrimSpace(clues); clues != "" {
		once = append(once, "<time_clues>\n"+clues+"\n</time_clues>")
	}
	for _, k := range []string{"project", "refs"} {
		v, ok := sectionResult(prompt, k)
		s, isStr := v.(string)
		if !ok || !isStr {
			return nil, k
		}
		switch {
		case s == "":
		case k == "refs":
			once = append(once, referenceContextBlocks(s)...)
		default:
			sys += "\n\n" + s
		}
	}
	return &Head{SystemPrompt: sys, DynamicContext: dyn, Once: once}, ""
}

// headsTTL bounds how long a turn_prompt answer waits for its turn_tools.
const headsTTL = 2 * time.Minute

// Heads keeps turn_prompt answers whose guide comes in turn_tools, by
// prepareId.
type Heads struct {
	mu sync.Mutex
	m  map[string]heldPrompt
}

type heldPrompt struct {
	prompt *jsonx.Object
	at     time.Time
}

// Put keeps prompt (Go's turn_prompt answer) for prepareID.
func (h *Heads) Put(prepareID string, prompt *jsonx.Object) {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := time.Now()
	if h.m == nil {
		h.m = map[string]heldPrompt{}
	}
	for k, v := range h.m {
		if now.Sub(v.at) > headsTTL {
			delete(h.m, k)
		}
	}
	h.m[prepareID] = heldPrompt{prompt: prompt, at: now}
}

// Take returns and forgets what Put kept for prepareID.
func (h *Heads) Take(prepareID string) *jsonx.Object {
	h.mu.Lock()
	defer h.mu.Unlock()
	p, ok := h.m[prepareID]
	if !ok {
		return nil
	}
	delete(h.m, prepareID)
	return p.prompt
}
