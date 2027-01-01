package app

import (
	"errors"
	"fmt"
	"log"
	"math"
	"runtime"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// ActivityRecorderSettings.tsx: the recorder's switch and live status,
// macOS permissions, the capture / OCR / privacy / storage knobs (written
// into settings.activityRecorder and pushed live to the recorder), recent
// sessions, and the Clear-all danger zone with its AlertDialog.

func init() { settingsPages["activity"] = (*App).settingsActivity }

const (
	activityStatusEvery   = 5 * time.Second  // useSWR refreshInterval 5000
	activitySessionsEvery = 10 * time.Second // useSWR refreshInterval 10_000
	activitySessionsLimit = 8
	activityFailedLimit   = 100
)

// siActivityRotateCcw is lucide rotate-ccw: re-analyze one session.
var siActivityRotateCcw = lucideStroke(`<path d="M3 12a9 9 0 1 0 9-9 9.75 9.75 0 0 0-6.74 2.74L3 8"></path><path d="M3 3v5h5"></path>`, "2")

type activityState struct {
	status   *api.ActivityStatus
	statusAt time.Time
	statusIn bool

	perms   *api.ActivityPermissions
	permsIn bool

	sessions   []api.ActivitySession
	sessionsAt time.Time
	sessionsIn bool
	// failed counts the sessions whose analysis failed (up to
	// activityFailedLimit); analyzing holds the ids being re-analyzed, and
	// retrying is a batch retry on its way (alma-releases#620).
	failed    int
	analyzing map[string]bool
	retrying  bool

	toggling  bool
	toggleErr string

	confirm  bool
	clearing bool
	dlg      presence

	nums        map[string]*g3NumDraft
	langs, apps string
	langsFocus  bool
	appsFocus   bool
	rules       string
	rulesFocus  bool
}

// activityDefaults is defaultActivitySettings(), JSON-shaped.
func activityDefaults() map[string]any {
	return map[string]any{
		"enabled":                  false, // opt-in (X: @AnderLu29)
		"snapshotDebounceMs":       float64(8000),
		"heartbeatIntervalMs":      float64(120_000),
		"idleThresholdMs":          float64(30_000),
		"typingPauseMs":            float64(1200),
		"visualCheckIntervalMs":    float64(12_000),
		"histogramChangeThreshold": 0.05,
		"pixelDiffThreshold":       0.02,
		"pixelTolerance":           float64(30),
		"enableOcr":                true,
		"ocrLanguages":             []any{"en-US", "zh-Hans", "zh-Hant", "ja"},
		"enableInputMonitor":       true,
		"sensitiveApps":            activitySensitiveAppsDefault(),
		"maxStorageBytes":          float64(10 * 1024 * 1024 * 1024),
		"captureFormat":            "jpg",
		"jpegQuality":              float64(55),
		"ocrEveryN":                float64(3),
	}
}

// activitySensitiveAppsDefault is the server's DEFAULT_SENSITIVE_APPS
// (electron/services/activityRecorderPolicy.ts): Bitwarden is
// com.bitwarden.desktop, and the Passwords app is never captured either.
func activitySensitiveAppsDefault() []any {
	return []any{
		"com.apple.keychainaccess",
		"com.apple.Passwords",
		"com.1password.1password",
		"com.agilebits.onepassword7",
		"com.bitwarden.desktop",
		"com.lastpass.LastPass",
		"com.dashlane.dashlanephonefinal",
	}
}

// activityCfg is settings.activityRecorder, or nil before it exists.
func (a *App) activityCfg() map[string]any {
	m, _ := a.sw.get("activityRecorder").(map[string]any)
	return m
}

func activityNum(cfg map[string]any, k string, def float64) float64 {
	if v, ok := cfg[k].(float64); ok {
		return v
	}
	if v, ok := cfg[k].(int); ok {
		return float64(v)
	}
	return def
}

func activityBool(cfg map[string]any, k string, def bool) bool {
	if v, ok := cfg[k].(bool); ok {
		return v
	}
	return def
}

func activityList(cfg map[string]any, k string) []string {
	var out []string
	switch l := cfg[k].(type) {
	case []any:
		for _, v := range l {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
	case []string:
		out = append(out, l...)
	}
	return out
}

// activityUpdate is updateActivity: merge into settings and push the
// partial config to the running recorder.
func (a *App) activityUpdate(partial map[string]any) {
	merged := map[string]any{}
	cfg := a.activityCfg()
	if cfg == nil {
		cfg = activityDefaults()
	}
	for k, v := range cfg {
		merged[k] = v
	}
	for k, v := range partial {
		merged[k] = v
	}
	a.sw.set("activityRecorder", merged)
	if client := a.client; client != nil {
		go func() {
			if err := client.ActivityRecorderUpdateConfig(a.ctx, partial); err != nil {
				log.Printf("[ActivityRecorderSettings] updateConfig failed: %v", err)
			}
		}()
	}
}

func (a *App) activityFetchStatus(st *activityState, done func()) {
	if a.client == nil || st.statusIn {
		return
	}
	st.statusIn = true
	client := a.client
	go func() {
		s, err := client.ActivityRecorderStatus(a.ctx)
		a.update(func() {
			st.statusIn = false
			st.statusAt = time.Now()
			if err == nil {
				st.status = s
			}
			if done != nil {
				done()
			}
		})
	}()
}

func (a *App) activityFetchPerms(st *activityState) {
	if a.client == nil || st.permsIn {
		return
	}
	st.permsIn = true
	client := a.client
	go func() {
		pm, err := client.ActivityRecorderPermissions(a.ctx)
		a.update(func() {
			st.permsIn = false
			if err == nil {
				st.perms = pm
			}
		})
	}()
}

func (a *App) activityFetchSessions(st *activityState) {
	if a.client == nil || st.sessionsIn {
		return
	}
	st.sessionsIn = true
	client := a.client
	go func() {
		list, err := client.ActivityRecorderSessions(a.ctx, activitySessionsLimit)
		failed, ferr := client.ActivityRecorderFailedSessions(a.ctx, activityFailedLimit)
		a.update(func() {
			st.sessionsIn = false
			st.sessionsAt = time.Now()
			if err == nil {
				st.sessions = list
			}
			if ferr == nil {
				st.failed = len(failed)
			}
		})
	}()
}

// activityReanalyze runs one session's analysis again and puts the result
// in its row.
func (a *App) activityReanalyze(st *activityState, id string) {
	client := a.client
	if client == nil || st.analyzing[id] {
		return
	}
	if st.analyzing == nil {
		st.analyzing = map[string]bool{}
	}
	st.analyzing[id] = true
	go func() {
		s, err := client.ActivityRecorderAnalyzeSession(a.ctx, id)
		a.update(func() {
			delete(st.analyzing, id)
			if err == nil && s != nil {
				for i := range st.sessions {
					if st.sessions[i].ID == id {
						st.sessions[i] = *s
					}
				}
			}
			a.activityFetchSessions(st)
		})
	}()
}

// activityRetryFailed sends every failed session back to the analyzer.
func (a *App) activityRetryFailed(st *activityState) {
	client := a.client
	if client == nil || st.retrying {
		return
	}
	st.retrying = true
	go func() {
		_, err := client.ActivityRecorderRetryFailed(a.ctx)
		a.update(func() {
			st.retrying = false
			if err == nil {
				st.failed = 0
			}
			a.activityFetchSessions(st)
		})
	}()
}

// activityErrText is `[status] detail` as the renderer's client throws it.
func activityErrText(err error) string {
	var e *api.Error
	if errors.As(err, &e) {
		return fmt.Sprintf("[%d] %s", e.Status, e.Message)
	}
	return err.Error()
}

// activityToggle is handleToggle.
func (a *App) activityToggle(st *activityState, next bool) {
	st.toggling = true
	st.toggleErr = ""
	a.activityUpdate(map[string]any{"enabled": next})
	client := a.client
	if client == nil {
		st.toggling = false
		return
	}
	go func() {
		var err error
		if next {
			err = client.ActivityRecorderStart(a.ctx)
		} else {
			err = client.ActivityRecorderStop(a.ctx)
		}
		var s *api.ActivityStatus
		var pm *api.ActivityPermissions
		if err == nil {
			s, _ = client.ActivityRecorderStatus(a.ctx)
			pm, _ = client.ActivityRecorderPermissions(a.ctx)
		}
		a.update(func() {
			st.toggling = false
			if err != nil {
				st.toggleErr = activityErrText(err)
				return
			}
			if s != nil {
				st.status, st.statusAt = s, time.Now()
			}
			if pm != nil {
				st.perms = pm
			}
		})
	}()
}

// activityClearAll is handleClearAll: delete every session one by one.
func (a *App) activityClearAll(st *activityState) {
	client := a.client
	if client == nil || st.clearing {
		return
	}
	st.clearing = true
	go func() {
		if list, err := client.ActivityRecorderSessions(a.ctx, 10_000); err == nil {
			for _, s := range list {
				_ = client.ActivityRecorderDeleteSession(a.ctx, s.ID) // continue past failures
			}
		}
		s, _ := client.ActivityRecorderStatus(a.ctx)
		sessions, serr := client.ActivityRecorderSessions(a.ctx, activitySessionsLimit)
		a.update(func() {
			if s != nil {
				st.status, st.statusAt = s, time.Now()
			}
			if serr == nil {
				st.sessions = sessions
			}
			st.clearing = false
			st.confirm = false
		})
	}()
}

// ---- formatting ----

func activityBytes(b float64) string {
	switch {
	case b < 1024:
		return g3FormatNum(b) + " B"
	case b < 1024*1024:
		return fmt.Sprintf("%.1f KB", b/1024)
	case b < 1024*1024*1024:
		return fmt.Sprintf("%.1f MB", b/(1024*1024))
	}
	return fmt.Sprintf("%.2f GB", b/(1024*1024*1024))
}

func activityDurationMin(ms float64) string {
	mins := int(math.Round(ms / 60_000))
	if mins < 60 {
		return fmt.Sprintf("%dm", mins)
	}
	return fmt.Sprintf("%dh %dm", mins/60, mins%60)
}

func activityRelative(ts float64, now time.Time) string {
	diff := float64(now.UnixMilli()) - ts
	n := func(d float64) int { return int(math.Round(diff / d)) }
	switch {
	case diff < 60_000:
		return i18n.T("settings.activityRecorder.justNow", "just now")
	case diff < 3600_000:
		return i18n.T("settings.activityRecorder.minutesAgo", "{{n}}m ago", "n", n(60_000))
	case diff < 86400_000:
		return i18n.T("settings.activityRecorder.hoursAgo", "{{n}}h ago", "n", n(3_600_000))
	}
	return i18n.T("settings.activityRecorder.daysAgo", "{{n}}d ago", "n", n(86_400_000))
}

var activityNewline = lazyre.New(`\r?\n`)

func activitySplit(s string, sep *lazyre.Regexp) []any {
	out := []any{}
	for _, part := range sep.Split(s, -1) {
		if t := strings.TrimSpace(part); t != "" {
			out = append(out, t)
		}
	}
	return out
}

var activityComma = lazyre.New(`,`)

// ---- page ----

func (a *App) settingsActivity(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	s := &a.sw
	st := pageState[activityState](s, "activity")
	if st.nums == nil {
		st.nums = map[string]*g3NumDraft{}
	}
	cfg := a.activityCfg()
	if cfg == nil && s.local != nil {
		// useEffect: ensure defaults exist so the UI has something to bind to.
		// Seeded as saved too: opening the page is not an edit to save.
		s.seed("activityRecorder", activityDefaults())
		cfg = a.activityCfg()
		c.After(time.Millisecond)
	}
	enabled := activityBool(cfg, "enabled", false)
	now := c.Now()

	page := ui.Column(c.Key("activity-page")).Gap(sgCardGap) // sgStack, kept as an element for g3Mounted
	if g3Mounted(page) {
		// The SWR hooks revalidate on mount.
		a.activityFetchStatus(st, nil)
		a.activityFetchPerms(st)
		if enabled {
			a.activityFetchSessions(st)
		}
	} else {
		if left := activityStatusEvery - now.Sub(st.statusAt); left <= 0 {
			a.activityFetchStatus(st, nil)
			// A permission is given in System Settings: see it arrive.
			if pm := st.perms; pm != nil && (pm.ScreenRecording != "granted" || !pm.Accessibility) {
				a.activityFetchPerms(st)
			}
		} else {
			c.After(left)
		}
		if enabled {
			if left := activitySessionsEvery - now.Sub(st.sessionsAt); left <= 0 {
				a.activityFetchSessions(st)
			} else {
				c.After(left)
			}
		}
	}

	status := st.status
	count := 0
	if status != nil && status.SessionCount != nil {
		count = *status.SessionCount
	}

	page.Children(func() {
		sGroup(c.Key("main"), p, "", func() { a.activityMain(c, p, st, enabled) })
		if pm := st.perms; pm != nil && pm.Platform == "darwin" {
			sGroup(c.Key("perms"), p, T("settings.activityRecorder.macosPermissions", "macOS permissions"), func() {
				if activityPermRow(c.Key("perm-screen"), p, T("settings.activityRecorder.screenRecording", "Screen Recording"), "", pm.ScreenRecording == "granted") {
					a.activityOpenPerm(st, "screen")
				}
				if activityPermRow(c.Key("perm-ax"), p, T("settings.activityRecorder.accessibilityLabel", "Accessibility"), T("settings.activityRecorder.accessibilityHint", "For noticing typing and clicks."), pm.Accessibility) {
					a.activityOpenPerm(st, "accessibility")
				}
			})
		}
		sGroup(c.Key("capture"), p, T("settings.activityRecorder.captureSection", "Capture"), func() { a.activityCapture(c, p, st, cfg, !enabled) })
		sGroup(c.Key("storage"), p, T("settings.activityRecorder.storageQuotaSection", "Storage"), func() { a.activityStorage(c, p, st, cfg, enabled) })
		sAdvanced(c, p, "activity", nil, func() { a.activityAdvanced(c, p, st, cfg, !enabled) })
		if enabled && len(st.sessions) > 0 {
			note := T("settings.activityRecorder.sessionCount", "{{count}} in all", "count", count)
			sGroupNote(c.Key("sessions"), p, T("settings.activityRecorder.recentSessions", "Recent sessions"), note, func() { a.activitySessions(c, p, st, now) })
		}
	})

	g3AlertDialog(c, p, "activity-clear", &st.dlg, st.confirm, func() { st.confirm = false },
		T("settings.activityRecorder.deleteAllTitle", "Delete all activity data?"),
		T("settings.activityRecorder.deleteAllDesc", "", "count", count),
		func() {
			if g3AlertButton(c.Key("cancel"), p, false, T("common.cancel", "Cancel")).Clicked() {
				st.confirm = false
			}
			if g3AlertButton(c.Key("delete"), p, true, T("settings.activityRecorder.deleteEverything", "Delete everything")).Clicked() {
				// AlertDialogAction closes the dialog as it fires.
				st.confirm = false
				a.activityClearAll(st)
			}
		})
}

func (a *App) activityOpenPerm(st *activityState, which string) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		_ = client.ActivityRecorderOpenPermission(a.ctx, which)
		a.update(func() { a.activityFetchPerms(st) })
	}()
}

