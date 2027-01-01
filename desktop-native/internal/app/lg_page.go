package app

// Legion (docs/legion.md): a standing squad of agents for a project — a
// commander, engineers, a reviewer, a scout — each with a callsign, a rank
// and a record, sent out on an operation together. The server is
// electron/legion (GET/POST /api/legion/*); the commander directs the
// members through Lead. This is the page on /agents/legion: one click
// assembles a squad from the project (the scaffold), which can be
// re-templated or undone until it is changed by hand; Deploy starts an
// operation in a new commander chat.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

const lgRoute = "/agents/legion"

var (
	lgIFlag    = lucide(`<path d="M4 15s1-1 4-1 5 2 8 2 4-1 4-1V3s-1 1-4 1-5-2-8-2-4 1-4 1z"/><line x1="4" x2="4" y1="22" y2="15"/>`)
	lgIUndo    = lucide(`<path d="M3 7v6h6"/><path d="M21 17a9 9 0 0 0-9-9 9 9 0 0 0-6 2.3L3 13"/>`)
	lgIMore    = lucide(`<circle cx="12" cy="12" r="1"/><circle cx="19" cy="12" r="1"/><circle cx="5" cy="12" r="1"/>`)
	lgIX       = lucide(`<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`)
	lgIPlay    = lucide(`<polygon points="6 3 20 12 6 21 6 3"/>`)
	lgIOpen    = lucide(`<path d="M15 3h6v6"/><path d="M10 14 21 3"/><path d="M18 13v6a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2h6"/>`)
	lgITarget  = lucide(`<circle cx="12" cy="12" r="10"/><circle cx="12" cy="12" r="6"/><circle cx="12" cy="12" r="2"/>`)
	lgIRefresh = lucide(`<path d="M21 12a9 9 0 0 0-9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"/><path d="M3 3v5h5"/><path d="M3 12a9 9 0 0 0 9 9 9.75 9.75 0 0 0 6.74-2.74L21 16"/><path d="M16 16h5v5"/>`)
)

// lgState is the page's state (UI thread).
type lgState struct {
	host              string // the computer whose squads these are ("" = this one)
	fetched, fetching bool
	unsupported       bool // a server without /api/legion (an older Alma)
	err               string
	seq               int
	squads            []api.LegionSquad
	roster            []api.LegionUnit
	squadID           string
	prefRead          bool

	place      string // the project a new squad is assembled for
	toPlace    bool   // just opened: show the place's squad once the squads are in
	assembling bool   // the assemble panel over existing squads (New squad)
	busy       string // the action in flight: scaffold, blank, template, undo, delete, debrief

	switcher, placeOpen, moreOpen     bool
	switcherPres, placePres, morePres presence
	deploy                            lgDeployForm
	del                               bool
	delPres                           presence
	debrief                           *api.LegionDebriefed // the last debrief's answer, for the operation shown
}

type lgDeployForm struct {
	open bool
	pres presence
	task string
	busy bool
	err  string
	// scoutOnly: send only the scout, for a briefing to read first.
	scoutOnly bool
	kept      string // the task as last kept for this squad (lgDraftKey)
}

// lgDraftKey is where a squad's unsent task is kept: closing the dialog,
// or Alma, does not lose what was written in it (X: @KoKoQwQ46).
func lgDraftKey(host, squad string) string { return "legion-draft:" + host + ":" + squad }

// lgOpenDeploy opens the deploy dialog with the squad's unsent task.
func (st *lgState) lgOpenDeploy(squad string) {
	if st.deploy.busy { // still on its way: show it, don't start another
		st.deploy.open = true
		return
	}
	task, _ := cvLocalGet(lgDraftKey(st.host, squad))
	st.deploy = lgDeployForm{open: true, pres: st.deploy.pres, task: task, kept: task}
}

// lgKeepDraft keeps task as the squad's unsent one; an empty one is dropped.
func lgKeepDraft(host, squad, task string) {
	if strings.TrimSpace(task) == "" {
		cvLocalDel(lgDraftKey(host, squad))
		return
	}
	cvLocalSet(lgDraftKey(host, squad), task)
}

type lgKey struct {
	a    *App
	host string
}

var (
	lgStatesMu sync.Mutex
	lgStates   = map[lgKey]*lgState{}
	lgHosts    = map[*App]string{} // the computer each App's Legion shows
)

// lg is the Legion of the computer the herdr sidebar shows: squads live
// on each computer's own server, so with another computer's agents on
// show the page is that computer's squads, not this one's — this one's
// read as an empty Legion there (Discord: jym).
func (a *App) lg() *lgState {
	return a.lgStateFor(a.lgHost())
}

func (a *App) lgStateFor(host string) *lgState {
	lgStatesMu.Lock()
	defer lgStatesMu.Unlock()
	st := lgStates[lgKey{a, host}]
	if st == nil {
		st = &lgState{host: host}
		lgStates[lgKey{a, host}] = st
	}
	return st
}

func (a *App) lgStateExisting(host string) *lgState {
	lgStatesMu.Lock()
	defer lgStatesMu.Unlock()
	return lgStates[lgKey{a, host}]
}

// lgHost is the computer whose Legion is in play: the one the herdr side
// shows while it is on screen (the page, its sidebar, a pane route); an
// Alma chat's own computer's otherwise.
func (a *App) lgHost() string {
	route := a.cvRoute()
	if !herdr.IsAgentsPath(route) {
		return ""
	}
	if h, _, ok := herdr.AgentsRoute(route); ok {
		if h == herdr.LocalHostID {
			return ""
		}
		return h
	}
	if a.hds.reg != nil {
		if sel := a.hds.reg.State().Selected; sel != "" {
			if sel == herdr.LocalHostID {
				return ""
			}
			return sel
		}
	}
	lgStatesMu.Lock()
	defer lgStatesMu.Unlock()
	return lgHosts[a]
}

// lgUseHost makes host's Legion the one shown.
func (a *App) lgUseHost(host string) {
	if host == herdr.LocalHostID {
		host = ""
	}
	lgStatesMu.Lock()
	lgHosts[a] = host
	lgStatesMu.Unlock()
}

// lgAppFor is the App of host: this one for "", or the remembered
// computer's remote chat (rcKid); nil until it can be had.
func (a *App) lgAppFor(host string) *App {
	if host == "" {
		return a
	}
	return a.rcRoot().rcKid(host)
}

// lgApp is the App of the computer whose Legion is shown: its client,
// projects, models and chats all belong to that computer.
func (a *App) lgApp() *App {
	return a.lgAppFor(a.lgHost())
}

// lgClient is the server of the Legion shown: this computer's, or the
// remembered computer's through its chat's tunnel; nil until it can be had.
func (a *App) lgClient() *api.Client {
	if target := a.lgApp(); target != nil {
		return target.client
	}
	return nil
}

