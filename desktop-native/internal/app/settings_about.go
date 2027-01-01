package app

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// Settings → About: the version and its update, when updates come
// (upd_schedule_ui.go), Alma for the phone (mobile_app.go), and where to
// get help. The restart dialog an update ends with is here too.

func init() { settingsPages["about"] = (*App).settingsAbout }

const (
	aboutFeedbackURL = tempooIssuesURL
	aboutAuthorURL   = "https://x.com/yetone"
)

// aboutVersion is app.getVersion(), and aboutUpdatesEnabled
// autoUpdateSupported: a development build cannot update itself. The e2e
// test pins both.
var (
	aboutVersion = func() string {
		if v := mygo.App.Version(); v != "" {
			return v
		}
		return "0.0.0"
	}
	aboutUpdatesEnabled = func() bool { return pkgUpdatesEnabled() } // pkgupd_updater.go
)

// aboutUpdate is the main process's AutoUpdateStatusPayload snapshot: it
// outlives the page, as Electron's does, so reopening Settings mid-check
// or mid-download shows where it is. Only the UI goroutine touches it.
type aboutUpdate struct {
	status      string // idle, checking, update-available, update-not-available, downloading, update-downloaded, error, unsupported
	version     string
	detail      string
	checkedAt   time.Time
	transferred int64
	total       int64
	bps         float64
	pending     *pkgUpdate
	// downloading is isDownloading, downloadErr downloadError and
	// restarting isRestarting.
	downloading bool
	downloadErr string
	restarting  bool
	// upd_latest.go: next is a newer update downloading while version
	// stays staged, afterNext the restart waiting for it, restartCheck
	// the restart's look at the feed, nextFailed the last newer version
	// whose download failed.
	next         *pkgUpdate
	afterNext    func()
	restartCheck bool
	nextFailed   string
	// the speed sample.
	sampleAt    time.Time
	sampleBytes int64
}

var aboutUpd aboutUpdate

// aboutPage is the page's own state.
type aboutPage struct {
	checking    bool
	restartOpen bool
	restartPres presence
	supportOpen bool
	sup         supState
	verCopied   int // ux24_version.go
	// ios and android are the Mobile app row's popovers (mobile_app.go).
	ios, android mobileAppPop
}

func (a *App) settingsAbout(c *ui.Context, p *theme.Palette) {
	if a.rc.parent != nil { // Alma on another computer (rc_about.go)
		a.rcAbout(c, p)
		return
	}
	st := pageState[aboutPage](&a.sw, "about")
	T := i18n.T
	u := &aboutUpd
	supported := aboutUpdatesEnabled()
	if !supported {
		u.status, u.detail = "unsupported", ""
	} else if u.status == "" || u.status == "unsupported" {
		u.status, u.detail = "idle", ""
	}

	sgStack(c.Key("about-page"), func() {
		// This Tempoo: its version, its update, and when updates come
		// (upd_schedule.go).
		sGroup(c.Key("about"), p, "", func() {
			aboutVersionRow(c, p, aboutVersion(), func() { a.ux24CopyVersion(c, p, st) }) // ux24_version.go
			a.aboutUpdateRow(c, p, st, u, supported)
			if supported {
				a.aboutScheduleRows(c, p)
			}
		})
		if supported {
			a.aboutAdvanced(c, p)
		}
		// Monk Universe ecosystem links (omit official Alma mobile promo, support chat, and Discord).
		a.monkAboutEcosystemCard(c, p)
		sGroup(c.Key("help"), p, T("settings.about.help", "Help"), func() {
			sRow(c.Key("feedback"), p, T("settings.about.feedbackTitle", "Feedback"), "", func() {
				if sButton(c.Key("feedback-open"), p, btnOutline, T("settings.about.feedback", "Send feedback"), false).Clicked() {
					openExternal(aboutFeedbackURL)
				}
			})
		})
		ui.Box(c.Key("author")).Padding(0, sgRule+sgCardPadX).Children(func() {
			aboutAuthorLine(c, p, tempooAboutDescription())
		})
	})
	a.supportDialog(c, p, &st.supportOpen, &st.sup)
	a.aboutRestartDialog(c, p, st, u)
}

