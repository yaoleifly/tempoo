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
	running := status != nil && status.Running
	totalBytes := float64(0)
	if status != nil {
		totalBytes = status.TotalBytes
	}
	maxBytes := activityNum(cfg, "maxStorageBytes", 10*1024*1024*1024)
	pct := math.Min(100, math.Round(totalBytes/maxBytes*100))
	locked := status != nil && status.ScreenLocked
	fg, muted := p.Foreground, p.MutedForeground

	page.Children(func() {
		// Hero: the switch and live status.
		sCard(c, p, func() {
			ui.Row(c).AlignItems(ui.Start).Justify(ui.SpaceBetween).Gap(sgRowGapX).Children(func() {
				ui.Column(c).Grow(1).Basis(0).MinWidth(0).Gap(sgTextY).Children(func() {
					ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
						ui.Icon(c, siActivity17Activity).Size(18, 18).TextColor(fg).Shrink(0)
						ui.Text(c, T("settings.activityRecorder.title", "Activity Recorder")).FontSize(13).FontWeight(600).LineHeight(1.5).TextColor(fg)
						if running {
							activityPill(c, p, true, T("settings.activityRecorder.recording", "recording"))
						}
						if locked {
							activityPill(c, p, false, T("settings.activityRecorder.screenLocked", "screen locked"))
						}
					})
					ui.Text(c, activityDesc(runtime.GOOS)).FontSize(textSm).LineHeight(lhSm).TextColor(muted)
				})
				ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Shrink(0).Children(func() {
					if st.toggling {
						sp := ui.Box(c.Key("spin"))
						sp.Children(func() {
							ui.Icon(c, siActivityLoader2).Size(16, 16).TextColor(muted).SpinningOf(sp, "spin", time.Second)
						})
					}
					sw := ui.Box(c.Key("enable"))
					if st.toggling {
						sw.Opacity(0.5).PassThrough()
					}
					sw.Children(func() {
						if sSwitch(c, p, T("settings.activityRecorder.title", "Activity Recorder"), enabled) && !st.toggling {
							a.activityToggle(st, !enabled)
						}
					})
				})
			})
			if st.toggleErr != "" {
				ui.Text(c, st.toggleErr).FontSize(textXs).LineHeight(lhXs).TextColor(activityRed(p))
			}
			if enabled {
				ui.Row(c).Gap(sgInlineX).Children(func() {
					sessions := 0
					if status != nil && status.SessionCount != nil {
						sessions = *status.SessionCount
					}
					cur := T("settings.activityRecorder.idle", "idle")
					if status != nil && status.CurrentSessionID != nil && *status.CurrentSessionID != "" {
						cur = T("settings.activityRecorder.active", "active")
					}
					front := "—"
					if status != nil && status.Frontmost != nil && status.Frontmost.AppName != nil {
						front = *status.Frontmost.AppName
					}
					activityStat(c, p, siActivityClock, T("settings.activityRecorder.statSessions", "Sessions"), fmt.Sprint(sessions))
					activityStat(c, p, siActivityDatabase, T("settings.activityRecorder.statSnapshots", "Snapshots"), activityBytes(totalBytes))
					activityStat(c, p, siActivityZap, T("settings.activityRecorder.statCurrentSession", "Current session"), cur)
					activityStat(c, p, siActivityFocus, T("settings.activityRecorder.statFrontApp", "Front app"), front)
				})
				ui.Column(c).Gap(sgChipGap).Children(func() {
					ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgInlineX).Children(func() {
						ui.RichText(c).FontSize(textXs).LineHeight(lhXs).TextColor(muted).Children(func() {
							ui.Text(c, T("settings.activityRecorder.storageUsedLabel", "Storage used:")+" ")
							ui.Text(c, activityBytes(totalBytes)).FontWeight(500).TextColor(fg)
							ui.Text(c, " "+T("settings.activityRecorder.storageUsedOf", "of {{max}} ({{pct}}%)", "max", activityBytes(maxBytes), "pct", int(pct)))
						})
						ui.Text(c, T("settings.activityRecorder.autoDeleteHint", "")).FontSize(11).LineHeight(14.6667 / 11).TextColor(muted)
					})
					bar := ui.Box(c.Key("bar")).Height(6.5).Radius(3.25).Background(p.Muted).Clip()
					w := fadeValue(bar, fgKey{}, float32(pct), hoverDuration)
					bar.Children(func() {
						if w > 0 {
							ui.Box(c).Height(6.5).Radius(3.25).Background(ui.Hex("#7089b0")).WidthPercent(w)
						}
					})
				})
			}
		})

		// Permissions (macOS).
		if pm := st.perms; pm != nil && pm.Platform == "darwin" {
			sCard(c, p, func() {
				ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					activityH4(c, fg, siActivity17ShieldCheck, T("settings.activityRecorder.macosPermissions", "macOS Permissions"))
					if activityGhostIcon(c.Key("perm-refresh"), p, siActivityRefreshCw).Clicked() {
						a.activityFetchPerms(st)
					}
				})
				ui.Column(c).Gap(sgFieldY).Children(func() {
					detail := pm.ScreenRecording
					if activityPermRow(c.Key("perm-screen"), p, T("settings.activityRecorder.screenRecording", "Screen Recording"), pm.ScreenRecording == "granted", detail) {
						a.activityOpenPerm(st, "screen")
					}
					detail = T("settings.activityRecorder.notGranted", "not granted")
					if pm.Accessibility {
						detail = T("settings.activityRecorder.granted", "granted")
					}
					if activityPermRow(c.Key("perm-ax"), p, T("settings.activityRecorder.accessibilityLabel", "Accessibility (for global keyboard/mouse)"), pm.Accessibility, detail) {
						a.activityOpenPerm(st, "accessibility")
					}
				})
			})
		}

		// Capture.
		sCard(c, p, func() {
			activityH4(c, fg, siActivity17Zap, T("settings.activityRecorder.captureSection", "Capture"))
			ui.Column(c).Gap(sgStackY).Children(func() {
				type field struct {
					key, label, hint string
					def, lo, hi      float64
				}
				fields := []field{
					{"snapshotDebounceMs", T("settings.activityRecorder.snapshotDebounceLabel", ""), T("settings.activityRecorder.snapshotDebounceHint", ""), 8000, 3000, 30_000},
					{"heartbeatIntervalMs", T("settings.activityRecorder.heartbeatIntervalLabel", ""), T("settings.activityRecorder.heartbeatIntervalHint", ""), 120_000, 60_000, 300_000},
					{"idleThresholdMs", T("settings.activityRecorder.idleThresholdLabel", ""), T("settings.activityRecorder.idleThresholdHint", ""), 30_000, 10_000, 600_000},
					{"typingPauseMs", T("settings.activityRecorder.typingPauseLabel", ""), T("settings.activityRecorder.typingPauseHint", ""), 1200, 800, 5_000},
					{"visualCheckIntervalMs", T("settings.activityRecorder.visualPollLabel", ""), T("settings.activityRecorder.visualPollHint", ""), 12_000, 0, 30_000},
					{"jpegQuality", T("settings.activityRecorder.jpegQualityLabel", ""), T("settings.activityRecorder.jpegQualityHint", ""), 55, 30, 95},
				}
				for i := 0; i < len(fields); i += 2 {
					ui.Row(c).Gap(sgFieldX).AlignItems(ui.Start).Children(func() {
						for _, f := range fields[i : i+2] {
							ui.Column(c.Key(f.key)).Grow(1).Basis(0).MinWidth(0).Children(func() {
								if n, ok := a.activityNumberField(c, p, st, f.key, f.label, f.hint, activityNum(cfg, f.key, f.def), f.lo, f.hi, !enabled); ok {
									a.activityUpdate(map[string]any{f.key: n})
								}
							})
						}
					})
				}
			})
		})

		// OCR + input monitor: the Swift Vision OCR and input monitor are
		// macOS-only, and the redaction rules apply to OCR text, so the
		// card has nothing to set elsewhere (activityRecorderService).
		if runtime.GOOS == "darwin" {
			sCard(c, p, func() {
				activityH4(c, fg, siActivity17FileText, T("settings.activityRecorder.ocrInputSection", "OCR & Input"))
				if v, ok := activitySwitchRow(c.Key("ocr"), p, T("settings.activityRecorder.runOcrLabel", ""), T("settings.activityRecorder.runOcrHint", ""), activityBool(cfg, "enableOcr", true), !enabled); ok {
					a.activityUpdate(map[string]any{"enableOcr": v})
				}
				if v, ok := activitySwitchRow(c.Key("input"), p, T("settings.activityRecorder.inputMonitorLabel", ""), T("settings.activityRecorder.inputMonitorHint", ""), activityBool(cfg, "enableInputMonitor", true), !enabled); ok {
					a.activityUpdate(map[string]any{"enableInputMonitor": v})
				}
				grid := ui.Row(c.Key("ocr-grid")).Gap(sgFieldX).AlignItems(ui.Start)
				col := (grid.LayoutBounds().W - 2*sgFieldX) / 3
				grid.Children(func() {
					ui.Column(c).Grow(1).Basis(0).MinWidth(0).Children(func() {
						activityFieldLabel(c, p, T("settings.activityRecorder.ocrLanguagesLabel", ""))
						langs := strings.Join(activityList(cfg, "ocrLanguages"), ", ")
						if !st.langsFocus {
							st.langs = langs
						}
						in := g3ShellInput(c.Key("langs"), p, &st.langs, "en-US, zh-Hans, zh-Hant, ja").Disabled(!enabled)
						st.langsFocus = in.Focused()
						if in.Changed() {
							a.activityUpdate(map[string]any{"ocrLanguages": activitySplit(st.langs, activityComma)})
						}
					})
					every := ui.Column(c.Key("every")).Shrink(0)
					if col > 0 {
						every.Width(col)
					} else {
						every.Grow(0.5).Basis(0)
					}
					every.Children(func() {
						if n, ok := a.activityNumberField(c, p, st, "ocrEveryN", T("settings.activityRecorder.ocrEveryNLabel", ""), T("settings.activityRecorder.ocrEveryNHint", ""), activityNum(cfg, "ocrEveryN", 3), 1, 20, !enabled); ok {
							a.activityUpdate(map[string]any{"ocrEveryN": math.Max(1, math.Round(n))})
						}
					})
				})
				// The user's own redaction rules, on top of the built-in keys /
				// tokens / cards (piiRedactor.ts): one regex per line.
				ui.Column(c.Key("redact")).Children(func() {
					activityFieldLabel(c, p, T("settings.activityRecorder.ocrRedactLabel", "Redaction rules"))
					rules := strings.Join(activityList(cfg, "ocrRedactRules"), "\n")
					if !st.rulesFocus {
						st.rules = rules
					}
					ta := x2TaGrip(c.Key("rules"), p, sgAreaH, func() ui.Element {
						return ui.TextAreaBase(c, &st.rules).Lines(1, 1000).MinHeight(sgAreaH).Padding(sgAreaPadY, sgInputPadX)
					}) // x2_textarea.go
					g3Field(ta, p, "1[3-9]\\d{9}\n\\d{17}[\\dXx]").Radius(radiusMd).Font(theme.FontMono).Disabled(!enabled)
					st.rulesFocus = ta.Focused()
					if ta.Changed() {
						a.activityUpdate(map[string]any{"ocrRedactRules": activitySplit(st.rules, activityNewline)})
					}
					sDesc(c, p, T("settings.activityRecorder.ocrRedactHint", "One regular expression per line. Matching text is replaced with [REDACTED] before it is saved."), 0).Margin(sgChipGap, 0, 0, 0)
				})
			})
		}

		// Privacy: sensitive apps.
		sCard(c, p, func() {
			activityHead(c, fg, siActivity17ShieldAlert, T("settings.activityRecorder.sensitiveAppsSection", "Sensitive apps (never captured)"), func() {
				sDesc(c, p, activitySensitiveAppsHint(runtime.GOOS), 0)
			})
			apps := strings.Join(activityList(cfg, "sensitiveApps"), "\n")
			if !st.appsFocus {
				st.apps = apps
			}
			ta := x2TaGrip(c.Key("apps"), p, sgAreaH, func() ui.Element {
				return ui.TextAreaBase(c, &st.apps).Lines(1, 1000).MinHeight(sgAreaH).Padding(sgAreaPadY, sgInputPadX)
			}) // x2_textarea.go
			g3Field(ta, p, activitySensitiveAppsPlaceholder(runtime.GOOS)).Radius(radiusMd).
				Font(theme.FontMono).Disabled(!enabled)
			// Apps dragged from Finder land here as their bundle IDs.
			if enabled {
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
			if runtime.GOOS == "darwin" { // it reads a .app's bundle ID
				ui.Row(c.Key("apps-add")).Children(func() {
					if g3SmallIconButton(c, p, false, siPromptsPlus, 13, T("settings.activityRecorder.addApp", "Add App…"), !enabled).Clicked() {
						a.activityPickApps(st)
					}
				})
			}
		})

		// Storage quota.
		sCard(c, p, func() {
			activityH4(c, fg, siActivity17Database, T("settings.activityRecorder.storageQuotaSection", "Storage quota"))
			ui.Row(c).Gap(sgFieldX).AlignItems(ui.Start).Children(func() {
				ui.Column(c.Key("max")).Grow(1).Basis(0).MinWidth(0).Children(func() {
					mb := math.Round(maxBytes / (1024 * 1024))
					if n, ok := a.activityNumberField(c, p, st, "maxStorageMB", T("settings.activityRecorder.maxStorageLabel", ""), T("settings.activityRecorder.maxStorageHint", ""), mb, 100, 200_000, !enabled); ok {
						a.activityUpdate(map[string]any{"maxStorageBytes": n * 1024 * 1024})
					}
				})
				ui.Column(c.Key("dir")).Grow(1).Basis(0).MinWidth(0).Children(func() {
					activityFieldLabel(c, p, T("settings.activityRecorder.outputDirectory", "Output directory"))
					dir, _ := cfg["outputDir"].(string)
					if dir == "" && status != nil {
						dir = status.OutputDir
					}
					g3ShellInput(c.Key("dir-in"), p, &dir, "").ReadOnly(true).Font(theme.FontMono)
				})
			})
			ui.Text(c, T("settings.activityRecorder.tieringHint", "")).FontSize(11).LineHeight(czDenLH()).TextColor(muted.Alpha(0.8))
		})

		// Recent sessions.
		if enabled && len(st.sessions) > 0 {
			sCard(c, p, func() {
				ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Children(func() {
					activityH4(c, fg, siActivity17Clock, T("settings.activityRecorder.recentSessions", "Recent sessions"))
					ui.Row(c).Gap(sgChipGap).AlignItems(ui.Center).Children(func() {
						if st.failed > 0 || st.retrying {
							n := fmt.Sprint(st.failed)
							if st.failed >= activityFailedLimit {
								n = fmt.Sprintf("%d+", activityFailedLimit-1)
							}
							if activityGhostText(c.Key("retry-failed"), p, siActivityRotateCcw,
								T("settings.activityRecorder.retryFailed", "Retry failed ({{count}})", "count", n), st.retrying).Clicked() {
								a.activityRetryFailed(st)
							}
						}
						if activityGhostIcon(c.Key("sess-refresh"), p, siActivityRefreshCw).Clicked() {
							a.activityFetchSessions(st)
						}
					})
				})
				ui.Column(c).Gap(sgFieldY).Children(func() {
					for _, ss := range st.sessions {
						if activitySessionRow(c.Key(ss.ID), p, ss, now, st.analyzing[ss.ID]) {
							a.activityReanalyze(st, ss.ID)
						}
					}
				})
			})
		}

		// Danger zone.
		danger := sCard(c, p, func() {
			activityHead(c, p.Destructive, siActivity17Trash2, T("settings.activityRecorder.dangerZone", "Danger zone"), func() {
				sDesc(c, p, T("settings.activityRecorder.dangerZoneHint", ""), 0)
			})
			disabled := st.clearing || status == nil || (status.SessionCount != nil && *status.SessionCount == 0)
			icon := siActivityTrash2
			if st.clearing {
				icon = siActivityLoader2
			}
			b := mgBtn(c.Key("clear"), p, btnOpt{V: btnDanger, Sm: true, Icon: icon, Spin: st.clearing,
				Label: T("settings.activityRecorder.clearAllData", "Clear all activity data"), Disabled: disabled})
			if b.Clicked() && !disabled {
				st.confirm = true
			}
		})
		danger.Border(sgRule, p.Destructive.Alpha(0.3))

		if running {
			sgInset(c, func() { sDesc(c, p, T("settings.activityRecorder.runningFooter", ""), 0) })
		}
	})

	count := 0
	if status != nil && status.SessionCount != nil {
		count = *status.SessionCount
	}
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

