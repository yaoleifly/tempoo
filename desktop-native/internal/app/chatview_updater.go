package app

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/egoist/mygo"
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/sidecar"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// UpdaterDialog.tsx: the Software Update dialog the sidebars' update badge
// opens. The update state is the About page's (aboutUpd), the main
// process's AutoUpdateStatusPayload snapshot both windows read.

// ---- per-window state ----

// cvAppState is what this file set (updater, onboarding, Christmas) keeps
// per App without adding fields to App.
type cvAppState struct {
	updOpen     bool
	updPres     presence
	updFrost    frosted // the scrim's material, reused so a frame boxes no new value
	updChecking bool
	updStarted  bool
	updTimer    *time.Timer
	// upd_schedule.go: when the checks started, the last background
	// check, the schedule last seen, and the automatic restart's state.
	updSince   time.Time
	updLastTry time.Time
	updSched   string
	updArmed   bool
	updAsking  bool
	updWaitWhy string

	onb       cvOnboarding
	xmas      cvChristmas
	space     cvSpaceCount
	started   bool
	mainShown bool
}

var (
	cvAppStatesMu sync.Mutex
	cvAppStates   = map[*App]*cvAppState{}
)

func (a *App) cvApp() *cvAppState {
	cvAppStatesMu.Lock()
	defer cvAppStatesMu.Unlock()
	st := cvAppStates[a]
	if st == nil {
		st = &cvAppState{mainShown: true}
		cvAppStates[a] = st
	}
	return st
}

// ---- localStorage ----

// cvLocal is the renderer's localStorage for the keys this file set reads
// (alma-update-badge-skipped-version, christmas-effect-enabled,
// christmas-music-muted, hasLaunchedBefore): a JSON object of strings in
// the data directory, beside the palette's recent queries.
var cvLocal struct {
	mu     sync.Mutex
	loaded bool
	from   string
	m      map[string]string
}

// cvLocalPath is where cvLocal lives; tests point it into a temp dir.
var cvLocalPath = func() string {
	dir := sidecar.DataDir()
	if dir == "" {
		d, err := os.UserConfigDir()
		if err != nil {
			return ""
		}
		dir = filepath.Join(d, "alma")
	}
	return filepath.Join(dir, "native-local-storage.json")
}

func cvLocalGet(key string) (string, bool) {
	p := cvLocalPath()
	cvLocal.mu.Lock()
	defer cvLocal.mu.Unlock()
	if !cvLocal.loaded || cvLocal.from != p {
		cvLocal.loaded = true
		cvLocal.from = p
		cvLocal.m = map[string]string{}
		if p != "" {
			if b, err := os.ReadFile(p); err == nil {
				_ = json.Unmarshal(b, &cvLocal.m)
			}
		}
	}
	v, ok := cvLocal.m[key]
	return v, ok
}

func cvLocalSet(key, value string) {
	cvLocalGet(key) // loads
	cvLocal.mu.Lock()
	cvLocal.m[key] = value
	cvLocal.mu.Unlock()
	cvLocalChanged()
}

func cvLocalDel(key string) {
	cvLocalGet(key) // loads
	cvLocal.mu.Lock()
	_, ok := cvLocal.m[key]
	delete(cvLocal.m, key)
	cvLocal.mu.Unlock()
	if ok {
		cvLocalChanged()
	}
}

// cvLocalChanged has the file written after a change (local_store.go).
func cvLocalChanged() {
	p := cvLocalPath()
	localFiles.later(p, func() []byte {
		cvLocal.mu.Lock()
		if !cvLocal.loaded || cvLocal.from != p {
			cvLocal.mu.Unlock()
			return nil // the store moved on (a finished test's temp file)
		}
		m := maps.Clone(cvLocal.m)
		cvLocal.mu.Unlock()
		b, err := json.Marshal(m)
		if err != nil {
			return nil
		}
		return b
	})
}

// ---- updateBadgeSkip.ts ----