// activityRed is text-red-600 dark:text-red-400.
func activityRed(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#c28e8b")
	}
	return ui.Hex("#a46f67")
}

type activityPulseKey struct{}

// activityGhostText is a ghost sm button with an icon and a label; busy
// spins the icon and disables it (mgBtn).
func activityGhostText(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, busy bool) ui.Element {
	if busy {
		icon = siActivityLoader2
	}
	return mgBtn(c, p, btnOpt{V: btnGhost, Sm: true, Icon: icon, Spin: busy, Label: label, Disabled: busy}).Shrink(0)
}

// activityPermRow is a macOS permission: given, or the way to give it. It
// reports a click on its "Open System Settings" button.
func activityPermRow(c *ui.Context, p *theme.Palette, label, hint string, granted bool) (clicked bool) {
	sRow(c, p, label, hint, func() {
		if granted {
			sValue(c, p, i18n.T("settings.activityRecorder.granted", "Allowed"))
			return
		}
		clicked = sButton(c.Key("open"), p, btnOutlineSm, i18n.T("settings.activityRecorder.openSystemSettings", "Open System Settings"), false).Clicked()
	})
	return clicked
}

// activitySessionRow is one recent session: title, meta line and the
// analysis description (line-clamp-2), with its re-analyze button — shown
// on a failed session, while it runs, and on hover. It reports a click on
// that button.
func activitySessionRow(c *ui.Context, p *theme.Palette, s api.ActivitySession, now time.Time, analyzing bool) bool {
	T := i18n.T
	clicked := false
	failed := s.AnalysisStatus == "failed"
	sgRowFree(c, p, func() { activitySessionText(c, p, s, now, failed) }, func() {
		b := ui.ButtonBase(c.Key("reanalyze")).Size(swControlH, swControlH).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).
			Label(T("settings.activityRecorder.reanalyze", "Re-analyze")).Disabled(analyzing)
		if b.Hovered() && !analyzing {
			b.Background(rowHover(p))
		}
		if !failed && !analyzing && !b.Hovered() && !b.Focused() {
			b.Opacity(0.35)
		}
		b.Transition(colorFade(hoverDuration)).Children(func() {
			if analyzing {
				ui.Icon(c, siActivityLoader2).Size(13, 13).TextColor(p.MutedForeground).SpinningOf(b, "spin", 800*time.Millisecond)
			} else {
				ui.Icon(c, siActivityRotateCcw).Size(13, 13).TextColor(p.MutedForeground)
			}
		})
		clicked = b.Clicked() && !analyzing
	})
	return clicked
}

