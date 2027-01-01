package archiver

// What must not stay in the archive. The files are
// plain text that `alma memory grep` reads into other chats' turns, so:
//
//   - an incognito chat and a bot room's hidden lane are never written, on
//     any path (kept, state);
//   - a chat that is deleted, or switched to incognito, loses its file at
//     once (Observe → Forget), whether it went to Recently Deleted or for
//     good; restored, it is written again (ArchiveThread);
//   - what earlier versions left behind goes in a sweep, once per launch and
//     after a full rebuild.
//
// A file is removed on its front matter alone (readHead): the folder can be
// the user's own, with Markdown of theirs in it.

import (
	"bufio"
	"bytes"
	"database/sql"
	"errors"
	"io"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/botlane"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/trash"
)

// private is the WHERE condition of a chat that has no archive: incognito,
// or a bot room's lane.
var private = `(COALESCE(is_incognito, 0) <> 0 OR NOT (` + botlane.NotLane("") + `))`

// kept is the WHERE condition of the chats a pass writes.
var kept = `title NOT LIKE '⏰ Cron:%' AND NOT ` + private

// trashFile moves a file to the user's trash (tests replace it).
var trashFile = trash.File

type chatState int

const (
	chatKept    chatState = iota // it has an archive
	chatPrivate                  // incognito, or a lane
	chatGone                     // no such chat
)

// state is what the database says about a chat now, and its created_at.
func (s *Service) state(id string) (chatState, string, error) {
	db := s.DB()
	if db == nil {
		return chatKept, "", errors.New("no database")
	}
	var hidden bool
	var created sql.NullString
	err := db.QueryRow(`SELECT `+private+`, created_at FROM chat_threads WHERE id = ?`, id).Scan(&hidden, &created)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return chatGone, "", nil
	case err != nil:
		return chatKept, "", err
	case hidden:
		return chatPrivate, created.String, nil
	}
	return chatKept, created.String, nil
}

var (
	deletedFrame = []byte(`{"type":"thread_deleted"`)
	updatedFrame = []byte(`{"type":"thread_updated"`)
	incognitoOn  = []byte(`"isIncognito":true`)
)

// Observe hears every thread broadcast, Go's and Node's: a deleted chat and
// one that is incognito now lose their archive. It is called for each frame
// of a streaming reply, so it looks at the type before it parses.
func (s *Service) Observe(frame []byte) {
	if !bytes.HasPrefix(frame, deletedFrame) && (!bytes.HasPrefix(frame, updatedFrame) || !bytes.Contains(frame, incognitoOn)) {
		return
	}
	v, err := jsonx.Parse(frame)
	if err != nil {
		return
	}
	top, ok := jsonx.AsObject(v)
	if !ok {
		return
	}
	data, ok := jsonx.AsObject(top.Val("data"))
	if !ok || data == nil {
		return
	}
	if top.Val("type") == "thread_updated" && data.Val("isIncognito") != true {
		return // the words are in its title or metadata
	}
	if id, ok := data.Val("id").(string); ok {
		s.Forget(id)
	}
}

// Forget removes the archives of chats that are gone or private; one that is
// neither (restored meanwhile) keeps its file. It returns at once: ids given
// while a removal runs, or before the archiver is up, are taken together, so
// a hundred chats deleted at once read the folder once or twice.
func (s *Service) Forget(ids ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopped {
		return // the next launch's sweep
	}
	for _, id := range ids {
		if id == "" {
			continue
		}
		if t := s.pending[id]; t != nil {
			t.Stop()
			delete(s.pending, id)
		}
		if s.gone == nil {
			s.gone = map[string]struct{}{}
		}
		s.gone[id] = struct{}{}
	}
	s.forgetLocked()
}

// forgetLocked starts the removal of what Forget collected (s.mu is held).
func (s *Service) forgetLocked() {
	if !s.started || s.stopped || s.forgetting || len(s.gone) == 0 {
		return
	}
	s.forgetting = true
	s.inflight.Add(1)
	go func() {
		defer s.inflight.Done()
		for {
			s.mu.Lock()
			ids := s.gone
			s.gone = nil
			if len(ids) == 0 {
				s.forgetting = false
				s.mu.Unlock()
				return
			}
			s.mu.Unlock()
			s.removeArchives(ids) // once stopped too: the user has deleted the chat
		}
	}()
}

// dirs are the folders archives are in: the one written to, and the default
// workspace's when another was chosen after it had some.
func (s *Service) dirs() []string {
	s.mu.Lock()
	out := []string{filepath.Clean(s.dir)}
	s.mu.Unlock()
	if s.OwnDir != "" {
		if own := filepath.Join(s.OwnDir, "threads"); own != out[0] {
			out = append(out, own)
		}
	}
	return out
}

func (s *Service) removeArchives(ids map[string]struct{}) {
	s.files.Lock()
	defer s.files.Unlock()
	// A file starts with its chat's created day, which a chat that is still
	// there tells; for a deleted one every file is looked at.
	days, all := map[string]bool{}, false
	for id := range ids {
		st, created, err := s.state(id)
		switch {
		case err != nil:
			log.Printf("[ThreadArchiver] Could not look up thread %s, its archive goes as asked: %v", id, err)
			all = true
		case st == chatKept:
			delete(ids, id)
		case st == chatPrivate && created != "":
			days[utf16Prefix(created, 10)+"_"] = true
		default:
			all = true
		}
	}
	if len(ids) == 0 {
		return
	}
	n := 0
	for _, dir := range s.dirs() {
		eachArchive(dir, func(name string) bool { return all || dayOf(days, name) }, func(path string, h head) bool {
			if _, ok := ids[h.id]; ok {
				if err := os.Remove(path); err != nil {
					log.Printf("[ThreadArchiver] Could not remove the archive of thread %s: %v", h.id, err)
				} else {
					n++
				}
			}
			return true
		})
	}
	if n > 0 {
		log.Printf("[ThreadArchiver] Removed %d archive(s) of deleted or private chats", n)
	}
}