const cvSkipKey = "alma-update-badge-skipped-version"

// cvSkipUpdateVersion is skipUpdateVersion: the badge comes back only for
// a different version.
func cvSkipUpdateVersion(version string) {
	if version != "" {
		cvLocalSet(cvSkipKey, version)
	}
}

// cvUpdateBadge is isUpdateBadgeVisible with the badge's label: whether
// the sidebar shows its update badge, and its text (updater.badgeRestart
// once downloaded, else updater.badge). The sidebar draws it with
// cvUpdateBadgeButton.
func (a *App) cvUpdateBadge() (show bool, label string) {
	if k := a.cvBadgeHost(); k != nil { // the computer the window shows (rc_about.go)
		return k.rcUpdateBadge()
	}
	u := &aboutUpd
	if u.status != "update-available" && u.status != "update-downloaded" {
		return false, ""
	}
	if skipped, _ := cvLocalGet(cvSkipKey); u.version != "" && u.version == skipped {
		return false, ""
	}
	if u.status == "update-downloaded" {
		return true, i18n.T("updater.badgeRestart", "Restart to update")
	}
	return true, i18n.T("updater.badge", "Update")
}

type cvBadgeKey struct{}

// cvUpdateBadgeButton is the sidebar's Update Badge: flex shrink-0 gap-1.5
// whitespace-nowrap px-2 py-1 rounded-md text-xs bg-primary/15
// hover:bg-primary/25 text-primary (transition-colors 150ms), an
// ArrowUpCircle 12 before the label, titled updater.updateAvailable. It
// opens the dialog, and draws nothing while there is no update.
func (a *App) cvUpdateBadgeButton(c *ui.Context, p *theme.Palette) {
	show, label := a.cvUpdateBadge()
	if !show {
		return
	}
	b := ui.ButtonBase(c.Key("cv-update-badge")).Shrink(0).Padding(3.25, 6.5).Radius(radiusMd).Gap(4.875).AlignItems(ui.Center).
		Label(label).Tooltip(i18n.T("updater.updateAvailable", "Update available"))
	bg := p.Primary.Alpha(0.15)
	if b.Hovered() {
		bg = p.Primary.Alpha(0.25)
	}
	b.Background(bg).Transition(colorFade(hoverDuration))
	if b.Clicked() {
		a.cvBadgeClicked()
	}
	compact := a.sbFootPill(c, label) // a footer too narrow: the icon alone (sx_sidebar.go)
	if compact {
		b.Padding(3.25, 5.6875).Tooltip(label)
	}
	b.Children(func() {
		ui.Icon(c, cvaiCircleArrowUp).Size(12, 12).TextColor(p.Primary) // ArrowUpCircle size={12}
		if !compact {
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.Primary).MaxLines(1)
		}
	})
}

// ---- checks ----

// cvUpdaterAuto is whether this App runs the main process's automatic
// checks (auto-updater.ts: 15s after start, off the launch's busy first
// seconds, then every 30 minutes; Settings → About can make it daily or
// manual, upd_schedule.go). Tests pin the update state instead.
var cvUpdaterAuto = func() bool { return !testing.Testing() }

const (
	cvUpdFirstCheck = 15 * time.Second
	cvUpdInterval   = 30 * time.Minute
)

// cvUpdaterStart starts the automatic checks once: the schedule is looked
// at every updTickEvery (upd_schedule.go updTick).
func (a *App) cvUpdaterStart() {
	st := a.cvApp()
	if st.updStarted || !cvUpdaterAuto() || !aboutUpdatesEnabled() {
		return
	}
	st.updStarted = true
	st.updSince = time.Now()
	if a.updPrefs().schedule != updSchedManual {
		a.c3UpdPrewarmStart() // c3_updater.go: the 60s cache pre-warm
	}
	var tick func()
	tick = func() {
		a.update(func() {
			a.updTick(time.Now())
			st.updTimer = time.AfterFunc(updTickEvery, tick)
		})
	}
	st.updTimer = time.AfterFunc(updTickEvery, tick)
}