// lgForgetHost drops cached Legion state for a forgotten computer.
func (a *App) lgForgetHost(host string) {
	if host == "" {
		return
	}
	k := lgKey{a, host}
	lgStatesMu.Lock()
	delete(lgStates, k)
	lgStatesMu.Unlock()
	lgxMu.Lock()
	delete(lgxStates, k)
	lgxMu.Unlock()
	lgBattlesMu.Lock()
	delete(lgBattles, k)
	lgBattlesMu.Unlock()
}

// lgOnConnected refetches a remote computer's Legion once its chat tunnel
// comes up, if the sidebar or page tried before it was ready.
func (a *App) lgOnConnected() {
	if a.rc.parent == nil || a.rc.host == "" {
		return
	}
	r := a.rc.parent
	if st := r.lgStateExisting(a.rc.host); st != nil && (!st.fetched || st.err != "") {
		r.lgFetchOf(st)
	}
}

// ---- data ----

// lgFetch refetches the squads, roster and projects of the computer shown.
func (a *App) lgFetch() {
	a.lgFetchOf(a.lg())
}

func (a *App) lgFetchOf(st *lgState) {
	if st == nil || st.fetching {
		return
	}
	target := a.lgAppFor(st.host)
	if target == nil || target.client == nil {
		return
	}
	cl := target.client
	st.fetching = true
	st.seq++
	seq := st.seq
	if target != a && len(target.models) == 0 {
		go target.loadModels(cl)
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 20*time.Second)
		defer cancel()
		squads, err := cl.LegionSquads(ctx)
		var roster []api.LegionUnit
		var workspaces []api.Workspace
		var wsErr error
		if err == nil {
			roster, err = cl.LegionRoster(ctx)
		}
		if err == nil {
			// A remote computer's projects aren't fetched until its Alma
			// sidebar draws, so read them alongside Legion here; if the
			// server doesn't answer (e.g. a bare Legion test double), keep
			// whatever workspaces target already holds.
			workspaces, wsErr = cl.Workspaces(ctx, true, true)
		}
		a.update(func() {
			st.fetching = false
			if seq != st.seq {
				return
			}
			st.fetched = true
			var ae *api.Error
			if errors.As(err, &ae) && ae.Status == 404 {
				st.unsupported = true
				return
			}
			if err != nil {
				st.err = err.Error()
				return
			}
			st.unsupported, st.err = false, ""
			st.squads, st.roster = squads, roster
			if wsErr == nil {
				target.sb.workspaces = workspaces
				target.sbTouch()
			}
			a.lgPickOf(st)
		})
	}()
}

func lgLastPrefKey(host string) string {
	if host == "" {
		return "alma.legion.last"
	}
	return "alma.legion.last." + host
}

// lgPick keeps the shown squad one that exists: the last one shown, else
// the place's, else the first.
func (a *App) lgPick() {
	a.lgPickOf(a.lg())
}

func (a *App) lgPickOf(st *lgState) {
	if !st.prefRead {
		st.prefRead = true
		if st.squadID == "" {
			artPrefGet(lgLastPrefKey(st.host), &st.squadID)
		}
	}
	a.lgToPlace(st)
	if st.squad() != nil {
		return
	}
	st.squadID = a.lgSquadForPlace(st)
	if st.squadID == "" && len(st.squads) > 0 {
		st.squadID = st.squads[0].ID
	}
}

func (st *lgState) squad() *api.LegionSquad {
	for i := range st.squads {
		if st.squads[i].ID == st.squadID {
			return &st.squads[i]
		}
	}
	return nil
}

func (a *App) lgSelect(id string) {
	a.lgSelectOf(a.lg(), id)
}

func (a *App) lgSelectOf(st *lgState, id string) {
	st.squadID, st.debrief, st.assembling, st.toPlace = id, nil, false, false
	artPrefSet(lgLastPrefKey(st.host), id)
}

// lgPut puts a squad the server answered with in the list and shows it.
func (a *App) lgPut(s *api.LegionSquad) {
	a.lgPutOf(a.lg(), s)
}

func (a *App) lgPutOf(st *lgState, s *api.LegionSquad) {
	if s == nil {
		return
	}
	i := slices.IndexFunc(st.squads, func(x api.LegionSquad) bool { return x.ID == s.ID })
	if i >= 0 {
		st.squads[i] = *s
	} else {
		st.squads = append(st.squads, *s)
	}
	a.lgSelectOf(st, s.ID)
}

// lgDo runs an action against the server off the UI thread, with busy set
// to name until it lands; done runs on the UI thread with its error.
func (a *App) lgDo(name string, run func(ctx context.Context, cl *api.Client) error, done func(err error)) {
	st := a.lg()
	cl := a.lgClient()
	if cl == nil || st.busy != "" {
		return
	}
	st.busy = name
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
		defer cancel()
		err := run(ctx, cl)
		a.update(func() {
			st.busy = ""
			if err != nil {
				a.showError(lgErrText(err))
			}
			if done != nil {
				done(err)
			}
			a.lgFetchOf(st)
		})
	}()
}

// lgErrText is the server's own words.
func lgErrText(err error) string {
	var ae *api.Error
	if errors.As(err, &ae) && ae.Message != "" {
		return ae.Message
	}
	return err.Error()
}

// lgOnEvent refetches on legion_changed (a CLI edit, a debrief, a
// promotion) while the page has been opened once. Events on a belong to
// a's own server: this computer's (""), or on a remote chat (rcKid) both
// its own Alma-side cache and the root window's Herdr-side Legion for
// that computer.
func (a *App) lgOnEvent(ev api.Event) {
	if ev.Type != "legion_changed" {
		return
	}
	a.lgOpStaleHost("") // lg_battle.go
	if st := a.lgStateExisting(""); st != nil && st.fetched {
		a.lgFetchOf(st)
	}
	if a.rc.parent != nil && a.rc.host != "" {
		r := a.rc.parent
		r.lgOpStaleHost(a.rc.host)
		if st := r.lgStateExisting(a.rc.host); st != nil && st.fetched {
			r.lgFetchOf(st)
		}
	}
}

// ---- places ----

// lgProjects are the projects a squad can be assembled for: local folders
// on the computer whose Legion is shown (never this computer's list when
// showing another computer's Legion, where its IDs 404 as "project not found").
func (a *App) lgProjects() []api.Workspace {
	target := a.lgApp()
	if target == nil {
		return nil
	}
	var out []api.Workspace
	for _, w := range target.sb.workspaces {
		if w.RemoteHostID != nil || w.IsTemporary || w.IsDefault || w.Path == "" || sbWsArchived(&w) || w.ParentWorkspaceID != nil {
			continue
		}
		out = append(out, w)
	}
	return out
}

