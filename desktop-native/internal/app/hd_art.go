package app

// The artifacts dock in a herdr chat: the same dock as an Alma thread's
// (artifacts_*.go), on the folder the chat's pane runs in. A herdr chat has
// no Alma thread, so the dock keeps a second artState for the herdr page
// (artS picks it there), owned by "hd:<host>:<pane>" where a thread's is
// owned by its id. The folder's workspace comes from POST
// /api/workspaces/resolve-path on the pane's computer: its git top level,
// so a chat in a worktree shows that worktree. A remembered computer's
// panes go through its tunnel, with a client of their own (s.client).
//
// Files, Commit, Terminal and Browser read the workspace as for a thread.
// Changes, which for a thread lists its file writes, lists what the chat's
// own tool calls wrote and edited, and Outputs the files and subagents its
// tool calls made. Terminal has the agent's own terminal first (hd_term.go).
// Side chats are about the session (ux34_side_agent.go).
// Tools and Mentions are thread things, left out. The dock opens from the
// rail, as a thread's.

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var artHdStates = map[*App]*artState{} // under artStatesMu

// artHdMode is whether the dock on screen is a herdr chat's: the herdr page,
// no thread routed.
// A side chat drawn in that dock has its own thread routed meanwhile (sideHd,
// ux34DockTab).
func (a *App) artHdMode() bool { return a.sideHd != "" || a.current == "" && a.hdsOn() }

// artIsHd is whether a dock owner is a herdr pane.
func artIsHd(owner string) bool { return strings.HasPrefix(owner, "hd:") }

func artHdOwnerOf(sel *hdcSel) string { return "hd:" + sel.HostID + ":" + sel.Pane.ID }

// artOwner is what the dock on screen belongs to: the thread, or on the
// herdr page the selected pane ("" with none, or a pane without a folder).
func (a *App) artOwner() string {
	if a.sideHd != "" {
		return a.sideHd
	}
	if a.current != "" {
		return a.current
	}
	if !a.hdsOn() {
		return ""
	}
	if sel := a.hdcSelection(); sel != nil && sel.Pane.Cwd != "" {
		return artHdOwnerOf(sel)
	}
	return ""
}

// cl is the client s's workspace is reached through.
func (s *artState) cl(a *App) *api.Client {
	if s.client != nil {
		return s.client
	}
	return a.client
}

// artCl is the client the dock's workspace is reached through: a remote
// herdr pane's computer, else this one's.
func (a *App) artCl() *api.Client {
	if s := a.artS(); s.client != nil {
		return s.client
	}
	return a.client
}

// artSide is the computer s's paths are on (rc_files.go): a remote herdr
// pane's, reached through s.client, else the chat's (rcSide).
func (a *App) artSide(s *artState) rcSide {
	if s == nil || !s.hd || s.client == nil {
		return a.rcSide()
	}
	host := artHdHost(s.threadID)
	name := host
	if sel := a.hdcSelection(); sel != nil && sel.HostID == host && sel.HostName != "" {
		name = sel.HostName
	}
	return rcSide{remote: true, cl: s.client, host: host, name: name}
}

// hdcSide is the computer the selected herdr chat's paths are on: a
// remote pane's, else this one. Without a way there, reads fail and say so
// (sideFileError) rather than open this computer's file of the same name.
func (a *App) hdcSide() rcSide {
	sel := a.hdcSelection()
	if sel != nil && sel.Machine != "" {
		// Another machine's pane: no way there, rather than this
		// computer's file of the same path.
		return rcSide{remote: true, host: sel.HostID + "/" + sel.Machine, name: sel.Machine}
	}
	if sel == nil || !sel.Remote {
		return a.rcSide()
	}
	sd := rcSide{remote: true, host: sel.HostID, name: sel.HostName}
	if s := a.artS(); s.hd {
		sd.cl, _ = a.artHdClient(s, sel)
	}
	return sd
}

// apClientFor is the client whose server u is on (ap_server.go): this
// computer's, or a remote herdr pane's. Else this computer's, which the
// preview server then refuses, as it did any other URL.
func (a *App) apClientFor(u string) *api.Client {
	if c := a.client; c != nil && strings.HasPrefix(u, c.Base+"/") {
		return c
	}
	artStatesMu.Lock()
	s := artHdStates[a]
	artStatesMu.Unlock()
	if s != nil {
		for _, c := range s.hdClients {
			if c != nil && strings.HasPrefix(u, c.Base+"/") {
				return c
			}
		}
	}
	return a.client
}