func activitySessionText(c *ui.Context, p *theme.Palette, s api.ActivitySession, now time.Time, failed bool) {
	T := i18n.T
	title := ""
	if s.AnalysisTitle != nil {
		title = *s.AnalysisTitle
	}
	if title == "" {
		title = strings.Join(s.AppNames, ", ")
	}
	if title == "" {
		title = T("settings.activityRecorder.sessionFallback", "Session")
	}
	ui.Text(c, title).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.Foreground).MaxLines(1)
	dur := T("settings.activityRecorder.active", "active")
	if s.DurationMs != nil && *s.DurationMs != 0 {
		dur = activityDurationMin(*s.DurationMs)
	}
	meta := T("settings.activityRecorder.sessionMeta", "{{when}} · {{duration}} · {{snapshots}} snapshots · {{events}} events",
		"when", activityRelative(s.StartedAt, now), "duration", dur, "snapshots", s.SnapshotCount, "events", s.EventCount)
	ui.Text(c, meta).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1).Margin(sgTextY, 0, 0, 0)
	if failed {
		msg := T("settings.activityRecorder.analysisFailed", "Analysis failed")
		if s.AnalysisError != nil && *s.AnalysisError != "" {
			msg += ": " + *s.AnalysisError
		}
		ui.Text(c, msg).FontSize(textXs).LineHeight(lhXs).TextColor(p.Destructive).MaxLines(2).Margin(sgTextY, 0, 0, 0)
	} else if s.AnalysisDescription != nil && *s.AnalysisDescription != "" {
		ui.Text(c, *s.AnalysisDescription).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground.Alpha(0.8)).MaxLines(2).Margin(sgTextY, 0, 0, 0)
	}
}