// aboutDesc is a line of small grey text.
func aboutDesc(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
}

// aboutAuthorLine is the page's last line, whose <author> links to them.
func aboutAuthorLine(c *ui.Context, p *theme.Palette, s string) {
	before, rest, ok := strings.Cut(s, "<author>")
	name, after, _ := strings.Cut(rest, "</author>")
	if !ok {
		aboutDesc(c, p, s)
		return
	}
	ui.RichText(c).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Children(func() {
		if before != "" {
			ui.Text(c, before)
		}
		link := ui.Text(c.Key("author"), name).Underline().Cursor(ui.CursorPointer)
		if link.Hovered() {
			link.TextColor(p.Foreground)
		}
		if link.Clicked() {
			openExternal(aboutAuthorURL)
		}
		if after != "" {
			ui.Text(c, after)
		}
	})
}

// aboutStatusMessage says how the update stands, with its version.
func aboutStatusMessage(u *aboutUpdate) string {
	keys := map[string]string{
		"idle":                 "idle",
		"checking":             "checking",
		"update-available":     "updateAvailable",
		"update-not-available": "upToDate",
		"downloading":          "downloading",
		"update-downloaded":    "downloaded",
		"error":                "error",
		"unsupported":          "unsupported",
	}
	msg := ""
	if k, ok := keys[u.status]; ok {
		msg = i18n.T("settings.about.status."+k, k)
	}
	if u.version != "" {
		msg += " · " + u.version
	}
	return msg
}

// aboutLocaleTime is Date.toLocaleString() in en-US.
func aboutLocaleTime(t time.Time) string {
	return fxSysDateTime(t.Local()) // system locale (fx_sysdates.go)
}

type abBarKey struct{}

// aboutProgress is the download progress: an h-2 bg-secondary track with
// the bar (transition-all 300ms, or the 1.5s indeterminate sweep) over the
// text-xs mono numbers.
func aboutProgress(c *ui.Context, p *theme.Palette, u *aboutUpdate) {
	if !aboutDownloading(u) {
		return
	}
	determinate := u.total > 0
	percent := 0.0
	if determinate && u.transferred > 0 {
		percent = math.Min(100, float64(u.transferred)/float64(u.total)*100)
	}
	ui.Column(c).Gap(sgTextY).Children(func() {
		track := ui.Box(c.Key("about-progress")).Height(6.5).Radius(3.25).Clip().Background(p.Secondary)
		track.Children(func() {
			w := track.Bounds().W
			if determinate {
				bw := fadeValue(track, abBarKey{}, float32(math.Max(0, percent))/100*w, 300*time.Millisecond)
				ui.Box(c).Width(bw).Height(6.5).Background(p.Primary)
			} else {
				// indeterminate: translateX(-100%) → translateX(400%) of a w-1/3
				// bar, swept as it paints (no build a frame).
				t := track.PaintLoop("indeterminate", 1500*time.Millisecond, mpCSSEaseInOut) // mp_tips.go: CSS ease-in-out
				ui.Box(c).Absolute().Left(0).Top(0).WidthPercent(100.0 / 3).Height(6.5).Background(p.Primary).
					PaintTranslate(func(pt *ui.Painter, r ui.Rect) (float32, float32) { return r.W * (-1 + 5*t(pt)), 0 })
			}
		})
		mono := func(s string, op float32, ml float32) {
			ui.Text(c, s).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Opacity(op).Margin(0, 0, 0, ml)
		}
		if !determinate {
			mono(i18n.T("updater.downloading", "Downloading…"), 1, 0)
			return
		}
		// One paragraph, not a row of texts: its runs share a baseline and
		// the spaces between them, where separate texts each took their own
		// line box from the font fallback and the percentage rode higher
		// than the sizes, almost touching them (Discord: tangcuyu, Linux).
		muted := p.MutedForeground
		ui.RichText(c).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(muted).Children(func() {
			ui.Text(c, fmt.Sprintf("%.1f%% ", percent))
			ui.Text(c, fmt.Sprintf("(%s / %s)", aboutBytes(u.transferred), aboutBytes(u.total))).TextColor(muted.Alpha(0.8))
			if sp := aboutSpeed(u.bps); sp != "" {
				ui.Text(c, " · "+sp)
			}
			if eta := aboutEta(u.total-u.transferred, u.bps); eta != "" {
				ui.Text(c, " · ETA "+eta)
			}
		})
	})
}