func dayOf(days map[string]bool, name string) bool {
	i := strings.IndexByte(name, '_')
	return i > 0 && days[name[:i+1]]
}

// sweep clears what earlier versions left (and a delete the server did not
// live to see): the archives of private chats, and of chats that are gone.
//
// A missing chat is not always a deleted one: a workspace folder can be
// shared by two computers' Almas, and after a new or an older database the
// archive may be all that is left of a chat. So a file goes for good only
// when this database remembers the chat (rememberedIn). One it does not
// remember goes to the system trash, and only from this Alma's own folder
// when the chat was made since this database was; any other stays.
func (s *Service) sweep() {
	db := s.DB()
	if db == nil {
		return
	}
	var birth string // when this database was made
	_ = db.QueryRow(`SELECT COALESCE(min(created_at), '') FROM workspaces`).Scan(&birth)
	var removed, trashed, left int
	for _, dir := range s.dirs() {
		own := birth != "" && s.OwnDir != "" && dir == filepath.Join(s.OwnDir, "threads")
		eachArchive(dir, func(string) bool { return !s.isStopped() }, func(path string, h head) bool {
			s.files.Lock()
			defer s.files.Unlock()
			st, _, err := s.state(h.id)
			if err != nil {
				log.Printf("[ThreadArchiver] Sweep stopped: %v", err)
				return false
			}
			if st == chatKept {
				return true
			}
			if now, ok := readHead(path); !ok || now.id != h.id {
				return true // written over since: another chat of the same day and title
			}
			count := &left
			switch {
			case st == chatPrivate || remembered(db, h.id):
				count, err = &removed, os.Remove(path)
			case own && !before(h.created, birth):
				count, err = &trashed, trashFile(path)
			}
			if err != nil {
				log.Printf("[ThreadArchiver] Could not remove the archive of thread %s: %v", h.id, err)
				count = &left
			}
			*count++
			return true
		})
	}
	if removed+trashed+left > 0 {
		log.Printf("[ThreadArchiver] Archives of deleted or private chats: %d removed, %d moved to the trash, %d left", removed, trashed, left)
	}
}

// before is a < b for two created_at values; one that is no date is before
// everything.
func before(a, b string) bool {
	x, ok := parseJSDate(a)
	if !ok {
		return true
	}
	y, ok := parseJSDate(b)
	return !ok || x.Before(y)
}

// rememberedIn are the tables that keep a chat's id after its row is gone.
var rememberedIn = []string{"thread_trash", "agent_op_traces", "thread_briefs", "turn_contexts", "usage_records", "aux_usage_records"}

// remembered is whether the database has had the chat.
func remembered(db *sql.DB, id string) bool {
	for _, t := range rememberedIn {
		var one int
		if db.QueryRow(`SELECT 1 FROM `+t+` WHERE thread_id = ? LIMIT 1`, id).Scan(&one) == nil {
			return true
		}
	}
	return false
}

// head is an archive's front matter, what identifies it.
type head struct{ id, created string }

// eachArchive calls fn for each archive in dir whose name want takes, until
// fn returns false. A file that is not one of the archiver's is passed over.
func eachArchive(dir string, want func(name string) bool, fn func(path string, h head) bool) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range entries {
		name := e.Name()
		if !e.Type().IsRegular() || !strings.HasSuffix(name, ".md") || !want(name) {
			continue
		}
		path := filepath.Join(dir, name)
		if h, ok := readHead(path); ok && !fn(path, h) {
			return
		}
	}
}

// headLimit bounds the front matter: a title is a line of it, whole.
const headLimit = 256 << 10

// readHead reads an archive's front matter; false = not a file BuildMarkdown
// wrote: every key in its order, and a name that starts with the created day.
func readHead(path string) (head, bool) {
	f, err := os.Open(path)
	if err != nil {
		return head{}, false
	}
	defer f.Close()
	r := bufio.NewReader(io.LimitReader(f, headLimit))
	line := func() string {
		l, err := r.ReadString('\n')
		if err != nil {
			return ""
		}
		return l[:len(l)-1]
	}
	if line() != "---" {
		return head{}, false
	}
	id, ok := strings.CutPrefix(line(), "threadId: ")
	if !ok || id == "" || !strings.HasPrefix(line(), `title: "`) {
		return head{}, false
	}
	var created string
	for { // a title can have line breaks of its own
		l, err := r.ReadString('\n')
		if err != nil {
			return head{}, false
		}
		if created, ok = strings.CutPrefix(l[:len(l)-1], "createdAt: "); ok {
			break
		}
	}
	for _, k := range []string{"updatedAt: ", "model: ", "messageCount: "} {
		if !strings.HasPrefix(line(), k) {
			return head{}, false
		}
	}
	if line() != "---" || created == "" || !strings.HasPrefix(filepath.Base(path), utf16Prefix(created, 10)+"_") {
		return head{}, false
	}
	return head{id, created}, true
}