// activitySensitiveAppsHint says what a sensitive-apps line is matched
// against: the bundle ID on macOS, the foreground process's name on
// Windows and the active window's title on Linux (pollFrontmostWindow).
func activitySensitiveAppsHint(goos string) string {
	switch goos {
	case "darwin":
		return i18n.T("settings.activityRecorder.sensitiveAppsHint", "")
	case "windows":
		return i18n.T("settings.activityRecorder.sensitiveAppsHintWindows", "One process name per line. Captures are suppressed when any of these is frontmost.")
	}
	return i18n.T("settings.activityRecorder.sensitiveAppsHintLinux", "One window title per line. Captures are suppressed when any of these is frontmost.")
}

func activitySensitiveAppsPlaceholder(goos string) string {
	if goos == "darwin" {
		return "com.apple.keychainaccess\ncom.apple.Passwords\ncom.bitwarden.desktop"
	}
	return "KeePassXC\n1Password\nBitwarden"
}

// activityDesc is the recorder's intro; OCR runs on macOS only.
func activityDesc(goos string) string {
	if goos == "darwin" {
		return i18n.T("settings.activityRecorder.desc", "")
	}
	return i18n.T("settings.activityRecorder.descNoOcr", "Takes screenshots and notes the window in front, so Chat can answer “what was I just doing?”. Screenshots stay on this computer; each session’s window titles and URLs go to the Tool model to be summarized into memory.")
}

