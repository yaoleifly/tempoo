package app

// A remote chat's About page: the Alma on that computer, its version and
// its updates, checked, downloaded and restarted into from here (jym: the
// Mac driving Alma on Windows could not update it). The requests go
// through the computer's tunnel, a paired device's as a phone's are, so
// that computer installs without asking at its own screen.

import (
	"context"
	"errors"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

type rcAboutPage struct {
	upd         *api.HostUpdate
	loadErr     string
	loading     bool
	busy        string // check, download, install
	msg         string
	msgIsErr    bool
	restarting  bool
	restartFrom string
	restartAt   time.Time
	polling     bool
	asked       time.Time
	restart     bool
	restartP    presence
}

// rcAboutRestartGrace is how long after a remote Restart Now we ignore a poll
// returning the exact pre-restart version with status "update-downloaded" (the
// host waits 1s after answering "installing" before quitting).
var rcAboutRestartGrace = 15 * time.Second

func rcAboutErrText(err error) string {
	if err == nil {
		return ""
	}
	var ae *api.Error
	if errors.As(err, &ae) && ae.Message != "" {
		return ae.Message
	}
	return err.Error()
}

// rcAboutPoll is how often a download under way is read again.
var rcAboutPoll = 1500 * time.Millisecond

func (a *App) rcAbout(c *ui.Context, p *theme.Palette) {
	st := pageState[rcAboutPage](&a.sw, "rc-about")
	T := i18n.T
	if st.upd == nil && !st.loading && (st.asked.IsZero() || time.Since(st.asked) > 10*time.Second) {
		a.rcAboutLoad(st)
	}
	u := st.upd
	sgStack(c.Key("rc-about-page"), func() {
		aboutCard(c.Key("rc-about"), p, func() {
			aboutHeader(c, p, nil, T("settings.about.title", "About"), func() {})
			aboutSection(c, func() {
				ui.Column(c).Gap(sgStackY).Children(func() {
					ui.Column(c).Children(func() {
						aboutMuted(c, p, T("settings.about.version", "Current version"))
						v := "…"
						if u != nil && u.Version != "" {
							v = u.Version
						}
						ui.Text(c, v).FontSize(16.25).FontWeight(600).LineHeight(22.75 / 16.25).TextColor(p.Foreground)
					})
					ui.Column(c).Children(func() {
						aboutMuted(c, p, T("settings.about.statusLabel", "Update status"))
						aboutValue(c, p, rcAboutStatus(st))
						if u != nil && u.Status.Status == "downloading" {
							aboutProgress(c, p, &aboutUpdate{status: "downloading", transferred: u.Status.Transferred, total: u.Status.Total, bps: u.Status.BPS})
						}
					})
					if st.msg != "" {
						ui.Text(c, st.msg).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					}
				})
			})
			ui.Row(c).Padding(0, sgCardPadX).Gap(sgInlineX).AlignItems(ui.Center).Justify(ui.End).Children(func() {
				a.rcAboutButtons(c, p, st)
			})
		})
	})
	aboutRestartConfirm(c, p, "rc-about-restart", &st.restart, &st.restartP, func() { a.rcAboutInstall(st) })
}

// rcAboutStatus is the status line: the updater's state and version, or
// why it could not be read.
func rcAboutStatus(st *rcAboutPage) string {
	if st.upd == nil {
		if st.restarting {
			return i18n.T("updater.restarting", "Restarting…")
		}
		if st.loadErr != "" {
			return st.loadErr
		}
		return i18n.T("settings.about.status.checking", "checking")
	}
	u := &aboutUpdate{status: st.upd.Status.Status, version: st.upd.Status.Version, detail: st.upd.Status.Detail}
	if !st.upd.Supported {
		u.status, u.version = "unsupported", ""
	}
	if u.status == "" {
		u.status = "idle"
	}
	return aboutStatusMessage(u)
}

func (a *App) rcAboutButtons(c *ui.Context, p *theme.Palette, st *rcAboutPage) {
	T := i18n.T
	u := st.upd
	if u == nil || !u.Supported {
		return
	}
	status := u.Status.Status
	switch {
	case status == "update-available" && st.busy == "":
		if sButtonIcon(c.Key("download"), p, btnPrimary, siAbDownload, false, T("updater.downloadNow", "Download Now"), false).Clicked() {
			a.rcAboutDownload(st)
		}
	case status == "downloading" || st.busy == "download":
		sButtonIcon(c.Key("downloading"), p, btnPrimary, siAbLoader2, true, T("updater.downloading", "Downloading..."), true)
	case status == "update-downloaded":
		label, icon := T("updater.restartNow", "Restart Now"), (*ui.SVG)(nil)
		if st.busy == "install" {
			label, icon = T("updater.restarting", "Restarting…"), siAbLoader2
		}
		if sButtonIcon(c.Key("restart"), p, btnPrimary, icon, st.busy == "install", label, st.busy != "").Clicked() {
			st.restart = true
		}
	}
	v := btnPrimary
	if status == "update-available" || status == "update-downloaded" {
		v = btnOutline
	}
	label := T("settings.about.checkUpdates", "Check for updates")
	if st.busy == "check" {
		label = T("settings.about.checking", "Checking…")
	}
	if sButton(c.Key("check"), p, v, label, st.busy != "" || status == "downloading").Clicked() {
		a.rcAboutCheck(st)
	}
}

// rcAboutLoad reads the computer's update state; while a download is
// under way it reads it again until the download ends.
func (a *App) rcAboutLoad(st *rcAboutPage) {
	cl := a.client
	if cl == nil {
		return
	}
	st.loading, st.asked = true, time.Now()
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 15*time.Second)
		u, err := cl.HostUpdate(ctx)
		cancel()
		a.update(func() {
			st.loading = false
			if err != nil {
				st.loadErr = rcAboutErrText(err)
				return
			}
			if st.restarting {
				if st.restartFrom != "" && u.Version == st.restartFrom && u.Status.Status == "update-downloaded" && time.Since(st.restartAt) < rcAboutRestartGrace {
					// The host answered before its 1s quit timer fired; keep
					// waiting so the page doesn't snap back to the old version.
					st.asked = time.Now()
					return
				}
				st.restarting, st.restartFrom = false, ""
				st.msg, st.msgIsErr = "", false
			} else if st.msgIsErr {
				st.msg, st.msgIsErr = "", false
			}
			st.upd, st.loadErr = u, ""
			if (u.Status.Status == "downloading" || st.busy == "download") && !st.polling {
				st.polling = true
				go func() {
					time.Sleep(rcAboutPoll)
					a.update(func() {
						st.polling = false
						if a.sw.win != nil {
							a.rcAboutLoad(st)
						}
					})
				}()
			}
		})
	}()
}