// aboutBytes, aboutSpeed and aboutEta are formatBytes, formatSpeed and
// formatEta.
func aboutBytes(b int64) string {
	if b <= 0 {
		return "0 B"
	}
	sizes := []string{"B", "KB", "MB", "GB"}
	i := min(int(math.Floor(math.Log(float64(b))/math.Log(1024))), len(sizes)-1)
	return fmt.Sprintf("%.1f %s", float64(b)/math.Pow(1024, float64(i)), sizes[i])
}

func aboutSpeed(bps float64) string {
	switch {
	case bps <= 0:
		return ""
	case bps < 1024:
		return fmt.Sprintf("%.0f B/s", bps)
	case bps < 1024*1024:
		return fmt.Sprintf("%.1f KB/s", bps/1024)
	}
	return fmt.Sprintf("%.1f MB/s", bps/(1024*1024))
}

func aboutEta(remaining int64, bps float64) string {
	if bps <= 0 || remaining < 0 {
		return ""
	}
	s := int(math.Ceil(float64(remaining) / bps))
	switch {
	case s < 1:
		return "<1s"
	case s < 60:
		return fmt.Sprintf("%ds", s)
	}
	m := s / 60
	if m < 60 {
		return fmt.Sprintf("%dm %02ds", m, s%60)
	}
	return fmt.Sprintf("%dh %02dm", m/60, m%60)
}

// aboutButtons is what can be done about the update now.
func (a *App) aboutButtons(c *ui.Context, p *theme.Palette, st *aboutPage, u *aboutUpdate) {
	T := i18n.T
	available := u.status == "update-available"
	downloaded := u.status == "update-downloaded"
	label := T("settings.about.checkNow", "Check now")
	if st.checking {
		label = T("settings.about.checking", "Checking…")
	}
	if sButton(c.Key("check"), p, btnOutline, label, st.checking || u.downloading || u.next != nil).Clicked() {
		a.aboutCheck(st)
	}
	if u.downloadErr != "" && !u.downloading {
		if sButton(c.Key("retry"), p, btnOutline, T("updater.retry", "Retry"), false).Clicked() {
			a.aboutDownload()
		}
	}
	if available && !u.downloading && !downloaded {
		if sButtonIcon(c.Key("download"), p, btnPrimary, siAbDownload, false, T("updater.downloadNow", "Download now"), false).Clicked() {
			a.aboutDownload()
		}
	}
	if u.downloading {
		sButtonIcon(c.Key("downloading"), p, btnPrimary, siAbLoader2, true, T("updater.downloading", "Downloading…"), true)
	}
	if downloaded {
		label := T("updater.restartNow", "Restart now")
		var icon *ui.SVG
		if u.restarting {
			label, icon = T("updater.restarting", "Restarting…"), siAbLoader2
		}
		if sButtonIcon(c.Key("restart"), p, btnPrimary, icon, u.restarting, label, u.restarting).Clicked() {
			st.restartOpen = true
		}
	}
}