// activityMain is the recorder's switch and, while it is on, what it is
// doing now.
func (a *App) activityMain(c *ui.Context, p *theme.Palette, st *activityState, enabled bool) {
	T := i18n.T
	status := st.status
	title := T("settings.activityRecorder.title", "Activity recorder")
	spec := sRowSpec{title: title, desc: activityDesc(runtime.GOOS), alert: st.toggleErr, control: func() {
		if st.toggling {
			sp := ui.Box(c.Key("spin"))
			sp.Children(func() {
				ui.Icon(c, siActivityLoader2).Size(14, 14).TextColor(p.MutedForeground).SpinningOf(sp, "spin", 800*time.Millisecond)
			})
		}
		sw := ui.Box(c.Key("enable"))
		if st.toggling {
			sw.Opacity(0.5).PassThrough()
		}
		sw.Children(func() {
			if sSwitch(c, p, title, enabled) && !st.toggling {
				a.activityToggle(st, !enabled)
			}
		})
	}}
	switch {
	case status == nil:
	case status.ScreenLocked:
		spec.badge = func() { mgBadge(c, p, T("settings.activityRecorder.screenLocked", "screen locked"), false) }
	case status.Running:
		spec.badge = func() { activityRecBadge(c, p, T("settings.activityRecorder.recording", "recording")) }
	}
	sRowOf(c.Key("on"), p, spec)
	if !enabled || status == nil {
		return
	}
	sRow(c.Key("now"), p, T("settings.activityRecorder.statCurrentSession", "Current session"), "", func() {
		cur := T("settings.activityRecorder.idle", "idle")
		if status.CurrentSessionID != nil && *status.CurrentSessionID != "" {
			cur = T("settings.activityRecorder.active", "active")
		}
		if status.Frontmost != nil && status.Frontmost.AppName != nil && *status.Frontmost.AppName != "" {
			cur += " · " + *status.Frontmost.AppName
		}
		sValue(c, p, cur)
	})
}

