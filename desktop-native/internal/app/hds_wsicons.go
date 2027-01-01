package app

// Each herdr workspace's own logo (GET /api/herdr/workspace-icons): the
// host's Alma finds it in the folder the workspace's panes are in (an app
// icon, a build icon, a logo, a favicon; electron/herdr/project-icon.ts),
// and rows and cards show it in place of the name's first letter. iOS and
// Android show the same. A card's menu sets an icon of one's own (Change
// icon…), kept by the host's Alma (custom-icons.ts) for every client, and
// Reset icon goes back to the one found.

import (
	"bytes"
	"context"
	"encoding/base64"
	"mime"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// hdsIconHost is what is known of one computer's workspace logos.
type hdsIconHost struct {
	byWs    map[string]string // workspace id → data: URL
	custom  map[string]bool   // the ones someone chose (Reset icon)
	canSet  bool              // the host's Alma keeps chosen icons (it lists `custom`)
	at      time.Time         // last asked
	folders string            // the pane folders last asked about
	busy    bool
	fails   int  // asks in a row that got no answer
	off     bool // the host's Alma doesn't have the route

	looks map[string]hdsWsLook // by workspace id, for the list as of store and seq
	store *herdr.Store
	seq   uint64

	askedOf *herdr.Store // the list whose folders were last looked at
	asked   uint64
}

// hdsWsLook is what stands for a space on a row: its logo, else its letter.
type hdsWsLook struct {
	name, letter string
	img          ui.ImageSource
}

// hdsIconEvery: a logo rarely changes; a new folder is asked about at once.
const hdsIconEvery = 5 * time.Minute

// every is how long the last ask stands: after one that failed (the
// computer's Alma restarting, its tunnel changing route) two seconds, then
// twice as long each time, up to a minute.
func (h *hdsIconHost) every() time.Duration {
	if h.fails == 0 {
		return hdsIconEvery
	}
	return min(time.Second<<min(h.fails, 6), time.Minute)
}

// hdsIconFolders is the host's workspace and pane folders, as one string to compare.
func hdsIconFolders(snap herdr.Snapshot) string {
	seen := map[string]bool{}
	var l []string
	for _, ws := range snap.Workspaces {
		if ws.Folder != "" && !seen[ws.Folder] {
			seen[ws.Folder] = true
			l = append(l, ws.Folder)
		}
	}
	for _, p := range snap.Panes {
		if p.Cwd != "" && !seen[p.Cwd] {
			seen[p.Cwd] = true
			l = append(l, p.Cwd)
		}
	}
	sort.Strings(l)
	return strings.Join(l, "\x00")
}

// hdsPollWsIcons asks the selected computer every few minutes, and at once
// when a workspace or pane opens in a folder not asked about yet. Called each
// frame, for each computer the list shows.
func (a *App) hdsPollWsIcons(sel hdsSel) {
	if sel.Host == nil || sel.Store == nil || !sel.State.Connected || !sel.State.HerdrOnline {
		return
	}
	h := a.hdsIconHostOf(sel.Host.ID)
	if h.busy || h.off {
		return
	}
	fresh := time.Since(h.at) < h.every()
	if fresh && h.asked == sel.State.Seq && h.askedOf == sel.Store {
		return // nothing opened since the folders were last looked at
	}
	h.asked, h.askedOf = sel.State.Seq, sel.Store
	folders := hdsIconFolders(sel.State.Snapshot)
	if folders == "" || fresh && !hdsPRNewFolder(h.folders, folders) {
		return // no list yet (herdr just back): the answer would name no logo
	}
	h.busy, h.at, h.folders = true, time.Now(), folders
	be := sel.Store.Backend
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
		defer cancel()
		r, err := be.Get(ctx, "/api/herdr/workspace-icons")
		a.update(func() {
			h.busy = false
			m, _ := r.JSON.(map[string]any)
			raw, answered := m["icons"].(map[string]any)
			switch {
			case err == nil && hdsNoRoute(r):
				h.off = true // an older Alma
			case err != nil || !r.OK || !answered:
				// What was shown stays. Ask again soon, even if nothing else
				// redraws the window.
				h.fails++
				h.at = time.Now()
				time.AfterFunc(h.every()+100*time.Millisecond, func() { a.onUI(a.redrawAll) })
			default:
				h.fails = 0
				next := map[string]string{}
				for ws, v := range raw {
					if u, ok := v.(string); ok && u != "" {
						next[ws] = u
					}
				}
				custom := map[string]bool{}
				ids, canSet := m["custom"].([]any)
				h.canSet = canSet
				for _, v := range ids {
					if id, ok := v.(string); ok {
						custom[id] = true
					}
				}
				h.byWs, h.custom, h.looks = next, custom, nil
			}
		})
	}()
}

