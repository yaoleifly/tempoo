package app

// Inline artifacts as ChatMessageCard.tsx parses them: over the message's
// whole text (its text parts joined by "\n"), not one part at a time, so
// an artifact whose fence opens in one text part and closes in a later one
// (a tool call between them) is still one artifact. When the message has
// artifacts, the cleaned text stands at the first text part and the other
// text parts draw nothing, as groupedParts does with cleanedTextParts.

import (
	"strings"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

type x1ArtCache struct {
	full     string
	arts     []msgArtifact
	text     string
	streamID string
	first    int
}

type x1ArtKey struct {
	id     string
	stream bool
}

var x1ArtCaches = map[*App]map[x1ArtKey]*x1ArtCache{}

var (
	x1ArtHrBefore = lazyre.New(`\n---\n+(<!--artifact:[a-zA-Z0-9-]+-->)`)
	x1ArtHrAfter  = lazyre.New(`(<!--artifact:[a-zA-Z0-9-]+-->)\n+---\n`)
	x1ArtBlank3   = lazyre.New(`\n{3,}`)
)

// x1ArtWhole parses message m's whole text for text part idx. ok false:
// the message has no artifacts, and part idx draws as before. Otherwise
// draw is false for every text part but the first, which draws text with
// arts (stream: the message's text still streams).
func (a *App) x1ArtWhole(m *api.Message, idx int, live bool) (arts []msgArtifact, text string, draw, stream, ok bool) {
	e, streaming := a.x1ArtRead(m, live)
	if e == nil || len(e.arts) == 0 {
		return nil, "", false, false, false
	}
	if idx != e.first {
		return nil, "", false, false, true
	}
	a.apAddArtifacts(e.arts, e.streamID, m.ID)
	return e.arts, e.text, true, streaming, true
}

// x1ArtRead is x1ArtWhole's reading of m, the same for every text part: a
// reply being drawn asks it once (msg_pass.go), not once a part.
func (a *App) x1ArtRead(m *api.Message, live bool) (e *x1ArtCache, streaming bool) {
	if a.msgPass.m != m {
		return a.x1ArtParse(m, live)
	}
	k := &a.msgPass.art[0]
	if live {
		k = &a.msgPass.art[1]
	}
	if !k.read {
		k.e, k.streaming = a.x1ArtParse(m, live)
		k.read = true
	}
	return k.e, k.streaming
}

// x1ArtParse is m's artifacts, nil when it has none to look for, and
// whether its text still streams.
func (a *App) x1ArtParse(m *api.Message, live bool) (_ *x1ArtCache, streaming bool) {
	parts := m.Message.Parts
	first, n := -1, 0
	for i := range parts {
		if parts[i].Type != "text" {
			continue
		}
		if first < 0 {
			first = i
		}
		n++
		if live && parts[i].State != "done" {
			streaming = true
		}
	}
	if first < 0 {
		return nil, false
	}
	var full string
	if n == 1 {
		// Fast path: single text part avoids strings.Builder allocation on every frame.
		full = msgStripToolLines(parts[first].Text)
	} else {
		var b strings.Builder
		wrote := 0
		for i := range parts {
			if parts[i].Type != "text" {
				continue
			}
			if wrote > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(msgStripToolLines(parts[i].Text))
			wrote++
		}
		full = b.String()
	}
	if !(strings.Contains(full, msgFence3) || strings.Contains(full, "<artifact")) {
		return nil, false
	}
	cs := x1ArtCaches[a]
	if cs == nil {
		cs = map[x1ArtKey]*x1ArtCache{}
		x1ArtCaches[a] = cs
	}
	// The part being written asks for the message as it streams, those
	// above it as it stands: each has its own entry, or one would throw
	// the other's away on every frame.
	key := x1ArtKey{m.ID, streaming}
	e := cs[key]
	if e == nil || e.full != full {
		// Streaming incremental fast path: when appending plain tokens that cannot
		// open or close an artifact fence/XML tag (including across the boundary),
		// update the cached entry in O(len(delta)) instead of re-running 5+ global
		// regexes across the entire message on every token.
		if e != nil && streaming && e.first == first && len(full) > len(e.full) && strings.HasPrefix(full, e.full) {
			delta := full[len(e.full):]
			prevTailSafe := !strings.HasSuffix(e.full, "`") && !strings.HasSuffix(e.full, "<") && !strings.HasSuffix(e.full, "-") && !strings.HasSuffix(e.full, "\n")
			if prevTailSafe && !strings.Contains(delta, "``") && !strings.Contains(delta, "<") && !strings.Contains(delta, "\n---") && !strings.Contains(delta, "\n\n\n") {
				if e.streamID != "" && len(e.arts) > 0 {
					e.arts[len(e.arts)-1].content += delta
					e.full = full
					goto cached
				}
				if e.streamID == "" && len(e.arts) > 0 {
					if e.text != "" {
						e.text += delta
					}
					e.full = full
					goto cached
				}
				if e.streamID == "" && len(e.arts) == 0 {
					e.full = full
					goto cached
				}
			}
		}
		if len(cs) > 256 {
			clear(cs)
		}
		e = &x1ArtCache{full: full, first: first}
		e.arts, e.text = msgParseArtifacts(full, m.ID)
		if streaming {
			t, rest, ok := apStreamTail(e.text, m.ID, len(e.arts))
			e.text = rest
			if ok {
				e.arts = append(e.arts, t)
				e.streamID = t.id
			}
		}
		if len(e.arts) > 0 {
			e.text = x1ArtBlank3.ReplaceAllString(x1ArtHrAfter.ReplaceAllString(x1ArtHrBefore.ReplaceAllString(e.text, "\n$1"), "$1\n"), "\n\n")
			e.text = strings.TrimSpace(e.text)
		}
		cs[key] = e
	}
cached:
	return e, streaming
}