// activityCapture is what a snapshot takes in, and which apps never get
// one. OCR and the input monitor are macOS-only.
func (a *App) activityCapture(c *ui.Context, p *theme.Palette, st *activityState, cfg map[string]any, off bool) {
	T := i18n.T
	if runtime.GOOS == "darwin" {
		if on := activityBool(cfg, "enableOcr", true); sSwitchRow(c.Key("ocr"), p, T("settings.activityRecorder.runOcrLabel", ""), T("settings.activityRecorder.runOcrHint", ""), on, off) {
			a.activityUpdate(map[string]any{"enableOcr": !on})
		}
		if on := activityBool(cfg, "enableInputMonitor", true); sSwitchRow(c.Key("input"), p, T("settings.activityRecorder.inputMonitorLabel", ""), T("settings.activityRecorder.inputMonitorHint", ""), on, off) {
			a.activityUpdate(map[string]any{"enableInputMonitor": !on})
		}
	}
	spec := sRowSpec{title: T("settings.activityRecorder.sensitiveAppsSection", "Apps never captured"), desc: activitySensitiveAppsHint(runtime.GOOS), below: func() {
		if !st.appsFocus {
			st.apps = strings.Join(activityList(cfg, "sensitiveApps"), "\n")
		}
		ta := activityArea(c.Key("apps"), p, &st.apps, activitySensitiveAppsPlaceholder(runtime.GOOS), off)
		// Apps dragged from Finder land here as their bundle IDs.
		if !off {
			if files := ta.DroppedFiles(); len(files) > 0 {
				a.activityAddApps(st, files)
			}
			if ta.FileDragOver() {
				ta.Border(sgRule, p.Ring)
			}
		}
		st.appsFocus = ta.Focused()
		if ta.Changed() {
			a.activityUpdate(map[string]any{"sensitiveApps": activitySplit(st.apps, activityNewline)})
		}
	}}
	if runtime.GOOS == "darwin" { // it reads a .app's bundle ID
		spec.control = func() {
			if sButton(c.Key("apps-add"), p, btnOutlineSm, T("settings.activityRecorder.addApp", "Add app…"), off).Clicked() {
				a.activityPickApps(st)
			}
		}
	}
	sRowOf(c.Key("apps-row"), p, spec)
}

