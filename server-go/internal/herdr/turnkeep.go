package herdr

import (
	"encoding/json"
	"log"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
)

// Latest turns kept across restarts. The first snapshot after a start names
// every agent pane, asleep ones too, and each name began with reading the
// transcript back to the user's last ask: with 537 sleeping chats that was
// 20 s at two cores and more, after every update, to find names that
// turn-titles.json already had. What was read is written down with the
// file's size and time, and read again only once the file changed.

// turnRules is the version of how a latest turn is told (ReadLatestTurn and
// what it goes by). Raise it when the same transcript would now give another
// turn, so those kept are read anew. TestTurnRulesVersion watches over it.
const turnRules = 1

const (
	// keepTurnsMS is how long changes wait to be written down together.
	keepTurnsMS = 15_000
	// keepTurnDays: a turn not asked for this long is let go.
	keepTurnDays = 30
	// unnamedDays: a turn the model had no usable name for is put to it
	// again after this long, not at every start.
	unnamedDays = 7
)

// keptTurn is a transcript's latest turn as TurnNamer needs it.
type keptTurn struct {
	// Size and Mod (ns) are the transcript's when it was read.
	Size int64 `json:"size"`
	Mod  int64 `json:"mod"`
	// Day (since 1970) is when it was last asked for.
	Day int64 `json:"day"`
	// ID is the turn's, "" for a transcript with none.
	ID string `json:"id,omitempty"`
	// Title is the model's name for it; Ask the user's own words, for
	// while there is none.
	Title string `json:"title,omitempty"`
	Ask   string `json:"ask,omitempty"`
	// Text is what the model names it from, until it has.
	Text string `json:"text,omitempty"`
	// Unnamed is the day the model answered with nothing usable.
	Unnamed int64 `json:"unnamed,omitempty"`
	// Mark is turnMark at Size: what is still there once the transcript
	// only grew. "" for a turn told by no ask of the user's.
	Mark string `json:"mark,omitempty"`
}

// turnSource is the file a turn was read from, as it was then.
type turnSource struct {
	path      string
	size, mod int64
}

// turnSourceOf is t's file, ok false when its latest turn isn't told by one
// file alone.
func turnSourceOf(t TurnTailReader) (s turnSource, ok bool) {
	tr, _ := t.(*herdrtranscript.Transcript)
	if tr == nil || tr.Path == "" || tr.Sidechain {
		return s, false
	}
	switch tr.Format {
	case "", herdrtranscript.Claude, herdrtranscript.Pi, herdrtranscript.Codex:
	default:
		return s, false
	}
	st, err := os.Stat(tr.Path)
	if err != nil || !st.Mode().IsRegular() {
		return s, false
	}
	return turnSource{tr.Path, st.Size(), st.ModTime().UnixNano()}, true
}

// TurnKeep is the latest turns kept in a file, by transcript.
type TurnKeep struct {
	file  string
	now   func() time.Time
	after func(ms float64, f func()) func()

	mu     sync.Mutex
	turns  map[string]*keptTurn
	saving bool
	dirty  bool
}

type keptTurns struct {
	Rules int                  `json:"rules"`
	Turns map[string]*keptTurn `json:"turns"`
}

// NewTurnKeep reads the turns kept in file. after is setTimeout (nil:
// time.AfterFunc).
func NewTurnKeep(file string, after func(ms float64, f func()) func()) *TurnKeep {
	k := &TurnKeep{file: file, now: time.Now, after: after, turns: map[string]*keptTurn{}}
	if after == nil {
		k.after = func(ms float64, f func()) func() {
			tm := time.AfterFunc(time.Duration(ms*float64(time.Millisecond)), f)
			return func() { tm.Stop() }
		}
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return k
	}
	var saved keptTurns
	if json.Unmarshal(data, &saved) != nil || saved.Rules != turnRules {
		return k
	}
	for path, t := range saved.Turns {
		// A title the rules now call generic is asked for anew
		// (TurnTitles.load does the same).
		if t != nil && !IsGenericTurnTitle(t.Title) {
			k.turns[path] = t
		}
	}
	return k
}

func (k *TurnKeep) day() int64 { return k.now().Unix() / 86_400 }

// get is the turn read from s before, ok false when there is none or the
// file changed since.
func (k *TurnKeep) get(s turnSource) (t keptTurn, ok bool) {
	k.mu.Lock()
	defer k.mu.Unlock()
	had := k.turns[s.path]
	if had == nil || had.Size != s.size || had.Mod != s.mod {
		return t, false
	}
	if d := k.day(); had.Day != d {
		had.Day = d
		k.changedLocked()
	}
	return *had, true
}

// last is the turn read from file the last time, whatever it holds now.
func (k *TurnKeep) last(file string) keptTurn {
	k.mu.Lock()
	defer k.mu.Unlock()
	if had := k.turns[file]; had != nil {
		return *had
	}
	return keptTurn{}
}

// put notes t as s's latest turn, and gives it back with the name it has:
// a chat that went on with "continue" is still in the turn it was in.
func (k *TurnKeep) put(s turnSource, t keptTurn) keptTurn {
	k.mu.Lock()
	defer k.mu.Unlock()
	if had := k.turns[s.path]; had != nil && had.ID == t.ID && had.Title != "" {
		t.Title, t.Ask, t.Text = had.Title, "", ""
	}
	// Its own words: cut from the page read, they would keep all of it.
	t.ID, t.Ask, t.Text = strings.Clone(t.ID), strings.Clone(t.Ask), strings.Clone(t.Text)
	t.Size, t.Mod, t.Day = s.size, s.mod, k.day()
	k.turns[s.path] = &t
	k.changedLocked()
	return t
}

// named notes what the model said to s's turn id: its title, or with
// title "" that it had nothing usable.
func (k *TurnKeep) named(s turnSource, id, title string) {
	k.mu.Lock()
	defer k.mu.Unlock()
	t := k.turns[s.path]
	if t == nil || t.ID != id {
		return
	}
	// The name is the turn's however far its file went on since; that there
	// is none was said of what the turn held then.
	if title == "" && (t.Size != s.size || t.Mod != s.mod) {
		return
	}
	n := *t
	if title != "" {
		n.Title, n.Text, n.Ask, n.Unnamed = title, "", "", 0
	} else {
		n.Unnamed = k.day()
	}
	if n == *t {
		return
	}
	k.turns[s.path] = &n
	k.changedLocked()
}

func (k *TurnKeep) changedLocked() {
	k.dirty = true
	if k.saving {
		return
	}
	k.saving = true
	k.after(keepTurnsMS, func() {
		k.mu.Lock()
		k.saving = false
		k.mu.Unlock()
		k.Save()
	})
}

// Save writes the turns down now, if any changed (nil: nothing).
func (k *TurnKeep) Save() {
	if k == nil {
		return
	}
	k.mu.Lock()
	defer k.mu.Unlock()
	if !k.dirty {
		return
	}
	k.dirty = false
	old := k.day() - keepTurnDays
	for path, t := range k.turns {
		if t.Day < old {
			delete(k.turns, path)
		}
	}
	data, err := json.Marshal(keptTurns{turnRules, k.turns})
	if err == nil {
		err = writePrivate(k.file, data)
	}
	if err != nil {
		log.Printf("[herdr] keeping the agents' latest turns failed: %v", err)
	}
}

// writePrivate puts data at file, whole or not at all, for the user alone:
// it holds what they asked.
func writePrivate(file string, data []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".turns-*") // 0600
	if err != nil {
		return err
	}
	_, err = tmp.Write(data)
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), file)
	}
	if err != nil {
		os.Remove(tmp.Name())
	}
	return err
}