// aboutCheck is handleCheckUpdates: the main process's check, which
// reports checking, then what it found.
func (a *App) aboutCheck(st *aboutPage) {
	u := &aboutUpd
	if u.next != nil {
		return // upd_latest.go: a newer one is downloading already
	}
	// A staged update stays staged through the check (upd_latest.go): the
	// Restart button doesn't go away, and something newer downloads over
	// it.
	staged := u.status == "update-downloaded"
	st.checking = true
	if !staged {
		u.status, u.version, u.detail = "checking", "", ""
	}
	auto := a.sw.on("general.autoDownloadUpdates")
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		up, err := pkgCheck(ctx)
		a.update(func() {
			st.checking = false
			u.checkedAt = time.Now()
			if staged && u.status == "update-downloaded" {
				if err == nil && auto {
					a.updSupersede(up, nil)
				}
				return
			}
			switch {
			case errors.Is(err, mygo.ErrUpdatesDisabled):
				u.status, u.detail = "unsupported", d6ErrText(err)
			case err != nil:
				u.status, u.detail = "error", d6ErrText(err)
			case up == nil:
				u.status, u.version, u.pending = "update-not-available", "", nil
			default:
				u.status, u.version, u.pending = "update-available", up.Version, up
				if auto {
					a.aboutDownload()
				}
			}
		})
	}()
}

// aboutDownload is handleDownloadUpdate: Install downloads, verifies and
// stages the update, which runs after Relaunch.
func (a *App) aboutDownload() {
	u := &aboutUpd
	up := u.pending
	if up == nil || u.downloading {
		return
	}
	u.downloading, u.downloadErr = true, ""
	u.status, u.transferred, u.total, u.bps = "downloading", 0, 0, 0
	u.sampleAt, u.sampleBytes = time.Now(), 0
	go func() {
		// The offer can be half an hour old: ask again, so a release that
		// came out since is the one downloaded (after T3Code #37476). A
		// failed check keeps the offer in hand.
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		if fresh, err := pkgCheck(ctx); err == nil && fresh != nil {
			up = fresh
			a.update(func() { u.pending, u.version = fresh, fresh.Version })
		}
		cancel()
		err := up.Install(context.Background(), a.updProgressFn()) // upd_latest.go
		a.update(func() {
			u.downloading = false
			if err != nil {
				u.status, u.detail = "error", d6ErrText(err)
				u.downloadErr = d6ErrText(err)
				if u.downloadErr == "" {
					u.downloadErr = i18n.T("updater.downloadFailed", "Download failed. Please try again.")
				}
				u.restarting = false
				a.a2Downloaded(false) // a2_update.go
				return
			}
			u.status, u.detail = "update-downloaded", ""
			if a.a2Downloaded(true) { // a2_update.go: notify; the dialog only on a shown page
				pageState[aboutPage](&a.sw, "about").restartOpen = true
			}
		})
	}()
}

// aboutRestartDialog is the AlertDialog asking to restart into the
// downloaded update: bg-black/50 overlay fading 150ms, the content (max-w-lg,
// p-6, gap-4) fading and zooming from 95% over 200ms.
func (a *App) aboutRestartDialog(c *ui.Context, p *theme.Palette, st *aboutPage, u *aboutUpdate) {
	aboutRestartConfirm(c, p, "about-restart", &st.restartOpen, &st.restartPres, func() {
		u.restarting = true
		if mygo.App.IsReady() {
			a.updRestartUser() // upd_restore.go + upd_latest.go
		}
	})
}