// activityStorage is how much the snapshots take, their cap, and the way
// to be rid of them all.
func (a *App) activityStorage(c *ui.Context, p *theme.Palette, st *activityState, cfg map[string]any, enabled bool) {
	T := i18n.T
	status := st.status
	maxBytes := activityNum(cfg, "maxStorageBytes", 10*1024*1024*1024)
	if enabled {
		sRow(c.Key("used"), p, T("settings.activityRecorder.storageUsedLabel", "Used"), "", func() {
			total := float64(0)
			if status != nil {
				total = status.TotalBytes
			}
			bar := ui.Box(c.Key("bar")).Width(120).Height(4).Radius(2).Background(p.Muted).Clip()
			w := fadeValue(bar, fgKey{}, float32(math.Min(100, total/maxBytes*100)), hoverDuration)
			bar.Children(func() {
				if w > 0 {
					ui.Box(c).Height(4).Radius(2).Background(p.Foreground.Alpha(0.6)).WidthPercent(w)
				}
			})
			ui.Text(c, T("settings.activityRecorder.storageUsedOf", "{{used}} of {{max}}", "used", activityBytes(total), "max", activityBytes(maxBytes))).
				FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).MaxLines(1)
		})
	}
	mb := math.Round(maxBytes / (1024 * 1024))
	if n, ok := sNumberRow(c.Key("max"), p, st.num("maxStorageMB", 1), T("settings.activityRecorder.maxStorageLabel", ""), T("settings.activityRecorder.maxStorageHint", ""), "MB", mb, 100, 200_000, true, !enabled); ok {
		a.activityUpdate(map[string]any{"maxStorageBytes": n * 1024 * 1024})
	}
	sRow(c.Key("clear"), p, T("settings.activityRecorder.clearAllData", "Delete all activity data"), T("settings.activityRecorder.dangerZoneHint", ""), func() {
		disabled := st.clearing || status == nil || (status.SessionCount != nil && *status.SessionCount == 0)
		o := btnOpt{V: btnDanger, Sm: true, Label: T("common.delete", "Delete"), Disabled: disabled}
		if st.clearing {
			o.Icon, o.Spin = siActivityLoader2, true
		}
		if mgBtn(c.Key("clear-all"), p, o).Clicked() && !disabled {
			st.confirm = true
		}
	})
}

// activityAdvanced is how often it captures and how, for the few who
// tune it. The settings keep milliseconds; the page shows seconds.
func (a *App) activityAdvanced(c *ui.Context, p *theme.Palette, st *activityState, cfg map[string]any, off bool) {
	T := i18n.T
	for _, f := range []struct {
		key, label, hint, unit string
		def, lo, hi, scale     float64
	}{
		{"snapshotDebounceMs", T("settings.activityRecorder.snapshotDebounceLabel", ""), "", "s", 8000, 3000, 30_000, 1000},
		{"heartbeatIntervalMs", T("settings.activityRecorder.heartbeatIntervalLabel", ""), T("settings.activityRecorder.heartbeatIntervalHint", ""), "s", 120_000, 60_000, 300_000, 1000},
		{"typingPauseMs", T("settings.activityRecorder.typingPauseLabel", ""), "", "s", 1200, 800, 5_000, 1000},
		{"visualCheckIntervalMs", T("settings.activityRecorder.visualPollLabel", ""), T("settings.activityRecorder.visualPollHint", ""), "s", 12_000, 0, 30_000, 1000},
		{"idleThresholdMs", T("settings.activityRecorder.idleThresholdLabel", ""), T("settings.activityRecorder.idleThresholdHint", ""), "s", 30_000, 10_000, 600_000, 1000},
		{"jpegQuality", T("settings.activityRecorder.jpegQualityLabel", ""), "", "%", 55, 30, 95, 1},
	} {
		v := activityNum(cfg, f.key, f.def) / f.scale
		if n, ok := sNumberRow(c.Key(f.key), p, st.num(f.key, f.scale), f.label, f.hint, f.unit, v, f.lo/f.scale, f.hi/f.scale, f.scale == 1, off); ok {
			a.activityUpdate(map[string]any{f.key: math.Round(n * f.scale)})
		}
	}
	if runtime.GOOS == "darwin" {
		if n, ok := sNumberRow(c.Key("every"), p, st.num("ocrEveryN", 1), T("settings.activityRecorder.ocrEveryNLabel", ""), T("settings.activityRecorder.ocrEveryNHint", ""), "", activityNum(cfg, "ocrEveryN", 3), 1, 20, true, off); ok {
			a.activityUpdate(map[string]any{"ocrEveryN": math.Max(1, math.Round(n))})
		}
		langs := T("settings.activityRecorder.ocrLanguagesLabel", "")
		sRow(c.Key("langs-row"), p, langs, T("settings.activityRecorder.ocrLanguagesHint", ""), func() {
			if !st.langsFocus {
				st.langs = strings.Join(activityList(cfg, "ocrLanguages"), ", ")
			}
			in := g3ShellInput(c.Key("langs"), p, &st.langs, "en-US, zh-Hans, zh-Hant, ja").Label(langs).Width(sTextW).Disabled(off)
			st.langsFocus = in.Focused()
			if in.Changed() {
				a.activityUpdate(map[string]any{"ocrLanguages": activitySplit(st.langs, activityComma)})
			}
		})
		// The user's own redaction rules, on top of the built-in keys /
		// tokens / cards (piiRedactor.ts): one regex per line.
		sRowOf(c.Key("redact"), p, sRowSpec{title: T("settings.activityRecorder.ocrRedactLabel", "Redaction rules"), desc: T("settings.activityRecorder.ocrRedactHint", ""), below: func() {
			if !st.rulesFocus {
				st.rules = strings.Join(activityList(cfg, "ocrRedactRules"), "\n")
			}
			ta := activityArea(c.Key("rules"), p, &st.rules, "1[3-9]\\d{9}\n\\d{17}[\\dXx]", off)
			st.rulesFocus = ta.Focused()
			if ta.Changed() {
				a.activityUpdate(map[string]any{"ocrRedactRules": activitySplit(st.rules, activityNewline)})
			}
		}})
	}
	dir, _ := cfg["outputDir"].(string)
	if dir == "" && st.status != nil {
		dir = st.status.OutputDir
	}
	sRow(c.Key("dir"), p, T("settings.activityRecorder.outputDirectory", "Output directory"), "", func() {
		g3ShellInput(c.Key("dir-in"), p, &dir, "").ReadOnly(true).Width(2 * sTextW)
	})
}