// rcAboutOnReconnect refreshes a remote computer's cached update state when
// its socket reconnects (for example right after a remote Restart Now finishes).
func (a *App) rcAboutOnReconnect() {
	var st *rcAboutPage
	if v, ok := a.sw.pages["rc-about"].(*rcAboutPage); ok {
		st = v
	} else if v, ok := a.sw.kept["rc-about"].(*rcAboutPage); ok {
		st = v
	}
	if st == nil || st.loading || st.busy != "" {
		return
	}
	if st.restarting || a.sw.win != nil || st.upd != nil {
		a.rcAboutLoad(st)
	}
}

func (a *App) rcAboutCheck(st *rcAboutPage) {
	cl := a.client
	if cl == nil {
		return
	}
	st.busy, st.msg, st.msgIsErr = "check", "", false
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 90*time.Second)
		status, msg, err := cl.CheckHostUpdate(ctx)
		cancel()
		a.update(func() {
			st.busy = ""
			if err != nil {
				st.msg, st.msgIsErr = rcAboutErrText(err), true
			} else if status == "error" && msg != "" {
				st.msg, st.msgIsErr = msg, false
			}
			a.rcAboutLoad(st)
		})
	}()
}

func (a *App) rcAboutDownload(st *rcAboutPage) {
	cl := a.client
	if cl == nil {
		return
	}
	st.busy, st.msg, st.msgIsErr = "download", "", false
	a.rcAboutLoad(st)
	go func() {
		// Answers when the download is done; the page follows the status.
		err := cl.DownloadHostUpdate(a.ctx)
		a.update(func() {
			st.busy = ""
			if err != nil {
				st.msg, st.msgIsErr = rcAboutErrText(err), true
			}
			a.rcAboutLoad(st)
		})
	}()
}

