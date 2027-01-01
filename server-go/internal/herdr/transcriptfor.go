package herdr

// The service's transcriptFor, prepareTranscript and homeFor (index.ts):
// which session file a pane's chat reads, Claude Code's, pi's, Codex's,
// agy's, or the copy of an OpenCode or Grok session; for a pane on another
// machine, the copy herdr-core brought here.

import (
	"errors"
	"path/filepath"
	"sync"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// PaneTranscript is transcriptFor's answer: the file, its format and the
// session, or Code, the lookup's error (pane_not_found, no_agent_session,
// session_not_saved, transcript_not_found, remote_unavailable,
// unsupported_agent), with what was looked at for a Codex pane without a
// session.
type PaneTranscript struct {
	Path, Format, SessionID string
	Code                    string
	Detail                  *herdrtranscript.CodexSessionMiss
	// Packed: Path is a rollout Codex has packed. It is read with
	// PackedLines, or Unpacked first.
	Packed bool
}

// Reader is the transcript to read, nil for an error. The OpenCode, Grok
// and CodeBuddy copies are in Claude Code's lines.
func (t PaneTranscript) Reader(images *herdrtranscript.ImageStore) *herdrtranscript.Transcript {
	if t.Code != "" {
		return nil
	}
	switch t.Format {
	case herdrtranscript.Claude, herdrtranscript.Pi, herdrtranscript.Codex, herdrtranscript.Agy, "opencode", "grok", herdrtranscript.CodeBuddy:
		return &herdrtranscript.Transcript{Path: t.Path, Format: t.Format, Images: images}
	}
	return nil
}

// branchSession is `branch ? sessionId~branch : sessionId`: a rewound agy
// conversation is another branch, so what is kept by session (the chat's
// page, its rail, its recaps) starts over on it.
func branchSession(t *herdrtranscript.Transcript, session string) (string, error) {
	branch, err := t.AgyBranch()
	if err != nil || branch == "" {
		return session, err
	}
	return session + "~" + branch, nil
}

// PaneTranscriptsOptions are what the lookup reads.
type PaneTranscriptsOptions struct {
	// PaneSession is paneSession; Remote is remoteAddress ("" for this
	// machine's pane).
	PaneSession func(paneID string) *jsonx.Object
	Remote      func(paneID string) string
	// Core is herdr-core's source (nil without it).
	Core *CoreSource
	// Explain is codexSessions.explain (nil: no detail).
	Explain func(paneID string) *herdrtranscript.CodexSessionMiss
	// Home is os.homedir(); Getenv is process.env.
	Home   string
	Getenv func(string) string
	// ClaudeDirs is claudeConfigDirsNow.
	ClaudeDirs func() []string
	// CodexHomes overrides CodexHomes(home, ...) when set.
	CodexHomes func() []string
	// CodexUnpackedDir overrides herdrtranscript.CodexUnpackedDir() when set.
	CodexUnpackedDir string
	// Remote copies: RemoteTranscript is core.remoteTranscript (nil: Core's).
	RemoteTranscript func(address, agent, sessionID string) (file, home string, err error)
}

type remoteFile struct{ key, file, err, home string }

// PaneTranscripts is the service's lookup, with the remote copies the
// last prepareTranscript of each pane made.
type PaneTranscripts struct {
	o PaneTranscriptsOptions

	mu     sync.Mutex
	remote map[string]remoteFile
}

// NewPaneTranscripts is the lookup over o.
func NewPaneTranscripts(o PaneTranscriptsOptions) *PaneTranscripts {
	if o.Getenv == nil {
		o.Getenv = func(string) string { return "" }
	}
	if o.RemoteTranscript == nil && o.Core != nil {
		o.RemoteTranscript = o.Core.RemoteTranscript
	}
	return &PaneTranscripts{o: o, remote: map[string]remoteFile{}}
}

// paneAgentSession is a pane's agent_session fields, "" for a missing one.
type paneAgentSession struct{ agent, kind, value string }

func sessionOf(p *jsonx.Object) (paneAgentSession, bool) {
	s, _ := p.Val("agent_session").(*jsonx.Object)
	if s == nil {
		return paneAgentSession{}, false
	}
	str := func(k string) string { v, _ := s.Val(k).(string); return v }
	return paneAgentSession{str("agent"), str("kind"), str("value")}, true
}

func (s paneAgentSession) remoteKind() bool {
	return s.agent == "codex" || s.agent == "claude" || s.agent == "agy" || s.agent == "grok" || herdrtranscript.IsPiAgent(s.agent)
}

func (t *PaneTranscripts) remoteAddress(paneID string) string {
	if t.o.Remote == nil {
		return ""
	}
	return t.o.Remote(paneID)
}

func (t *PaneTranscripts) pane(paneID string) *jsonx.Object {
	if t.o.PaneSession == nil {
		return nil
	}
	return t.o.PaneSession(paneID)
}

func (t *PaneTranscripts) opencodeCopy(id string) (string, bool) {
	db := herdrtranscript.OpencodeDb(herdrtranscript.OpencodeDataDir(t.o.Getenv("XDG_DATA_HOME"), t.o.Home))
	return herdrtranscript.OpencodeHistoryCopy(id, db, herdrtranscript.OpencodeCopiesDir())
}

func (t *PaneTranscripts) grokCopy(id string) (string, bool) {
	sessions := herdrtranscript.GrokSessionsDir(herdrtranscript.GrokHome(t.o.Getenv("GROK_HOME"), t.o.Home))
	return herdrtranscript.GrokHistoryCopy(id, sessions, herdrtranscript.GrokCopiesDir())
}

// codeBuddyDir is this machine's CodeBuddy Code folder.
func (t *PaneTranscripts) codeBuddyDir() string {
	return herdrtranscript.CodeBuddyHome(t.o.Getenv("CODEBUDDY_CONFIG_DIR"), t.o.Home)
}

func (t *PaneTranscripts) codeBuddyCopy(id, cwd string) (string, bool) {
	dir := t.codeBuddyDir()
	src := herdrtranscript.FindCodeBuddyTranscript(id, cwd, dir)
	if src == "" {
		return "", false
	}
	return herdrtranscript.CodeBuddyHistoryCopy(id, src, filepath.Join(dir, "blobs"), herdrtranscript.CodeBuddyCopiesDir())
}

// Prepare is prepareTranscript: brings the local copy of a remote pane's
// transcript up to date; for this machine's OpenCode, Grok or CodeBuddy
// session, its copy.
func (t *PaneTranscripts) Prepare(paneID string) {
	address := t.remoteAddress(paneID)
	var s paneAgentSession
	cwd := ""
	if p := t.pane(paneID); p != nil {
		s, _ = sessionOf(p)
		cwd, _ = p.Val("cwd").(string)
	}
	if address == "" {
		if s.agent == "opencode" && s.kind == "id" && s.value != "" {
			t.opencodeCopy(s.value)
		}
		if s.agent == "grok" && s.kind == "id" && s.value != "" {
			t.grokCopy(s.value)
		}
		if s.agent == "codebuddy" && s.kind == "id" && s.value != "" {
			t.codeBuddyCopy(s.value, cwd)
		}
		return
	}
	if s.value == "" || s.kind != "id" || !s.remoteKind() || t.o.RemoteTranscript == nil {
		t.mu.Lock()
		delete(t.remote, paneID)
		t.mu.Unlock()
		return
	}
	file, home, err := t.o.RemoteTranscript(address, s.agent, s.value)
	r := remoteFile{key: s.agent + ":" + s.value}
	if err == nil {
		r.file, r.home = file, home
	} else {
		r.err = remoteCode(err)
	}
	t.mu.Lock()
	t.remote[paneID] = r
	t.mu.Unlock()
}

// remoteCode is the error code of a remote lookup's failure.
func remoteCode(err error) string {
	if errors.Is(err, ErrRemoteUnavailable) {
		return "remote_unavailable"
	}
	return "transcript_not_found"
}

// HomeFor is homeFor: the home folder of the machine a pane's agent runs
// on, for the chat to shorten paths with.
func (t *PaneTranscripts) HomeFor(paneID string) string {
	if t.remoteAddress(paneID) != "" {
		t.mu.Lock()
		r := t.remote[paneID]
		t.mu.Unlock()
		if r.home != "" {
			return r.home
		}
	}
	return t.o.Home
}

// unsaved says a pane's pi keeps its conversation in memory only, so looking
// on for its file is no use. Older clients say for the code what they say
// for an agent without transcripts.
func (t *PaneTranscripts) unsaved(paneID string, p *jsonx.Object) bool {
	agent, _ := p.Val("agent").(string)
	return herdrtranscript.IsPiAgent(agent) && t.o.Core != nil && isCoreID(paneID) &&
		t.o.Core.Sessions != nil && t.o.Core.Sessions.Unsaved(fromCoreID(paneID))
}

// For is transcriptFor.
func (t *PaneTranscripts) For(paneID string) PaneTranscript {
	p := t.pane(paneID)
	if p == nil {
		return PaneTranscript{Code: "pane_not_found"}
	}
	s, _ := sessionOf(p)
	if remote := t.remoteAddress(paneID); remote != "" {
		return t.remoteFor(paneID, remote, s)
	}
	if s.value == "" || s.kind == "" {
		if t.unsaved(paneID, p) {
			return PaneTranscript{Code: "session_not_saved"}
		}
		// What was looked at, so the empty chat can say more than "not yet".
		var detail *herdrtranscript.CodexSessionMiss
		if agent, _ := p.Val("agent").(string); agent == "codex" {
			if isCoreID(paneID) {
				if t.o.Core != nil {
					detail = t.o.Core.ExplainCodex(fromCoreID(paneID))
				}
			} else if t.o.Explain != nil {
				detail = t.o.Explain(paneID)
			}
		}
		return PaneTranscript{Code: "no_agent_session", Detail: detail}
	}
	found := func(file, format string) PaneTranscript {
		if file == "" {
			return PaneTranscript{Code: "transcript_not_found"}
		}
		return PaneTranscript{Path: file, Format: format, SessionID: s.value}
	}
	home := t.o.Home
	if herdrtranscript.IsPiAgent(s.agent) {
		file := herdrtranscript.FindPiTranscript(s.kind, s.value, home)
		if file == "" && t.unsaved(paneID, p) {
			return PaneTranscript{Code: "session_not_saved"}
		}
		return found(file, herdrtranscript.Pi)
	}
	if s.kind != "id" {
		return PaneTranscript{Code: "no_agent_session"}
	}
	switch s.agent {
	case "agy":
		// Begun in the Antigravity app and not moved on since: no transcript yet, only agy's database.
		roots := herdrtranscript.AgyDataDirs(home, t.o.Getenv)
		file := herdrtranscript.FindAgyTranscript(s.value, roots)
		if file == "" {
			file, _ = herdrtranscript.AgyHistoryCopy(s.value, roots, herdrtranscript.AgyCopiesDir())
		}
		return found(file, "agy")
	case "opencode":
		file, _ := t.opencodeCopy(s.value)
		return found(file, "opencode")
	case "grok":
		file, _ := t.grokCopy(s.value)
		return found(file, "grok")
	case "codebuddy":
		cwd, _ := p.Val("cwd").(string)
		file, _ := t.codeBuddyCopy(s.value, cwd)
		return found(file, herdrtranscript.CodeBuddy)
	case "codex":
		homes := herdrtranscript.CodexHomes(home, home, t.o.Getenv("CODEX_HOME"), herdrtranscript.SeenCodexHomes())
		return found(herdrtranscript.FindCodexTranscript(s.value, homes), herdrtranscript.Codex)
	case "claude":
	default:
		return PaneTranscript{Code: "unsupported_agent"}
	}
	cwd, _ := p.Val("cwd").(string)
	envDir := t.o.Getenv("CLAUDE_CONFIG_DIR")
	file := herdrtranscript.FindClaudeTranscript(s.value, cwd, home, nil, envDir)
	if file == "" && t.o.ClaudeDirs != nil {
		file = herdrtranscript.FindClaudeTranscript(s.value, cwd, home, t.o.ClaudeDirs(), envDir)
	}
	return found(file, herdrtranscript.Claude)
}

// ForSession resolves a local agent's transcript file directly from its
// agent kind, session value and working folder, without a live pane.
func (t *PaneTranscripts) ForSession(agent, session, cwd string) PaneTranscript {
	if session == "" {
		return PaneTranscript{Code: "no_agent_session"}
	}
	found := func(file, format string) PaneTranscript {
		if file == "" {
			return PaneTranscript{Code: "transcript_not_found"}
		}
		return PaneTranscript{Path: file, Format: format, SessionID: session}
	}
	home := t.o.Home
	if herdrtranscript.IsPiAgent(agent) {
		kind := "id"
		if filepath.IsAbs(session) {
			kind = "path"
		}
		return found(herdrtranscript.FindPiTranscript(kind, session, home), herdrtranscript.Pi)
	}
	switch agent {
	case "agy":
		roots := herdrtranscript.AgyDataDirs(home, t.o.Getenv)
		file := herdrtranscript.FindAgyTranscript(session, roots)
		if file == "" {
			file, _ = herdrtranscript.AgyHistoryCopy(session, roots, herdrtranscript.AgyCopiesDir())
		}
		return found(file, "agy")
	case "opencode":
		file, _ := t.opencodeCopy(session)
		return found(file, "opencode")
	case "grok":
		file, _ := t.grokCopy(session)
		return found(file, "grok")
	case "codebuddy":
		file, _ := t.codeBuddyCopy(session, cwd)
		return found(file, herdrtranscript.CodeBuddy)
	case "codex":
		var homes []string
		if t.o.CodexHomes != nil {
			homes = t.o.CodexHomes()
		} else {
			homes = herdrtranscript.CodexHomes(home, home, t.o.Getenv("CODEX_HOME"), herdrtranscript.SeenCodexHomes())
		}
		file, packed := herdrtranscript.FindCodexRecord(session, homes)
		f := found(file, herdrtranscript.Codex)
		f.Packed = packed
		return f
	case "claude":
		envDir := t.o.Getenv("CLAUDE_CONFIG_DIR")
		file := herdrtranscript.FindClaudeTranscript(session, cwd, home, nil, envDir)
		if file == "" && t.o.ClaudeDirs != nil {
			file = herdrtranscript.FindClaudeTranscript(session, cwd, home, t.o.ClaudeDirs(), envDir)
		}
		return found(file, herdrtranscript.Claude)
	default:
		return PaneTranscript{Code: "unsupported_agent"}
	}
}

// Unpacked is f with a file that can be read from any place in it.
func (t *PaneTranscripts) Unpacked(f PaneTranscript) (PaneTranscript, error) {
	if !f.Packed {
		return f, nil
	}
	dir := t.o.CodexUnpackedDir
	if dir == "" {
		dir = herdrtranscript.CodexUnpackedDir()
	}
	file, err := herdrtranscript.UnpackCodex(f.Path, dir)
	f.Path, f.Packed = file, false
	return f, err
}

// remoteFor is remoteTranscriptFor: the copy Prepare made.
func (t *PaneTranscripts) remoteFor(paneID, address string, s paneAgentSession) PaneTranscript {
	if s.value == "" || s.kind == "" {
		if t.o.Core != nil {
			if unreadable, _ := t.o.Core.MachineUnreadable(address); unreadable {
				return PaneTranscript{Code: "remote_unavailable"}
			}
		}
		return PaneTranscript{Code: "no_agent_session"}
	}
	if s.kind != "id" || !s.remoteKind() {
		return PaneTranscript{Code: "remote_unavailable"}
	}
	t.mu.Lock()
	known, ok := t.remote[paneID]
	t.mu.Unlock()
	if !ok || known.key != s.agent+":"+s.value {
		return PaneTranscript{Code: "transcript_not_found"}
	}
	if known.file == "" {
		if known.err != "" {
			return PaneTranscript{Code: known.err}
		}
		return PaneTranscript{Code: "transcript_not_found"}
	}
	format := herdrtranscript.Claude
	switch {
	case s.agent == "codex":
		format = herdrtranscript.Codex
	case s.agent == "agy":
		format = "agy"
	case s.agent == "grok":
		format = herdrtranscript.Grok
	case herdrtranscript.IsPiAgent(s.agent):
		format = herdrtranscript.Pi
	}
	return PaneTranscript{Path: known.file, Format: format, SessionID: s.value}
}