// cvUpdaterCheck is the background checkForUpdates: it leaves a download
// alone, and with general.autoDownloadUpdates downloads what it finds. A
// staged update doesn't stop it (upd_latest.go): something newer
// downloads over it. done (on the UI goroutine) says whether the check
// got an answer, or had nothing to ask.
func (a *App) cvUpdaterCheck(done func(answered bool)) {
	st := a.cvApp()
	u := &aboutUpd
	if updChecksPaused(a.updPrefs(), time.Now()) {
		done(false)
		return
	}
	if st.updChecking || u.downloading || u.status == "downloading" || u.status == "checking" || u.next != nil || u.restarting {
		done(true)
		return
	}
	st.updChecking = true
	autoOn := a.updAutoDownloadFn() // upd_latest.go: the settings, or a client-only process's row
	go func() {
		auto := autoOn()
		ctx, cancel := context.WithTimeout(a.ctx, 60*time.Second)
		defer cancel()
		up, err := updFeedCheck(ctx)
		a.update(func() {
			st.updChecking = false
			done(err == nil)
			if updChecksPaused(a.updPrefs(), time.Now()) {
				return
			}
			if u.downloading || u.status == "downloading" {
				return
			}
			if u.status == "update-downloaded" {
				// The staged update stays what is shown until a newer one
				// is staged in its place.
				if err == nil {
					u.checkedAt = time.Now()
					if auto && !u.restarting {
						a.updSupersedeAuto(up) // upd_latest.go
					}
				}
				return
			}
			u.checkedAt = time.Now()
			switch {
			case errors.Is(err, mygo.ErrUpdatesDisabled):
				u.status, u.detail = "unsupported", err.Error()
			case err != nil:
				// A failed background check stays quiet, as the main
				// process's does: the badge just doesn't show.
			case up == nil:
				u.status, u.version, u.pending = "update-not-available", "", nil
			default:
				u.status, u.version, u.pending = "update-available", up.Version, up
				if auto {
					a.a2AutoDownload() // a2_update.go: announced when done
				}
			}
		})
	}()
}

// ---- the dialog ----

// cvOpenUpdater opens the Software Update dialog (setIsUpdaterOpen(true)).
// The update is this computer's, so a remote chat's badge opens its
// parent's dialog (rc_host.go): the remote chat draws no dialog of its own.
func (a *App) cvOpenUpdater() {
	a = a.rcRoot()
	st := a.cvApp()
	st.updOpen = true
	if aboutUpd.status == "downloading" {
		aboutUpd.downloading = true
	}
	if a.win != nil {
		a.win.Invalidate()
	}
}

func (a *App) cvCloseUpdater() { a.rcRoot().cvApp().updOpen = false }

// cvUpdHTML is formatReleaseNotes's tag strip.
var cvUpdHTML = lazyre.New(`<[^>]+>`)

func cvReleaseNotes(notes string) string {
	if notes == "" {
		return ""
	}
	// Only markup outside code spans goes: a tag written as code
	// (`<barChart>`) is the note's text, and stripping it left 「以 、 或」
	// (Discord: tangcuyu).
	parts := strings.Split(notes, "`")
	for i := range parts {
		if i%2 == 0 || i == len(parts)-1 {
			parts[i] = cvUpdHTML.ReplaceAllString(parts[i], "")
		}
	}
	s := strings.Join(parts, "`")
	s = strings.NewReplacer("&nbsp;", " ", "&amp;", "&", "&lt;", "<", "&gt;", ">").Replace(s)
	return strings.TrimSpace(s)
}

// cvUpdBytes is the dialog's formatBytes (not the About page's).
func cvUpdBytes(b int64) string {
	switch {
	case b < 1024:
		return fmt.Sprintf("%d B", b)
	case b < 1024*1024:
		return fmt.Sprintf("%.1f KB", float64(b)/1024)
	}
	return fmt.Sprintf("%.1f MB", float64(b)/(1024*1024))
}