// activitySessions is the latest sessions, under the ones whose analysis
// failed when there are any.
func (a *App) activitySessions(c *ui.Context, p *theme.Palette, st *activityState, now time.Time) {
	T := i18n.T
	if st.failed > 0 || st.retrying {
		n := fmt.Sprint(st.failed)
		if st.failed >= activityFailedLimit {
			n = fmt.Sprintf("%d+", activityFailedLimit-1)
		}
		sRow(c.Key("failed"), p, T("settings.activityRecorder.analysisFailed", "Analysis failed"), "", func() {
			if activityGhostText(c.Key("retry-failed"), p, siActivityRotateCcw,
				T("settings.activityRecorder.retryFailed", "Retry failed ({{count}})", "count", n), st.retrying).Clicked() {
				a.activityRetryFailed(st)
			}
		})
	}
	for _, ss := range st.sessions {
		if activitySessionRow(c.Key(ss.ID), p, ss, now, st.analyzing[ss.ID]) {
			a.activityReanalyze(st, ss.ID)
		}
	}
}

// num is the draft of the number field key, stepping by its setting's
// step shown in units of scale.
func (st *activityState) num(key string, scale float64) *g3NumDraft {
	d := st.nums[key]
	if d == nil {
		d = &g3NumDraft{}
		st.nums[key] = d
	}
	d.step = fa2ActivityStep[key] / scale // fa2_numstep.go
	return d
}

// activityArea is a list of one thing a line, in the code font.
func activityArea(c *ui.Context, p *theme.Palette, v *string, placeholder string, off bool) ui.Element {
	ta := x2TaGrip(c, p, sgAreaH, func() ui.Element {
		return ui.TextAreaBase(c, v).Lines(1, 1000).MinHeight(sgAreaH).Padding(sgAreaPadY, sgInputPadX)
	}) // x2_textarea.go
	g3Field(ta, p, placeholder).Radius(swCardRadius).Font(theme.FontMono).Disabled(off)
	return ta
}

// activityRecBadge is a badge with a dot that breathes while it records.
func activityRecBadge(c *ui.Context, p *theme.Palette, label string) {
	pill := ui.Row(c).Gap(sgChipIconX).AlignItems(ui.Center)
	pill.Children(func() {
		// animate-pulse: opacity 1 → .5 → 1 over 2s, cubic-bezier(.4,0,.6,1).
		loop := pill.PaintLoop(activityPulseKey{}, 2*time.Second, ui.Linear)
		e := ui.CubicBezier(.4, 0, .6, 1)
		ui.Box(c).Size(5, 5).Radius(2.5).Background(activityRed(p)).PaintAlpha(func(pt *ui.Painter) float32 {
			t := loop(pt)
			if t < .5 {
				return 1 - .5*e(t*2)
			}
			return .5 + .5*e((t-.5)*2)
		})
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
	})
}
