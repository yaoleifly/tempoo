package cloudstt

import (
	"context"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// G197: style.ts deriveSpeechStyle, the speaking style a small model hears
// in what is read aloud (ttsAutoInstructions), in Go.

// SpeechStyleSystem is style.ts SPEECH_STYLE_SYSTEM.
const SpeechStyleSystem = `You direct a text-to-speech voice that will read the user's text aloud.
Write one short voice direction for it: the tone, emotion and pace that suit the text (e.g. "Warm and calm, unhurried, a gentle smile in the voice").
Write it in the same language as the text, at most 30 words. Answer with the direction only, no quotes, no preamble.`

const (
	// styleContextChars is CONTEXT_CHARS: the start of the text is enough
	// to hear its tone.
	styleContextChars = 2000
	styleCacheSize    = 32
	styleTimeout      = 8 * time.Second
)

// styleEntry is a style asked for: done closes once it is known.
type styleEntry struct {
	done  chan struct{}
	style string // "" is null
	inGo  bool
}

// styleCache is deriveSpeechStyle's cache: a style per text, the newest
// 32, a call in flight shared.
type styleCache struct {
	mu    sync.Mutex
	m     map[string]*styleEntry
	order []string // oldest first
}

func (c *styleCache) touch(text string) {
	for i, k := range c.order {
		if k == text {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
	c.order = append(c.order, text)
}

// get is the entry for text, a new one when there is none (fresh true).
func (c *styleCache) get(text string) (e *styleEntry, fresh bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]*styleEntry{}
	}
	if e := c.m[text]; e != nil {
		c.touch(text)
		return e, false
	}
	e = &styleEntry{done: make(chan struct{})}
	c.m[text] = e
	c.touch(text)
	for len(c.order) > styleCacheSize {
		delete(c.m, c.order[0])
		c.order = c.order[1:]
	}
	return e, true
}

// drop forgets text's entry when it is still e (a failure is not kept).
func (c *styleCache) drop(text string, e *styleEntry) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m[text] != e {
		return
	}
	delete(c.m, text)
	for i, k := range c.order {
		if k == text {
			c.order = append(c.order[:i], c.order[i+1:]...)
			break
		}
	}
}

var (
	styleLines  = lazyre.New(`\n+`)
	styleQuotes = lazyre.New(`^["'“”「『]+|["'“”」』]+$`)
)

// cleanStyle is style.ts cleanStyle: one line, no wrapping quotes, at most
// 200 characters; "" is null.
func cleanStyle(out string) string {
	s := jsonx.TrimJS(styleLines.Split(jsonx.TrimJS(out), 2)[0])
	s = jsonx.TrimJS(styleQuotes.ReplaceAllString(s, ""))
	if r := []rune(s); len(r) > 200 {
		s = string(r[:200])
	}
	return s
}

// deriveStyle is deriveSpeechStyle: the style for reading about aloud,
// "" when the small model gave none in time. inGo false: Node's (no small
// model here, a tool model Go does not build, a cut through a surrogate
// pair).
func (s *Service) deriveStyle(ctx context.Context, about string) (style string, inGo bool) {
	text := jsonx.TrimJS(about)
	if u := utf16.Encode([]rune(text)); len(u) > styleContextChars {
		if c := u[styleContextChars-1]; c >= 0xD800 && c < 0xDC00 {
			return "", false
		}
		text = string(utf16.Decode(u[:styleContextChars]))
	}
	if text == "" {
		return "", true
	}
	if s.Style == nil {
		return "", false
	}
	e, fresh := s.styles.get(text)
	if fresh {
		go s.askStyle(ctx, text, e)
	}
	select {
	case <-e.done:
		return e.style, e.inGo
	case <-ctx.Done():
		return "", true
	}
}

// askStyle asks the small model, waiting up to 8 s; the call itself goes
// on (its own 30 s), as Node's does.
func (s *Service) askStyle(ctx context.Context, text string, e *styleEntry) {
	type answer struct {
		text     string
		ok, inGo bool
	}
	got := make(chan answer, 1)
	go func() {
		t, ok, inGo := s.Style(context.WithoutCancel(ctx), SpeechStyleSystem, text)
		got <- answer{t, ok, inGo}
	}()
	after := s.After
	if after == nil {
		after = time.After
	}
	e.inGo = true
	select {
	case a := <-got:
		e.inGo = a.inGo
		if a.ok && a.inGo {
			e.style = cleanStyle(a.text)
		}
	case <-after(styleTimeout):
	}
	// A failure is not kept: dropped before anyone hears it, so the next
	// read asks again (as Node's then runs before the caller's await).
	if e.style == "" || !e.inGo {
		s.styles.drop(text, e)
	}
	close(e.done)
}

// styleOf is instructionsFor's derived step: the style for about (the
// whole message), or for text when there is none.
func (s *Service) styleOf(ctx context.Context, text, about string) (string, bool) {
	if jsonx.TrimJS(about) == "" {
		about = text
	}
	return s.deriveStyle(ctx, about)
}