// artHdHost is the host of a herdr dock owner "hd:<host>:<pane>".
func artHdHost(owner string) string {
	rest := strings.TrimPrefix(owner, "hd:")
	if i := strings.LastIndex(rest, ":"); i >= 0 {
		return rest[:i]
	}
	return rest
}

const artHdOpenPref = "herdr.artifactDock"

// artHdNew is the herdr page's dock state: open as it was left.
func artHdNew() *artState {
	s := &artState{hd: true, tab: artTabFiles, width: artDefaultWidth, explorerW: artExplorerDefault}
	s.railPinned = artPrefBool("alma:artifact-rail-pinned", true)
	s.open = artPrefBool(artHdOpenPref, false)
	// The chat's Outputs panel of before is the dock's Outputs tab now:
	// left open, the dock opens on it once.
	if artPrefBool(hdcOutPref, false) {
		artPrefSet(hdcOutPref, false)
		artPrefSet(artHdOpenPref, true)
		s.open, s.tab = true, artTabOutputs
	}
	s.contentVisible = s.open
	return s
}

// artHdSwitch is artThreadSwitch for the herdr page: the dock stays open
// or closed as it was, and follows the selected pane.
func (a *App) artHdSwitch() {
	s := a.artS()
	owner := a.artOwner()
	if owner == s.lastCurrent {
		return
	}
	s.lastCurrent = owner
	if owner == "" || !s.open {
		return
	}
	a.artBind(owner)
}

// artHdGuardNewChat keeps a newly sent Herdr chat from auto-opening the
// right sidebar Terminal when handing over from the new-chat page (where the
// dock was hidden because no pane existed yet). If the dock was left open on
// Terminal it closes now; otherwise owner is remembered so artHdBind will not
// pop open a saved Terminal tab once the workspace resolves.
func (a *App) artHdGuardNewChat(owner string) {
	s := a.artS()
	if !s.hd || !s.open {
		return
	}
	if s.tab == artTabTerminal {
		s.hdNoAutoTerm = ""
		a.artSetOpen(false)
		return
	}
	s.hdNoAutoTerm = owner
}

// artHdClient is the client for a pane's computer, made once per host.
func (a *App) artHdClient(s *artState, sel *hdcSel) (*api.Client, error) {
	if !sel.Remote {
		if a.client == nil {
			return nil, errors.New("not connected")
		}
		return nil, nil // a.client, looked up when used: it changes on reconnect
	}
	if c := s.hdClients[sel.HostID]; c != nil {
		return c, nil
	}
	base := bdRemoteBase(sel.HostID)
	if base == "" {
		return nil, errors.New("remote unavailable")
	}
	c := api.NewClient(base)
	c.Remote = true
	if s.hdClients == nil {
		s.hdClients = map[string]*api.Client{}
	}
	s.hdClients[sel.HostID] = c
	return c, nil
}