// activityPill is the hero's "recording" (red, with a pulsing dot) or
// "screen locked" (amber, with a lock) rounded-full badge.
func activityPill(c *ui.Context, p *theme.Palette, recording bool, label string) {
	bg, fg := ui.Hex("#b37c77").Alpha(0.1), activityRed(p)
	if !recording {
		bg, fg = ui.Hex("#cba887").Alpha(0.1), ui.Hex("#b28a71")
		if p.Dark {
			fg = ui.Hex("#d3bb93")
		}
	}
	pill := ui.Row(c).Gap(sgChipIconX).AlignItems(ui.Center).Padding(sgChipPadY, sgChipPadX).Radius(999).Background(bg)
	pill.Children(func() {
		if recording {
			// animate-pulse: opacity 1 → .5 → 1 over 2s, cubic-bezier(.4,0,.6,1).
			loop := pill.PaintLoop(activityPulseKey{}, 2*time.Second, ui.Linear)
			e := ui.CubicBezier(.4, 0, .6, 1)
			ui.Box(c).Size(4.875, 4.875).Radius(2.4375).Background(ui.Hex("#b37c77")).PaintAlpha(func(pt *ui.Painter) float32 {
				t := loop(pt)
				if t < .5 {
					return 1 - .5*e(t*2)
				}
				return .5 + .5*e((t-.5)*2)
			})
		} else {
			ui.Icon(c, siActivityLock).Size(11, 11).TextColor(fg)
		}
		ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(fg)
	})
}