// hdsNoRoute reports whether r is an older Alma's answer to a route it
// doesn't have: a 404, or its web app's page. The tunnel's own 404 (no way
// to that computer just now) and an answer cut off on the way are neither.
func hdsNoRoute(r herdr.Response) bool {
	if r.Status == 404 {
		m, _ := r.JSON.(map[string]any)
		e, _ := m["error"].(map[string]any)
		return e["code"] != "unknown_host"
	}
	return r.OK && r.JSON == nil && bytes.HasPrefix(bytes.TrimSpace(r.Raw), []byte("<"))
}

func (a *App) hdsIconHostOf(id string) *hdsIconHost {
	s := &a.hds
	if s.wsIcons == nil {
		s.wsIcons = map[string]*hdsIconHost{}
	}
	h := s.wsIcons[id]
	if h == nil {
		h = &hdsIconHost{}
		s.wsIcons[id] = h
	}
	return h
}

// hdsWsLookOf is what stands for the space workspace id is in, worked out
// once for each list: every row that draws asks.
func (a *App) hdsWsLookOf(sel hdsSel, id string) hdsWsLook {
	if sel.Host == nil {
		return hdsWsLook{}
	}
	h := a.hdsIconHostOf(sel.Host.ID)
	if h.looks == nil || h.store != sel.Store || h.seq != sel.State.Seq {
		h.looks, h.store, h.seq = map[string]hdsWsLook{}, sel.Store, sel.State.Seq
	}
	l, ok := h.looks[id]
	if !ok {
		if ws := sel.State.Snapshot.SpaceOf(id); ws != nil {
			l = hdsWsLook{name: hdsWsTitle(sel.State.Snapshot, sel.Host, ws), letter: hdsWsLetter(ws.Label), img: a.hdsWsIcon(sel, ws.ID)}
		}
		h.looks[id] = l
	}
	return l
}

// hdsWsMark draws a space at size: its logo as it is, or its letter in fg on
// a quiet tile. op fades each part on its own: a layer for every row would
// cost the list its cheap frames.
func hdsWsMark(c *ui.Context, p *theme.Palette, l hdsWsLook, size float32, op float32) ui.Element {
	return hdsWsMarkOn(c, l, size, op, mgCtlFg(p), p.Foreground)
}

func hdsWsMarkOn(c *ui.Context, l hdsWsLook, size, op float32, fg, tile ui.Color) ui.Element {
	b := ui.Box(c).Size(size, size).Shrink(0).Radius(size * .27).Justify(ui.Center).AlignItems(ui.Center)
	if l.img != nil {
		return b.Children(func() {
			img := ui.Image(c, l.img).Size(size, size).Fit(ui.Contain).Radius(size * .23)
			if op < 1 {
				img.Opacity(op)
			}
		})
	}
	return b.Background(tile.Alpha(0.08 * op)).Children(func() {
		ui.Text(c, l.letter).FontSize(size * .6).FontWeight(600).LineHeight(1).TextColor(fg.Alpha(op)).NoWrap()
	})
}

// A row's mark column: the agent's mark is 11 wide in it, a space's a bit
// more, over its edges, so titles start on one line either way.
const (
	hdsRowMarkX  = 8 // the row's own padding
	hdsRowAgentW = 11
	hdsRowMarkW  = 14
)

// hdsRowSpace is the space a row wears in place of its agent's mark: in a
// list of every space's chats, whose it is says more than what runs it.
func (a *App) hdsRowSpace(sel hdsSel, cv herdr.Conversation, showProject bool) (hdsWsLook, bool) {
	if !showProject || cv.Tab.WorkspaceID == "" {
		return hdsWsLook{}, false
	}
	l := a.hdsWsLookOf(sel, cv.Tab.WorkspaceID)
	return l, l.img != nil || l.letter != ""
}

// on is the title's colour on a retro theme's selection, the zero colour
// elsewhere.
func hdsRowSpaceMark(c *ui.Context, p *theme.Palette, l hdsWsLook, bright bool, op float32, twoLine bool, on ui.Color) {
	if !bright {
		op *= .6 // read
	}
	const over = (hdsRowMarkW - hdsRowAgentW) / 2.0
	top := float32(0)
	if twoLine {
		top = 4.5 - over
	}
	fg, tile := mgCtlFg(p), p.Foreground
	if on != (ui.Color{}) {
		fg, tile = on, on
	}
	hdsWsMarkOn(c, l, hdsRowMarkW, op, fg, tile).Margin(top, -over, 0, -over)
}