// artHdBind is artBind for a herdr pane: the pane's folder's workspace.
func (a *App) artHdBind(owner string) {
	s := a.artS()
	sel := a.hdcSelection()
	if !s.hd || sel == nil || artHdOwnerOf(sel) != owner || sel.Pane.Cwd == "" {
		return
	}
	cl, err := a.artHdClient(s, sel)
	if err != nil {
		s.hdErr = i18n.T("artifactsUi.hdUnavailable", "This chat's folder can't be opened from here.")
		return
	}
	if sel.Machine != "" {
		// Another machine's pane: its folder is not on the host, whose
		// folder of the same path is another one's files. Read there,
		// through the host's hc (hd_machine_files.go).
		s.hdErr = i18n.T("artifactsUi.hdUnavailable", "This chat's folder can't be opened from here.")
		a.hdMachBind(s, owner, sel, cl)
		return
	}
	s.hdMach = nil
	c := cl
	if c == nil {
		c = a.client
	}
	s.bindSeq++
	seq := s.bindSeq
	s.binding, s.hdErr = true, ""
	s.bindTried = time.Now()
	cwd := a.artHdDir(s, sel) // hd_workdir.go: the worktree the agent went on in
	host := ""
	if cl != nil {
		host = sel.HostID // a remote pane: its browser tabs go through it
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		ws, err := c.ArtWorkspaceForPath(ctx, cwd)
		a.update(func() {
			if s.bindSeq != seq {
				return
			}
			s.binding = false
			if err != nil || ws == nil || ws.ID == "" {
				var he *api.Error
				if cwd != sel.Pane.Cwd && errors.As(err, &he) && (he.Status == 404 || he.Status == 400) {
					// The worktree is gone (removed when the work was done): the pane's folder.
					if s.hdBad == nil {
						s.hdBad = map[string]bool{}
					}
					s.hdBad[cwd] = true
					a.artHdBind(owner)
					return
				}
				if errors.As(err, &he) && (he.Status == 404 || he.Status == 400) {
					// The folder is gone, or the computer's Alma predates the route.
					s.hdErr = i18n.T("artifactsUi.hdUnavailable", "This chat's folder can't be opened from here.")
					return
				}
				a.artA3BindRetry(owner, seq)
				return
			}
			same := s.wsID == ws.ID && s.client == cl
			noAutoTerm := s.hdNoAutoTerm == owner
			if noAutoTerm {
				s.hdNoAutoTerm = ""
			}
			s.threadID, s.hdCwd = owner, cwd
			a.bpSetHost(ws.ID, host)
			if same {
				// Another chat in the same folder: the files are the same,
				// the terminals are this chat's own.
				s.term.bind(a, s)
				return
			}
			a.artWorkspaceLeft()
			s.client = cl
			s.wsID, s.wsPath = ws.ID, ws.Path
			if ws.RemoteHostID != nil {
				s.wsRemoteHostID = *ws.RemoteHostID
			} else {
				s.wsRemoteHostID = ""
			}
			s.wsArtifacts, s.wsHidden = false, false
			s.git, s.fileWrites, s.preview = nil, nil, nil
			s.hdWritesSig = 0
			s.hdTrees = nil
			a.artHdLoadTrees(s, ws.ID) // hd_workdir.go
			s.pollAt = time.Time{}
			if _, plug := plpTabPanel(s.tab); plug && s.open {
				// A plugin's panel on screen stays (plp_panel.go).
			} else if s.tab == artTabSideChat && s.open {
				// So do side chats: this session's now (ux34_side_agent.go).
			} else if t := artSavedTab(ws.ID); t != "" && artHdTab(t) {
				if noAutoTerm && t == artTabTerminal {
					a.artSetOpen(false)
				} else {
					s.tab = t
				}
			}
			a.artWatch(ws.ID)
			a.artWorkspaceBound()
		})
	}()
}

// artHdTab is whether a tab is in a herdr chat's dock.
func artHdTab(id string) bool {
	return id != artTabMentions
}

// artHdFrame keeps the Changes tab's rows, the chat's own writes and
// edits, in step with the chat (worked out again only when its tool calls
// change).
func (a *App) artHdFrame() {
	s := a.artS()
	if !s.hd || s.threadID == "" || s.threadID != a.artOwner() {
		return
	}
	hs := a.hdcSt()
	sel := a.hdcSelection()
	if sel == nil || hs.store == nil || hs.key != sel.HostID+":"+sel.Pane.ID {
		return
	}
	cs := hs.store.State()
	a.artHdFollow(s, sel, cs) // hd_workdir.go
	items := cs.Items
	sig := outSig(0, s.threadID+"\x00"+sel.Pane.Cwd, len(items))
	for i := range items {
		if it := &items[i]; it.Kind == herdr.KindTool && it.Tool != nil {
			n := len(it.Tool.Input) * 4
			if it.Tool.Done {
				n += 2
			}
			if it.Tool.IsError {
				n++
			}
			sig = outSig(sig, it.ID, n)
		}
	}
	if s.hdWritesSig == sig && s.fileWrites != nil {
		return
	}
	s.hdWritesSig = sig
	s.fileWrites = artHdWrites(items, sel.Pane.Cwd, hdcHome())
	s.diff.loaded = true
}