// activityStat is Stat: a rounded-md border-border/60 p-2 box, its xs
// muted icon and label over a text-sm font-medium value.
func activityStat(c *ui.Context, p *theme.Palette, icon *ui.SVG, label, value string) {
	ui.Column(c).Grow(1).Basis(0).MinWidth(0).Padding(sgTilePad).Radius(sgNestRadius).Border(sgRule, p.Border.Alpha(0.6)).Gap(sgTextY).Children(func() {
		ui.Row(c).Gap(sgChipIconX).AlignItems(ui.Center).Children(func() {
			ui.Icon(c, icon).Size(14, 14).TextColor(p.MutedForeground).Shrink(0)
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
		ui.Text(c, value).FontSize(textSm).FontWeight(500).LineHeight(lhSm).TextColor(p.Foreground).MaxLines(1)
	})
}

// activityH4 is h4.flex.items-center.gap-2.text-sm.font-semibold with its
// 16px, 1.7-stroke icon.
func activityH4(c *ui.Context, fg ui.Color, icon *ui.SVG, label string) {
	ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Children(func() {
		ui.Icon(c, icon).Size(16, 16).TextColor(fg).Shrink(0)
		ui.Text(c, label).FontSize(textSm).FontWeight(600).LineHeight(lhSm).TextColor(fg)
	})
}

// activityHead is a card's activityH4 over its description (desc),
// sgTextY apart.
func activityHead(c *ui.Context, fg ui.Color, icon *ui.SVG, label string, desc func()) {
	ui.Column(c).Gap(sgTextY).Children(func() {
		activityH4(c, fg, icon, label)
		desc()
	})
}

// activityFieldLabel is label.text-xs.font-medium.text-muted-foreground
// over an Input's mt-1.
func activityFieldLabel(c *ui.Context, p *theme.Palette, s string) {
	ui.Text(c, s).FontSize(textXs).FontWeight(500).LineHeight(lhXs).TextColor(p.MutedForeground).Margin(0, 0, sgFieldY, 0)
}

// activityNumberField is the tab's NumberField: label, NumberInput and
// an 11px muted/80 hint.
func (a *App) activityNumberField(c *ui.Context, p *theme.Palette, st *activityState, key, label, hint string, value, lo, hi float64, disabled bool) (float64, bool) {
	d := st.nums[key]
	if d == nil {
		d = &g3NumDraft{}
		st.nums[key] = d
	}
	d.step = fa2ActivityStep[key] // fa2_numstep.go
	activityFieldLabel(c, p, label)
	n, ok := g3NumberInput(c.Key(key+"-in"), p, d, value, lo, hi, true, disabled)
	if hint != "" {
		ui.Text(c, hint).FontSize(11).LineHeight(czDenLH()).TextColor(p.MutedForeground.Alpha(0.8)).Margin(sgTextY, 0, 0, 0)
	}
	return n, ok
}

// activitySwitchRow is a mt-3 flex justify-between row: a text-sm label
// (in its 13px parent's 18.2px line) over an xs muted hint, and a Switch.
func activitySwitchRow(c *ui.Context, p *theme.Palette, label, hint string, on, disabled bool) (bool, bool) {
	toggled := false
	ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgRowGapX).Children(func() {
		ui.Column(c).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, label).FontSize(textSm).LineHeight(dnLH(13) / textSm).TextColor(p.Foreground)
			ui.Text(c, hint).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
		sw := ui.Box(c)
		if disabled {
			sw.Opacity(0.5).PassThrough()
		}
		sw.Children(func() {
			toggled = sSwitch(c, p, label, on) && !disabled
		})
	})
	return !on, toggled
}