// lgAddProject picks a folder on the computer whose Legion is shown and
// adds it as a project there (the native picker here, the remote folder
// browser on another computer).
func (a *App) lgAddProject() {
	st := a.lg()
	target := a.lgApp()
	if target == nil || target.client == nil {
		return
	}
	c := target.client
	target.rcPickDir(func(path string) {
		name := rcBase(path)
		if name == "" || name == "." {
			name = path
		}
		ws, err := c.CreateWorkspace(target.ctx, path, name)
		if err != nil && !strings.Contains(err.Error(), "already exists") {
			a.update(func() { a.showError(err.Error()) })
			return
		}
		a.update(func() {
			if err == nil && ws != nil {
				lgAdded(st, target, ws)
				return
			}
			st.place = lgFolderID + path // it is one already: the page finds it by its folder
			target.sbFetchWorkspaces()
		})
	}, nil)
}

// lgOpen opens the page at the project the person was in on that computer:
// its squad when it has one, and the place a new squad is for. The squad
// last looked at is only for coming from nowhere in particular: opened from
// project B, the page showed A's, and a task sent there went to A (X:
// @0x0000001b).
func (a *App) lgOpen() {
	st := a.lg()
	if id, seen := a.lgPlaceNow(); id != "" {
		st.place, st.toPlace = id, seen && a.cvRoute() != lgRoute
		a.lgToPlace(st)
	}
	a.navigate(lgRoute)
}

// lgPlaceNow is the project the person is in: the shown agent's folder's
// (its workspace's folder when that is no project yet), else the open
// chat's, else the one the list keeps to; "" for none. seen is false for a
// chat left behind on Alma's side while herdr's is shown.
func (a *App) lgPlaceNow() (id string, seen bool) {
	target := a.lgApp()
	if target == nil {
		return "", false
	}
	if h, pane, ok := herdr.AgentsRoute(a.cvRoute()); ok && pane != "" {
		dir, best := a.hdsPaneCwd(h, pane), ""
		for _, w := range a.lgProjects() {
			if lgUnder(dir, w.Path) && len(w.Path) > len(best) {
				best, id = w.Path, w.ID
			}
		}
		if id == "" {
			id = a.lgPaneFolder(h, pane)
		}
		return id, true
	}
	seen = !herdr.IsAgentsPath(a.cvRoute())
	if id = target.ux53OpenProject(); id != "" {
		return id, seen
	}
	return target.ux39Active(), seen
}