// artHdChange is a ThreadFileChange row, as the Changes tab reads them.
type artHdChange struct {
	Type            string  `json:"type"`
	FilePath        string  `json:"filePath"`
	Content         string  `json:"content,omitempty"`
	PreviousContent *string `json:"previousContent"`
	BytesWritten    int     `json:"bytesWritten,omitempty"`
	OldString       string  `json:"oldString,omitempty"`
	NewString       string  `json:"newString,omitempty"`
	ToolCallID      string  `json:"toolCallId"`
}

// artHdWrites is a herdr chat's file writes and edits: every Write, Edit,
// MultiEdit and apply_patch hunk that did not fail, oldest first, paths
// resolved against the chat's folder. Never nil: an empty list is a
// fetched "No file changes".
func artHdWrites(items []herdr.ChatItem, cwd, home string) []json.RawMessage {
	out := []json.RawMessage{}
	put := func(ch artHdChange) {
		if p := hdcResolvePath(ch.FilePath, cwd, home); p != "" {
			ch.FilePath = p
		}
		if b, err := json.Marshal(ch); err == nil {
			out = append(out, b)
		}
	}
	for i := range items {
		it := &items[i]
		if it.Kind != herdr.KindTool || it.Tool == nil || it.Tool.IsError {
			continue
		}
		t := it.Tool
		path := herdr.ChatFirstString("file_path", t.Input)
		if path == "" {
			path = herdr.ChatFirstString("path", t.Input)
		}
		id := t.ID
		if id == "" {
			id = it.ID
		}
		switch strings.ToLower(t.Name) {
		case "write":
			if path == "" {
				continue
			}
			content, _ := hdcStr(t.Input["content"])
			put(artHdChange{Type: "write", FilePath: path, Content: content, BytesWritten: len(content), ToolCallID: id})
		case "edit":
			if path == "" {
				continue
			}
			o, _ := hdcStr(t.Input["old_string"])
			n, _ := hdcStr(t.Input["new_string"])
			put(artHdChange{Type: "edit", FilePath: path, OldString: o, NewString: n, ToolCallID: id})
		case "multiedit":
			if path == "" {
				continue
			}
			edits, _ := t.Input["edits"].([]any)
			for j, e := range edits {
				m, _ := e.(map[string]any)
				o, _ := hdcStr(m["old_string"])
				n, _ := hdcStr(m["new_string"])
				put(artHdChange{Type: "edit", FilePath: path, OldString: o, NewString: n, ToolCallID: id + "#" + itoa(j)})
			}
		case "apply_patch":
			var h hdcChanges
			for _, v := range t.Input {
				if s, ok := v.(string); ok && strings.Contains(s, "*** Begin Patch") {
					h.patch(s)
				}
			}
			for _, f := range h.files {
				for j, ch := range f.changes {
					put(artHdChange{Type: "edit", FilePath: f.path, OldString: ch.old, NewString: ch.new, ToolCallID: id + "#" + f.path + "#" + itoa(j)})
				}
			}
		}
	}
	return out
}

// artHdMention is "Mention in chat" in a herdr chat's dock: @path into the
// chat's composer, relative to the chat's folder when inside it.
func (a *App) artHdMention(s *artState, rel string) bool {
	if !s.hd {
		return false
	}
	sel := a.hdcSelection()
	if sel == nil || artHdOwnerOf(sel) != s.threadID {
		return true
	}
	p := hdcRelPath(rcJoin(s.wsPath, rel), sel.Pane.Cwd)
	d := a.hdcSt().draft(sel.HostID + ":" + sel.Pane.ID)
	d.text = outMention(d.text, p)
	d.caret, d.focus = len([]rune(d.text)), true
	return true
}

// artHdUnavailable stands where "Preparing workspace…" would, once the
// pane's folder could not be resolved.
func (a *App) artHdUnavailable(c *ui.Context, p *theme.Palette, msg string) {
	ui.Column(c).Grow(1).FillWidth().AlignItems(ui.Center).Justify(ui.Center).Padding(13).Children(func() {
		ui.Text(c, msg).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).TextAlign(ui.Center)
	})
}