// aboutRestartConfirm is the Restart to Apply Update? alert: restart runs
// when it is confirmed (this computer's Alma, or a remote one's).
func aboutRestartConfirm(c *ui.Context, p *theme.Palette, key string, openp *bool, pres *presence, restart func()) {
	open := *openp
	if !pres.shown(open) {
		return
	}
	T := i18n.T
	ui.Overlay(c, func() {
		root := ui.Box(c.Key(key)).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		if root.OverlayShortcut(0, ui.KeyEscape) {
			*openp = false
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Background(lightScrim(ui.RGBA(0, 0, 0, 0.5)))
			if pres.entering {
				back.Jump(presenceKey{}, 0)
			}
			target := float32(0)
			if open {
				target = 1
			}
			back.Opacity(back.AnimateWith(presenceKey{}, target, radixDuration, cssEase))
			// Radix AlertDialog ignores outside presses.
			// The panel's own absolute layer paints it above the overlay.
			ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Center().PassThrough().Children(func() {
				ww, _ := c.Size()
				panel := ui.Column(c).Width(min(416, ww)).Gap(sgDialogGap).Padding(sgDialogPad).Radius(sgRadius).Border(sgRule, p.Border).Background(p.Background).
					Shadow(n1DlgShadow(p.Dark))
				pres.progress(panel, open, dialogDuration, cssEaseOut)
				pres.dialogPanel(panel, open)
				panel.Children(func() {
					ui.Column(c).Gap(sgDialogTextY).Children(func() {
						ui.Text(c, T("updater.restartConfirm.title", "Restart to apply update?")).FontSize(swTitleSize).FontWeight(600).
							LineHeight(swTitleLH / swTitleSize).TextColor(p.Foreground)
						ui.Text(c, T("updater.restartConfirm.description", "")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					})
					ui.Row(c).Justify(ui.End).Gap(sgInlineX).Children(func() {
						if sButton(c.Key("later"), p, btnOutline, T("updater.restartConfirm.later", "Later"), false).Clicked() {
							*openp = false
						}
						if sButton(c.Key("restart-now"), p, btnPrimary, T("updater.restartConfirm.restart", "Restart now"), false).Clicked() {
							*openp = false
							restart()
						}
					})
				})
			})
		})
	})
}

// aboutVersionRow is the version, and what copies it.
func aboutVersionRow(c *ui.Context, p *theme.Palette, version string, copy func()) {
	sRow(c.Key("version"), p, i18n.T("settings.about.version", "Version"), "", func() {
		sValue(c, p, version)
		if copy != nil {
			copy()
		}
	})
}

// aboutUpdateRow is the update: how it stands and when that was read, the
// buttons that move it on, and under them the download's progress and
// what the new version brings.
func (a *App) aboutUpdateRow(c *ui.Context, p *theme.Palette, st *aboutPage, u *aboutUpdate, supported bool) {
	T := i18n.T
	desc := u.detail
	if u.downloadErr != "" {
		desc = ""
	} else if desc == "" && !u.checkedAt.IsZero() {
		desc = T("settings.about.lastChecked", "Last checked") + " " + aboutLocaleTime(u.checkedAt)
	}
	spec := sRowSpec{title: aboutStatusMessage(u), desc: desc, alert: u.downloadErr}
	if supported {
		spec.control = func() { a.aboutButtons(c, p, st, u) }
	}
	// A manual check shows what the new version brings, every version
	// since this one (Discord: tangcuyu).
	notes := ""
	if u.pending != nil && u.status != "update-not-available" && u.status != "idle" {
		notes = cvReleaseNotes(u.pending.Notes)
	}
	if aboutDownloading(u) || notes != "" {
		spec.below = func() {
			aboutProgress(c, p, u)
			if notes != "" {
				ui.Scroll(c.Key("about-notes")).MaxHeight(260).Label(T("updater.changelog", "What's new")).Children(func() { cvUpdNotes(c, p, notes) })
			}
		}
	}
	sRowOf(c.Key("update"), p, spec)
}

// aboutDownloading says a download is under way; also a newer update a
// restart waits for (upd_latest.go).
func aboutDownloading(u *aboutUpdate) bool {
	return u.status == "downloading" || (u.downloading && u.status != "update-downloaded") || (u.restarting && u.next != nil)
}
