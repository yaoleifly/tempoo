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

// AboutSettings.tsx: the support entry (SupportDialog), the About card
// with the version and the updater, Send Feedback and Discord, and the
// restart AlertDialog an update download ends with.

func init() { settingsPages["about"] = (*App).settingsAbout }

const (
	aboutFeedbackURL = "https://github.com/yetone/alma-releases/issues/new"
	aboutDiscordURL  = "https://discord.gg/h5brCvjVDM"
	aboutAuthorURL   = "https://x.com/yetone"
)

// aboutDiscordIcon is the Discord mark the TSX inlines (fill currentColor).
var aboutDiscordIcon = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="24" height="24" viewBox="0 0 24 24" fill="currentColor"><path d="M20.317 4.37a19.791 19.791 0 0 0-4.885-1.515.074.074 0 0 0-.079.037c-.21.375-.444.864-.608 1.25a18.27 18.27 0 0 0-5.487 0 12.64 12.64 0 0 0-.617-1.25.077.077 0 0 0-.079-.037A19.736 19.736 0 0 0 3.677 4.37a.07.07 0 0 0-.032.027C.533 9.046-.32 13.58.099 18.057a.082.082 0 0 0 .031.057 19.9 19.9 0 0 0 5.993 3.03.078.078 0 0 0 .084-.028 14.09 14.09 0 0 0 1.226-1.994.076.076 0 0 0-.041-.106 13.107 13.107 0 0 1-1.872-.892.077.077 0 0 1-.008-.128 10.2 10.2 0 0 0 .372-.292.074.074 0 0 1 .077-.01c3.928 1.793 8.18 1.793 12.062 0a.074.074 0 0 1 .078.01c.12.098.246.198.373.292a.077.077 0 0 1-.006.127 12.299 12.299 0 0 1-1.873.892.077.077 0 0 0-.041.107c.36.698.772 1.362 1.225 1.993a.076.076 0 0 0 .084.028 19.839 19.839 0 0 0 6.002-3.03.077.077 0 0 0 .032-.054c.5-5.177-.838-9.674-3.549-13.66a.061.061 0 0 0-.031-.03zM8.02 15.33c-1.183 0-2.157-1.085-2.157-2.419 0-1.333.956-2.419 2.157-2.419 1.21 0 2.176 1.096 2.157 2.42 0 1.333-.956 2.418-2.157 2.418zm7.975 0c-1.183 0-2.157-1.085-2.157-2.419 0-1.333.955-2.419 2.157-2.419 1.21 0 2.176 1.096 2.157 2.42 0 1.333-.946 2.418-2.157 2.418z"/></svg>`)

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
		u.status, u.detail = "unsupported", T("settings.about.unsupportedHint", "Auto-update is only available on packaged macOS & Windows builds.")
	} else if u.status == "" || u.status == "unsupported" {
		u.status, u.detail = "idle", ""
	}

	sgStack(c.Key("about-page"), func() {
		// Official support: a chat on this computer's own models, so not on
		// one that is only a client.
		if !a.swClientOnly() {
			aboutCard(c.Key("support"), p, func() {
				aboutHeader(c, p, func() {
					ui.Icon(c, siAbShieldCheck).Size(17, 17).Shrink(0).TextColor(ui.Hex("#668e79")) // text-emerald-600
				}, T("support.entryTitle", "Official Support (zero-permission)"), func() {
					aboutDesc(c, p, T("support.entryDescription", ""))
				})
				aboutSection(c, func() {
					if sButton(c.Key("support-open"), p, btnOutline, T("support.entryButton", "Start a support session"), false).AlignSelf(ui.Start).Clicked() {
						st.supportOpen = true
					}
				})
			})
		}
		a.supportDialog(c, p, &st.supportOpen, &st.sup)

		// About.
		aboutCard(c.Key("about"), p, func() {
			aboutHeader(c, p, nil, T("settings.about.title", "About"), func() {
				aboutAuthorLine(c, p, T("settings.about.description", "Alma is a polished desktop orchestrator for AI providers, crafted by <author>yetone</author>."))
			})
			aboutSection(c, func() {
				ui.Column(c).Gap(sgStackY).Children(func() {
					ui.Column(c).Children(func() {
						aboutMuted(c, p, T("settings.about.version", "Current version"))
						ui.Row(c).AlignItems(ui.Center).Gap(sgIconX).Children(func() {
							ui.Text(c, aboutVersion()).FontSize(16.25).FontWeight(600).LineHeight(22.75 / 16.25).TextColor(p.Foreground)
							a.ux24CopyVersion(c, p, st) // ux24_version.go
						})
					})
					ui.Column(c).Children(func() {
						aboutMuted(c, p, T("settings.about.statusLabel", "Update status"))
						aboutValue(c, p, aboutStatusMessage(u))
						aboutProgress(c, p, u)
						if u.downloadErr != "" {
							ui.Text(c, u.downloadErr).FontSize(textSm).LineHeight(lhSm).TextColor(p.Destructive).Margin(sgFieldY, 0, 0, 0)
						}
					})
					// A manual check shows what the new version brings, every
					// version since this one (Discord: tangcuyu).
					if u.pending != nil && u.status != "update-not-available" && u.status != "idle" {
						if notes := cvReleaseNotes(u.pending.Notes); notes != "" {
							ui.Column(c).Children(func() {
								aboutMuted(c, p, T("updater.changelog", "What's New")).Margin(0, 0, sgTextY, 0)
								ui.Scroll(c.Key("about-notes")).MaxHeight(260).Children(func() {
									cvUpdNotes(c, p, notes)
								})
							})
						}
					}
					ui.Column(c).Children(func() {
						aboutMuted(c, p, T("settings.about.lastChecked", "Last checked"))
						last := T("settings.about.never", "Never")
						if !u.checkedAt.IsZero() {
							last = aboutLocaleTime(u.checkedAt)
						}
						aboutValue(c, p, last)
					})
				})
			})
			// CardFooter justify-between.
			ui.Row(c).Padding(0, sgCardPadX).Gap(sgRowGapX).AlignItems(ui.Center).Justify(ui.SpaceBetween).Children(func() {
				ui.Box(c).Shrink(1).MinWidth(0).Children(func() {
					if !supported {
						aboutMuted(c, p, T("settings.about.unsupportedHint", "Auto-update is only available on packaged macOS & Windows builds."))
					}
				})
				ui.Row(c).Gap(sgInlineX).Shrink(0).Children(func() { a.aboutButtons(c, p, st, u, supported) })
			})
		})

		// When updates come and what happens then (upd_schedule.go).
		if supported {
			a.aboutUpdatePrefs(c, p)
		}

		// Send Feedback.
		aboutCard(c.Key("feedback"), p, func() {
			aboutHeader(c, p, func() {
				ui.Icon(c, siAbMessageSquare).Size(16.25, 16.25).Shrink(0).TextColor(p.Foreground)
			}, T("settings.about.feedback", "Send Feedback"), func() {
				aboutDesc(c, p, T("settings.about.feedbackDesc", ""))
			})
			aboutSection(c, func() {
				if sButton(c.Key("feedback-open"), p, btnOutline, T("settings.about.feedback", "Send Feedback"), false).AlignSelf(ui.Stretch).Clicked() {
					openExternal(aboutFeedbackURL)
				}
			})
		})

		// Discord.
		aboutCard(c.Key("discord"), p, func() {
			aboutHeader(c, p, func() {
				ui.Icon(c, aboutDiscordIcon).Size(16.25, 16.25).Shrink(0).TextColor(p.Foreground)
			}, T("settings.about.discord", "Discord Community"), func() {
				aboutDesc(c, p, T("settings.about.discordDesc", ""))
			})
			aboutSection(c, func() {
				if sButton(c.Key("discord-open"), p, btnOutline, T("settings.about.joinDiscord", "Join Discord"), false).AlignSelf(ui.Stretch).Clicked() {
					openExternal(aboutDiscordURL)
				}
			})
		})
	})
	a.aboutRestartDialog(c, p, st, u)
}

// aboutCard is a card padded only above and below: its sections keep
// sgCardPadX off the sides, as the rows of the update settings under it
// do, so the text and buttons line up with their titles and controls.
func aboutCard(c *ui.Context, p *theme.Palette, fn func()) ui.Element {
	return sgCardBox(c, p).Padding(sgPadY(), 0).Gap(sgStackY).Children(fn)
}

// aboutSection is a CardHeader / CardContent / CardFooter: sgCardPadX in
// from the card's sides.
func aboutSection(c *ui.Context, fn func()) ui.Element {
	return ui.Column(c).Padding(0, sgCardPadX).Children(fn)
}

// aboutHeader is CardHeader (gap-1.5) over CardTitle (leading-none
// font-semibold, flex items-center gap-2 with an icon) and its
// CardDescription.
func aboutHeader(c *ui.Context, p *theme.Palette, icon func(), title string, desc func()) {
	aboutSection(c, func() {
		ui.Column(c).Gap(sgDialogTextY).Children(func() {
			ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
				if icon != nil {
					icon()
				}
				ui.Text(c, title).FontSize(13).FontWeight(600).LineHeight(1).TextColor(p.Foreground)
			})
			desc()
		})
	})
}

// aboutDesc is CardDescription: text-sm muted.
func aboutDesc(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
}

func aboutMuted(c *ui.Context, p *theme.Palette, s string) ui.Element { return aboutDesc(c, p, s) }

// aboutValue is p text-base font-medium.
func aboutValue(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(13).FontWeight(500).LineHeight(1.5).TextColor(p.Foreground)
}

// aboutAuthorLine is the Trans description, whose <author> is the
// underlined link to the author (hover:text-foreground).
func aboutAuthorLine(c *ui.Context, p *theme.Palette, s string) {
	before, rest, ok := strings.Cut(s, "<author>")
	name, after, _ := strings.Cut(rest, "</author>")
	if !ok {
		aboutDesc(c, p, s)
		return
	}
	ui.RichText(c).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).Children(func() {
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

// aboutStatusMessage is statusMessage.
func aboutStatusMessage(u *aboutUpdate) string {
	T := i18n.T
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
		msg = T("settings.about.status."+k, k)
	}
	if u.version != "" {
		msg += " • " + u.version
	}
	if u.detail != "" {
		msg += " — " + u.detail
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
	// upd_latest.go: also a newer update a restart waits for.
	active := u.status == "downloading" || (u.downloading && u.status != "update-downloaded") || (u.restarting && u.next != nil)
	if !active {
		return
	}
	determinate := u.total > 0
	percent := 0.0
	if determinate && u.transferred > 0 {
		percent = math.Min(100, float64(u.transferred)/float64(u.total)*100)
	}
	ui.Column(c).Margin(sgFieldY, 0, 0, 0).Gap(sgTextY).Children(func() {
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
			mono(i18n.T("updater.downloading", "Downloading..."), 1, 0)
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

// aboutButtons is the CardFooter's buttons.
func (a *App) aboutButtons(c *ui.Context, p *theme.Palette, st *aboutPage, u *aboutUpdate, supported bool) {
	T := i18n.T
	available := u.status == "update-available"
	downloaded := u.status == "update-downloaded"
	if available && !u.downloading && !downloaded {
		if sButtonIcon(c.Key("download"), p, btnPrimary, siAbDownload, false, T("updater.downloadNow", "Download Now"), false).Clicked() {
			a.aboutDownload()
		}
	}
	if u.downloading {
		sButtonIcon(c.Key("downloading"), p, btnPrimary, siAbLoader2, true, T("updater.downloading", "Downloading..."), true)
	}
	if downloaded {
		label := T("updater.restartNow", "Restart Now")
		var icon *ui.SVG
		if u.restarting {
			label, icon = T("updater.restarting", "Restarting…"), siAbLoader2
		}
		if sButtonIcon(c.Key("restart"), p, btnPrimary, icon, true, label, u.restarting).Clicked() {
			st.restartOpen = true
		}
	}
	if u.downloadErr != "" && !u.downloading {
		if sButton(c.Key("retry"), p, btnOutline, T("updater.retry", "Retry"), false).Clicked() {
			a.aboutDownload()
		}
	}
	v := btnPrimary
	if available || downloaded {
		v = btnOutline
	}
	label := T("settings.about.checkUpdates", "Check for updates")
	if st.checking {
		label = T("settings.about.checking", "Checking…")
	}
	if sButton(c.Key("check"), p, v, label, !supported || st.checking || u.downloading || u.next != nil).Clicked() {
		a.aboutCheck(st)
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
				u.status, u.detail = "unsupported", err.Error()
			case err != nil:
				u.status, u.detail = "error", err.Error()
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
				u.status, u.detail = "error", err.Error()
				u.downloadErr = err.Error()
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
						ui.Text(c, T("updater.restartConfirm.title", "Restart to Apply Update?")).FontSize(swTitleSize).FontWeight(600).
							LineHeight(swTitleLH / swTitleSize).TextColor(p.Foreground)
						ui.Text(c, T("updater.restartConfirm.description", "")).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
					})
					ui.Row(c).Justify(ui.End).Gap(sgInlineX).Children(func() {
						if sButton(c.Key("later"), p, btnOutline, T("updater.restartConfirm.later", "Later"), false).Clicked() {
							*openp = false
						}
						if sButton(c.Key("restart-now"), p, btnPrimary, T("updater.restartConfirm.restart", "Restart Now"), false).Clicked() {
							*openp = false
							restart()
						}
					})
				})
			})
		})
	})
}