// artHdSend sends text to the herdr chat owner is: false, and the user
// told, when that chat is gone.
func (a *App) artHdSend(owner, text string) bool { return a.artHdSendThen(owner, text, nil) }

// artHdSendThen is artHdSend with failed run once the send fails. The
// draft is not the message: what is being typed stays where it is
// (hdcPrompt), and a send of the composer's still in flight does not
// swallow this one. A failure says why, and leaves the text in an empty
// composer to be sent again.
func (a *App) artHdSendThen(owner, text string, failed func()) bool {
	sel := a.hdcSelection()
	if sel == nil || sel.Backend == nil || artHdOwnerOf(sel) != owner {
		a.showError(i18n.T("herdr.dock.chatGone", "That Herdr chat is no longer open, so nothing was added."))
		return false
	}
	hs := a.hdcSt()
	ps, key := hs.pane(sel), sel.HostID+":"+sel.Pane.ID
	a.hdcPrompt(ps, text, false, func(err error) {
		if err == nil {
			return
		}
		a.showError(i18n.T("herdr.dock.sendFailed", "Couldn't send it to the agent: {{error}}", "error", err.Error()))
		if d := hs.draft(key); strings.TrimSpace(d.text) == "" && len(d.atts) == 0 && d.quote == nil {
			d.text, d.caret = text, utf8.RuneCountInString(text)
		}
		if failed != nil {
			failed()
		}
	})
	return true
}

// artGenerating is whether the dock's owner is at work: the thread's
// generation, or the herdr pane's agent working.
func (a *App) artGenerating(owner string) bool {
	if !artIsHd(owner) {
		return a.generating[owner]
	}
	sel := a.hdcSelection()
	return sel != nil && artHdOwnerOf(sel) == owner && sel.Pane.AgentStatus == "working"
}

// artHdTerm is a herdr chat that has had terminals in its dock.
type artHdTerm struct {
	host, pane string
	client     *api.Client // nil: a.client
}

// artHdTermUsed notes that the chat s is bound to has terminals, so they
// are killed once the chat is closed (artHdReap).
func (a *App) artHdTermUsed(s *artState) {
	if !s.hd || !artIsHd(s.threadID) {
		return
	}
	sel := a.hdcSelection()
	if sel == nil || artHdOwnerOf(sel) != s.threadID {
		return
	}
	if s.hdTerms == nil {
		s.hdTerms = map[string]artHdTerm{}
	}
	s.hdTerms[s.threadID] = artHdTerm{host: sel.HostID, pane: sel.Pane.ID, client: s.client}
}

// artHdOwnRows is a herdr chat's terminals in its folder's workspace: a
// pane id a later herdr gave a chat in another folder does not bring the
// earlier chat's shells along.
func artHdOwnRows(rows []api.ArtTerminalSession, ws string) []api.ArtTerminalSession {
	out := rows[:0:0]
	for _, r := range rows {
		if r.WorkspaceID == "" || r.WorkspaceID == ws {
			out = append(out, r)
		}
	}
	return out
}

const artHdReapEvery = 2 * time.Second

// artHdReap kills the terminals of herdr chats that are gone: a pane its
// computer's live snapshot no longer has. Switching chats only drops the
// sockets (artTermState.leave), as for threads; closing one ends its shells.
func (a *App) artHdReap() {
	s := a.artS()
	if !s.hd || len(s.hdTerms) == 0 || a.hds.reg == nil || time.Since(s.hdReapAt) < artHdReapEvery {
		return
	}
	s.hdReapAt = time.Now()
	for owner, t := range s.hdTerms {
		run := a.hds.reg.Running(t.host)
		if run == nil {
			continue
		}
		st := run.State()
		if !st.Live || st.Snapshot.FindPane(t.pane) != nil {
			continue
		}
		delete(s.hdTerms, owner)
		c := t.client
		if c == nil {
			c = a.client
		}
		if c == nil {
			continue
		}
		if s.threadID == owner {
			s.term.closeAll()
		}
		go func() {
			ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
			defer cancel()
			rows, err := c.ArtTerminalSessions(ctx, "", owner)
			if err != nil {
				return
			}
			for _, r := range rows {
				_ = c.ArtTerminalKill(ctx, r.ID)
			}
		}()
	}
}
