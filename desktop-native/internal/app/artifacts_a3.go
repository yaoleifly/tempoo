package app

import (
	"net/url"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// The @object page's surfaces outside the dock (useSurfaceAction):
// terminal-ssh opens a dock terminal and types the ssh command, settings
// opens its section, route navigates.
func init() {
	artMentionSurfaceHook = func(a *App, act api.ArtRefSurfaceAction) {
		str := func(k string) string { v, _ := act.Params[k].(string); return v }
		switch act.Surface {
		case "terminal-ssh":
			a.artA3TermSSH(str("sshTarget"))
		case "settings":
			if sec := str("settingsSection"); sec != "" {
				a.openSettingsTab(sec, str("settingsAnchor"))
			}
		case "route":
			if r := str("route"); r != "" {
				if th, msg, ok := artA3ChatRoute(r); ok {
					a.srcJumpTo(th, msg) // src_overlays.go: open it, then scroll to the message
					return
				}
				a.navigate(artA3Route(r))
			}
		}
	}
}

// artA3Route maps a React route to the native router's: /chat/<id> is the
// thread id itself, every other route (/date/…, /team) is kept.
func artA3Route(r string) string {
	if id, ok := strings.CutPrefix(r, "/chat/"); ok {
		return id
	}
	return r
}

// artA3ChatRoute splits a /chat/<id> route into the thread and the
// message it points at: goToMessage's /chat/<id>#msg-<mid> (or
// ?message=<mid>). Handed whole to navigate, "<id>#msg-<mid>" was taken
// for a thread id and the button did nothing (Discord: Taichi94).
func artA3ChatRoute(r string) (thread, msg string, ok bool) {
	rest, ok := strings.CutPrefix(r, "/chat/")
	if !ok || rest == "" {
		return "", "", false
	}
	if i := strings.IndexByte(rest, '#'); i >= 0 {
		if m, found := strings.CutPrefix(rest[i+1:], "msg-"); found {
			msg = m
		}
		rest = rest[:i]
	}
	if i := strings.IndexByte(rest, '?'); i >= 0 {
		if q, err := url.ParseQuery(rest[i+1:]); err == nil && msg == "" {
			msg = q.Get("message")
		}
		rest = rest[:i]
	}
	if rest == "" {
		return "", "", false
	}
	if u, err := url.PathUnescape(rest); err == nil {
		rest = u
	}
	return rest, msg, true
}

// artA3TermSSH is useSurfaceAction's terminal-ssh: open the dock on the
// Terminal tab, create a session and, after the shell has had a beat to
// print its prompt, type `ssh <target>`.
func (a *App) artA3TermSSH(target string) {
	s := a.artS()
	c := s.cl(a)
	if s.wsID == "" || c == nil {
		a.showError(i18n.T("references.surfaceActions.needWorkspace", "This thread has no workspace — open one to create a terminal."))
		return
	}
	a.artOpen(artTabTerminal)
	st := &s.term
	st.counter++
	name := "Terminal " + itoa(st.counter)
	ws, th, seq := s.wsID, s.threadID, st.loadSeq
	a.artTermSized(st, func(cols, rows int) {
		go func() {
			id, err := c.ArtTerminalCreateAt(a.ctx, ws, th, name, "", cols, rows)
			a.update(func() {
				if err != nil {
					a.showError(err.Error())
					return
				}
				if st.loadSeq != seq {
					return
				}
				if st.find(id) == nil {
					st.add(a, id, name)
				}
				st.active = id
				st.focusReq = true
			})
			if err != nil || target == "" {
				return
			}
			time.Sleep(600 * time.Millisecond)
			_ = c.ArtTerminalInput(a.ctx, id, "ssh "+target+"\n")
		}()
	})
}

// artA3BindRetry is ArtifactSidebar's 1500ms ensureWorkspaceBound retry:
// a thread whose workspace is created lazily (its first tool call) shows
// it without reopening the dock.
func (a *App) artA3BindRetry(id string, seq int) {
	time.AfterFunc(1500*time.Millisecond, func() {
		a.update(func() {
			s := a.artS()
			if s.bindSeq == seq && s.open && s.wsID == "" && !s.binding && a.artOwner() == id {
				a.artBind(id)
			}
		})
	})
}

// artA3DiffTick is WorkspaceDiffViewer's refreshInterval: 5000 while the
// Changes tab is shown (the badge poll alone is every 10s).
func (a *App) artA3DiffTick(s *artState) {
	st := &s.diff
	now := time.Now()
	if st.nextAt.IsZero() {
		st.nextAt = now.Add(artA3DiffEvery) // bind just fetched
	} else if !now.Before(st.nextAt) {
		st.nextAt = now.Add(artA3DiffEvery)
		a.artDiffFetch(s)
	} else {
		return
	}
	// a frame when the next refresh is due (a.update redraws)
	time.AfterFunc(artA3DiffEvery, func() { a.update(func() {}) })
}

const artA3DiffEvery = 5 * time.Second

// artA3TermLinkClick is WebLinksAddon: a plain click on a URL opens it.
// A remote herdr pane's terminal runs on its computer, so its localhost
// URL is that computer's: it opens in the dock's browser, which goes
// through it (bpSetHost), not in this computer's browser.
func (a *App) artA3TermLinkClick(vt *vtTerm, line, col int) {
	u := artA3TermURLAt(vt.AbsLine(line), col)
	if u == "" {
		return
	}
	if s := a.artS(); s.hd && s.client != nil && artIsLoopbackURL(u) {
		a.brOpenInDock(u)
		return
	}
	openExternal(u)
}

// artIsLoopbackURL is whether u's host is this machine's own name for
// itself (localhost, 127.x, ::1, 0.0.0.0).
func artIsLoopbackURL(u string) bool {
	p, err := url.Parse(u)
	if err != nil {
		return false
	}
	h := strings.ToLower(p.Hostname())
	return h == "localhost" || strings.HasSuffix(h, ".localhost") || h == "0.0.0.0" || h == "::1" || strings.HasPrefix(h, "127.")
}

// artA3TermURLAt is the http(s) URL under col, or "": the run of
// non-space cells around col from its scheme, less trailing punctuation
// (xterm's web-links regex stops at spaces and quotes).
func artA3TermURLAt(l *vtLine, col int) string {
	if l == nil || col < 0 || col >= len(l.Cells) {
		return ""
	}
	stop := func(r rune) bool { return r == 0 || r == ' ' || strings.ContainsRune("\"'<>`", r) }
	if stop(l.Cells[col].R) {
		return ""
	}
	c0, c1 := col, col+1
	for c0 > 0 && !stop(l.Cells[c0-1].R) {
		c0--
	}
	for c1 < len(l.Cells) && !stop(l.Cells[c1].R) {
		c1++
	}
	var b strings.Builder
	at := 0 // byte offset of col in the run
	for x := c0; x < c1; x++ {
		if x == col {
			at = b.Len()
		}
		b.WriteRune(l.Cells[x].R)
	}
	run := b.String()
	start := -1
	for _, sch := range []string{"https://", "http://"} {
		for i := 0; ; {
			k := strings.Index(run[i:], sch)
			if k < 0 {
				break
			}
			if i+k <= at && i+k > start {
				start = i + k
			}
			i += k + 1
		}
	}
	if start < 0 {
		return ""
	}
	u := strings.TrimRight(run[start:], ".,;:!?)]}")
	if at >= start+len(u) || strings.HasSuffix(u, "://") {
		return ""
	}
	return u
}
