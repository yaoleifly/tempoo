package app

import (
	"cmp"
	"context"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// "Allow in This Chat" stood until the chat was deleted, with nothing to
// take it back (Discord: humorce): a chat that has one gets "Revoke Tool
// Access" in its menu, and asks again from its next tool.

// A chat's permission mode is the same allowance chosen ahead of time
// (composer_perm.go; X: @LockUrLep): "auto" is that button, "bypass" lets
// everything go.

// cgLoad reads which chats have a standing allowance, their modes, and
// whether key's tools ask at all.
func (a *App) cgLoad(cl *api.Client, key string) {
	if cl == nil {
		return
	}
	gen := a.sb.toolModeGen
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		g, err := cl.ToolGrants(ctx, key)
		if err != nil {
			return // an older server has no such list: no item
		}
		a.update(func() {
			if cl != a.client {
				return
			}
			if gen != a.sb.toolModeGen {
				a.cgLoad(cl, key) // a mode was set meanwhile: this answer may not know it
				return
			}
			a.sb.toolGrants = make(map[string]bool, len(g.ThreadIDs))
			for _, id := range g.ThreadIDs {
				a.sb.toolGrants[id] = true
			}
			a.sb.toolModes, a.sb.toolDefault = g.Modes, g.DefaultMode
			if a.sb.toolAsks == nil {
				a.sb.toolAsks = map[string]bool{}
			}
			a.sb.toolAsks[key] = g.Asks
		})
	}()
}

// cgMode notes a chat's permission mode.
func (a *App) cgMode(id, mode string) {
	s := &a.sb
	s.toolModeGen++
	if s.toolModes == nil {
		s.toolModes = map[string]string{}
	}
	if s.toolGrants == nil {
		s.toolGrants = map[string]bool{}
	}
	if mode == herdr.PermissionModeAuto || mode == herdr.PermissionModeBypass {
		s.toolModes[id], s.toolGrants[id] = mode, true
		return
	}
	s.toolModes[id] = herdr.PermissionModeAsk // over the default, too
	delete(s.toolGrants, id)
}

// cgDefault notes a changed security.defaultToolMode, and asks what became
// of the chats.
func (a *App) cgDefault(cl *api.Client, mode string) {
	a.sb.toolModeGen++
	a.sb.toolDefault = mode
	a.cgLoad(cl, a.current)
}

// cgModeOf is a chat's permission mode: its own, or the default.
func (a *App) cgModeOf(id string) string {
	return cmp.Or(a.sb.toolModes[id], a.sb.toolDefault, herdr.PermissionModeAsk)
}

// cgSetMode sets it: here at once, and back when the server did not take it.
func (a *App) cgSetMode(id, mode string) {
	cl, was := a.client, a.cgModeOf(id)
	if cl == nil || was == mode {
		return
	}
	a.cgMode(id, mode)
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		if err := cl.SetToolMode(ctx, id, mode); err != nil {
			a.update(func() {
				a.cgMode(id, was)
				a.showError(err.Error())
				a.cgLoad(cl, id)
			})
		}
	}()
}

// cgRevoke has a chat ask before its tools again.
func (a *App) cgRevoke(id string) {
	cl := a.client
	if cl == nil {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(a.ctxOrBg(), 15*time.Second)
		defer cancel()
		err := cl.RevokeToolGrants(ctx, id)
		a.update(func() {
			if err != nil {
				a.showError(err.Error())
				return
			}
			a.cgMode(id, herdr.PermissionModeAsk)
			a.showToast(i18n.T("chat.toolPermission.revoked", "This chat asks before using tools again"))
		})
	}()
}
