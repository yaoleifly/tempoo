package herdrtranscript

// /resume on a Claude Code session that is running in the background does
// not load it into the pane's Claude: that Claude parks its own talk as a
// job and opens the picked job in its agents view, after writing
// `Opening "<name>", running in the background (<job>)` into its own
// transcript. Claude's hooks for the picked session run in that job's
// process, not the pane's, so herdr's agent_session keeps the UUID from
// before /resume and the chat shows only "/resume" and that line
// (Discord: AndyChen1024). The line names the job, and the job's
// state.json names its session.

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	reAttachedJob = lazyre.New(`Opening .{1,600}?, running in the background \(([A-Za-z0-9_-]{4,64})\)`)
	reTalkLine    = lazyre.New(`"type"\s*:\s*"(user|assistant)"`)
)

// attachTail is how much of a transcript's end is looked through for the
// line; it is read attachChunk at a time from the end, as the last thing
// said is nearly always within the first of them.
const (
	attachTail  = 256 << 10
	attachChunk = 16 << 10
)

// attachBufs keeps the read buffers: a start looks through every Claude
// chat's transcript at once.
var attachBufs = sync.Pool{New: func() any { b := make([]byte, 0, attachChunk); return &b }}

// ClaudeAttachedJob is the job a Claude's transcript last said it opened
// from /resume, when nothing was said in that transcript after it; "" for
// none. Once the talk goes on here, the pane is back on its own session.
func ClaudeAttachedJob(transcript string) string {
	f, err := os.Open(transcript)
	if err != nil {
		return ""
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return ""
	}
	job, _, _ := attachedJobIn(f, max(fi.Size()-attachTail, 0), fi.Size())
	return job
}

// attachedJobIn looks from the end of f's bytes from..to back to the last
// line that names an opened job (its id) or is something said (""); found
// is false when neither is there.
func attachedJobIn(f io.ReaderAt, from, to int64) (job string, found, ok bool) {
	bp := attachBufs.Get().(*[]byte)
	defer attachBufs.Put(bp)
	for n := int64(attachChunk); ; n *= 4 {
		start := max(to-n, from)
		if int64(cap(*bp)) < to-start {
			*bp = make([]byte, to-start)
		}
		b := (*bp)[:to-start]
		if got, err := f.ReadAt(b, start); err != nil {
			if err != io.EOF {
				return "", false, false
			}
			b = b[:got]
		}
		for {
			i := bytes.LastIndexByte(b, '\n')
			if i < 0 && start > from {
				break // cut at its start: read again with more before it
			}
			line := b[i+1:]
			if bytes.Contains(line, attachedWords) {
				if m := reAttachedJob.FindSubmatch(line); m != nil {
					return string(m[1]), true, true
				}
			}
			if (bytes.Contains(line, userWord) || bytes.Contains(line, assistantWord)) && reTalkLine.Match(line) {
				return "", true, true
			}
			if i < 0 {
				return "", false, true
			}
			b = b[:i]
		}
	}
}

// What a line the patterns match always has in it, looked for first.
var (
	attachedWords = []byte(", running in the background (")
	assistantWord = []byte(`"assistant"`)
)

// ClaudeConfigOfTranscript is the Claude config folder a transcript is in
// (<config>/projects/<folder>/<id>.jsonl); "" when it is laid out otherwise.
func ClaudeConfigOfTranscript(transcript string) string {
	projects := filepath.Dir(filepath.Dir(transcript))
	if filepath.Base(projects) != "projects" {
		return ""
	}
	return filepath.Dir(projects)
}

// ClaudeAttached remembers, by transcript size and time, which session a
// Claude pane shows after /resume opened a background job.
type ClaudeAttached struct {
	Home   string
	EnvDir string

	mu      sync.Mutex
	found   map[string]foundTranscript // by session and folder
	seen    map[string]attachSeen
	missing map[string]time.Time // session → when no transcript was found
}

// attachSeenMax bounds the transcripts and the misses remembered; past it
// they start over. It was 256: with more Claude chats than that (sleeping
// ones are in every snapshot too) the memory was emptied in the middle of
// each read, so every read, every 2 s, opened every transcript again
// (postmortem/407).
const attachSeenMax = 8192

// attachAsleepEvery is how often a sleeping chat's transcript is looked at:
// no Claude runs in its pane to open a job there.
const attachAsleepEvery = 30 * time.Second

type attachSeen struct {
	size    int64
	mtimeNs int64
	session string
	at      time.Time // when the file was last looked at

	// What the lines before upTo say: the job, and the bytes just before
	// upTo, which tell a transcript that grew from one written anew.
	job   string
	upTo  int64
	guard string
}

// attachGuard is how many bytes are compared before what was read.
const attachGuard = 256

// foundTranscript is where a session's transcript is. Only one in its own
// folder is there for good: one found in another project's is looked for
// again after a while, as the session may go on in its own folder.
type foundTranscript struct {
	path string
	home bool
	at   time.Time
}