// cvUpdPanelW is max-w-md.
const cvUpdPanelW = 364

type cvUpdBarKey struct{}

// cvUpdButton is the dialog's small text button: mgBtn, as About's are.
func cvUpdButton(c *ui.Context, p *theme.Palette, key string, v btnVariant, icon *ui.SVG, spin bool, label string, disabled bool) ui.Element {
	return mgBtn(c.Key(key), p, btnOpt{V: v, Sm: true, Icon: icon, Spin: spin, Label: label, Disabled: disabled}).Shrink(0)
}

// cvUpdaterDialog draws the dialog while open, and while it plays its exit.
func (a *App) cvUpdaterDialog(c *ui.Context, p *theme.Palette) {
	st := a.cvApp()
	open := st.updOpen
	fa5Err := fa5UpdaterErr(open, &aboutUpd) // fa5_misc.go: before the early return, so it sees every frame
	if !st.updPres.shown(open) {
		return
	}
	u := &aboutUpd
	onClose := func() { st.updOpen = false }
	bg, border, _, _, _ := dataSDlgColors(p)

	newVersion := u.version
	if newVersion == "" && u.pending != nil {
		newVersion = u.pending.Version
	}
	available := u.status == "update-available"
	downloaded := u.status == "update-downloaded"
	downloading := u.status == "downloading" || (u.downloading && !downloaded)
	// upd_latest.go: Restart waits for a newer download, shown as one.
	waitNext := downloaded && u.restarting && u.next != nil
	if waitNext {
		newVersion = u.next.Version
	}
	downloadErr := u.downloadErr
	if downloadErr == "" && u.status == "error" && u.downloading {
		downloadErr = i18n.T("updater.downloadFailed", "Download failed. Please try again.")
	}
	if downloadErr == "" && fa5Err != "" && u.status == "error" { // fa5_misc.go: a check error while open
		downloadErr = fa5Err
	}
	notes := ""
	if u.pending != nil {
		notes = cvReleaseNotes(u.pending.Notes)
	}

	ui.Overlay(c, func() {
		root := ui.Box(c.Key("cv-updater")).Absolute().Left(0).Top(0).Right(0).Bottom(0).Modal()
		v := st.updPres.progress(root, open, dialogDuration, cssEaseOut)
		if open && root.OverlayShortcut(0, ui.KeyEscape) {
			onClose()
		}
		root.Children(func() {
			back := ui.Box(c).Absolute().Left(0).Top(0).Right(0).Bottom(0)
			// bg-black/30 backdrop-blur-[3px] fading in with opacity: the
			// tint and the blur ramp together rather than through a group
			// opacity, which a backdrop material can't sit inside.
			if v > 0 {
				st.updFrost.blur.Radius, st.updFrost.tint = 3*v, ui.RGBA(0, 0, 0, 0.3*v)
				back.Material(&st.updFrost)
			}
			if back.Clicked() && open {
				onClose()
			}
			ui.Column(c).Absolute().Left(0).Top(0).Right(0).Bottom(0).Justify(ui.Center).AlignItems(ui.Center).PassThrough().Children(func() {
				ww, wh := c.Size()
				panel := ui.Column(c).Width(min(cvUpdPanelW, ww-26)).MaxHeight(wh*0.9).Radius(12.125).Border(1, border).Background(bg).Clip().
					TransformOrigin(0.5, 0.5)
				if p.Dark {
					panel.Shadow(n1DlgShadow(p.Dark))
				} else {
					panel.Shadow(n1DlgShadow(p.Dark))
				}
				st.updPres.dialogPanel(panel, open)
				panel.Children(func() {
					// Header: px-5 pt-5 pb-4.
					ui.Column(c).Padding(16.25, 16.25, 13, 16.25).Shrink(0).Children(func() {
						ui.Text(c, i18n.T("updater.title", "Software Update")).FontSize(13).FontWeight(600).LineHeight(19.5 / 13).TextColor(p.Foreground)
						ui.Text(c, i18n.T("updater.description", "A new version is available")).FontSize(textSm).LineHeight(lhSm).
							TextColor(p.MutedForeground).Margin(1.625, 0, 0, 0)
					})
					// Version: px-5 pb-4, gap-3.
					ui.Row(c).Padding(0, 16.25, 13, 16.25).Gap(9.75).AlignItems(ui.Center).Shrink(0).Children(func() {
						cur := aboutVersion()
						if cur == "" {
							cur = "—"
						}
						ui.Text(c, cur).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground)
						ui.Icon(c, cvaiArrowRight).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(0.5))
						nv := newVersion
						if nv == "" {
							nv = "—"
						}
						// font-medium: the mono face has no 500, so Electron draws it at 400.
						ui.Text(c, nv).Font(theme.FontMono).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
					})
					if notes != "" {
						ui.Column(c).Padding(0, 16.25, 13, 16.25).Shrink(1).MinHeight(0).Children(func() {
							ui.Text(c, strings.ToUpper(i18n.T("updater.changelog", "What's New"))).FontSize(textXs).FontWeight(500).LineHeight(lhXs).
								LetterSpacing(0.025*textXs).TextColor(p.MutedForeground).Margin(0, 0, 6.5, 0)
							ui.Scroll(c.Key("cv-upd-notes")).MaxHeight(220).Children(func() {
								cvUpdNotes(c, p, notes)
							})
						})
					}
					if (downloading && !downloaded) || waitNext {
						cvUpdProgress(c, p, u)
					}
					if downloaded && !waitNext {
						fg := ui.Hex("#648c79")
						if p.Dark {
							fg = ui.Hex("#8fbca5")
						}
						cvUpdNotice(c, ui.Hex("#7ba791").Alpha(0.1), fg, cvaiCircleCheck, i18n.T("updater.downloadComplete", "Download complete! Ready to install."))
					}
					if downloadErr != "" {
						cvUpdNotice(c, p.Destructive.Alpha(0.1), p.Destructive, cvaiCircleAlert, downloadErr)
					}
					// Footer: px-5 py-4 gap-2 bg-muted/30 border-t border-border/50.
					ui.Box(c).Height(1).Shrink(0).Background(p.Border.Alpha(0.5))
					ui.Row(c).Padding(13, 16.25).Gap(6.5).Justify(ui.End).AlignItems(ui.Center).Wrap().Shrink(0).Background(p.Muted.Alpha(0.3)).Children(func() {
						if (available || downloaded) && !downloading && !u.restarting && newVersion != "" {
							if cvUpdButton(c, p, "skip", btnGhost, nil, false, i18n.T("updater.skipVersion", "Skip This Version"), false).Clicked() && open {
								cvSkipUpdateVersion(newVersion)
								onClose()
							}
							ui.Box(c).Grow(1)
						}
						later := i18n.T("common.cancel", "Cancel")
						if downloaded {
							later = i18n.T("updater.restartConfirm.later", "Later")
						}
						if cvUpdButton(c, p, "later", btnGhost, nil, false, later, false).Clicked() && open {
							updCallOffRestart() // upd_latest.go: a restart still waiting is off
							onClose()
						}
						if available && !downloading && !downloaded {
							if cvUpdButton(c, p, "download", btnPrimary, cvaiDownload, false, i18n.T("updater.downloadNow", "Download Now"), false).Clicked() && open {
								a.aboutDownload()
							}
						}
						if downloading && !downloaded {
							cvUpdButton(c, p, "downloading", btnPrimary, cvaiLoaderCircle, true, i18n.T("updater.downloading", "Downloading..."), true)
						}
						if downloaded {
							icon, label := cvaiRotateCcw, i18n.T("updater.restartNow", "Restart Now")
							if u.restarting {
								icon, label = cvaiLoaderCircle, i18n.T("updater.restarting", "Restarting…")
							}
							if cvUpdButton(c, p, "restart", btnPrimary, icon, u.restarting, label, u.restarting).Clicked() && open && !u.restarting {
								u.restarting = true
								if mygo.App.IsReady() {
									a.updRestartUser() // upd_restore.go + upd_latest.go
								}
							}
						}
						if downloadErr != "" {
							if cvUpdButton(c, p, "retry", btnOutline, nil, false, i18n.T("updater.retry", "Retry"), false).Clicked() && open {
								u.status = "update-available"
								a.aboutDownload()
							}
						}
					})
				})
			})
		})
	})
}

