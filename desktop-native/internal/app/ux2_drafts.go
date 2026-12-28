package app

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Every thread's unsent text survives a restart, as T3Code's per-thread
// drafts: kept in one prefs entry, written 300ms after the last edit,
// dropped when sent or emptied. The oldest go past uxDraftCap.

const (
	uxDraftsKey = "alma.threadDrafts"
	uxDraftCap  = 200
)

var (
	uxDraftDebounce = 300 * time.Millisecond
	uxDraftPersist  = true // off in unit tests: every App there starts clean
)

type uxDraft struct {
	Text string `json:"text"`
	At   int64  `json:"at"`
}

type uxDraftStore struct {
	mu     sync.Mutex
	loaded bool
	all    map[string]uxDraft
	seen   map[string]bool // keys whose saved draft was offered to the composer
	timer  *time.Timer
}

// uxDraftsPref is where a's drafts are kept. A dock App (ux34_side_home.go)
// has its own place: each App writes all it knows of, and would put back what
// another has sent.
func (a *App) uxDraftsPref() string {
	if a.rc.dock {
		return uxDraftsKey + ":" + a.rc.host
	}
	return uxDraftsKey
}

func (a *App) uxDrafts() *uxDraftStore {
	d := &a.ux2.drafts
	if !d.loaded {
		d.loaded = true
		d.all = map[string]uxDraft{}
		d.seen = map[string]bool{}
		if uxDraftPersist {
			_ = artPrefGet(a.uxDraftsPref(), &d.all)
		}
		if d.all == nil {
			d.all = map[string]uxDraft{}
		}
	}
	return d
}

// uxDraftLoad gives a thread's composer its saved text the first time it
// is built this session.
func (a *App) uxDraftLoad(key, text string) string {
	d := a.uxDrafts()
	if d.seen[key] {
		return text
	}
	d.seen[key] = true
	if text == "" {
		if v, ok := d.all[key]; ok {
			return v.Text
		}
	}
	return text
}

// uxDraftSave records the thread's text when it changed; the prefs file
// is written once the typing pauses.
func (a *App) uxDraftSave(key, text string) {
	d := a.uxDrafts()
	if !d.seen[key] || a.cmp.submitting || a.cmp.editID != "" {
		return
	}
	if v, ok := d.all[key]; ok && v.Text == text || !ok && text == "" {
		return
	}
	if text == "" {
		delete(d.all, key)
	} else {
		d.all[key] = uxDraft{Text: text, At: time.Now().UnixMilli()}
	}
	if !uxDraftPersist {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.timer != nil {
		d.timer.Stop()
	}
	snap := uxDraftTrim(d.all)
	pref := a.uxDraftsPref()
	d.timer = time.AfterFunc(uxDraftDebounce, func() { artPrefSet(pref, snap) })
}

// uxDraftForget drops a deleted thread's unsent text, kept and saved
// alike (T3Code #29564): it has no composer to come back to.
func (a *App) uxDraftForget(key string) {
	delete(a.draft, key)
	d := a.uxDrafts()
	if _, ok := d.all[key]; !ok {
		return
	}
	d.seen[key] = true
	sub, edit := a.cmp.submitting, a.cmp.editID
	a.cmp.submitting, a.cmp.editID = false, ""
	a.uxDraftSave(key, "")
	a.cmp.submitting, a.cmp.editID = sub, edit
}

// uxDraftTake puts text in key's composer, as if it had been typed there.
func (a *App) uxDraftTake(key, text string) {
	d := a.uxDrafts()
	a.draft[key], d.seen[key] = text, true
	sub, edit := a.cmp.submitting, a.cmp.editID
	a.cmp.submitting, a.cmp.editID = false, ""
	a.uxDraftSave(key, text)
	a.cmp.submitting, a.cmp.editID = sub, edit
}

// uxDraftTrim copies the drafts, the newest uxDraftCap of them.
func uxDraftTrim(all map[string]uxDraft) map[string]uxDraft {
	keys := make([]string, 0, len(all))
	for k := range all {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(i, j int) bool { return all[keys[i]].At > all[keys[j]].At })
	out := make(map[string]uxDraft, min(len(keys), uxDraftCap))
	for i, k := range keys {
		if i == uxDraftCap {
			break
		}
		out[k] = all[k]
	}
	return out
}

type ux2State struct {
	drafts uxDraftStore
}

// sbHasDraft reports whether the thread holds unsent text, so its sidebar
// row can say so, as T3Code's draft pen.
func (a *App) sbHasDraft(id string) bool {
	d := a.uxDrafts()
	if d.seen[id] {
		return strings.TrimSpace(a.draft[id]) != ""
	}
	return strings.TrimSpace(d.all[id].Text) != ""
}

// sbDraftPen is the row's draft mark; the open thread shows its draft in
// the composer already.
func (a *App) sbDraftPen(c *ui.Context, p *theme.Palette, id string, size float32) sbInk {
	if a.spRecordingIn(id) { // speech.go: dictation records into this thread, wherever you are
		return spRowMic(c, p, size)
	}
	if a.current == id || !a.sbHasDraft(id) {
		return sbInk{}
	}
	ink := p.MutedForeground.Alpha(0.7)
	b := ui.Box(c.Key("draft")).Shrink(0).Tooltip(i18n.T("sidebar.draft", "Unsent draft"))
	b.Children(func() {
		ui.Icon(c, icPencil).Size(size, size).TextColor(ink)
	})
	return sbInk{b, ink}
}
