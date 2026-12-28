package app

// Memory that cannot search says so. A provider with no embedding model
// (a custom gateway, X: Xezn_w) left semantic memory off without a word:
// the server's memory_retrieval_progress only reached the typing row, and
// that row never shows a "ready" stage. The server now tells why it had to
// look by words alone (noEmbeddingModel, error); the app raises it once and
// Settings → Memory keeps showing it under the model picker until it clears.

import (
	"encoding/json"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// memNoEmbeddingPref remembers that the no-model notice was shown: it is
// a setup hint, not news, so it toasts once ever. Settings keeps it.
const memNoEmbeddingPref = "alma-memory-no-embedding-notice"

type memNotice struct {
	missing bool   // no provider serves an embedding model
	err     string // the last retrieval failure
	// errToasted: a failing model toasts once per run, not every turn.
	errToasted bool
}

// memRetrievalNotice reads a memory_retrieval_progress payload, whichever
// thread it is for: the embedding setup is the app's, not the thread's.
func (a *App) memRetrievalNotice(data json.RawMessage) {
	var d struct {
		Stage            string `json:"stage"`
		NoEmbeddingModel bool   `json:"noEmbeddingModel"`
		Error            string `json:"error"`
	}
	if json.Unmarshal(data, &d) != nil || d.Stage != "ready" {
		return
	}
	n := &a.memNote
	switch {
	case d.NoEmbeddingModel:
		n.missing, n.err = true, ""
		if !artPrefBool(memNoEmbeddingPref, false) {
			artPrefSet(memNoEmbeddingPref, true)
			a.memNoticeToast(i18n.T("settings.memory.embeddingMissing", "Memory has no embedding model"),
				i18n.T("settings.memory.embeddingMissingDesc", ""))
		}
	case d.Error != "":
		n.missing, n.err = false, d.Error
		if !n.errToasted {
			n.errToasted = true
			a.memNoticeToast(i18n.T("settings.memory.embeddingFailed", "Memory's embedding model failed"),
				i18n.T("settings.memory.embeddingFailedDesc", d.Error))
		}
	default:
		// A search that ran: whatever was wrong is fixed.
		n.missing, n.err = false, ""
	}
}

func (a *App) memNoticeToast(title, desc string) {
	it := a.pushToast(toastError, title, desc)
	if it == nil {
		return
	}
	it.action = i18n.T("settings.memory.setUp", "Set Up")
	it.onAction = func() { a.openSettingsTab("memory", "") }
}

// memNoticeText is the panel Settings → Memory shows under the picker;
// empty when memory searched fine last time.
func (a *App) memNoticeText() (title, detail string) {
	switch n := a.memNote; {
	case n.missing:
		return i18n.T("settings.memory.embeddingMissing", "Memory has no embedding model"),
			i18n.T("settings.memory.embeddingMissingDesc", "")
	case n.err != "":
		return i18n.T("settings.memory.embeddingFailed", "Memory's embedding model failed"), n.err
	}
	return "", ""
}

// memNoticeClear: a new embedding model is picked, so the old reason no
// longer holds; the next search reports afresh.
func (a *App) memNoticeClear() { a.memNote = memNotice{} }

// memExtractOnEvent: the model that extracts memories fails, or works again
// (Discord: Freedom: days of failures that only the log knew of). The server
// tells once a streak.
func (a *App) memExtractOnEvent(ev api.Event) {
	if ev.Type != "memory_extraction" {
		return
	}
	var d struct {
		Failing    bool                  `json:"failing"`
		Extraction *api.MemoryExtraction `json:"extraction"`
	}
	if json.Unmarshal(ev.Data, &d) != nil {
		return
	}
	a.memExtract = d.Extraction
	if d.Failing && d.Extraction != nil {
		a.memNoticeToast(memExtractText(d.Extraction))
	}
}

func memExtractText(e *api.MemoryExtraction) (title, detail string) {
	name := func(model string) string {
		if _, m, ok := strings.Cut(model, ":"); ok {
			return m
		}
		return model
	}
	detail = i18n.T("settings.memory.extractFailedReason", "{{model}}: {{error}}", "model", name(e.Model), "error", e.Error)
	if e.StoodIn != "" {
		return i18n.T("settings.memory.extractStoodIn", "Memory's model failed, so {{model}} was used", "model", name(e.StoodIn)), detail
	}
	return i18n.T("settings.memory.extractFailed", "Memories could not be extracted"), detail
}

// memExtractPanel is the same under the memory tool model's picker, until an
// extraction works or another model is picked.
func (a *App) memExtractPanel(c *ui.Context, p *theme.Palette) {
	e := a.memExtract
	if e == nil {
		return
	}
	if picked := a.sw.str("memory.toolModel"); picked != "" && picked != e.Model {
		return
	}
	title, detail := memExtractText(e)
	memFailPanel(c, p, title, detail, nil)
}