// activityGhostIcon is Button size="sm" variant="ghost" holding a 14px
// icon (has-[>svg]:px-2.5).
func activityGhostIcon(c *ui.Context, p *theme.Palette, icon *ui.SVG) ui.Element {
	b := ui.ButtonBase(c).Height(26).Padding(0, sgTinyPad).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).Shrink(0)
	polDenBtn(b, 26, false) // ui.density, size sm (cz)
	if b.Hovered() {
		b.Background(rowHover(p))
	}
	b.Transition(colorFade(hoverDuration))
	return b.Children(func() { ui.Icon(c, icon).Size(14, 14).TextColor(p.Foreground) })
}

// activityGhostText is a ghost sm button with an icon and a label; busy
// spins the icon and disables it (mgBtn).
func activityGhostText(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string, busy bool) ui.Element {
	if busy {
		icon = siActivityLoader2
	}
	return mgBtn(c, p, btnOpt{V: btnGhost, Sm: true, Icon: icon, Spin: busy, Label: label, Disabled: busy}).Shrink(0)
}

// activityPermRow is PermissionRow; it reports a click on its "Open
// System Settings" button.
func activityPermRow(c *ui.Context, p *theme.Palette, label string, granted bool, detail string) bool {
	clicked := false
	ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Center).Gap(sgInlineX).Padding(sgTilePad).Radius(sgNestRadius).Border(sgRule, p.Border.Alpha(0.6)).Children(func() {
		ui.Row(c).Gap(sgIconX).AlignItems(ui.Center).Shrink(1).MinWidth(0).Children(func() {
			if granted {
				ui.Icon(c, siActivityShieldCheck).Size(15, 15).TextColor(ui.Hex("#7da991"))
			} else {
				ui.Icon(c, siActivityShieldAlert).Size(15, 15).TextColor(ui.Hex("#cba887"))
			}
			ui.Text(c, label).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
			ui.Text(c, "("+detail+")").FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
		})
		if !granted {
			open := i18n.T("settings.activityRecorder.openSystemSettings", "Open System Settings")
			b := mgBtn(c.Key("open"), p, btnOpt{V: btnGhost, Sm: true, Icon: siActivityExternalLink, Label: open}).Shrink(0)
			clicked = b.Clicked()
		}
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
	row := ui.Row(c).Padding(sgTilePad).Gap(sgInlineX).AlignItems(ui.Start).Radius(sgNestRadius).Border(sgRule, p.Border.Alpha(0.6))
	failed := s.AnalysisStatus == "failed"
	row.Children(func() {
		ui.Column(c).Grow(1).MinWidth(0).Children(func() { activitySessionText(c, p, s, now, failed) })
		if failed || analyzing || row.Hovered() {
			label := T("settings.activityRecorder.reanalyze", "Re-analyze")
			b := ui.ButtonBase(c.Key("reanalyze")).Size(22, 22).Radius(swCardRadius).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).
				Label(label).Disabled(analyzing)
			if b.Hovered() && !analyzing {
				b.Background(rowHover(p))
			}
			b.Transition(colorFade(hoverDuration)).Children(func() {
				if analyzing {
					ui.Icon(c, siActivityLoader2).Size(13, 13).TextColor(p.MutedForeground).SpinningOf(b, "spin", 800*time.Millisecond)
				} else {
					ui.Icon(c, siActivityRotateCcw).Size(13, 13).TextColor(p.Foreground)
				}
			})
			clicked = b.Clicked() && !analyzing
		}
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
	return i18n.T("settings.activityRecorder.descNoOcr", "Takes screenshots and notes the window in front, so Chat can answer “what was I just doing?”. Screenshots stay on this computer; each session’s window titles and URLs go to the Tool Model to be summarized into memory.")
}
