package app

// How an agent's chat is found by name: every word typed is somewhere in its
// title, latest task, workspace, agent or folder. The search itself is the
// palette's (palette_agents.go).

import (
	"strings"
	"unicode"

	"golang.org/x/text/runes"
	"golang.org/x/text/transform"
	"golang.org/x/text/unicode/norm"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

// hdsFold is s lowercased, its accents dropped: "Café" finds "cafe".
func hdsFold(s string) string {
	for _, r := range s {
		if r >= unicode.MaxASCII+1 {
			return hdsFoldWith(hdsFolder(), s)
		}
	}
	return strings.ToLower(s)
}

func hdsFolder() transform.Transformer {
	return transform.Chain(norm.NFD, runes.Remove(runes.In(unicode.Mn)), norm.NFC)
}

func hdsFoldWith(t transform.Transformer, s string) string {
	if out, _, err := transform.String(t, s); err == nil {
		s = out
	}
	return strings.ToLower(s)
}

// hdsSearchMatch says whether every word of query is somewhere in hay.
func hdsSearchMatch(query string, hay ...string) bool {
	words := strings.Fields(hdsFold(query))
	if len(words) == 0 {
		return true
	}
	h := hdsFold(strings.Join(hay, "\n"))
	for _, w := range words {
		if !strings.Contains(h, w) {
			return false
		}
	}
	return true
}

// hdsConvHay is what a chat is found by.
func hdsConvHay(snap herdr.Snapshot, cv herdr.Conversation) []string {
	hay := []string{cv.Title, herdr.LatestTask(cv.Pane, cv.Title), herdr.PaneAgentLabel(cv.Pane), cv.Pane.Cwd, cv.Pane.SessionAgent, cv.Pane.Agent}
	if ws := snap.FindWorkspace(cv.Tab.WorkspaceID); ws != nil {
		hay = append(hay, ws.Label, ws.Machine)
	}
	return hay
}