// hdsWsIcon is a space's logo, nil for none: its own workspace's, else one
// folded into it (same name, another id).
func (a *App) hdsWsIcon(sel hdsSel, id string) ui.ImageSource {
	if sel.Host == nil || id == "" {
		return nil
	}
	h := a.hds.wsIcons[sel.Host.ID]
	if h == nil || len(h.byWs) == 0 {
		return nil
	}
	u := h.byWs[id]
	if u == "" {
		for _, pn := range sel.State.Snapshot.Panes {
			if w := sel.State.Snapshot.SpaceOf(pn.WorkspaceID); w != nil && w.ID == id && h.byWs[pn.WorkspaceID] != "" {
				u = h.byWs[pn.WorkspaceID]
				break
			}
		}
	}
	if u == "" {
		return nil
	}
	img, _ := pjDataImage(u) // pj_identity.go: decoded once per URL
	return img
}

// hdsWsIconExts are the pictures Change icon… offers: what the host's Alma
// can draw (project-icon.ts squareIcon).
var hdsWsIconExts = []string{"png", "jpg", "jpeg", "webp", "svg", "ico"}

// hdsWsIconMenu says whether a workspace's menu offers its icon (the host's
// Alma keeps them), and whether it has one of its own.
func (a *App) hdsWsIconMenu(sel hdsSel, ws *herdr.Workspace) (offer, custom bool) {
	if ws == nil || sel.Host == nil || sel.Store == nil {
		return false, false
	}
	h := a.hds.wsIcons[sel.Host.ID]
	if h == nil || h.off || !h.canSet {
		return false, false
	}
	return true, h.custom[ws.ID]
}

// hdsPickWsIcon is Change icon…: a picture from disk, sent to the host's
// Alma, which draws it into the card's square and keeps it.
func (a *App) hdsPickWsIcon(sel hdsSel, ws herdr.Workspace) {
	if sel.Host == nil || sel.Store == nil {
		return
	}
	win, hostID, be := a.win, sel.Host.ID, sel.Store.Backend
	go func() {
		paths, err := mygo.Dialog.Open(mygo.OpenDialogOptions{Parent: win, Filters: []mygo.FileFilter{
			{Name: "Images", Extensions: hdsWsIconExts},
		}})
		if err != nil || len(paths) == 0 {
			return
		}
		b, err := os.ReadFile(paths[0])
		if err != nil {
			a.hdsFail("herdr.menu.iconFailed", "Couldn't change the icon: {{error}}", err)
			return
		}
		mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(paths[0])))
		if mt == "" {
			mt = "application/octet-stream"
		}
		a.hdsPutWsIcon(be, hostID, ws.ID, "data:"+mt+";base64,"+base64.StdEncoding.EncodeToString(b))
	}()
}

// hdsResetWsIcon is Reset icon: the logo found in the folder again.
func (a *App) hdsResetWsIcon(sel hdsSel, ws herdr.Workspace) {
	if sel.Host == nil || sel.Store == nil {
		return
	}
	be, hostID := sel.Store.Backend, sel.Host.ID
	go a.hdsPutWsIcon(be, hostID, ws.ID, "")
}

// hdsPutWsIcon sends a workspace's icon ("" for none) and shows the answer
// at once; after a reset the next look brings the found logo back.
func (a *App) hdsPutWsIcon(be *herdr.Backend, hostID, wsID, image string) {
	var v any
	if image != "" {
		v = image
	}
	ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
	defer cancel()
	r, err := be.Put(ctx, "/api/herdr/workspace-icons", map[string]any{"workspace": wsID, "image": v})
	if err == nil && !r.OK {
		msg := "The computer answered with HTTP " + strconv.Itoa(r.Status) + "."
		if m, ok := r.JSON.(map[string]any); ok {
			if e, ok := m["error"].(map[string]any); ok {
				if t, ok := e["message"].(string); ok && t != "" {
					msg = t
				}
			}
		}
		err = &herdr.AgentError{Message: msg}
	}
	if err != nil {
		a.hdsFail("herdr.menu.iconFailed", "Couldn't change the icon: {{error}}", err)
		return
	}
	m, _ := r.JSON.(map[string]any)
	icon, _ := m["icon"].(string)
	a.update(func() {
		h := a.hds.wsIcons[hostID]
		if h == nil {
			return
		}
		if h.byWs == nil {
			h.byWs = map[string]string{}
		}
		if h.custom == nil {
			h.custom = map[string]bool{}
		}
		h.looks = nil
		if icon != "" {
			h.byWs[wsID], h.custom[wsID] = icon, true
			return
		}
		delete(h.byWs, wsID)
		delete(h.custom, wsID)
		h.at = time.Time{} // ask again for the one found
	})
}
