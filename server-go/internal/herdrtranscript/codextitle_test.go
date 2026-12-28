package herdrtranscript

import (
	"database/sql"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseCodexTitle(t *testing.T) {
	for _, c := range []struct{ in, thread, project string }{
		{"mend the sail | boat", "mend the sail", "boat"},
		{"⠙ mend the sail | boat", "mend the sail", "boat"},
		{"check a | b, then c | boat", "check a | b, then c", "boat"},
		{"boat", "", ""},
		{"⠙ boat", "", ""},
		{"", "", ""},
		{" | boat", "", ""},
	} {
		got, ok := parseCodexTitle(c.in)
		if ok != (c.thread != "") || ok && (got.thread != c.thread || got.project != c.project) {
			t.Errorf("%q: %+v %v", c.in, got, ok)
		}
	}
}

// The cuts and the project's name are as Codex 0.180.0 wrote them.
func TestCodexTitleShows(t *testing.T) {
	long := "please go through every single window of the house and check that each of them closes"
	for _, c := range []struct {
		title, thread, cwd string
		want               bool
	}{
		{"mend the sail | boat", "mend the sail", "/w/boat", true},
		{"mend the sail | boat", "mend the sail", "/w/boat/hull/deep", true},
		{"mend the sail | boat", "mend the sail", `C:\w\boat`, true},
		{"mend the sail | boat", "mend the\n  sail", "/w/boat", true},
		{"mend the sail | boat", "mend the sail", "/w/lamp", false},
		{"mend the sail | boat", "mend the sails", "/w/boat", false},
		{"please go through every single window of the... | a-really-long-project...", long, "/w/a-really-long-project-folder-name", true},
		{"please go through every single window of the... | a-really-long-project...", "please go home", "/w/a-really-long-project-folder-name", false},
		{"fix... | boat", "fix the sail", "/w/boat", false},
		{"mend the sail | boat", "", "/w/boat", false},
		{"mend the sail | boat", "mend the sail", "", false},
	} {
		title, ok := parseCodexTitle(c.title)
		if !ok {
			t.Fatalf("%q not read", c.title)
		}
		if got := title.shows(CodexThread{Title: c.thread, Cwd: c.cwd}); got != c.want {
			t.Errorf("%q for %q in %s: %v", c.title, c.thread, c.cwd, got)
		}
	}
}

// titleRig is a finder over a registry alone: no rollout in any folder, as a
// Codex whose daemon holds them leaves the pane.
type titleRig struct {
	f       *CodexSessionFinder
	now     float64
	threads []CodexThread
	procs   []CodexProcess
}

func newTitleRig(t *testing.T) *titleRig {
	r := &titleRig{now: float64(time.Date(2026, 12, 28, 5, 0, 0, 0, time.UTC).UnixMilli())}
	r.f = NewCodexSessionFinder(CodexSessionFinderDeps{
		Home:      t.TempDir(),
		Now:       func() float64 { return r.now },
		Processes: func() ([]CodexProcess, error) { return r.procs, nil },
		Threads:   func() ([]CodexThread, error) { return r.threads, nil },
		Zone:      time.UTC,
	})
	return r
}

func (r *titleRig) find(panes ...CodexPane) string {
	r.now += 60_000
	var out []string
	for _, n := range r.f.Find(panes, nil, nil, nil) {
		out = append(out, n.PaneID+"="+n.SessionID)
	}
	return strings.Join(out, " ")
}

// A session of another project, opened from Codex's own list in a Codex
// started in the home folder, is the pane's (Discord: xiaoyumuxi).
func TestCodexThreadOfAnotherFolderByTitle(t *testing.T) {
	const hour = 3_600_000
	pane := func(id, title string) CodexPane {
		return CodexPane{PaneID: id, Agent: "codex", Cwd: "/home/me", Status: "working", Title: title}
	}
	for _, withProcess := range []bool{true, false} {
		rig := func(threads ...CodexThread) *titleRig {
			r := newTitleRig(t)
			r.threads = threads
			if withProcess {
				r.procs = []CodexProcess{{PaneID: "p1", Started: r.now}, {PaneID: "p2", Started: r.now}}
			}
			r.find(pane("p1", "me"), pane("p2", "me"))
			return r
		}
		old := newTitleRig(t).now - 24*hour
		boat := CodexThread{ID: "boat", Cwd: "/w/boat", Title: "mend the sail", Created: old, Updated: old}
		lamp := CodexThread{ID: "lamp", Cwd: "/w/lamp", Title: "paint it green", Created: old, Updated: old}

		if got := rig(boat, lamp).find(pane("p1", "⠙ mend the sail | boat")); got != "p1=boat" {
			t.Errorf("process %v: opened from the list: %q", withProcess, got)
		}
		if got := rig(boat, lamp).find(pane("p1", "me")); got != "" {
			t.Errorf("process %v: no thread in the title: %q", withProcess, got)
		}
		if got := rig(boat, lamp).find(pane("p1", "mend the sail | boat"), pane("p2", "paint it green | lamp")); got != "p1=boat p2=lamp" {
			t.Errorf("process %v: two panes: %q", withProcess, got)
		}

		// Two of one name: the one written since, or none.
		twin := boat
		twin.ID = "twin"
		if got := rig(boat, twin).find(pane("p1", "mend the sail | boat")); got != "" {
			t.Errorf("process %v: two of one name: %q", withProcess, got)
		}
		twin.Updated = old + 25*hour
		if got := rig(boat, twin).find(pane("p1", "mend the sail | boat")); got != "p1=twin" {
			t.Errorf("process %v: the one written since: %q", withProcess, got)
		}
		archived, side := boat, boat
		archived.Archived, side.Side = true, true
		if got := rig(archived, side).find(pane("p1", "mend the sail | boat")); got != "" {
			t.Errorf("process %v: archived or beside the chat: %q", withProcess, got)
		}

		// Shown in another pane already.
		r := rig(boat, lamp)
		held := pane("p2", "mend the sail | boat")
		held.Session = &CodexPaneSession{Agent: "codex", Value: "boat"}
		if got := r.find(pane("p1", "mend the sail | boat"), held); got != "" {
			t.Errorf("process %v: another pane's: %q", withProcess, got)
		}

		// Another picked from the list later: the pane follows, and stays.
		r = rig(boat, lamp)
		on := func(session, title string) CodexPane {
			p := pane("p1", title)
			p.Session = &CodexPaneSession{Agent: "codex", Value: session}
			return p
		}
		r.find(on("boat", "mend the sail | boat"))
		if got := r.find(on("boat", "mend the sail | boat")); got != "" {
			t.Errorf("process %v: moved off its own: %q", withProcess, got)
		}
		if got := r.find(on("boat", "paint it green | lamp")); got != "p1=lamp" {
			t.Errorf("process %v: another picked: %q", withProcess, got)
		}
		if got := r.find(on("lamp", "paint it green | lamp")); got != "" {
			t.Errorf("process %v: moved again: %q", withProcess, got)
		}
		if got := r.find(on("lamp", "mend the sail | boat")); got != "p1=boat" {
			t.Errorf("process %v: back to the first: %q", withProcess, got)
		}
	}
}

// The title a Codex left behind isn't the next one's in that terminal.
func TestCodexTitleOfTheOneBefore(t *testing.T) {
	r := newTitleRig(t)
	r.threads = []CodexThread{{ID: "boat", Cwd: "/w/boat", Title: "mend the sail"}}
	p := CodexPane{PaneID: "p1", Agent: "codex", Cwd: "/home/me", Title: "mend the sail | boat"}
	r.procs = []CodexProcess{{PaneID: "p1", Started: r.now + 58_000}}
	if got := r.find(p); got != "" {
		t.Errorf("just begun: %q", got)
	}
	if got := r.find(p); got != "p1=boat" {
		t.Errorf("a minute later: %q", got)
	}
}

// The registry's name of a thread, else its title; neither in an old one.
func TestCodexRegistryTitles(t *testing.T) {
	for name, c := range map[string]struct{ cols, vals, want string }{
		"named": {", name TEXT, title TEXT", ", 'the sail', 'mend the sail, please'", "the sail"},
		"title": {", name TEXT, title TEXT", ", NULL, 'mend\n the sail'", "mend the sail"},
		"old":   {"", "", ""},
	} {
		home := t.TempDir()
		db, err := sql.Open("sqlite3", "file:"+filepath.Join(home, "state_5.sqlite"))
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{
			`CREATE TABLE threads (id TEXT, cwd TEXT, created_at INTEGER, updated_at INTEGER, created_at_ms INTEGER, updated_at_ms INTEGER, archived INTEGER` + c.cols + `)`,
			`INSERT INTO threads VALUES ('boat', '/w/boat', 1, 2, NULL, NULL, 0` + c.vals + `)`,
		} {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(name, err)
			}
		}
		db.Close()
		got, err := registryThreads(home)
		if err != nil || len(got) != 1 || got[0].Title != c.want {
			t.Errorf("%s: %+v %v", name, got, err)
		}
	}
}