// lgUnder reports whether dir is root or in it.
func lgUnder(dir, root string) bool {
	rest, ok := strings.CutPrefix(dir, strings.TrimRight(root, `/\`))
	return ok && root != "" && (rest == "" || rest[0] == '/' || rest[0] == '\\')
}

// lgToPlace shows the place's squad, once, after the page is opened there.
func (a *App) lgToPlace(st *lgState) {
	if !st.toPlace || len(st.squads) == 0 {
		return
	}
	st.toPlace = false
	if id := a.lgSquadForPlace(st); id != "" && id != st.squadID {
		st.squadID, st.debrief, st.assembling = id, nil, false
	}
}

// lgSquadForPlace is the squad of the place, by its project or its folder.
func (a *App) lgSquadForPlace(st *lgState) string {
	if st.place == "" {
		return ""
	}
	for _, s := range st.squads {
		if s.ProjectID != nil && *s.ProjectID == st.place {
			return s.ID
		}
	}
	dir, ok := lgFolderOf(st.place)
	if !ok {
		for _, w := range a.lgProjects() {
			if w.ID == st.place {
				dir = w.Path
			}
		}
	}
	for _, s := range st.squads {
		if dir != "" && s.Cwd == dir {
			return s.ID
		}
	}
	return ""
}

// ---- labels ----

// lgPlainTerms caches the user's plain-engineering-terminology preference for Legion (#13).
var lgPlainTermsRead bool
var lgPlainTermsOn bool

func lgPlainTerms() bool {
	if !lgPlainTermsRead {
		lgPlainTermsRead = true
		artPrefGet("alma.legion.plainTerms", &lgPlainTermsOn)
	}
	return lgPlainTermsOn
}

func lgSetPlainTerms(on bool) {
	lgPlainTermsRead = true
	lgPlainTermsOn = on
	artPrefSet("alma.legion.plainTerms", on)
}

func lgRole(r string) string {
	if lgPlainTerms() {
		switch r {
		case "cmd":
			return i18n.T("legion.plain.cmd", "Lead")
		case "eng":
			return i18n.T("legion.plain.eng", "Builder")
		case "rev":
			return i18n.T("legion.plain.rev", "Reviewer")
		case "sco":
			return i18n.T("legion.plain.sco", "Explorer")
		}
		return r
	}
	switch r {
	case "cmd":
		return i18n.T("legion.role.cmd", "Commander")
	case "eng":
		return i18n.T("legion.role.eng", "Engineer")
	case "rev":
		return i18n.T("legion.role.rev", "Reviewer")
	case "sco":
		return i18n.T("legion.role.sco", "Scout")
	}
	return r
}

func lgAgent(ag string) string {
	switch ag {
	case "alma":
		return "Alma"
	case "claude":
		return "Claude Code"
	case "codex":
		return "Codex"
	case "pi":
		return "pi"
	case "omp":
		return "omp"
	case "agy":
		return "agy"
	case "opencode":
		return "OpenCode"
	}
	return ag
}

func lgFormation(f string) string {
	switch f {
	case "relay":
		return i18n.T("legion.formation.relay", "Relay")
	case "pincer":
		return i18n.T("legion.formation.pincer", "Pincer")
	case "race":
		return i18n.T("legion.formation.race", "Race")
	case "cover":
		return i18n.T("legion.formation.cover", "Cover")
	}
	return f
}

// lgFormationTip is a formation's play, as the commander is told it.
func lgFormationTip(f string) string {
	switch f {
	case "relay":
		return i18n.T("legion.formationTip.relay", "One engineer at a time: each starts when the one before has finished and been checked.")
	case "pincer":
		return i18n.T("legion.formationTip.pincer", "The task is split by area and every engineer starts at once; the reviewer checks the whole at the end.")
	case "race":
		return i18n.T("legion.formationTip.race", "Every engineer takes the same task at once, each in its own worktree; the reviewer compares them and the best one is kept.")
	case "cover":
		return i18n.T("legion.formationTip.cover", "The engineer does one step, the reviewer checks it, then the next. Never two steps unchecked.")
	}
	return ""
}

func lgRank(level int, name string) string {
	keys := []string{"recruit", "corporal", "sergeant", "secondLieutenant", "lieutenant", "captain", "major", "colonel"}
	if level >= 0 && level < len(keys) {
		return i18n.T("legion.rank."+keys[level], name)
	}
	return name
}

func lgCallsign(s string) string {
	if s == "" {
		return s
	}
	r, n := utf8.DecodeRuneInString(s) // a callsign may be in any language
	return string(unicode.ToUpper(r)) + s[n:]
}

func lgTemplates() []selOpt {
	return []selOpt{
		{"standard", i18n.T("legion.template.standard", "Standard")},
		{"light", i18n.T("legion.template.light", "Light")},
		{"assault", i18n.T("legion.template.assault", "Assault")},
	}
}

// ---- the sidebar entry ----

// lgEntry is Legion in the herdr sidebar's foot, after Boards. With
// another computer's agents on show it is that computer's Legion
// (Discord: jym: the entry was gone there, then it opened this
// computer's, empty). It says whether it is there.
func (a *App) lgEntry(c *ui.Context, p *theme.Palette, sel hdsSel) bool {
	if !a.featOn(featLegion) { // features_shown.go
		return false
	}
	if sel.Host != nil {
		a.lgUseHost(sel.Host.ID)
	} else {
		a.lgUseHost("")
	}
	st := a.lg()
	if st.unsupported || a.lgClient() == nil {
		return false
	}
	if !st.fetched {
		a.lgFetch()
	}
	if footIcon(c, p, "lg-entry", lgIFlag, i18n.T("legion.title", "Legion"), a.cvRoute() == lgRoute, nil).Clicked() {
		a.lgOpen()
	}
	return true
}

// ---- the page ----

// lgPage is the main area on /agents/legion.
func (a *App) lgPage(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	a.hds.shownPane = ""
	root := ui.Column(c.Key("lg-page:" + st.host)).Grow(1).MinHeight(0).FillWidth()
	if g3Mounted(root) {
		a.lgFetchOf(st) // entered (or switched computer): catch up
	}
	if !st.fetched && !st.fetching {
		a.lgFetchOf(st)
	}
	root.Children(func() {
		switch {
		case !st.fetched || (st.fetching && st.err != "" && len(st.squads) == 0):
			hdsEmpty(c, p, nil, true, i18n.T("herdr.empty.connecting", "Connecting…"), "")
		case st.unsupported:
			hdsEmpty(c, p, lgIFlag, false, i18n.T("legion.unavailable", "Legion needs a newer Alma server"), "")
		case st.err != "" && len(st.squads) == 0:
			ui.Column(c.Key("lg-err")).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(13).Padding(32).Children(func() {
				ui.Icon(c, lgIFlag).Size(22, 22).TextColor(p.MutedForeground.Alpha(0.7))
				ui.Text(c, st.err).MaxWidth(400).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).TextAlign(ui.Center)
				if g4Btn(c.Key("lg-retry"), p, g4B{v: g4Outline, label: i18n.T("common.retry", "Retry")}).Clicked() {
					a.lgFetchOf(st)
				}
			})
		case len(st.squads) == 0 || st.assembling:
			a.lgAssemble(c, p)
		default:
			a.lgHeader(c, p)
			switch a.lgx().view {
			case lgViewBarracks:
				a.lgBarracks(c, p) // lg_barracks.go
			case lgViewBases:
				a.lgBases(c, p)
			default:
				a.lgBody(c, p)
			}
		}
	})
	a.lgUnitDialog(c, p)
	// After the unit's card, so Pick on that card opens it on top (and in
	// the Barracks, where no battle is drawn).
	a.lgPerkDialog(c, p)
	a.lgRecruitDialog(c, p)
	a.lgPickDialog(c, p)
	a.lgDeployDialog(c, p)
	a.lgDeleteDialog(c, p)
	// The window overlays draw the front App's folder browser and the remote
	// sidebar's. Legion draws it for a remote App shown in neither place.
	if target := a.lgApp(); target != nil && target.rcRemote() && target != a && target != a.rcSideKid() {
		target.rcBrowseDialog(c, p)
	}
}

// lgAssemble is the empty page: the project, and one click to assemble its
// squad (or an empty one).
func (a *App) lgAssemble(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	place := a.lgPlace()
	ui.Column(c.Key("lg-none")).Grow(1).AlignItems(ui.Center).Justify(ui.Center).Gap(13).Padding(32).Children(func() {
		ui.Icon(c, lgIFlag).Size(22, 22).TextColor(p.MutedForeground.Alpha(0.7))
		ui.Text(c, i18n.T("legion.empty.title", "Assemble a squad")).FontSize(14).FontWeight(500).LineHeight(1.4).TextColor(p.Foreground)
		if place == nil {
			ui.Text(c, i18n.T("legion.empty.noProject", "Add a project first; a squad works in its folder.")).MaxWidth(360).FontSize(12.5).LineHeight(1.4).
				TextColor(p.MutedForeground).TextAlign(ui.Center)
			// The way to do what it asks, right here: the page said "add a
			// project first" and gave nothing to click (Discord: Ray).
			ui.Row(c.Key("lg-none-btns")).Gap(6.5).AlignItems(ui.Center).Margin(6.5, 0, 0, 0).Children(func() {
				if st.assembling && len(st.squads) > 0 {
					if g4Btn(c.Key("lg-asm-cancel"), p, g4B{v: g4Ghost, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
						st.assembling = false
					}
				}
				if g4Btn(c.Key("lg-add-project"), p, g4B{v: g4Primary, label: i18n.T("workspace.addWorkspace", "Add project")}).Clicked() {
					a.lgAddProject() // pick a folder on this computer or the remote one; the page follows once the project list comes back
				}
			})
			return
		}
		// The project it is for: a quiet switcher.
		pb := ui.ButtonBase(c.Key("lg-place")).Padding(3.25, 8).Gap(4.875).Radius(radiusMd).AlignItems(ui.Center).
			Label(i18n.T("legion.project", "Project"))
		if pb.Hovered() || st.placeOpen {
			pb.Background(p.Foreground.Alpha(.05))
		}
		pb.Transition(colorFade(hoverDuration)).Children(func() {
			ui.Icon(c, bdIFolder).Size(12, 12).Shrink(0).TextColor(p.MutedForeground)
			ui.Text(c, sbWsName(place)).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).SingleLine().Ellipsis("…").MaxWidth(280)
			ui.Icon(c, bdIChevron).Size(11, 11).Shrink(0).TextColor(p.MutedForeground)
		})
		if pb.Clicked() {
			st.placeOpen = !st.placeOpen
		}
		hdsPopover(c, p, pb, &st.placeOpen, &st.placePres, 240, false, func() {
			a.lgPlaceMenu(c, p)
		})
		ui.Row(c.Key("lg-asm-btns")).Gap(6.5).AlignItems(ui.Center).Margin(6.5, 0, 0, 0).Children(func() {
			if st.assembling && len(st.squads) > 0 {
				if g4Btn(c.Key("lg-asm-cancel"), p, g4B{v: g4Ghost, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
					st.assembling = false
				}
			}
			if g4Btn(c.Key("lg-blank"), p, g4B{v: g4Outline, label: i18n.T("legion.blank", "Start blank"), spin: st.busy == "blank", disabled: st.busy != ""}).Clicked() {
				a.lgMake("blank", *place, func(ctx context.Context, cl *api.Client, project, cwd string) (*api.LegionSquad, error) {
					return cl.LegionCreateSquad(ctx, project, cwd)
				})
			}
			if g4Btn(c.Key("lg-scaffold"), p, g4B{v: g4Primary, icon: lgIFlag, iconSize: 13, label: i18n.T("legion.assemble", "Assemble"), spin: st.busy == "scaffold", disabled: st.busy != ""}).Clicked() {
				a.lgMake("scaffold", *place, func(ctx context.Context, cl *api.Client, project, cwd string) (*api.LegionSquad, error) {
					return cl.LegionScaffold(ctx, project, cwd, "", "standard")
				})
			}
		})
	})
}

// lgHeader is the squad's strip: the switcher, its formation, Deploy.
func (a *App) lgHeader(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	s := st.squad()
	if s == nil {
		return
	}
	ui.Row(c.Key("lg-head")).Height(39).Shrink(0).AlignItems(ui.Center).Gap(6.5).PaddingStart(16).PaddingEnd(18).Children(func() {
		sw := ui.ButtonBase(c.Key("lg-switch")).MinWidth(0).Shrink(1).Padding(3.25, 6.5).Gap(4.875).Radius(radiusMd).
			AlignItems(ui.Center).Label(i18n.T("legion.switch", "Switch squad"))
		if sw.Hovered() || st.switcher {
			sw.Background(p.Foreground.Alpha(.05))
		}
		sw.Transition(colorFade(hoverDuration))
		sw.Children(func() {
			ui.Icon(c, lgIFlag).Size(12, 12).Shrink(0).TextColor(p.MutedForeground)
			ui.Text(c, s.Name).FontSize(13).LineHeight(16.25 / 13).FontWeight(500).TextColor(p.Foreground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
			rot := float32(0)
			if st.switcher {
				rot = 180
			}
			ic := ui.Icon(c, bdIChevron).Size(11, 11).Shrink(0).TextColor(p.MutedForeground)
			ic.Rotate(ic.AnimateWith(bdChevKey{}, rot, 180*time.Millisecond, bdEaseOut))
		})
		if sw.Clicked() {
			st.switcher = !st.switcher
		}
		hdsPopover(c, p, sw, &st.switcher, &st.switcherPres, 240, false, func() {
			for _, x := range st.squads {
				x := x
				it := hdsPopItem(c, p, "lg-sw:"+x.ID, nil, x.Name, p.Foreground, false)
				it.Children(func() {
					if x.ActiveOp != nil {
						ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(p.Foreground.Alpha(.55))
					}
					if x.ID == st.squadID {
						ui.Icon(c, bdICheck).Size(13, 13).Shrink(0).TextColor(p.Foreground)
					}
				})
				if it.Clicked() {
					st.switcher = false
					a.lgSelect(x.ID)
				}
			}
			hdsPopSep(c, p)
			if hdsPopItem(c, p, "lg-sw-new", bdIPlus, i18n.T("legion.newSquad", "New squad"), p.Foreground, false).Clicked() {
				st.switcher = false
				st.assembling = true
			}
		})
		// In sight too, not only in the menu under the squad's name
		// (X: KoKoQwQ46 looked for it all over).
		g := ghostIcon{w: 26, radius: radiusMd, icon: 14, fg: p.MutedForeground, hoverFg: p.Foreground}
		if g.build(c.Key("lg-new"), p, bdIPlus, i18n.T("legion.newSquad", "New squad")).Clicked() {
			st.switcher = false
			st.assembling = true
		}
		ui.Spacer(c).Grow(1)
		a.lgViewSwitch(c, p)
		more := g.build(c.Key("lg-more"), p, lgIMore, i18n.T("legion.more", "More"))
		if more.Clicked() {
			st.moreOpen = !st.moreOpen
		}
		hdsPopover(c, p, more, &st.moreOpen, &st.morePres, 220, true, func() {
			if hdsPopItem(c, p, "lg-refresh", lgIRefresh, i18n.T("legion.refresh", "Refresh"), p.Foreground, false).Clicked() {
				st.moreOpen = false
				a.lgFetch()
			}
			ptLabel := i18n.T("legion.plainTerms", "Plain engineering terms")
			ptItem := hdsPopItem(c, p, "lg-plain-terms", nil, ptLabel, p.Foreground, false)
			if lgPlainTerms() {
				ptItem.Children(func() {
					ui.Icon(c, bdICheck).Size(13, 13).Shrink(0).TextColor(p.Foreground)
				})
			}
			if ptItem.Clicked() {
				lgSetPlainTerms(!lgPlainTerms())
				st.moreOpen = false
			}
			hdsPopSep(c, p)
			delLabel := i18n.T("legion.deleteSquad", "Delete squad")
			if lgPlainTerms() {
				delLabel = i18n.T("legion.plain.deleteTeam", "Delete team")
			}
			if hdsPopItem(c, p, "lg-del", bdITrash, delLabel, p.Destructive, s.ActiveOp != nil).Clicked() && s.ActiveOp == nil {
				st.moreOpen = false
				st.del = true
			}
		})
		if s.ActiveOp == nil {
			// Greyed with no one to send, it says why on hover.
			tip := ""
			if len(s.Slots) == 0 {
				tip = i18n.T("legion.deployNeedsMembers", "Add someone to the squad first")
			}
			depLabel := i18n.T("legion.deploy", "Deploy")
			if lgPlainTerms() {
				depLabel = i18n.T("legion.plain.deploy", "Start run")
			}
			ui.Box(c.Key("lg-deploy-tip")).Shrink(0).Tooltip(tip).Children(func() {
				if g4Btn(c.Key("lg-deploy"), p, g4B{v: g4Primary, sm: true, icon: lgIPlay, iconSize: 10, label: depLabel, disabled: len(s.Slots) == 0}).Clicked() {
					st.lgOpenDeploy(s.ID)
				}
			})
		}
	})
}

func lgChip(c *ui.Context, p *theme.Palette, key, label string) {
	ui.Row(c.Key(key)).Shrink(0).AlignSelf(ui.Start).AlignItems(ui.Center).Padding(0, 6.5).Height(20).Radius(10).
		Background(p.Foreground.Alpha(.05)).Children(func() {
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).NoWrap()
	})
}

// lgBody is the squad, read top to bottom as it is set up: an operation
// under way first, then who is in it (with a tile to add someone), how
// they fight (each formation drawn and said in a line), the rules they
// keep and what counts as a win, each a card of rows; the last operation's
// debrief closes the page.
func (a *App) lgBody(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	s := st.squad()
	if s == nil {
		return
	}
	ui.Scroll(c.Key("lg-scroll")).Grow(1).MinHeight(0).FillWidth().Children(func() {
		ui.Column(c.Key("lg-in")).FillWidth().MaxWidth(lgPageW).AlignSelf(ui.Center).Gap(28).Padding(12, 24, 40, 24).Children(func() {
			if s.Scaffold != nil && s.ActiveOp == nil {
				a.lgScaffoldBar(c, p, s)
			}
			if s.ActiveOp != nil {
				if v := a.lgOpWant("op:" + s.ActiveOp.ID); v != nil {
					a.lgBattle(c, p, v) // lg_battle.go
				} else {
					a.lgOpBanner(c, p, s, s.ActiveOp)
				}
			}
			a.lgMembers(c, p, s) // lg_barracks.go
			a.lgFormationRow(c, p, s)
			a.lgOrdersEdit(c, p, s)
			a.lgObjectivesEdit(c, p, s)
			if s.ActiveOp == nil && s.LastOp != nil {
				lgSection(c, p, "lg-sec-last", i18n.T("legion.op.last", "Last operation"), func() {
					if v := a.lgOpWant("op:" + s.LastOp.ID); v != nil && v.Op.State != "active" {
						a.lgBattle(c, p, v)
					} else {
						lgLastOp(c, p, s.LastOp)
					}
				})
			}
		})
	})
}

// lgPageW is the squad page's column: wide enough for four formation
// cards in a row, narrow enough that a row's title and switch stay close.
const lgPageW = 760

// lgSection is a part of the squad page: its title, then its content.
func lgSection(c *ui.Context, p *theme.Palette, key, title string, fn func()) {
	ui.Column(c.Key(key)).FillWidth().Gap(10).Children(func() {
		ui.Text(c, title).PaddingStart(2).FontSize(13).LineHeight(1.4).FontWeight(600).TextColor(p.Foreground)
		fn()
	})
}

// lgScaffoldBar is a fresh scaffold's bar: what it was assembled from, the
// template, Undo.
func (a *App) lgScaffoldBar(c *ui.Context, p *theme.Palette, s *api.LegionSquad) {
	st := a.lg()
	sc := s.Scaffold
	ui.Row(c.Key("lg-scaf")).FillWidth().Wrap().GapX(10).GapY(8).AlignItems(ui.Center).Padding(8, 10).Radius(9).Border(1, p.Border).Children(func() {
		parts := []string{i18n.T("legion.scaf.areas", "{{n}} areas", "n", strconv.Itoa(sc.Scan.Regions))}
		if n := len(sc.Scan.Agents); n > 0 {
			names := make([]string, 0, n)
			for _, ag := range sc.Scan.Agents {
				names = append(names, lgAgent(ag))
			}
			parts = append(parts, strings.Join(names, ", "))
		}
		if n := len(sc.Recruits); n > 0 {
			parts = append(parts, i18n.T("legion.scaf.recruits", "{{n}} new", "n", strconv.Itoa(n)))
		}
		ui.Text(c, i18n.T("legion.scaf.from", "Assembled from {{name}}", "name", sc.Scan.Name)+" · "+strings.Join(parts, " · ")).
			Grow(1).MinWidth(160).Shrink(1).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxLines(2)
		if v, ok := sSegmented(c, p, "lg-tpl", sc.Template, lgTemplates()); ok && st.busy == "" {
			id := s.ID
			var made *api.LegionSquad
			a.lgDo("template", func(ctx context.Context, cl *api.Client) (err error) {
				made, err = cl.LegionScaffold(ctx, "", "", id, v)
				return err
			}, func(err error) {
				if err == nil {
					a.lgPutOf(st, made)
				}
			})
		}
		if g4Btn(c.Key("lg-undo"), p, g4B{v: g4Ghost, sm: true, icon: lgIUndo, iconSize: 12, label: i18n.T("legion.undo", "Undo"), spin: st.busy == "undo", disabled: st.busy != ""}).Clicked() {
			id := s.ID
			a.lgDo("undo", func(ctx context.Context, cl *api.Client) error { return cl.LegionUndo(ctx, id) }, func(err error) {
				if err == nil {
					st.squads = slices.DeleteFunc(st.squads, func(x api.LegionSquad) bool { return x.ID == id })
					st.squadID = ""
					a.lgPickOf(st)
				}
			})
		}
	})
}

// lgSlotCard is one member: callsign, role, agent and model, rank, area.
func (a *App) lgSlotCard(c *ui.Context, p *theme.Palette, i int, sl api.LegionSlot) bool {
	u := sl.Unit
	name := "—"
	if u != nil {
		name = lgCallsign(u.Callsign)
	}
	b := ui.ButtonBase(c.Key("slot-"+strconv.Itoa(i))).Column().FillWidth().FillHeight().AlignItems(ui.Start).Gap(6).Padding(12, 14).Radius(lgCardR).Border(1, p.Border).Label(name)
	b.Background(p.Card)
	if b.Hovered() {
		b.Background(p.Card.Mix(p.Foreground, .04))
	}
	b.Transition(colorFade(hoverDuration))
	b.Children(func() {
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			ui.Text(c, name).FontSize(14).FontWeight(600).LineHeight(1.3).TextColor(p.Foreground).MinWidth(0).Shrink(1).SingleLine().Ellipsis("…")
			if sl.Recruit {
				ui.Text(c, i18n.T("legion.new", "new")).FontSize(10.5).LineHeight(1.3).TextColor(p.MutedForeground).
					Padding(0, 5).Radius(4).Border(1, p.Border).Shrink(0)
			}
			ui.Spacer(c).Grow(1)
			if u != nil {
				ui.Text(c, lgRole(u.Role)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Shrink(0)
			}
		})
		if u == nil {
			return
		}
		who := a.lgAgentModel(u.Agent, u.Model)
		if u.Computer != nil && u.Computer.Label != "" {
			who += " · " + u.Computer.Label
		}
		ui.Text(c, who).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground.Alpha(.86)).SingleLine().Ellipsis("…")
		ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			lgPips(c, p, u.Rank)
			ui.Text(c, lgRank(u.Rank, u.RankName)).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).SingleLine().Ellipsis("…").MinWidth(0).Shrink(1)
		})
		if sl.Area != "" || sl.Why != "" {
			line := sl.Area
			if sl.Why != "" {
				if line != "" {
					line += " — "
				}
				line += sl.Why
			}
			ui.Text(c, line).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
		}
	})
	return b.Clicked()
}

// lgPips is a rank as up to seven small bars, the earned ones solid.
func lgPips(c *ui.Context, p *theme.Palette, rank int) {
	ui.Row(c).Gap(2).Shrink(0).AlignItems(ui.Center).Children(func() {
		for i := 1; i <= 7; i++ {
			col := p.Foreground.Alpha(.12)
			if i <= rank {
				col = p.Foreground.Alpha(.7)
			}
			ui.Box(c).Size(3, 9).Radius(1).Background(col)
		}
	})
}

// lgOpBanner is the operation in progress: its task, its commander,
// Debrief and End, and the last debrief's objectives.
func (a *App) lgOpBanner(c *ui.Context, p *theme.Palette, s *api.LegionSquad, op *api.LegionOp) {
	st := a.lg()
	ui.Column(c.Key("lg-op")).FillWidth().Gap(8).Padding(10, 12).Radius(9).Border(1, p.Foreground.Alpha(.18)).Children(func() {
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(6, 6).Radius(3).Shrink(0).Background(p.Foreground.Alpha(.7))
			ui.Text(c, i18n.T("legion.op.active", "In operation")+" · "+lgSince(op.StartedAt)).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.MutedForeground).Grow(1).MinWidth(0)
		})
		ui.Text(c, op.Task).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(3).Ellipsis("…")
		if d := st.debrief; d != nil && d.Op.ID == op.ID && len(d.Runs) > 0 {
			ui.Column(c.Key("lg-runs")).FillWidth().Gap(3).Children(func() {
				for i, r := range d.Runs {
					mark := "✓"
					fg := p.MutedForeground
					if !r.OK {
						mark, fg = "✗", p.Destructive
					}
					if r.Goal != "" {
						ui.Text(c.Key("run-"+strconv.Itoa(i)), mark+" "+r.Goal).FontSize(12).LineHeight(1.5).TextColor(fg).SingleLine().Ellipsis("…")
					} else {
						ui.Text(c.Key("run-"+strconv.Itoa(i)), mark+" "+r.Cmd).Font(theme.FontMono).FontSize(11.5).LineHeight(1.5).TextColor(fg).SingleLine().Ellipsis("…")
					}
				}
			})
		}
		ui.Row(c.Key("lg-op-btns")).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
			if g4Btn(c.Key("lg-op-open"), p, g4B{v: g4Outline, sm: true, icon: lgIOpen, iconSize: 12, label: i18n.T("legion.op.open", "Open commander")}).Clicked() {
				a.lgOpenLead(op.Lead)
			}
			ui.Spacer(c).Grow(1)
			if g4Btn(c.Key("lg-op-end"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("legion.op.end", "End"), spin: st.busy == "end", disabled: st.busy != ""}).Clicked() {
				a.lgRunDebrief(op.ID, false, true)
			}
			signoff := len(s.Objectives) == 0
			label := i18n.T("legion.op.debrief", "Debrief")
			if signoff {
				label = i18n.T("legion.op.signoff", "Sign off")
			}
			if g4Btn(c.Key("lg-op-debrief"), p, g4B{v: g4Primary, sm: true, label: label, spin: st.busy == "debrief", disabled: st.busy != ""}).Clicked() {
				a.lgRunDebrief(op.ID, signoff, false)
			}
		})
	})
}

func (a *App) lgRunDebrief(opID string, signoff, end bool) {
	st := a.lg()
	name := "debrief"
	if end {
		name = "end"
	}
	var out *api.LegionDebriefed
	a.lgDo(name, func(ctx context.Context, cl *api.Client) (err error) {
		out, err = cl.LegionDebrief(ctx, opID, signoff, end)
		return err
	}, func(err error) {
		if err != nil || out == nil {
			return
		}
		st.debrief = out
		switch out.Op.State {
		case "won":
			a.showToast(i18n.T("legion.op.won", "Operation won"))
		case "lost":
			a.showToast(i18n.T("legion.op.lost", "Operation ended"))
		case "ended":
			a.showToast(i18n.T("legion.op.ended", "Operation stopped"))
		default:
			a.showError(i18n.T("legion.op.failing", "Objectives still failing"))
		}
	})
}

// lgOpenLead opens a commander: an Alma chat, or this computer's herdr
// pane.
func (a *App) lgOpenLead(ref string) {
	a.lgOpenRef(ref) // lg_battle.go
}

func lgLastOp(c *ui.Context, p *theme.Palette, op *api.LegionOp) {
	state := i18n.T("legion.op.wonShort", "Won")
	switch op.State {
	case "lost":
		state = i18n.T("legion.op.lostShort", "Lost")
	case "ended":
		state = i18n.T("legion.op.endedShort", "Ended")
	}
	line := i18n.T("legion.op.last", "Last operation") + " · " + state
	if op.MVP != "" {
		line += " · " + i18n.T("legion.op.mvp", "MVP {{name}}", "name", lgCallsign(op.MVP))
	}
	ui.Column(c.Key("lg-last")).FillWidth().Gap(3).Children(func() {
		ui.Text(c, line).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		ui.Text(c, op.Task).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground.Alpha(.86)).SingleLine().Ellipsis("…")
	})
}

func lgSince(ms int64) string {
	if ms <= 0 {
		return ""
	}
	d := time.Since(time.UnixMilli(ms))
	switch {
	case d < time.Minute:
		return i18n.T("legion.justNow", "just now")
	case d < time.Hour:
		return i18n.T("legion.minutes", "{{n}} min", "n", strconv.Itoa(int(d.Minutes())))
	default:
		return fmt.Sprintf("%dh %dm", int(d.Hours()), int(d.Minutes())%60)
	}
}

// ---- dialogs ----

// lgPerkText is an ability in the user's language. The server keeps the
// English words, which go into the unit's brief; one it doesn't know (an
// older or a newer server's) is shown as sent.
func lgPerkText(id, text string) string {
	if id == "" {
		return text
	}
	return i18n.T("legion.perk.text."+id, text)
}

// lgDeployDialog is Deploy: the task, then a new commander chat briefed
// with the squad.
func (a *App) lgDeployDialog(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	f := &st.deploy
	s := st.squad()
	close := func() { f.open = false }
	send := func() {
		task := strings.TrimSpace(f.task)
		if task == "" || f.busy || s == nil || a.lgClient() == nil {
			return
		}
		f.busy, f.err = true, ""
		host, cl, id, scout := st.host, a.lgClient(), s.ID, f.scoutOnly && lgHasScout(s)
		go func() {
			ctx, cancel := context.WithTimeout(a.ctx, 2*time.Minute)
			defer cancel()
			out, err := cl.LegionDeploy(ctx, id, task, scout)
			a.update(func() {
				f.busy = false
				if err != nil {
					f.err = lgErrText(err)
					return
				}
				close()
				lgKeepDraft(host, id, "")
				f.task, f.kept = "", ""
				a.lgFetchOf(st)
				ref := out.Lead
				if out.ThreadID != "" {
					ref = leadAlmaRef(out.ThreadID)
				}
				a.lgOpenRefOn(host, ref)
			})
		}()
	}
	name, folder := "", ""
	if s != nil {
		name, folder = s.Name, c1ArtShowPath(s.Cwd)
	}
	if s != nil && f.open && !f.busy && f.task != f.kept {
		f.kept = f.task
		lgKeepDraft(st.host, s.ID, f.task)
	}
	// Room for a long task: eight lines from the start, more as it grows,
	// as far as the window goes.
	_, wh := c.Size()
	most := min(24, max(8, int((wh-300)/20)))
	bdDialog(c, p, "lg-deploy-dlg", &f.pres, f.open, close, 640, func() {
		g4DlgHeader(c, p, i18n.T("legion.deployTitle", "Deploy {{name}}", "name", name), folder)
		ui.Column(c).Gap(10).Padding(sgStep6, sgStep16).Children(func() {
			in := g3Textarea(c.Key("lg-task"), p, &f.task, i18n.T("legion.taskPlaceholder", "What is the operation? e.g. Ship offline mode for the iOS app"), most).Lines(8, most)
			if f.pres.entering {
				in.Focus()
			}
			if s != nil {
				parts := []string{}
				for _, sl := range s.Slots {
					if sl.Unit != nil {
						parts = append(parts, lgCallsign(sl.Unit.Callsign))
					}
				}
				ui.Text(c, lgFormation(s.Formation)+" · "+strings.Join(parts, ", ")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(2)
				if lgHasScout(s) {
					ui.Row(c.Key("lg-scout-only")).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						label := i18n.T("legion.scoutOnly", "Send only the scout")
						ui.Text(c, label).Grow(1).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
						if sSwitch(c, p, label, f.scoutOnly) {
							f.scoutOnly = !f.scoutOnly
						}
					})
				}
			}
			if f.err != "" {
				g4Xs(c, f.err, p.Destructive)
			}
		})
		g4DlgFooter(c, func() {
			ui.Box(c).Grow(1)
			if g4Btn(c.Key("lg-dep-cancel"), p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				close()
			}
			if g4Btn(c.Key("lg-dep-go"), p, g4B{v: g4Primary, icon: lgIPlay, iconSize: 10, label: i18n.T("legion.deploy", "Deploy"), spin: f.busy, disabled: strings.TrimSpace(f.task) == "" || f.busy}).Clicked() {
				send()
			}
		})
	})
}

func (a *App) lgDeleteDialog(c *ui.Context, p *theme.Palette) {
	st := a.lg()
	s := st.squad()
	close := func() { st.del = false }
	name := ""
	if s != nil {
		name = s.Name
	}
	bdDialog(c, p, "lg-del-dlg", &st.delPres, st.del, close, 400, func() {
		g4DlgHeader(c, p, i18n.T("legion.deleteTitle", "Delete {{name}}?", "name", name), i18n.T("legion.deleteDesc", "Its units stay on the roster with their record."))
		g4DlgFooter(c, func() {
			ui.Box(c).Grow(1)
			if g4Btn(c.Key("lg-del-cancel"), p, g4B{v: g4Outline, label: i18n.T("common.cancel", "Cancel")}).Clicked() {
				close()
			}
			if g4Btn(c.Key("lg-del-ok"), p, g4B{v: g4Danger, label: i18n.T("common.delete", "Delete"), spin: st.busy == "delete", disabled: st.busy != "" || s == nil}).Clicked() && s != nil {
				id := s.ID
				a.lgDo("delete", func(ctx context.Context, cl *api.Client) error { return cl.LegionDeleteSquad(ctx, id) }, func(err error) {
					if err == nil {
						close()
						st.squads = slices.DeleteFunc(st.squads, func(x api.LegionSquad) bool { return x.ID == id })
						st.squadID = ""
						a.lgPickOf(st)
					}
				})
			}
		})
	})
}

// lgHasScout is whether the squad has a scout to send ahead alone.
func lgHasScout(s *api.LegionSquad) bool {
	for _, sl := range s.Slots {
		if sl.Unit != nil && sl.Unit.Role == "sco" {
			return true
		}
	}
	return false
}

// Use the Legion host's enabled chat models, including on a paired computer.
func (a *App) lgModels() []api.Model {
	if target := a.lgApp(); target != nil {
		return target.models
	}
	return nil
}

// ACP units run as Alma chats. Keep the existing provider:model wire format
// so older clients and units recruited with --agent alma work too.
func (a *App) lgACP(agent, model string) (api.Model, bool) {
	if provider, _, ok := strings.Cut(model, ":"); agent == "alma" && ok {
		for _, m := range a.lgModels() {
			if m.ProviderType == "acp" && m.ProviderID == provider {
				return m, true
			}
		}
	}
	return api.Model{}, false
}

func lgACPName(m api.Model) string {
	name := m.ProviderName
	if name == "" {
		name = m.ProviderID
	}
	return name + " (ACP)"
}

func (a *App) lgAgentModel(agent, model string) string {
	if m, ok := a.lgACP(agent, model); ok {
		return lgACPName(m) + " · " + strings.TrimPrefix(model, m.ProviderID+":")
	}
	if model != "" {
		return lgAgent(agent) + " · " + model
	}
	return lgAgent(agent)
}

// An ACP selection stays on that provider. The empty Alma default would
// silently switch to another provider. Keep a previously saved model visible
// even if it is no longer enabled (Discord: Asty).
func (a *App) lgAlmaModels(cur string) []selOpt {
	provider, acp := a.lgACP("alma", cur)
	var opts []selOpt
	if !acp {
		opts = append(opts, selOpt{"", i18n.T("legion.unit.modelDefault", "The agent's default")})
	}
	have := false
	for _, m := range a.lgModels() {
		if (m.ProviderType == "acp") != acp || (acp && m.ProviderID != provider.ProviderID) {
			continue
		}
		name := m.DisplayName()
		if !acp && m.ProviderName != "" {
			name = m.ProviderName + " · " + name
		}
		opts = append(opts, selOpt{m.Key(), name})
		have = have || m.Key() == cur
	}
	if cur != "" && !have {
		opts = append(opts, selOpt{cur, cur})
	}
	return opts
}