func (a *App) rcAboutInstall(st *rcAboutPage) {
	cl := a.client
	if cl == nil {
		return
	}
	prevVer := ""
	if st.upd != nil {
		prevVer = st.upd.Version
	}
	st.busy, st.msg, st.msgIsErr = "install", "", false
	go func() {
		ctx, cancel := context.WithTimeout(a.ctx, 30*time.Second)
		status, err := cl.InstallHostUpdate(ctx)
		cancel()
		a.update(func() {
			st.busy = ""
			switch {
			case err != nil:
				st.msg, st.msgIsErr = rcAboutErrText(err), true
			case status == "installing":
				now := time.Now()
				st.msg = i18n.T("settings.about.remoteRestarting", "Alma on that computer is restarting into the update.")
				st.msgIsErr = false
				st.upd, st.loadErr = nil, ""
				// Don't immediately re-poll on the next frame (the host waits
				// 1s before quitting); rcAboutOnReconnect reloads once it's back.
				st.asked = now
				st.restarting, st.restartFrom, st.restartAt = true, prevVer, now
			case status == "not-ready":
				a.rcAboutLoad(st)
			default:
				st.msg, st.msgIsErr = i18n.T("settings.about.remoteAsked", "Confirm the restart on that computer."), false
			}
		})
	}()
}

// ---- the sidebar's update badge ----

// While the window shows another computer, the sidebar's update badge is
// that computer's Alma: its update, and a click opens its About, where
// Download and Restart Now go to it. It was this computer's updater, one
// the window was not about (Discord: jym).

// rcBadgeRefresh is how often the badge reads the host's update state
// again; rcBadgeRetry, after a read that failed.
var (
	rcBadgeRefresh = 10 * time.Minute
	rcBadgeRetry   = time.Minute
)

// cvBadgeHost is the remote chat the window shows, ready, or nil for this
// computer: the herdr side's picked computer (settingsApp), else the Alma
// side's (rcFront).
func (a *App) cvBadgeHost() *App {
	k := a
	if a.rc.parent == nil {
		if k = a.settingsApp(); k == a {
			k = a.rcFront()
		}
	}
	if k.rc.parent == nil || k.client == nil || !k.rcReady() {
		return nil
	}
	return k
}

// rcUpdateBadge is cvUpdateBadge for the computer a's chat is on.
func (a *App) rcUpdateBadge() (show bool, label string) {
	st := pageState[rcAboutPage](&a.sw, "rc-about")
	if !st.loading && st.busy == "" {
		wait := rcBadgeRefresh
		if st.upd == nil {
			wait = rcBadgeRetry
		}
		if st.asked.IsZero() || time.Since(st.asked) > wait {
			a.rcAboutLoad(st)
		}
	}
	u := st.upd
	if u == nil || !u.Supported {
		return false, ""
	}
	switch u.Status.Status {
	case "update-downloaded":
		return true, i18n.T("updater.badgeRestart", "Restart to update")
	case "update-available":
		return true, i18n.T("updater.badge", "Update")
	}
	return false, ""
}

// cvBadgeClicked opens the updater the badge speaks for.
func (a *App) cvBadgeClicked() {
	if k := a.cvBadgeHost(); k != nil {
		k.rcOpenAbout()
		return
	}
	a.cvOpenUpdater()
}

// rcOpenAbout opens the host's Settings on its About (the menu's About
// asked by name stays this computer's, rcSettingsTab).
func (a *App) rcOpenAbout() {
	a.showSettings("", "")
	a.settingsTab, a.sw.tab = "about", "about"
	if a.sw.win != nil {
		a.sw.win.Invalidate()
	}
}
