package herdr

// delete-chat.ts: deleting a chat's own session record (Delete… in a
// chat's menu, with "Also delete the session" ticked; Discord: flydreamu2,
// #898): the files the agent CLI keeps for that one session, found by its
// exact id, so it can't be resumed afterwards. Only Claude Code,
// Antigravity (agy) and pi (omp), never Codex, whose ~/.codex/sessions
// also holds what other tools read. Nothing outside the agent's own
// folders is touched, and nothing is matched by prefix or pattern beyond
// the id.

import (
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/ncruces/go-sqlite3"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// hasSessionRecord is hasSessionRecord: an agent whose record may go.
func hasSessionRecord(agent string) bool {
	return agent == "claude" || agent == "agy" || agent == "pi" || agent == "omp"
}

// safeID is SAFE_ID: letters, digits, '-', '_' and '.'.
var safeID = lazyre.New(`^[A-Za-z0-9][A-Za-z0-9._-]{5,127}$`)

// safeSessionID is safeSessionId: a session id safe to put in a path,
// never with "..".
func safeSessionID(id string) bool {
	return safeID.MatchString(id) && !strings.Contains(id, "..")
}

// SessionRecordPlaces is SessionRecordPlaces: Claude Code's state folders,
// agy's app data folders, and the home folder.
type SessionRecordPlaces struct {
	Claude, Agy []string
	Home        string
}

// within is within: p is inside root (not root itself).
func within(root, p string) bool {
	rel, err := filepath.Rel(root, p)
	return err == nil && rel != "." && rel != "" && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}

func dirEntries(dir string) []os.DirEntry {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	return ents
}

// SessionRecordPaths is sessionRecordPaths: the files and folders that
// hold this session, by the agent's own layout.
func SessionRecordPaths(agent, session string, places SessionRecordPlaces) []string {
	out := []string{}
	add := func(p string) {
		if _, err := os.Stat(p); err == nil && !slices.Contains(out, p) {
			out = append(out, p)
		}
	}
	if agent == "pi" || agent == "omp" {
		roots := []string{filepath.Join(places.Home, ".pi", "agent", "sessions"), filepath.Join(places.Home, ".omp", "agent", "sessions")}
		if filepath.IsAbs(session) {
			// A session file: only one under pi's own sessions folders.
			file := filepath.Clean(session)
			if strings.HasSuffix(file, ".jsonl") && slices.ContainsFunc(roots, func(r string) bool { return within(r, file) }) {
				add(file)
			}
			return out
		}
		if !safeSessionID(session) {
			return out
		}
		for _, root := range roots {
			for _, d := range dirEntries(root) {
				if !d.IsDir() {
					continue
				}
				for _, f := range dirEntries(filepath.Join(root, d.Name())) {
					if f.Type().IsRegular() && (f.Name() == session+".jsonl" || strings.HasSuffix(f.Name(), "_"+session+".jsonl")) {
						add(filepath.Join(root, d.Name(), f.Name()))
					}
				}
			}
		}
		return out
	}
	if !safeSessionID(session) {
		return out
	}
	if agent == "claude" {
		for _, dir := range places.Claude {
			projects := filepath.Join(dir, "projects")
			for _, d := range dirEntries(projects) {
				if !d.IsDir() {
					continue
				}
				add(filepath.Join(projects, d.Name(), session+".jsonl"))
				// Its subagents' transcripts and big tool results.
				add(filepath.Join(projects, d.Name(), session))
			}
			add(filepath.Join(dir, "file-history", session))
			add(filepath.Join(dir, "session-env", session))
			for _, f := range dirEntries(filepath.Join(dir, "todos")) {
				if f.Type().IsRegular() && strings.HasPrefix(f.Name(), session+"-agent-") && strings.HasSuffix(f.Name(), ".json") {
					add(filepath.Join(dir, "todos", f.Name()))
				}
			}
		}
		return out
	}
	for _, dir := range places.Agy {
		for _, ext := range []string{".db", ".db-wal", ".db-shm", ".pb"} {
			add(filepath.Join(dir, "conversations", session+ext))
		}
		add(filepath.Join(dir, "implicit", session+".pb"))
		add(filepath.Join(dir, "brain", session))
		add(filepath.Join(dir, "annotations", session+".pbtxt"))
	}
	return out
}

// forgetAgyIndex takes the session out of agy's index, so its own list
// doesn't offer it any more.
func forgetAgyIndex(dirs []string, session string) {
	for _, dir := range dirs {
		file := filepath.Join(dir, "conversation_summaries.db")
		if _, err := os.Stat(file); err != nil {
			continue
		}
		if err := deleteAgyRows(file, session); err != nil {
			log.Printf("[herdr] couldn't take %s out of agy's index: %v", session, err)
		}
	}
}

func deleteAgyRows(file, session string) error {
	db, err := sqlite3.OpenFlags(file, sqlite3.OPEN_READWRITE)
	if err != nil {
		return err
	}
	defer db.Close()
	if err := db.BusyTimeout(2 * time.Second); err != nil {
		return err
	}
	run := func(sql string) error {
		st, _, err := db.Prepare(sql)
		if err != nil {
			return err
		}
		defer st.Close()
		if err := st.BindText(1, session); err != nil {
			return err
		}
		return st.Exec()
	}
	if err := run("DELETE FROM conversation_summaries WHERE conversation_id = ?"); err != nil {
		return err
	}
	_ = run("DELETE FROM conversation_parents WHERE conversation_id = ?") // an older agy without the table
	return nil
}

// DeleteSessionRecord is deleteSessionRecord: deletes the session's
// record; what was removed.
func DeleteSessionRecord(agent, session string, places SessionRecordPlaces) []string {
	removed := []string{}
	for _, p := range SessionRecordPaths(agent, session, places) {
		if err := os.RemoveAll(p); err != nil {
			log.Printf("[herdr] couldn't delete %s: %v", p, err)
			continue
		}
		removed = append(removed, p)
	}
	if agent == "agy" && safeSessionID(session) {
		forgetAgyIndex(places.Agy, session)
	}
	return removed
}
