package turns

// G339: drift from f2d209145 (activeToolSet.ts hideLoadedToolErrors). A
// direct call to a catalog tool the turn left out is settled by the SDK as
// an error card ("Model tried to call unavailable tool 'Edit'. Available
// tools: …") before the next step loads the tool and the model calls it
// again (deferredToolsCalled), so the chat showed a red error for a call
// that went through on the retry (Discord: tangcuyu). That card is dropped
// from the streamed and stored message; one for a name the catalog lacks
// (made up by the model) stays, since nothing loads it.

import (
	"iter"
	"strings"

	"github.com/yetone/alma/server-go/ai"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var unavailableToolError = lazyre.New(`^Model tried to call unavailable tool '([^']+)'`)

// loadedToolError reports p as the unavailable-tool card of a catalog tool.
func loadedToolError(p *ai.UIMessagePart, catalog map[string]*ai.Tool) bool {
	if p.State != "output-error" || p.ErrorText == nil {
		return false
	}
	m := unavailableToolError.FindStringSubmatch(*p.ErrorText)
	if m == nil {
		return false
	}
	name := m[1]
	if _, ok := catalog[name]; !ok {
		return false
	}
	switch {
	case p.Type == "dynamic-tool":
		return p.ToolName == name
	case strings.HasPrefix(p.Type, "tool-"):
		return p.Type[len("tool-"):] == name
	}
	return false
}

// withoutLoadedToolErrors is withoutLoadedToolErrors: m without those
// cards (m itself when it has none).
func withoutLoadedToolErrors(m ai.UIMessage, catalog map[string]*ai.Tool) ai.UIMessage {
	var out []ai.UIMessagePart
	dropped := false
	for i := range m.Parts {
		if loadedToolError(&m.Parts[i], catalog) {
			if !dropped {
				out = append(make([]ai.UIMessagePart, 0, len(m.Parts)), m.Parts[:i]...)
				dropped = true
			}
			continue
		}
		if dropped {
			out = append(out, m.Parts[i])
		}
	}
	if dropped {
		m.Parts = out
	}
	return m
}

// hideLoadedToolErrors is hideLoadedToolErrors over the turn's snapshots;
// catalog is the turn's tools when it has an active set (nil: none hidden).
func hideLoadedToolErrors(src iter.Seq2[ai.UIMessage, error], catalog map[string]*ai.Tool) iter.Seq2[ai.UIMessage, error] {
	return func(yield func(ai.UIMessage, error) bool) {
		for m, err := range src {
			if !yield(withoutLoadedToolErrors(m, catalog), err) {
				return
			}
		}
	}
}
