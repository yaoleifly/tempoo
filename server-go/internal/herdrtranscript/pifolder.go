package herdrtranscript

import (
	"bufio"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
)

// PiFolder is where one pi or omp keeps the sessions of the folder it works
// in. Two of them are the same place when they are equal.
//
// Most keep them in ~/.pi/agent/sessions, a folder for each working folder.
// One started with `--session-dir`, `--agent-dir` or their environment
// variables keeps them elsewhere (X: @shenggxhz).
type PiFolder struct {
	Home, Cwd, Agent string
	// Dir is the folder of its own; "" for the usual one.
	Dir string
	// Shared says Dir holds the sessions of every working folder side by
	// side, as `--session-dir` has it.
	Shared bool
}

// PiFolderAt is the folder of a pi working in cwd. sessionDir is its
// `--session-dir`, agentDir its `--agent-dir`, each absolute, "" for none.
func PiFolderAt(home, cwd, agent, sessionDir, agentDir string) PiFolder {
	f := PiFolder{Home: home, Cwd: cwd, Agent: agent}
	usual := piSessionDir(home, cwd, agent)
	switch {
	case sessionDir != "":
		if d := filepath.Clean(sessionDir); d != usual {
			f.Dir, f.Shared = d, true
		}
	case agentDir != "":
		name := PiSessionDirName(cwd)
		if agent == "omp" {
			name = OmpSessionDirName(realOr(cwd), realOr(home), realOr(nodeTmpdir()), runtime.GOOS == "windows")
		}
		if d := filepath.Join(agentDir, "sessions", name); d != usual {
			f.Dir = d
		}
	}
	return f
}

func (f PiFolder) path() string {
	if f.Dir != "" {
		return f.Dir
	}
	return piSessionDir(f.Home, f.Cwd, f.Agent)
}

// files is the session files of the folder and where they lie; ok false when
// it can't be read.
func (f PiFolder) files() (dir string, files []PiSessionFile, ok bool) {
	dir = f.path()
	files, ok = piSessionFiles(dir)
	if !f.Shared || len(files) == 0 {
		return dir, files, ok
	}
	mine := files[:0]
	for _, s := range files {
		if in := piSessionCwd(filepath.Join(dir, s.Name)); in != "" && (in == f.Cwd || realOr(in) == realOr(f.Cwd)) {
			mine = append(mine, s)
		}
	}
	return dir, mine, ok
}

// Sessions is the sessions in the folder.
func (f PiFolder) Sessions() []PiSessionFile {
	_, files, _ := f.files()
	return files
}

// SessionIn is the one session begun since `since` that none in claimed is,
// else (alone) the one written to last, if written to since writtenSince
// (math.Inf(-1) for any time). "" for none.
func (f PiFolder) SessionIn(since float64, claimed map[string]bool, alone bool, writtenSince float64) string {
	dir, files, ok := f.files()
	if !ok {
		return ""
	}
	var fits, begun []PiSessionFile
	for _, f := range files {
		if !claimed[f.ID] {
			fits = append(fits, f)
			if f.At >= since {
				begun = append(begun, f)
			}
		}
	}
	if len(begun) == 1 {
		return begun[0].ID
	}
	if !alone {
		return ""
	}
	latest, mtime, have := "", 0.0, false
	for _, f := range fits {
		st, err := os.Stat(filepath.Join(dir, f.Name))
		if err != nil {
			continue // gone since the listing
		}
		if m := mtimeMs(st); !have || m > mtime {
			latest, mtime, have = f.ID, m, true
		}
	}
	if have && mtime >= writtenSince {
		return latest
	}
	return ""
}

// TouchedSince says session id was begun or written to since `since`.
func (f PiFolder) TouchedSince(id string, since float64) bool {
	dir, files, _ := f.files()
	s := findPiFile(files, id)
	if s == nil {
		return false
	}
	if s.At >= since {
		return true
	}
	st, err := os.Stat(filepath.Join(dir, s.Name))
	return err == nil && mtimeMs(st) >= since
}

// BeganAt is when session id began; ok false when its file is gone.
func (f PiFolder) BeganAt(id string) (float64, bool) {
	_, files, _ := f.files()
	if s := findPiFile(files, id); s != nil {
		return s.At, true
	}
	return 0, false
}

// WrittenAt is when session id was written to last; ok false when its file
// is gone.
func (f PiFolder) WrittenAt(id string) (float64, bool) {
	dir, files, _ := f.files()
	s := findPiFile(files, id)
	if s == nil {
		return 0, false
	}
	st, err := os.Stat(filepath.Join(dir, s.Name))
	if err != nil {
		return 0, false
	}
	return mtimeMs(st), true
}

// OmpActivated is the omp session taken up last since `since`, of those not
// in claimed; ok false for none.
func (f PiFolder) OmpActivated(since float64, claimed map[string]bool) (id string, at float64, ok bool) {
	dir, files, _ := f.files()
	for _, s := range files {
		if claimed[s.ID] {
			continue
		}
		file := filepath.Join(dir, s.Name)
		st, err := os.Stat(file)
		if err != nil || mtimeMs(st) < since {
			continue
		}
		if t, has := OmpActivatedAt(file); has && t >= since && (!ok || t > at) {
			id, at, ok = s.ID, t, true
		}
	}
	return id, at, ok
}

// Remember keeps where session id's file is for FindPiTranscript, which
// looks only in the usual folders by itself. A usual folder needs none.
func (f PiFolder) Remember(id string) {
	if f.Dir == "" || !ValidSessionID(id) {
		return
	}
	known := f.Home + "\x00" + id
	if p, ok := piFound.get(known); ok {
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() {
			return
		}
	}
	files, _ := piSessionFiles(f.Dir)
	if s := findPiFile(files, id); s != nil {
		piFound.put(known, filepath.Join(f.Dir, s.Name))
	}
}

// piSessionCwd is the folder the session in file was begun in, from its
// first line, which never changes; "" when it says none.
func piSessionCwd(file string) string {
	piCwds.mu.Lock()
	cwd, ok := piCwds.m[file]
	piCwds.mu.Unlock()
	if ok {
		return cwd
	}
	fh, err := os.Open(file)
	if err != nil {
		return ""
	}
	defer fh.Close()
	line, err := bufio.NewReader(io.LimitReader(fh, 64*1024)).ReadBytes('\n')
	if err != nil {
		return "" // still being written
	}
	var head struct {
		Type string `json:"type"`
		Cwd  string `json:"cwd"`
	}
	if json.Unmarshal(line, &head) != nil || head.Type != "session" {
		head.Cwd = ""
	}
	piCwds.mu.Lock()
	defer piCwds.mu.Unlock()
	if piCwds.m == nil || len(piCwds.m) >= 8192 {
		piCwds.m = map[string]string{}
	}
	piCwds.m[strings.Clone(file)] = strings.Clone(head.Cwd)
	return head.Cwd
}

var piCwds struct {
	mu sync.Mutex
	m  map[string]string
}


// PiFlagTakesValue says pi's flag has its value in the word after it.
func PiFlagTakesValue(flag string) bool { return piValueFlags[flag] }