// Session is the session a Claude pane whose agent_session is session (in
// folder cwd) shows instead; "" when it shows that one. asleep says the
// pane's chat sleeps: no Claude is running in it.
func (a *ClaudeAttached) Session(session, cwd string, asleep bool) string {
	if !ValidSessionID(session) {
		return ""
	}
	key := session + "\x00" + cwd
	a.mu.Lock()
	at := a.found[key]
	path := at.path
	was, seen := a.seen[path]
	missed, wasMissing := a.missing[session]
	a.mu.Unlock()
	if seen && asleep && time.Since(was.at) < attachAsleepEvery {
		return was.session
	}
	var fi os.FileInfo
	if path != "" && (at.home || time.Since(at.at) < 30*time.Second) {
		if st, err := os.Stat(path); err == nil {
			fi = st
		}
	}
	if fi == nil {
		// Looking for a transcript not in cwd's folder reads every project
		// folder, so one not found is looked for again only after a while.
		if wasMissing && time.Since(missed) < 30*time.Second {
			return ""
		}
		path = FindClaudeTranscript(session, cwd, a.Home, nil, a.EnvDir)
		st, err := os.Stat(path)
		a.mu.Lock()
		if path == "" {
			if a.missing == nil || len(a.missing) >= attachSeenMax {
				a.missing = map[string]time.Time{}
			}
			a.missing[session] = time.Now()
			delete(a.found, key)
			a.mu.Unlock()
			return ""
		}
		if err != nil {
			a.mu.Unlock()
			return ""
		}
		if a.found == nil || len(a.found) >= attachSeenMax {
			a.found = map[string]foundTranscript{}
		}
		a.found[key] = foundTranscript{path: path, home: filepath.Base(filepath.Dir(path)) == claudeProjectDir(cwd), at: time.Now()}
		was, seen = a.seen[path]
		a.mu.Unlock()
		fi = st
	}
	now := attachSeen{size: fi.Size(), mtimeNs: fi.ModTime().UnixNano(), at: time.Now()}
	if seen && was.size == now.size && was.mtimeNs == now.mtimeNs {
		was.at = now.at
		a.keep(path, was)
		return was.session
	}
	var ok bool
	if now.job, now.upTo, now.guard, ok = attachedJobNow(path, now.size, was); !ok {
		return ""
	}
	if now.job != "" {
		now.session = a.sessionOfJob(now.job, session, cwd, path)
	}
	a.keep(path, now)
	return now.session
}

func (a *ClaudeAttached) keep(path string, s attachSeen) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.seen == nil || len(a.seen) >= attachSeenMax {
		a.seen = map[string]attachSeen{}
	}
	a.seen[path] = s
}

// sessionOfJob is the session of job, as the config folders' jobs have it,
// when it isn't session itself and has a transcript; "" otherwise.
func (a *ClaudeAttached) sessionOfJob(job, session, cwd, path string) string {
	for _, dir := range uniqNonEmpty([]string{ClaudeConfigOfTranscript(path), a.EnvDir, filepath.Join(a.Home, ".claude")}) {
		for _, j := range ClaudeJobs(dir) {
			if j.Short == job && j.SessionID != session && FindClaudeTranscript(j.SessionID, cwd, a.Home, []string{dir}, a.EnvDir) != "" {
				return j.SessionID
			}
		}
	}
	return ""
}

// attachedJobNow is ClaudeAttachedJob of the first size bytes of path. A
// transcript only grows, so when was is what an earlier look found, only
// the lines written since are read.
func attachedJobNow(path string, size int64, was attachSeen) (string, int64, string, bool) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, "", false
	}
	defer f.Close()
	from, before := max(size-attachTail, 0), ""
	if was.guard != "" && size >= was.upTo && size-was.upTo <= attachTail && bytesBefore(f, was.upTo) == was.guard {
		from, before = was.upTo, was.job
	}
	job, found, ok := attachedJobIn(f, from, size)
	if !ok {
		return "", 0, "", false
	}
	if !found {
		job = before
	}
	// The last line may be half written: it is read again next time.
	upTo := lastLineStart(f, size)
	return job, upTo, bytesBefore(f, upTo), true
}

// lastLineStart is where the last line of f's first size bytes begins: size
// itself after a newline.
func lastLineStart(f io.ReaderAt, size int64) int64 {
	floor := max(size-attachTail, 0)
	bp := attachBufs.Get().(*[]byte)
	defer attachBufs.Put(bp)
	b := (*bp)[:attachChunk]
	for to := size; to > floor; {
		start := max(to-attachChunk, floor)
		n, err := f.ReadAt(b[:to-start], start)
		if err != nil && err != io.EOF {
			return floor
		}
		if i := bytes.LastIndexByte(b[:n], '\n'); i >= 0 {
			return start + int64(i) + 1
		}
		to = start
	}
	return floor
}

// bytesBefore is the attachGuard bytes of f before at; "" when there are
// none or they can't be read.
func bytesBefore(f io.ReaderAt, at int64) string {
	b := make([]byte, min(at, attachGuard))
	if n, _ := f.ReadAt(b, at-int64(len(b))); n < len(b) {
		return ""
	}
	return string(b)
}