// cvUpdNotice is the downloaded / error box: mx-5 mb-4 flex gap-2
// rounded-md px-3 py-2.5, a 13 icon and text-sm.
func cvUpdNotice(c *ui.Context, bg, fg ui.Color, icon *ui.SVG, text string) {
	ui.Row(c).Margin(0, 16.25, 13, 16.25).Padding(8.125, 9.75).Gap(6.5).AlignItems(ui.Center).Radius(radiusMd).Background(bg).Shrink(0).Children(func() {
		ui.Icon(c, icon).Size(13, 13).TextColor(fg).Shrink(0)
		ui.Text(c, text).FontSize(textSm).LineHeight(lhSm).TextColor(fg).Shrink(1)
	})
}

// cvUpdProgress is the Download Progress block: the label (with the
// Incremental chip) and the sizes, the h-1.5 bar (determinate once real
// progress flows, else the 1.5s indeterminate sweep) and speed · ETA.
func cvUpdProgress(c *ui.Context, p *theme.Palette, u *aboutUpdate) {
	total := u.total
	hasTotal := total > 0
	determinate := hasTotal && u.transferred > 0
	percent := 0.0
	if determinate {
		percent = math.Min(100, float64(u.transferred)/float64(total)*100)
	}
	ui.Column(c).Padding(0, 16.25, 13, 16.25).Shrink(0).Children(func() {
		ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Margin(0, 0, 6.5, 0).Children(func() {
			ui.Row(c).Gap(4.875).AlignItems(ui.Center).Children(func() {
				ui.Text(c, i18n.T("updater.downloading", "Downloading...")).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				c3UpdIncrementalChip(c, p, u) // c3_updater.go
			})
			sizes := "…"
			if hasTotal {
				sizes = cvUpdBytes(u.transferred) + " / " + cvUpdBytes(total)
			}
			ui.Text(c, sizes).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
		track := ui.Box(c.Key("cv-upd-track")).Height(4.875).Radius(2.4375).Clip().Background(p.Secondary)
		track.Children(func() {
			w := track.Bounds().W
			if determinate {
				x := fadeValue(track, cvUpdBarKey{}, float32(percent)/100*w-w, hoverDuration)
				ui.Box(c).Absolute().Left(0).Top(0).Width(w).Height(4.875).Background(p.Primary).Translate(x, 0)
			} else {
				// A third of the track, swept as it paints (no build a frame).
				t := track.PaintLoop("indeterminate", 1500*time.Millisecond, twEaseInOut)
				ui.Box(c).Absolute().Left(0).Top(0).WidthPercent(100.0 / 3).Height(4.875).Background(p.Primary).
					PaintTranslate(func(pt *ui.Painter, r ui.Rect) (float32, float32) { return r.W * (-1 + 5*t(pt)), 0 })
			}
		})
		sp := aboutSpeed(u.bps)
		eta := ""
		if hasTotal {
			eta = aboutEta(max(0, total-u.transferred), u.bps)
		}
		if sp != "" || eta != "" {
			ui.Row(c).Justify(ui.SpaceBetween).Margin(4.875, 0, 0, 0).Children(func() {
				ui.Text(c, sp).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
				if eta != "" {
					eta = "ETA " + eta
				}
				ui.Text(c, eta).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
			})
		}
	})
}

// cvUpdNotes is the changelog as markdown: the release notes carry
// tables, numbered lists, links and section headings, which a line-by-line
// reading flattened into "| a | b |" runs. Notes that span several
// versions (nupdate's notesSince) show each version under its number in
// mono; a single version's heading is dropped, the dialog names it.
func cvUpdNotes(c *ui.Context, p *theme.Palette, notes string) {
	secs := cvUpdSections(notes)
	o := cvUpdMdOptions(p)
	ui.Column(c).AlignSelf(ui.Stretch).Children(func() {
		for i, s := range secs {
			if s.version != "" && len(secs) > 1 {
				top := float32(9.75)
				if i == 0 {
					top = 0
				}
				ui.Text(c, s.version).Font(theme.FontMono).FontSize(textSm).FontWeight(600).LineHeight(1.625).
					TextColor(p.Foreground).Margin(top, 0, 1.625, 0)
			}
			if s.body != "" {
				markdown.View(c.Key(fmt.Sprintf("upd-md-%d", i)), s.body, o)
			}
		}
	})
}

type cvUpdSection struct{ version, body string }

// cvUpdSections splits notes at their "## <version>" headings; text before
// the first stays a section of its own. A heading inside a code fence is
// the fence's text.
func cvUpdSections(notes string) []cvUpdSection {
	var out []cvUpdSection
	cur := cvUpdSection{}
	var buf []string
	push := func() {
		cur.body = strings.TrimSpace(strings.Join(buf, "\n"))
		if cur.version != "" || cur.body != "" {
			out = append(out, cur)
		}
		buf = buf[:0]
	}
	fence := ""
	for _, line := range strings.Split(strings.ReplaceAll(notes, "\r\n", "\n"), "\n") {
		if fence != "" {
			if mdFenceCloses(line, fence) { // md_fence.go
				fence = ""
			}
		} else if f := mdFenceOpen(line); f != "" {
			fence = f
		} else if v := cvUpdVersionHeading(line); v != "" {
			push()
			cur = cvUpdSection{version: v}
			continue
		}
		buf = append(buf, line)
	}
	push()
	return out
}

// cvUpdMdCache keeps one Options per palette: markdown.View keeps its
// parse in the view's state, keyed on the Options it was given.
var cvUpdMdCache sync.Map // *theme.Palette → *markdown.Options

// cvUpdMdOptions is the support dialog's compact markdown (fa2_support_md.go)
// at the notes' text-foreground/80, with hairline tables as wide as their
// cells, wrapping down to the dialog's width (its longest words beyond).
func cvUpdMdOptions(p *theme.Palette) *markdown.Options {
	if o, ok := cvUpdMdCache.Load(p); ok {
		return o.(*markdown.Options)
	}
	o := &markdown.Options{}
	fa2SupMarkdown(p, o, "")
	th := o.Theme
	fg := p.Foreground.Alpha(0.8)
	th.Text, th.Muted, th.QuoteText, th.Link, th.Strong, th.Code = fg, p.MutedForeground, fg, fg, p.Foreground, fg
	for i := range th.Headings {
		th.Headings[i].Color = p.Foreground
	}
	th.TableBorder = p.Border
	th.TableHeader = p.Foreground.Alpha(0.04)
	th.TableHeaderText = p.Foreground
	th.TableCellPadding = [2]float32{0.6, 0.3}
	th.TableMaxColumn = 14
	th.TableFit = true
	th.TableFontSize = 0.92
	cvUpdMdCache.Store(p, o)
	return o
}

var cvUpdVersionRe = lazyre.New(`^##\s+v?(\d+\.\d+\.\d+\S*)\s*$`)

// cvUpdVersionHeading is the version a "## 0.4.880" line names, else "".
func cvUpdVersionHeading(line string) string {
	if m := cvUpdVersionRe.FindStringSubmatch(strings.TrimSpace(line)); m != nil {
		return m[1]
	}
	return ""
}
