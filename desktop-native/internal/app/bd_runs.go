package app

// Runs view & Autopilot inspection for Boards (docs/board-autopilot.md):
// calm botanical-monochrome surface hierarchy matching Alma's Magpie/Linear
// palette (p.Card on p.Background, msgGreen / msgRed accents, theme.FontMono
// for code & metrics), centered editorial 2-zone layout, Attempt Timeline
// ribbon, clean Y-gutter Progress Curve, unified monospace Diff & Log
// inspector, 10-second Replay, and structured cross-project overview (#1141).

import (
	"fmt"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	bdIRuns   = lucide(`<path d="M22 12h-2.48a2 2 0 0 0-1.93 1.46l-2.35 8.36a.25.25 0 0 1-.48 0L9.24 2.18a.25.25 0 0 0-.48 0l-2.35 8.36A2 2 0 0 1 4.49 12H2"/>`)
	bdIPause  = lucide(`<rect x="14" y="4" width="4" height="16" rx="1"/><rect x="6" y="4" width="4" height="16" rx="1"/>`)
	bdIStop   = lucide(`<rect x="5" y="5" width="14" height="14" rx="2"/>`)
	bdIGitPr  = lucide(`<circle cx="18" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><path d="M13 6h3a2 2 0 0 1 2 2v7"/><line x1="6" x2="6" y1="9" y2="21"/>`)
	bdIMerge  = lucide(`<circle cx="18" cy="18" r="3"/><circle cx="6" cy="6" r="3"/><path d="M6 21V9a9 9 0 0 0 9 9"/>`)
	bdILayers = lucide(`<polygon points="12 2 2 7 12 12 22 7 12 2"/><polyline points="2 17 12 22 22 17"/><polyline points="2 12 12 17 22 12"/>`)
	bdIDiff   = lucide(`<path d="M14.5 2H6a2 2 0 0 0-2 2v16a2 2 0 0 0 2 2h12a2 2 0 0 0 2-2V7.5L14.5 2z"/><polyline points="14 2 14 8 20 8"/><path d="M12 11v6"/><path d="M9 14h6"/>`)
	bdIXClose = lucide(`<path d="M18 6 6 18"/><path d="m6 6 12 12"/>`)
)

// bdKeptColor / bdBadColor reuse Alma's botanical desaturated sage & muted rose
// so Board Autopilot blends seamlessly into Light, Dark, and Soft Dark themes.
func bdKeptColor(p *theme.Palette) ui.Color { return msgGreen(p) }
func bdBadColor(p *theme.Palette) ui.Color  { return msgRed(p) }

func bdAttemptStatusLabel(status string) string {
	switch status {
	case "baseline":
		return i18n.T("board.runs.baseline", "Baseline")
	case "kept":
		return i18n.T("board.runs.colKept", "Kept")
	case "undone":
		return i18n.T("board.runs.undone", "Undone")
	case "crash":
		return i18n.T("board.runs.crash", "Failed")
	case "rejected":
		return i18n.T("board.runs.rejected", "Rejected")
	case "rework":
		return i18n.T("board.runs.rework", "Rework")
	default:
		return status
	}
}

func bdTrackStateLabel(state string) string {
	switch state {
	case "editing":
		return i18n.T("board.runs.track.editing", "Editing")
	case "verifying":
		return i18n.T("board.runs.track.verifying", "Verifying")
	case "reviewing":
		return i18n.T("board.runs.track.reviewing", "Reviewing")
	case "provisioning":
		return i18n.T("board.runs.track.provisioning", "Preparing")
	case "idle":
		return i18n.T("board.runs.track.idle", "Idle")
	case "paused":
		return i18n.T("board.runs.status.paused", "Paused")
	case "done":
		return i18n.T("board.runs.status.completed", "Completed")
	default:
		return state
	}
}

func bdMetricDeltaPct(base, best *float64) (string, bool) {
	if base == nil || best == nil || math.Abs(*base) < 1e-9 {
		return "", false
	}
	pct := (*best - *base) / math.Abs(*base) * 100
	if math.Abs(pct) < 0.05 {
		return "0%", true
	}
	if pct > 0 {
		return fmt.Sprintf("+%.1f%%", pct), true
	}
	return fmt.Sprintf("−%.1f%%", math.Abs(pct)), true
}

func bdFormatSignedDelta(d float64, unit string) string {
	if d > 0 {
		return "+" + bdFormatMetricVal(d, unit)
	}
	if d < 0 {
		return "−" + bdFormatMetricVal(math.Abs(d), unit)
	}
	return bdFormatMetricVal(0, unit)
}

// ── REST API helpers for Autopilot Runs & Overview ──────────────────

func (a *App) bdFetchBoardRunsOf(st *bdState) {
	id := st.boardID
	if id == "" || a.bdBackend(st) == nil {
		return
	}
	go func() {
		var ov bdBoardRunsOverview
		err := a.bdCall(st, http.MethodGet, bdPath(id, "runs"), nil, &ov)
		a.update(func() {
			if st.boardID != id || err != nil {
				return
			}
			st.runsOv = &ov
			if st.runCardID == "" && len(ov.Runs) > 0 {
				st.runCardID = ov.Runs[0].CardID
			}
			if st.view == "runs" && st.runCardID != "" {
				a.bdFetchRunDetailOf(st, st.runCardID)
			}
			a.ux22AwakeSync()
		})
	}()
}

func (a *App) bdFetchRunDetailOf(st *bdState, cardID string) {
	if cardID == "" || a.bdBackend(st) == nil {
		return
	}
	etag := ""
	if st.runDetail != nil && st.runDetail.Run != nil && st.runDetail.Run.CardID == cardID {
		etag = st.runDetail.Run.ETag
	} else {
		st.runLoading = true
	}
	path := bdPath("cards", cardID, "run") + "?limit=200"
	if etag != "" {
		path += "&etag=" + url.QueryEscape(etag)
	}
	go func() {
		var out bdRunDetail
		err := a.bdCall(st, http.MethodGet, path, nil, &out)
		a.update(func() {
			if st.runCardID != cardID {
				return
			}
			st.runLoading = false
			if err != nil || out.Unchanged {
				return
			}
			st.runDetail = &out
			if st.runSelAttempt == "" && len(out.Attempts) > 0 {
				st.runSelAttempt = out.Attempts[len(out.Attempts)-1].ID
			}
			a.ux22AwakeSync()
		})
	}()
}

func (a *App) bdFetchOverviewOf(st *bdState) {
	if st.overviewLoading || a.bdBackend(st) == nil {
		return
	}
	st.overviewLoading = true
	go func() {
		var ov bdOverview
		err := a.bdCall(st, http.MethodGet, "/api/boards/overview", nil, &ov)
		a.update(func() {
			st.overviewLoading = false
			if err == nil {
				st.overview = &ov
			}
		})
	}()
}

func (a *App) bdFetchVerifyPresets(st *bdState, f *bdForm, dir, boardID string) {
	key := dir + "|" + boardID
	if key == "|" || f.verifyLoadedFor == key || a.bdBackend(st) == nil {
		return
	}
	f.verifyLoadedFor = key
	q := url.Values{}
	if dir != "" {
		q.Set("dir", dir)
	}
	if boardID != "" {
		q.Set("boardId", boardID)
	}
	go func() {
		var out struct {
			Presets []bdVerifyPreset `json:"presets"`
		}
		err := a.bdCall(st, http.MethodGet, "/api/boards/detect-verify?"+q.Encode(), nil, &out)
		a.update(func() {
			if err == nil {
				f.verifyPresets = out.Presets
			}
		})
	}()
}

func (a *App) bdProbeVerifyWithAI(st *bdState, f *bdForm, dir, boardID, cardTitle, cardBody string) {
	if f.verifyProbeBusy || a.bdBackend(st) == nil {
		return
	}
	f.verifyProbeBusy = true
	f.verifyProbeErr = ""
	body := map[string]any{
		"dir":     dir,
		"boardId": boardID,
		"goal":    strings.TrimSpace(f.verifyGoal),
		"title":   cardTitle,
		"body":    cardBody,
		"dryRun":  true,
	}
	go func() {
		var out struct {
			Verify           bdVerifySpec     `json:"verify"`
			Presets          []bdVerifyPreset `json:"presets"`
			Source           string           `json:"source"`
			DryRunRan        bool             `json:"dryRunRan"`
			DryRunExit       int              `json:"dryRunExit"`
			DryRunDurationMs int64            `json:"dryRunDurationMs"`
		}
		err := a.bdCall(st, http.MethodPost, "/api/boards/detect-verify", body, &out)
		a.update(func() {
			f.verifyProbeBusy = false
			if err != nil {
				f.verifyProbeErr = err.Error()
				return
			}
			if len(out.Presets) > 0 {
				f.verifyPresets = out.Presets
			}
			f.verifyProbeCmd = out.Verify.Command
			f.verifyProbeSummary = out.Verify.AutoSummary
			f.verifyProbeDurMs = out.DryRunDurationMs
			f.verifyProbeExit = out.DryRunExit
		})
	}()
}

func (a *App) bdOpenCardRuns(st *bdState, cardID string) {
	st.view = "runs"
	st.runCardID = cardID
	st.runSelAttempt = ""
	st.runReplay = false
	a.bdFetchBoardRunsOf(st)
	a.bdFetchRunDetailOf(st, cardID)
}

func (a *App) bdStartCardRun(st *bdState, cardID string) {
	if st.runActing != "" || a.bdBackend(st) == nil {
		return
	}
	st.runActing = "start"
	go func() {
		err := a.bdCall(st, http.MethodPost, bdPath("cards", cardID, "run", "start"), map[string]any{}, nil)
		a.update(func() {
			st.runActing = ""
			if err != nil {
				a.pushToast(toastError, i18n.T("board.runs.startFailed", "Couldn't start Autopilot: {{error}}", "error", err.Error()), "")
				return
			}
			st.detail = ""
			a.bdOpenCardRuns(st, cardID)
			a.bdFetchBoardOf(st)
		})
	}()
}

func (a *App) bdPauseCardRun(st *bdState, cardID string, resume bool) {
	if st.runActing != "" || a.bdBackend(st) == nil {
		return
	}
	st.runActing = "pause"
	go func() {
		err := a.bdCall(st, http.MethodPost, bdPath("cards", cardID, "run", "pause"), map[string]any{"resume": resume}, nil)
		a.update(func() {
			st.runActing = ""
			if err != nil {
				a.pushToast(toastError, err.Error(), "")
				return
			}
			a.bdFetchRunDetailOf(st, cardID)
			a.bdFetchBoardRunsOf(st)
		})
	}()
}

func (a *App) bdStopCardRun(st *bdState, cardID string) {
	if st.runActing != "" || a.bdBackend(st) == nil {
		return
	}
	st.runActing = "stop"
	go func() {
		err := a.bdCall(st, http.MethodPost, bdPath("cards", cardID, "run", "stop"), map[string]any{}, nil)
		a.update(func() {
			st.runActing = ""
			if err != nil {
				a.pushToast(toastError, err.Error(), "")
				return
			}
			a.bdFetchRunDetailOf(st, cardID)
			a.bdFetchBoardRunsOf(st)
		})
	}()
}

func (a *App) bdCheckCardRun(st *bdState, cardID, trackID string) {
	if st.runActing != "" || a.bdBackend(st) == nil {
		return
	}
	st.runActing = "check"
	go func() {
		err := a.bdCall(st, http.MethodPost, bdPath("cards", cardID, "run", "check"), map[string]any{"trackId": trackID}, nil)
		a.update(func() {
			st.runActing = ""
			if err != nil {
				a.pushToast(toastError, err.Error(), "")
				return
			}
			a.bdFetchRunDetailOf(st, cardID)
			a.bdFetchBoardRunsOf(st)
		})
	}()
}

func (a *App) bdQueueIdea(st *bdState, cardID, text string) {
	text = strings.TrimSpace(text)
	if text == "" || st.runIdeaBusy || a.bdBackend(st) == nil {
		return
	}
	st.runIdeaBusy = true
	go func() {
		err := a.bdCall(st, http.MethodPost, bdPath("cards", cardID, "run", "queue"), map[string]any{"text": text, "source": "user"}, nil)
		a.update(func() {
			st.runIdeaBusy = false
			if err != nil {
				a.pushToast(toastError, err.Error(), "")
				return
			}
			st.runNewIdea = ""
			a.bdFetchRunDetailOf(st, cardID)
		})
	}()
}

func (a *App) bdRemoveQueueIdea(st *bdState, cardID, ideaID string) {
	if a.bdBackend(st) == nil {
		return
	}
	go func() {
		_ = a.bdCall(st, http.MethodPost, bdPath("cards", cardID, "run", "queue"), map[string]any{"removeId": ideaID}, nil)
		a.update(func() { a.bdFetchRunDetailOf(st, cardID) })
	}()
}

func (a *App) bdFetchAttemptDiff(st *bdState, cardID, attemptID string) {
	if cardID == "" || attemptID == "" || a.bdBackend(st) == nil {
		return
	}
	st.runSelAttempt = attemptID
	st.runDiffOpen = true
	st.runAttemptDiff = nil
	go func() {
		var det bdAttemptDetail
		err := a.bdCall(st, http.MethodGet, bdPath("cards", cardID, "run", "attempts", attemptID), nil, &det)
		a.update(func() {
			if err != nil {
				a.pushToast(toastError, err.Error(), "")
				st.runDiffOpen = false
				return
			}
			st.runAttemptDiff = &det
		})
	}()
}

func (a *App) bdLandCardRun(st *bdState, cardID, trackID, strategy string) {
	if st.runActing != "" || a.bdBackend(st) == nil {
		return
	}
	st.runActing = "land"
	go func() {
		var out struct {
			Branch string `json:"branch"`
			Result string `json:"result"`
		}
		err := a.bdCall(st, http.MethodPost, bdPath("cards", cardID, "run", "land"), map[string]any{
			"trackId":     trackID,
			"strategy":    strategy,
			"markDone":    strategy != "pr",
			"cleanOthers": true,
		}, &out)
		a.update(func() {
			st.runActing = ""
			if err != nil {
				a.pushToast(toastError, err.Error(), "")
				return
			}
			a.pushToast(toastSuccess, i18n.T("board.runs.landed", "Landed {{branch}} ({{result}})", "branch", out.Branch, "result", out.Result), "")
			a.bdFetchRunDetailOf(st, cardID)
			a.bdFetchBoardOf(st)
		})
	}()
}

// ── Runs View UI ────────────────────────────────────────────────────

func bdFormatMetricVal(v float64, unit string) string {
	s := strconv.FormatFloat(v, 'f', -1, 64)
	if math.Abs(v) < 100 && math.Abs(v-math.Round(v)) > 1e-6 {
		s = strconv.FormatFloat(v, 'f', 3, 64)
		s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	}
	if unit != "" {
		return s + unit
	}
	return s
}

func bdAttemptVisible(attempts []bdAttemptRecord, replay bool, replayIdx int) []bdAttemptRecord {
	if !replay || replayIdx >= len(attempts) {
		return attempts
	}
	if replayIdx < 1 {
		return attempts[:min(1, len(attempts))]
	}
	return attempts[:replayIdx]
}

// bdRunsView renders the native Runs view with spacious 2-zone layout.
func (a *App) bdRunsView(c *ui.Context, p *theme.Palette, pageW float32) {
	st := a.bdSt()
	scroll := ui.Scroll(c.Key("bd-runs-root")).Grow(1).MinHeight(0).FillWidth()
	if g3Mounted(scroll) {
		a.bdFetchBoardRunsOf(st)
	}
	scroll.Children(func() {
		ui.Column(c.Key("bd-runs-center")).FillWidth().MaxWidth(1060).AlignSelf(ui.Center).
			Padding(8, 24, 32, 24).Gap(14).Children(func() {
			ov := st.runsOv
			if ov != nil && len(ov.Runs) > 1 {
				a.bdRunsStripSelector(c, p, st, ov)
			}
			if st.runCardID == "" && ov != nil && len(ov.Runs) > 0 {
				st.runCardID = ov.Runs[0].CardID
				a.bdFetchRunDetailOf(st, st.runCardID)
			}
			if st.runDetail == nil || st.runDetail.Run == nil {
				a.bdRunsEmpty(c, p, st)
				return
			}
			run := st.runDetail.Run
			allAttempts := st.runDetail.Attempts

			// Drive Replay step timer ONLY while actively replaying (zero rebuilds on idle).
			if st.runReplay {
				if len(allAttempts) <= 1 || st.runReplayIdx >= len(allAttempts) {
					st.runReplay = false
				} else {
					stepDur := max(120*time.Millisecond, min(600*time.Millisecond, 10*time.Second/time.Duration(len(allAttempts))))
					if time.Since(st.runReplayAt) >= stepDur {
						st.runReplayIdx++
						st.runReplayAt = time.Now()
						if st.runReplayIdx <= len(allAttempts) {
							st.runSelAttempt = allAttempts[st.runReplayIdx-1].ID
						}
					}
					if st.runReplay {
						c.After(stepDur)
					}
				}
			}
			attempts := bdAttemptVisible(allAttempts, st.runReplay, st.runReplayIdx)

			// 1. Unified Calm Hero Card (Title + Actions + Hero Metric & KPI Strip)
			a.bdRunsHeroCard(c, p, st, run, attempts, len(allAttempts))

			// 2. Unified Visualization & Inspector Deck (Attempt Ribbon + Progress Curve | Selected Attempt)
			a.bdRunsVisualDeck(c, p, st, run, attempts, pageW)

			// 3. Asymmetric 2-Column Workspace: Left (Attempts Feed: Kept | Undone) | Right (Parallel Tracks + Next Queue)
			a.bdRunsWorkspace(c, p, st, run, attempts, pageW)
		})
	})
}

func (a *App) bdRunsStripSelector(c *ui.Context, p *theme.Palette, st *bdState, ov *bdBoardRunsOverview) {
	ui.Row(c.Key("bd-runs-picker")).FillWidth().Shrink(0).Gap(6).AlignItems(ui.Center).Wrap().Children(func() {
		for _, rs := range ov.Runs {
			rs := rs
			sel := rs.CardID == st.runCardID
			b := ui.ButtonBase(c.Key("run-tab:"+rs.CardID)).Height(28).Padding(0, 11).Radius(8).Gap(6).AlignItems(ui.Center).Label(rs.CardTitle)
			fg := p.MutedForeground
			if sel {
				b.Background(p.Card).Border(1, p.Border)
				fg = p.Foreground
			} else if b.Hovered() {
				b.Background(p.Foreground.Alpha(.04))
				fg = p.Foreground
			}
			b.Children(func() {
				switch rs.Status {
				case "running":
					hdsWorking(c, bdKeptColor(p), 9)
				case "needs_you":
					ui.Box(c).Size(6, 6).Radius(3).Background(hdsOrange500).Shrink(0)
				case "completed":
					ui.Box(c).Size(6, 6).Radius(3).Background(bdKeptColor(p)).Shrink(0)
				default:
					ui.Box(c).Size(6, 6).Radius(3).Background(p.MutedForeground.Alpha(.45)).Shrink(0)
				}
				ui.Text(c, rs.CardTitle).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(fg).MaxLines(1).Ellipsis("…")
				meta := fmt.Sprintf("%d/%d", rs.KeptCount, rs.TotalAttempts)
				ui.Text(c, meta).Font(theme.FontMono).FontSize(10).LineHeight(1).TextColor(p.MutedForeground).NoWrap()
			})
			if b.Clicked() {
				st.runCardID = rs.CardID
				st.runSelAttempt = ""
				st.runReplay = false
				a.bdFetchRunDetailOf(st, rs.CardID)
			}
		}
	})
}

func (a *App) bdRunsEmpty(c *ui.Context, p *theme.Palette, st *bdState) {
	ui.Column(c.Key("bd-runs-empty")).FillWidth().Padding(48, 32).Radius(12).Background(p.Card).Border(1, p.Border).
		AlignItems(ui.Center).Justify(ui.Center).Gap(10).Children(func() {
		ui.Icon(c, bdIRuns).Size(22, 22).TextColor(p.MutedForeground.Alpha(0.65))
		ui.Text(c, i18n.T("board.runs.emptyTitle", "No Autopilot runs yet")).FontSize(14).FontWeight(500).TextColor(p.Foreground)
		ui.Text(c, i18n.T("board.runs.emptyDesc", "Start Autopilot on any card — AI will automatically choose and verify the right check for your project.")).
			FontSize(textSm).LineHeight(lhSm).TextColor(p.MutedForeground).MaxWidth(420).TextAlign(ui.Center)
		ui.Row(c).Gap(8).Margin(6, 0, 0, 0).Children(func() {
			if g4Btn(c.Key("bd-runs-cfg"), p, g4B{v: g4Outline, sm: true, icon: bdISettings, iconSize: 12, label: i18n.T("board.runs.configure", "Autopilot settings")}).Clicked() {
				a.bdOpenSettings()
				st.form.tab = "autopilot"
			}
			if g4Btn(c.Key("bd-runs-back"), p, g4B{v: g4Ghost, sm: true, label: i18n.T("board.view.board", "Board")}).Clicked() {
				st.view = "board"
			}
		})
	})
}

func (a *App) bdRunsHeroCard(c *ui.Context, p *theme.Palette, st *bdState, run *bdRunState, attempts []bdAttemptRecord, totalAttempts int) {
	keptVisible := 0
	for _, att := range attempts {
		if att.Status == "kept" {
			keptVisible++
		}
	}
	stLabel, stCol := i18n.T("board.runs.status."+run.Status, run.Status), p.MutedForeground
	switch run.Status {
	case "running":
		stLabel = i18n.T("board.runs.status.running", "Running")
		stCol = bdKeptColor(p)
	case "needs_you":
		stLabel = i18n.T("board.needsYou", "Needs you")
		stCol = hdsOrange500
	case "completed":
		stLabel = i18n.T("board.runs.status.completed", "Completed")
		stCol = bdKeptColor(p)
	case "paused":
		stLabel = i18n.T("board.runs.status.paused", "Paused")
	case "stopped":
		stLabel = i18n.T("board.runs.status.stopped", "Stopped")
	}

	ui.Column(c.Key("bd-runs-kpi")).FillWidth().Shrink(0).Padding(16, 18).Radius(12).
		Background(p.Card).Border(1, p.Border).Gap(14).Children(func() {
		// Row 1: Title + Status Pill + Action Cluster
		ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).Wrap().Children(func() {
			// Status badge
			ui.Row(c).Height(22).Padding(0, 8).Radius(11).Background(stCol.Alpha(.12)).Gap(5).AlignItems(ui.Center).Shrink(0).Children(func() {
				if run.Status == "running" {
					hdsWorking(c, stCol, 9)
				} else {
					ui.Box(c).Size(6, 6).Radius(3).Background(stCol).Shrink(0)
				}
				ui.Text(c, stLabel).FontSize(11).FontWeight(600).TextColor(stCol).NoWrap()
			})

			title := run.CardTitle
			if title == "" {
				title = run.CardID
			}
			ui.Text(c, title).FontSize(15).LineHeight(1.3).FontWeight(600).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").MinWidth(120).Shrink(1)

			if run.Verify.Command != "" {
				ui.Row(c).Height(22).Padding(0, 8).Radius(6).Background(p.CodeBlockBg).Border(1, p.CodeBlockEdge).AlignItems(ui.Center).Gap(5).Shrink(1).MinWidth(0).Children(func() {
					if run.Verify.AutoGenerated {
						ui.Text(c, i18n.T("board.verify.autoBadge", "AI Auto")).FontSize(10).FontWeight(600).TextColor(p.Foreground.Alpha(.72)).NoWrap()
					}
					ui.Text(c, run.Verify.Command).Font(theme.FontMono).FontSize(10.5).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").MaxWidth(260)
				})
			}

			ui.Spacer(c).Grow(1)

			// Controls
			ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
				if totalAttempts > 1 {
					rpLabel := i18n.T("board.runs.replay", "Replay")
					rpVar := g4Ghost
					if st.runReplay {
						rpLabel = i18n.T("board.runs.stopReplay", "Stop replay")
						rpVar = g4Outline
					}
					if g4Btn(c.Key("bd-run-replay"), p, g4B{v: rpVar, sm: true, icon: bdIPlay, iconSize: 10, label: rpLabel}).Clicked() {
						if st.runReplay {
							st.runReplay = false
						} else {
							st.runReplay = true
							st.runReplayIdx = 1
							st.runReplayAt = time.Now()
						}
					}
				}
				if run.Status == "running" {
					if g4Btn(c.Key("bd-run-pause"), p, g4B{v: g4Outline, sm: true, icon: bdIPause, iconSize: 11, label: i18n.T("board.runs.pause", "Pause"), spin: st.runActing == "pause"}).Clicked() {
						a.bdPauseCardRun(st, run.CardID, false)
					}
				} else if run.Status == "paused" || run.Status == "needs_you" {
					if g4Btn(c.Key("bd-run-resume"), p, g4B{v: g4Primary, sm: true, icon: bdIPlay, iconSize: 10, label: i18n.T("board.runs.resume", "Resume"), spin: st.runActing == "pause"}).Clicked() {
						a.bdPauseCardRun(st, run.CardID, true)
					}
				}
				if run.Status == "running" || run.Status == "paused" || run.Status == "needs_you" {
					if g4Btn(c.Key("bd-run-stop"), p, g4B{v: g4Ghost, sm: true, icon: bdIStop, iconSize: 11, fg: bdBadColor(p), label: i18n.T("board.runs.stop", "Stop"), spin: st.runActing == "stop"}).Clicked() {
						a.bdStopCardRun(st, run.CardID)
					}
				}
				if keptVisible > 0 {
					ui.Box(c).Width(1).Height(16).Background(p.Border).Margin(0, 2)
					if g4Btn(c.Key("bd-land-pr"), p, g4B{v: g4Outline, sm: true, icon: bdIGitPr, iconSize: 11, label: i18n.T("board.runs.openPr", "Open PR"), spin: st.runActing == "land"}).Clicked() {
						a.bdLandCardRun(st, run.CardID, run.BestTrackID, "pr")
					}
					if g4Btn(c.Key("bd-land-merge"), p, g4B{v: g4Primary, sm: true, icon: bdIMerge, iconSize: 11, label: i18n.T("board.runs.merge", "Merge"), spin: st.runActing == "land"}).Clicked() {
						a.bdLandCardRun(st, run.CardID, run.BestTrackID, "merge")
					}
				}
			})
		})

		ui.Box(c).Height(1).FillWidth().Background(p.Border.Alpha(.65))

		// Row 2: Hero Metric + Tabular KPI Strip
		ui.Row(c).FillWidth().Gap(24).AlignItems(ui.Center).Wrap().Children(func() {
			if run.Verify.Metric != nil && run.BestMetric != nil {
				u := run.Verify.Metric.Unit
				dirArrow := "↓"
				if run.Verify.Metric.Direction == "higher" {
					dirArrow = "↑"
				}
				ui.Column(c).Gap(3).Shrink(0).Children(func() {
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, fmt.Sprintf("%s %s", run.Verify.Metric.Name, dirArrow)).Font(theme.FontMono).FontSize(11).TextColor(p.MutedForeground)
						if run.Verify.Metric.Target != nil {
							ui.Text(c, i18n.T("board.runs.target", "Target {{v}}", "v", bdFormatMetricVal(*run.Verify.Metric.Target, u))).
								FontSize(10.5).TextColor(p.MutedForeground.Alpha(.85)).FontFeatures("tnum")
						}
					})
					ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Text(c, bdFormatMetricVal(*run.BestMetric, u)).FontSize(22).LineHeight(1.15).FontWeight(600).TextColor(p.Foreground).FontFeatures("tnum").NoWrap()
						if run.BaselineMetric != nil {
							ui.Text(c, "← "+bdFormatMetricVal(*run.BaselineMetric, u)).FontSize(12).TextColor(p.MutedForeground).FontFeatures("tnum").NoWrap()
							if pct, ok := bdMetricDeltaPct(run.BaselineMetric, run.BestMetric); ok {
								ui.Box(c).Height(20).Padding(0, 7).Radius(6).Background(bdKeptColor(p).Alpha(.13)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
									ui.Text(c, pct).Font(theme.FontMono).FontSize(11).FontWeight(600).TextColor(bdKeptColor(p)).NoWrap()
								})
							}
						}
					})
				})
				ui.Box(c).Width(1).Height(34).Background(p.Border.Alpha(.75)).Shrink(0)
			}

			statCell := func(label, val string, accent bool) {
				ui.Column(c).Gap(3).Shrink(0).Children(func() {
					ui.Text(c, label).FontSize(11).TextColor(p.MutedForeground).NoWrap()
					col := p.Foreground
					if accent {
						col = bdKeptColor(p)
					}
					ui.Text(c, val).FontSize(15).LineHeight(1.2).FontWeight(600).TextColor(col).FontFeatures("tnum").NoWrap()
				})
			}

			statCell(i18n.T("board.runs.keptOfTotal", "Kept / Total"),
				fmt.Sprintf("%d / %d", run.KeptCount, run.TotalAttempts), true)
			statCell(i18n.T("board.runs.colTrying", "Tracks"), strconv.Itoa(len(run.Tracks)), false)
			statCell(i18n.T("board.runs.undone", "Undone"), strconv.Itoa(run.UndoneCount), false)
			if run.CostUSD > 0 {
				statCell(i18n.T("board.runs.cost", "Cost"), fmt.Sprintf("$%.2f", run.CostUSD), false)
			}
			if run.StatusReason != "" {
				ui.Spacer(c).Grow(1)
				ui.Text(c, run.StatusReason).FontSize(textXs).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").MinWidth(0).Shrink(1)
			}
		})
	})
}

// bdRunsVisualDeck combines the full-width Attempt Timeline Ribbon on top with
// Progress Curve (left) + Selected Attempt Inspector (right) in one refined card.
func (a *App) bdRunsVisualDeck(c *ui.Context, p *theme.Palette, st *bdState, run *bdRunState, attempts []bdAttemptRecord, pageW float32) {
	ui.Column(c.Key("bd-vis-deck")).FillWidth().Padding(16, 18).Radius(12).
		Background(p.Card).Border(1, p.Border).Gap(14).Children(func() {
		a.bdAttemptRibbon(c, p, st, run, attempts)

		ui.Box(c).Height(1).FillWidth().Background(p.Border.Alpha(.6))

		wide := pageW >= 860 && run.Verify.Metric != nil
		if wide {
			ui.Row(c.Key("bd-vis-split")).FillWidth().Gap(18).AlignItems(ui.Stretch).Children(func() {
				ui.Column(c.Key("bd-vis-curve")).Grow(6).MinWidth(0).Children(func() {
					a.bdProgressCurvePlot(c, p, st, run, attempts)
				})
				ui.Box(c).Width(1).Background(p.Border.Alpha(.6)).Shrink(0)
				ui.Column(c.Key("bd-vis-sel")).Grow(4).MinWidth(260).Children(func() {
					a.bdSelectedAttemptPanel(c, p, st, run, attempts)
				})
			})
		} else {
			ui.Column(c.Key("bd-vis-stack")).FillWidth().Gap(14).Children(func() {
				if run.Verify.Metric != nil {
					a.bdProgressCurvePlot(c, p, st, run, attempts)
					ui.Box(c).Height(1).FillWidth().Background(p.Border.Alpha(.6))
				}
				a.bdSelectedAttemptPanel(c, p, st, run, attempts)
			})
		}
	})
}

// bdAttemptRibbon renders sleek numbered attempt capsules with zero-rebuild breathing dots for live tracks.
func (a *App) bdAttemptRibbon(c *ui.Context, p *theme.Palette, st *bdState, run *bdRunState, attempts []bdAttemptRecord) {
	liveTracks := 0
	for _, tr := range run.Tracks {
		if tr.State == "editing" || tr.State == "verifying" || tr.State == "reviewing" || tr.State == "provisioning" {
			liveTracks++
		}
	}
	still := c.Preferences().ReduceMotion
	fps := float32(hdsWorkingFPS)
	if !d1Active(c) {
		fps = hdsWorkingFPSBackground
	}

	ui.Column(c.Key("bd-strip-card")).FillWidth().Gap(9).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(10).Children(func() {
			ui.Text(c, i18n.T("board.runs.attemptStrip", "Attempt timeline")).FontSize(12.5).FontWeight(600).TextColor(p.Foreground)
			ui.Spacer(c).Grow(1)
			legend := func(col ui.Color, label string) {
				ui.Row(c).Gap(4).AlignItems(ui.Center).Children(func() {
					ui.Box(c).Size(7, 7).Radius(3.5).Background(col)
					ui.Text(c, label).FontSize(10.5).TextColor(p.MutedForeground).NoWrap()
				})
			}
			legend(bdKeptColor(p), i18n.T("board.runs.colKept", "Kept"))
			legend(p.Foreground.Alpha(.22), i18n.T("board.runs.undone", "Undone"))
			if liveTracks > 0 {
				legend(p.Foreground.Alpha(.55), i18n.T("board.runs.colTrying", "Trying"))
			}
		})

		totalCells := len(attempts) + liveTracks
		const tileW, tileH, gap = float32(34), float32(24), float32(6)
		canvas := ui.Box(c.Key("bd-strip-canvas")).FillWidth().Height(30).Shrink(0)
		if canvas.Clicked() && len(attempts) > 0 {
			if px, _, ok := canvas.PointerPosition(); ok {
				idx := int(px / (tileW + gap))
				if idx >= 0 && idx < len(attempts) {
					st.runSelAttempt = attempts[idx].ID
				}
			}
		}
		keptCol := bdKeptColor(p)
		badCol := bdBadColor(p)
		selID := st.runSelAttempt
		canvas.Draw(func(pt *ui.Painter, r ui.Rect) {
			if totalCells == 0 {
				pt.Text(r.X, r.Y+18, i18n.T("board.runs.waitingFirst", "Waiting for first checkpoint…"), 11.5, p.MutedForeground)
				return
			}
			maxVisible := max(1, int((r.W+gap)/(tileW+gap)))
			start := 0
			if totalCells > maxVisible {
				start = totalCells - maxVisible
			}
			x := r.X
			y := r.Y + 3
			for i := start; i < totalCells; i++ {
				if i < len(attempts) {
					att := attempts[i]
					fill := p.Foreground.Alpha(.055)
					stroke := p.Border
					ink := p.MutedForeground
					switch att.Status {
					case "kept":
						fill = keptCol.Alpha(.16)
						stroke = keptCol.Alpha(.48)
						ink = keptCol
					case "baseline":
						fill = p.Foreground.Alpha(.09)
						stroke = p.Foreground.Alpha(.22)
						ink = p.Foreground.Alpha(.82)
					case "crash", "rejected":
						fill = badCol.Alpha(.14)
						stroke = badCol.Alpha(.42)
						ink = badCol
					}
					bw := float32(1)
					edgeCol := stroke
					if att.ID == selID {
						bw = 1.5
						edgeCol = p.Foreground
						ink = p.Foreground
					}
					pt.Fill(ui.Rect{X: x, Y: y, W: tileW, H: tileH}, edgeCol, 6)
					inner := ui.Rect{X: x + bw, Y: y + bw, W: tileW - 2*bw, H: tileH - 2*bw}
					pt.Fill(inner, p.Card, max(1, 6-bw))
					pt.Fill(inner, fill, max(1, 6-bw))
					lbl := fmt.Sprintf("#%d", att.Seq)
					tx := x + 10
					if att.Seq >= 10 {
						tx = x + 6.5
					}
					pt.Text(tx, y+5.5, lbl, 10.5, ink)
				} else {
					alpha := float32(.35)
					if !still {
						ns := p3ClockSince(pt.Now())
						ph := float64(ns%int64(1800*time.Millisecond)) / float64(1800*time.Millisecond)
						alpha = float32(0.18 + 0.36*(0.5+0.5*math.Sin(ph*2*math.Pi)))
						pt.AnimationFrameRate(fps)
					}
					pt.Fill(ui.Rect{X: x, Y: y, W: tileW, H: tileH}, p.Foreground.Alpha(alpha*0.55), 6)
					inner := ui.Rect{X: x + 1, Y: y + 1, W: tileW - 2, H: tileH - 2}
					pt.Fill(inner, p.Card, 5)
					pt.Fill(inner, p.Foreground.Alpha(alpha*0.18), 5)
					pt.Fill(ui.Rect{X: x + tileW/2 - 3, Y: y + tileH/2 - 3, W: 6, H: 6}, p.Foreground.Alpha(alpha+0.25), 3)
				}
				x += tileW + gap
			}
		})
	})
}

// bdProgressCurvePlot draws a crisp monotonic progress chart with a clean left Y-axis gutter (zero label collisions).
func (a *App) bdProgressCurvePlot(c *ui.Context, p *theme.Palette, st *bdState, run *bdRunState, attempts []bdAttemptRecord) {
	metric := run.Verify.Metric
	if metric == nil {
		return
	}
	var pts []struct {
		id   string
		idx  int
		val  float64
		kept bool
	}
	for i, att := range attempts {
		if att.Metric == nil {
			continue
		}
		pts = append(pts, struct {
			id   string
			idx  int
			val  float64
			kept bool
		}{att.ID, i, *att.Metric, att.Status == "kept" || att.Status == "baseline"})
	}
	keptCol := bdKeptColor(p)
	selID := st.runSelAttempt

	ui.Column(c.Key("bd-curve-card")).FillWidth().Gap(6).Children(func() {
		ui.Row(c).FillWidth().AlignItems(ui.Center).Children(func() {
			dirArrow := "↓"
			if metric.Direction == "higher" {
				dirArrow = "↑"
			}
			ui.Text(c, fmt.Sprintf("%s %s", metric.Name, dirArrow)).Font(theme.FontMono).FontSize(11.5).FontWeight(600).TextColor(p.Foreground.Alpha(.85))
			ui.Spacer(c).Grow(1)
			if metric.Target != nil {
				ui.Text(c, i18n.T("board.runs.target", "Target {{v}}", "v", bdFormatMetricVal(*metric.Target, metric.Unit))).
					Font(theme.FontMono).FontSize(10.5).TextColor(keptCol)
			}
		})

		ui.Box(c.Key("bd-curve-canvas")).FillWidth().Height(154).Shrink(0).Draw(func(pt *ui.Painter, r ui.Rect) {
			if len(pts) == 0 {
				pt.Text(r.X, r.Y+74, i18n.T("board.runs.noMetricYet", "Waiting for baseline measurement…"), 11.5, p.MutedForeground)
				return
			}
			minV, maxV := pts[0].val, pts[0].val
			for _, q := range pts {
				minV = min(minV, q.val)
				maxV = max(maxV, q.val)
			}
			if metric.Target != nil {
				minV = min(minV, *metric.Target)
				maxV = max(maxV, *metric.Target)
			}
			rawSpan := maxV - minV
			if rawSpan < 1e-9 {
				rawSpan = 1
			}
			// Breathing room top & bottom so dots never clip grid edges.
			padV := rawSpan * 0.12
			loV, hiV := minV-padV, maxV+padV
			span := hiV - loV

			padL, padR, padT, padB := float32(54), float32(12), float32(10), float32(22)
			plotX := r.X + padL
			cw := max(1, r.W-padL-padR)
			ch := max(1, r.H-padT-padB)
			toX := func(i int) float32 {
				if len(attempts) <= 1 {
					return plotX + cw/2
				}
				return plotX + cw*float32(i)/float32(len(attempts)-1)
			}
			toY := func(v float64) float32 {
				norm := (v - loV) / span
				return r.Y + padT + ch*float32(1-norm)
			}

			// Horizontal gridlines & clean left-gutter Y labels (zero overlap with curve!)
			midV := (minV + maxV) / 2
			for _, yv := range []float64{maxV, midV, minV} {
				yy := toY(yv)
				pt.Line(plotX, yy, plotX+cw, yy, .75, p.Foreground.Alpha(.065))
				pt.Text(r.X, yy-6, bdFormatMetricVal(yv, metric.Unit), 10, p.MutedForeground)
			}

			// Target dashed guide
			if metric.Target != nil {
				ty := toY(*metric.Target)
				var tp ui.Path
				tp.MoveTo(plotX, ty).LineTo(plotX+cw, ty)
				tp.Dash(0, 4, 3)
				pt.StrokePath(&tp, 1, keptCol.Alpha(.48))
			}

			// Monotonic best-so-far step-line + gentle area wash underneath
			var line ui.Path
			var area ui.Path
			started := false
			bestSoFar := 0.0
			firstX, lastX, lastY := float32(0), float32(0), float32(0)
			baseY := r.Y + padT + ch
			for _, q := range pts {
				x := toX(q.idx)
				if q.kept {
					if !started {
						bestSoFar = q.val
						y := toY(bestSoFar)
						line.MoveTo(x, y)
						area.MoveTo(x, baseY).LineTo(x, y)
						started = true
						firstX, lastX, lastY = x, x, y
					} else {
						better := (metric.Direction == "higher" && q.val > bestSoFar) || (metric.Direction != "higher" && q.val < bestSoFar)
						if better {
							bestSoFar = q.val
						}
						y := toY(bestSoFar)
						line.LineTo(x, lastY).LineTo(x, y)
						area.LineTo(x, lastY).LineTo(x, y)
						lastX, lastY = x, y
					}
				}
			}
			if started {
				endX := toX(len(attempts) - 1)
				if endX > lastX {
					line.LineTo(endX, lastY)
					area.LineTo(endX, lastY)
					lastX = endX
				}
				area.LineTo(lastX, baseY).LineTo(firstX, baseY).Close()
				pt.FillPath(&area, keptCol.Alpha(.085))
				pt.StrokePath(&line, 1.9, keptCol)
			}

			// Scatter dots
			for _, q := range pts {
				x, y := toX(q.idx), toY(q.val)
				if q.id == selID {
					pt.Fill(ui.Rect{X: x - 6.5, Y: y - 6.5, W: 13, H: 13}, keptCol.Alpha(.18), 6.5)
				}
				if q.kept {
					pt.Fill(ui.Rect{X: x - 4.5, Y: y - 4.5, W: 9, H: 9}, p.Card, 4.5)
					pt.Fill(ui.Rect{X: x - 3.2, Y: y - 3.2, W: 6.4, H: 6.4}, keptCol, 3.2)
				} else {
					pt.Fill(ui.Rect{X: x - 2.5, Y: y - 2.5, W: 5, H: 5}, p.Foreground.Alpha(.24), 2.5)
				}
			}

			// Clean bottom X-axis ticks
			step := max(1, len(attempts)/5)
			for i := 0; i < len(attempts); i += step {
				pt.Text(toX(i)-6, r.Y+r.H-14, fmt.Sprintf("#%d", attempts[i].Seq), 9.5, p.MutedForeground.Alpha(.8))
			}
			if lastIdx := len(attempts) - 1; lastIdx > 0 && lastIdx%step != 0 {
				pt.Text(toX(lastIdx)-10, r.Y+r.H-14, fmt.Sprintf("#%d", attempts[lastIdx].Seq), 9.5, p.MutedForeground.Alpha(.8))
			}
		})
	})
}

func (a *App) bdSelectedAttemptPanel(c *ui.Context, p *theme.Palette, st *bdState, run *bdRunState, attempts []bdAttemptRecord) {
	var sel *bdAttemptRecord
	for i := range attempts {
		if attempts[i].ID == st.runSelAttempt {
			sel = &attempts[i]
			break
		}
	}
	if sel == nil && len(attempts) > 0 {
		sel = &attempts[len(attempts)-1]
	}
	if sel == nil {
		return
	}

	badgeBg, badgeFg := p.Secondary, p.SecondaryFg
	switch sel.Status {
	case "kept":
		badgeBg, badgeFg = bdKeptColor(p).Alpha(.14), bdKeptColor(p)
	case "crash", "rejected":
		badgeBg, badgeFg = bdBadColor(p).Alpha(.14), bdBadColor(p)
	}

	ui.Column(c.Key("bd-sel-att")).FillWidth().FillHeight().Gap(9).Children(func() {
		// Top meta bar
		ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
			ui.Text(c, fmt.Sprintf("#%d", sel.Seq)).Font(theme.FontMono).FontSize(12.5).FontWeight(600).TextColor(p.Foreground)
			ui.Box(c).Height(20).Padding(0, 7).Radius(6).Background(badgeBg).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
				ui.Text(c, bdAttemptStatusLabel(sel.Status)).FontSize(10.5).FontWeight(600).TextColor(badgeFg).NoWrap()
			})
			if sel.Agent != "" {
				ui.Text(c, sel.Agent).Font(theme.FontMono).FontSize(10.5).TextColor(p.MutedForeground).NoWrap()
			}
			ui.Spacer(c).Grow(1)
			if sel.DiffStat.Files > 0 {
				ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
					ui.Text(c, fmt.Sprintf("+%d", sel.DiffStat.Insertions)).Font(theme.FontMono).FontSize(11).TextColor(bdKeptColor(p))
					ui.Text(c, fmt.Sprintf("−%d", sel.DiffStat.Deletions)).Font(theme.FontMono).FontSize(11).TextColor(bdBadColor(p))
				})
			}
		})

		// Metric callout
		if sel.Metric != nil && run.Verify.Metric != nil {
			u := run.Verify.Metric.Unit
			ui.Row(c).Gap(8).AlignItems(ui.Center).Children(func() {
				ui.Text(c, bdFormatMetricVal(*sel.Metric, u)).FontSize(18).FontWeight(600).TextColor(p.Foreground).FontFeatures("tnum")
				if sel.MetricDelta != nil {
					dCol := bdKeptColor(p)
					if sel.Status != "kept" {
						dCol = p.MutedForeground
					}
					ui.Text(c, bdFormatSignedDelta(*sel.MetricDelta, u)).Font(theme.FontMono).FontSize(11.5).FontWeight(500).TextColor(dCol)
				}
			})
		}

		// Hypothesis
		if sel.Hypothesis != "" {
			ui.Text(c, sel.Hypothesis).FontSize(13).LineHeight(1.45).FontWeight(500).TextColor(p.Foreground).MaxLines(3).Ellipsis("…")
		}
		if sel.Reason != "" {
			ui.Text(c, sel.Reason).FontSize(textXs).LineHeight(1.45).TextColor(p.MutedForeground).MaxLines(3).Ellipsis("…")
		}

		// Review Gate note — calm neutral surface + muted ink (never neon green paragraph)
		if sel.Review != nil {
			rvFg, rvTag := bdKeptColor(p), i18n.T("board.runs.reviewPass", "Pass")
			if !sel.Review.Pass {
				rvFg, rvTag = bdBadColor(p), i18n.T("board.runs.reviewFail", "Rework")
			}
			ui.Column(c).FillWidth().Padding(8, 10).Radius(8).Background(p.CodeBlockBg).Border(1, p.CodeBlockEdge).Gap(4).Children(func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
					ui.Text(c, i18n.T("board.runs.reviewGate", "Review Gate")).FontSize(10.5).FontWeight(600).TextColor(p.Foreground.Alpha(.8))
					ui.Box(c).Height(16).Padding(0, 5.5).Radius(4).Background(rvFg.Alpha(.14)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
						ui.Text(c, rvTag).FontSize(9.5).FontWeight(600).TextColor(rvFg).NoWrap()
					})
				})
				ui.Text(c, sel.Review.Summary).FontSize(11.5).LineHeight(1.4).TextColor(p.MutedForeground).MaxLines(2).Ellipsis("…")
			})
		}

		ui.Spacer(c).Grow(1)

		ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
			if sel.ArchiveRef != "" {
				ui.Text(c, sel.ArchiveRef).Font(theme.FontMono).FontSize(10).TextColor(p.MutedForeground.Alpha(.75)).MaxLines(1).Ellipsis("…").Grow(1).MinWidth(0)
			} else {
				ui.Spacer(c).Grow(1)
			}
			if g4Btn(c.Key("bd-att-diff"), p, g4B{v: g4Outline, sm: true, icon: bdIDiff, iconSize: 11, label: i18n.T("board.runs.diff", "Diff")}).Clicked() {
				a.bdFetchAttemptDiff(st, run.CardID, sel.ID)
			}
		})
	})
}

// bdRunsWorkspace renders the spacious 2-column asymmetric workspace:
// Left (58%): Kept | Undone attempts feed (wide rows, zero 1-char wraps!)
// Right (42%): Active Parallel Tracks + Next Ideas Queue
func (a *App) bdRunsWorkspace(c *ui.Context, p *theme.Palette, st *bdState, run *bdRunState, attempts []bdAttemptRecord, pageW float32) {
	var kept, undone []bdAttemptRecord
	for i := len(attempts) - 1; i >= 0; i-- {
		switch attempts[i].Status {
		case "kept":
			kept = append(kept, attempts[i])
		case "undone", "rework", "crash", "rejected":
			undone = append(undone, attempts[i])
		}
	}

	leftCol := func() {
		ui.Column(c.Key("bd-runs-feed")).Grow(3).MinWidth(0).Gap(10).Children(func() {
			// Section header with clean Kept | Undone segmented switch
			ui.Row(c).FillWidth().AlignItems(ui.Center).Gap(8).Children(func() {
				ui.Row(c.Key("bd-feed-seg")).Height(28).Padding(2).Radius(8).Background(p.Foreground.Alpha(.055)).Gap(2).AlignItems(ui.Center).Children(func() {
					tab := func(undoneTab bool, label string, count int, sage bool) {
						on := st.runShowUndone == undoneTab
						b := ui.ButtonBase(c.Key("feed-tab:"+label)).Height(24).Padding(0, 10).Radius(6).Gap(5).AlignItems(ui.Center).Label(label)
						fg := p.MutedForeground
						if on {
							b.Background(p.Card).Shadow(0, 1, 2, 0, ui.RGBA(0, 0, 0, .06))
							fg = p.Foreground
						} else if b.Hovered() {
							fg = p.Foreground
						}
						b.Children(func() {
							ui.Text(c, label).FontSize(textXs).FontWeight(500).TextColor(fg).NoWrap()
							cCol := p.MutedForeground
							if sage && count > 0 {
								cCol = bdKeptColor(p)
							}
							ui.Text(c, strconv.Itoa(count)).Font(theme.FontMono).FontSize(10.5).FontWeight(600).TextColor(cCol).NoWrap()
						})
						if b.Clicked() {
							st.runShowUndone = undoneTab
						}
					}
					tab(false, i18n.T("board.runs.colKept", "Kept"), len(kept), true)
					tab(true, i18n.T("board.runs.undone", "Undone"), len(undone), false)
				})
				ui.Spacer(c).Grow(1)
				if st.runShowUndone && len(undone) > 0 {
					ui.Text(c, i18n.T("board.runs.undoneCount", "{{n}} undone", "n", strconv.Itoa(len(undone)))).
						FontSize(11).TextColor(p.MutedForeground)
				}
			})

			list := kept
			if st.runShowUndone {
				list = undone
			}
			if len(list) == 0 {
				ui.Box(c).FillWidth().Padding(24, 16).Radius(10).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					msg := i18n.T("board.runs.noKeptYet", "No improvements kept yet.")
					if st.runShowUndone {
						msg = i18n.T("board.runs.noUndoneYet", "No reverted attempts.")
					}
					ui.Text(c, msg).FontSize(textXs).TextColor(p.MutedForeground)
				})
				return
			}

			for _, item := range list {
				item := item
				sel := item.ID == st.runSelAttempt
				card := ui.ButtonBase(c.Key("att-row:"+item.ID)).FillWidth().Padding(12, 14).Radius(10).
					Background(p.Card).Column().Gap(5).AlignItems(ui.Stretch).Label(item.ID)
				if sel {
					card.Border(1, p.Foreground.Alpha(.38))
				} else {
					card.Border(1, p.Border)
				}
				if card.Hovered() && !sel {
					card.Background(p.Card.Mix(p.Foreground, 0.02))
				}
				card.Children(func() {
					// Line 1: dot + #seq + Hypothesis + right-aligned metric & delta
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Children(func() {
						dotCol := p.MutedForeground.Alpha(.45)
						if item.Status == "kept" {
							dotCol = bdKeptColor(p)
						} else if item.Status == "crash" || item.Status == "rejected" {
							dotCol = bdBadColor(p)
						}
						ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(dotCol).Shrink(0)
						ui.Text(c, fmt.Sprintf("#%d", item.Seq)).Font(theme.FontMono).FontSize(11.5).FontWeight(600).TextColor(p.MutedForeground).Shrink(0)
						title := item.Hypothesis
						if title == "" {
							title = item.Reason
						}
						ui.Text(c, title).Grow(1).MinWidth(0).FontSize(13).LineHeight(1.35).FontWeight(500).TextColor(p.Foreground).MaxLines(2).Ellipsis("…")
						if item.Metric != nil && run.Verify.Metric != nil {
							u := run.Verify.Metric.Unit
							ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(c, bdFormatMetricVal(*item.Metric, u)).Font(theme.FontMono).FontSize(12).FontWeight(600).TextColor(p.Foreground).NoWrap()
								if item.MetricDelta != nil {
									dCol := p.MutedForeground
									if item.Status == "kept" {
										dCol = bdKeptColor(p)
									}
									ui.Text(c, bdFormatSignedDelta(*item.MetricDelta, u)).Font(theme.FontMono).FontSize(11).TextColor(dCol).NoWrap()
								}
							})
						}
					})
					// Line 2: subtle metadata (agent, diffstat, review/reason)
					ui.Row(c).FillWidth().Gap(10).AlignItems(ui.Center).PaddingStart(14).Children(func() {
						if item.Agent != "" {
							ui.Text(c, item.Agent).Font(theme.FontMono).FontSize(10.5).TextColor(p.MutedForeground).NoWrap()
						}
						if item.DiffStat.Files > 0 {
							ui.Row(c).Gap(4).AlignItems(ui.Center).Shrink(0).Children(func() {
								ui.Text(c, fmt.Sprintf("+%d", item.DiffStat.Insertions)).Font(theme.FontMono).FontSize(10.5).TextColor(bdKeptColor(p))
								ui.Text(c, fmt.Sprintf("−%d", item.DiffStat.Deletions)).Font(theme.FontMono).FontSize(10.5).TextColor(bdBadColor(p))
							})
						}
						note := item.Reason
						if note == "" && item.Review != nil {
							note = item.Review.Summary
						}
						if note != "" {
							ui.Text(c, note).Grow(1).MinWidth(0).FontSize(11).TextColor(p.MutedForeground.Alpha(.88)).MaxLines(1).Ellipsis("…")
						} else {
							ui.Spacer(c).Grow(1)
						}
					})
				})
				if card.Clicked() {
					a.bdFetchAttemptDiff(st, run.CardID, item.ID)
				}
			}
		})
	}

	rightCol := func() {
		ui.Column(c.Key("bd-runs-side")).Grow(2).MinWidth(280).Gap(16).Children(func() {
			// Section A: Active Parallel Tracks
			ui.Column(c.Key("bd-runs-trying")).FillWidth().Gap(8).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).PaddingStart(2).Children(func() {
					ui.Text(c, i18n.T("board.runs.colTrying", "Trying")).FontSize(12.5).FontWeight(600).TextColor(p.Foreground)
					ui.Text(c, strconv.Itoa(len(run.Tracks))).Font(theme.FontMono).FontSize(11).TextColor(p.MutedForeground)
				})
				for _, tr := range run.Tracks {
					tr := tr
					ui.Column(c.Key("tr:"+tr.ID)).FillWidth().Padding(11, 13).Radius(10).Background(p.Card).Border(1, p.Border).Gap(6).Children(func() {
						ui.Row(c).FillWidth().Gap(7).AlignItems(ui.Center).Children(func() {
							if tr.State == "editing" || tr.State == "verifying" || tr.State == "reviewing" {
								hdsWorking(c, bdKeptColor(p), 9)
							} else {
								ui.Box(c).Size(6, 6).Radius(3).Background(p.MutedForeground.Alpha(.45))
							}
							lbl := tr.Label
							if lbl == "" {
								lbl = tr.ID
							}
							ui.Text(c, lbl).Grow(1).MinWidth(0).FontSize(12.5).FontWeight(600).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
							ui.Box(c).Height(19).Padding(0, 7).Radius(5).Background(p.Secondary).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
								ui.Text(c, bdTrackStateLabel(tr.State)).FontSize(10).FontWeight(500).TextColor(p.SecondaryFg).NoWrap()
							})
						})
						if tr.Progress != nil && tr.Progress.Tool != "" {
							line := tr.Progress.Tool
							if tr.Progress.Target != "" {
								line += " · " + tr.Progress.Target
							}
							ui.Text(c, line).Font(theme.FontMono).FontSize(11).TextColor(p.Foreground.Alpha(.82)).MaxLines(1).Ellipsis("…")
						}
						if tr.Error != "" {
							ui.Text(c, tr.Error).FontSize(11).TextColor(bdBadColor(p)).MaxLines(2).Ellipsis("…")
						}
						ui.Row(c).FillWidth().Gap(6).AlignItems(ui.Center).Children(func() {
							if tr.Branch != "" {
								ui.Text(c, tr.Branch).Font(theme.FontMono).FontSize(10.5).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Grow(1).MinWidth(0)
							} else {
								ui.Spacer(c).Grow(1)
							}
							if tr.PaneID != "" {
								if g4Btn(c.Key("tr-open:"+tr.ID), p, g4B{v: g4Ghost, sm: true, icon: bdIChat, iconSize: 11, label: i18n.T("board.openChat", "Open chat")}).Clicked() {
									a.hdsOpenPane(st.host, tr.PaneID)
								}
							}
							if run.Status == "running" && tr.State == "editing" {
								if g4Btn(c.Key("tr-check:"+tr.ID), p, g4B{v: g4Outline, sm: true, label: i18n.T("board.runs.checkNow", "Verify now"), spin: st.runActing == "check"}).Clicked() {
									a.bdCheckCardRun(st, run.CardID, tr.ID)
								}
							}
						})
					})
				}
			})

			// Section B: Next Queue (unified card list + inline input)
			ui.Column(c.Key("bd-runs-next")).FillWidth().Gap(8).Children(func() {
				ui.Row(c).AlignItems(ui.Center).Gap(6).PaddingStart(2).Children(func() {
					ui.Text(c, i18n.T("board.runs.colNext", "Next")).FontSize(12.5).FontWeight(600).TextColor(p.Foreground)
					if len(run.NextQueue) > 0 {
						ui.Text(c, strconv.Itoa(len(run.NextQueue))).Font(theme.FontMono).FontSize(11).TextColor(p.MutedForeground)
					}
				})
				ui.Column(c.Key("bd-next-card")).FillWidth().Padding(11, 13).Radius(10).Background(p.Card).Border(1, p.Border).Gap(8).Children(func() {
					for idx, q := range run.NextQueue {
						q := q
						if idx > 0 {
							ui.Box(c).Height(1).FillWidth().Background(p.Border.Alpha(.55))
						}
						ui.Row(c.Key("q:"+q.ID)).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
							ui.Text(c, fmt.Sprintf("%d.", idx+1)).Font(theme.FontMono).FontSize(11).TextColor(p.MutedForeground).Padding(1, 0, 0, 0).Shrink(0)
							ui.Text(c, q.Text).Grow(1).MinWidth(0).FontSize(12.5).LineHeight(1.4).TextColor(p.Foreground).MaxLines(3).Ellipsis("…")
							g := ghostIcon{w: 18, radius: 5, icon: 10, fg: p.MutedForeground, hoverFg: p.Foreground}
							if g.build(c.Key("qrm:"+q.ID), p, bdIXClose, i18n.T("common.remove", "Remove")).Clicked() {
								a.bdRemoveQueueIdea(st, run.CardID, q.ID)
							}
						})
					}
					if len(run.NextQueue) > 0 {
						ui.Box(c).Height(1).FillWidth().Background(p.Border.Alpha(.55))
					}
					in := g3Input(c.Key("bd-next-in"), p, &st.runNewIdea, i18n.T("board.runs.addIdeaPh", "Queue next idea…"))
					if in.Submitted() {
						a.bdQueueIdea(st, run.CardID, st.runNewIdea)
					}
					if strings.TrimSpace(st.runNewIdea) != "" {
						ui.Row(c).FillWidth().Children(func() {
							ui.Spacer(c).Grow(1)
							if g4Btn(c.Key("bd-next-add"), p, g4B{v: g4Primary, sm: true, label: i18n.T("board.runs.addIdea", "Add to queue"), spin: st.runIdeaBusy}).Clicked() {
								a.bdQueueIdea(st, run.CardID, st.runNewIdea)
							}
						})
					}
				})
			})
		})
	}

	if pageW >= 860 {
		ui.Row(c.Key("bd-runs-2col")).FillWidth().Gap(16).AlignItems(ui.Start).Children(func() {
			leftCol()
			rightCol()
		})
	} else {
		ui.Column(c.Key("bd-runs-stack-2")).FillWidth().Gap(16).Children(func() {
			leftCol()
			rightCol()
		})
	}
}

// bdRunDiffDialog displays a true monospace Git Diff (with soft row highlights
// and tab expansion) plus Verification Output for any attempt (kept OR undone).
func (a *App) bdRunDiffDialog(c *ui.Context, p *theme.Palette) {
	st := a.bdSt()
	close := func() { st.runDiffOpen = false }
	bdDialog(c, p, "bd-run-diff-dlg", &st.runDiffPres, st.runDiffOpen, close, 780, func() {
		det := st.runAttemptDiff
		title := i18n.T("board.runs.diffTitle", "Attempt Diff")
		sub := ""
		if det != nil {
			title = fmt.Sprintf("#%d · %s", det.Attempt.Seq, bdAttemptStatusLabel(det.Attempt.Status))
			sub = det.Attempt.Hypothesis
			if sub == "" {
				sub = det.Attempt.Reason
			}
		}
		g4DlgHeader(c, p, title, sub)
		ui.Column(c).Gap(12).Padding(sgStep6, sgStep16).Children(func() {
			if det == nil {
				ui.Text(c, i18n.T("common.loading", "Loading…")).FontSize(textSm).TextColor(p.MutedForeground)
				return
			}
			// Monospace metadata ribbon
			att := det.Attempt
			ui.Row(c).FillWidth().Padding(7, 10).Radius(8).Background(p.CodeBlockBg).Border(1, p.CodeBlockEdge).Gap(12).AlignItems(ui.Center).Wrap().Children(func() {
				if att.Agent != "" {
					ui.Text(c, att.Agent).Font(theme.FontMono).FontSize(11).FontWeight(600).TextColor(p.Foreground)
				}
				if att.DiffStat.Files > 0 {
					ui.Row(c).Gap(5).AlignItems(ui.Center).Children(func() {
						ui.Text(c, fmt.Sprintf("+%d", att.DiffStat.Insertions)).Font(theme.FontMono).FontSize(11).FontWeight(600).TextColor(bdKeptColor(p))
						ui.Text(c, fmt.Sprintf("−%d", att.DiffStat.Deletions)).Font(theme.FontMono).FontSize(11).FontWeight(600).TextColor(bdBadColor(p))
					})
				}
				if att.ArchiveRef != "" {
					ui.Text(c, att.ArchiveRef).Font(theme.FontMono).FontSize(10.5).TextColor(p.MutedForeground)
				}
				ui.Spacer(c).Grow(1)
				if att.DurationMs > 0 {
					ui.Text(c, fmt.Sprintf("%.1fs", float64(att.DurationMs)/1000)).Font(theme.FontMono).FontSize(10.5).TextColor(p.MutedForeground)
				}
			})

			if det.Diff != "" {
				ui.Column(c).Gap(5).Children(func() {
					bdFieldLabel(c, p, i18n.T("board.runs.gitDiff", "Git Diff"))
					ui.Scroll(c.Key("bd-diff-scroll")).MaxHeight(310).Radius(8).Background(p.CodeBlockBg).Border(1, p.CodeBlockEdge).Padding(6, 0).Children(func() {
						ui.Column(c).FillWidth().Gap(0).Children(func() {
							addTint := bdKeptColor(p).Alpha(.13)
							delTint := bdBadColor(p).Alpha(.13)
							hunkTint := p.Foreground.Alpha(.045)
							for i, rawLine := range strings.Split(det.Diff, "\n") {
								if i > 400 {
									ui.Text(c, "… (truncated)").Font(theme.FontMono).FontSize(11).TextColor(p.MutedForeground).Padding(4, 12)
									break
								}
								line := strings.ReplaceAll(rawLine, "\t", "    ")
								row := ui.Row(c.Key("dl-"+strconv.Itoa(i))).FillWidth().Padding(1.5, 10).MinWidth(0)
								col := p.Foreground.Alpha(.84)
								switch {
								case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
									row.Background(addTint)
									col = bdKeptColor(p)
								case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
									row.Background(delTint)
									col = bdBadColor(p)
								case strings.HasPrefix(line, "@@"):
									row.Background(hunkTint)
									col = p.MutedForeground
								case strings.HasPrefix(line, "diff ") || strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "---") || strings.HasPrefix(line, "+++"):
									col = p.MutedForeground
								}
								row.Children(func() {
									ui.Text(c, line).Font(theme.FontMono).FontSize(11).LineHeight(1.45).TextColor(col).Selectable()
								})
							}
						})
					})
				})
			}
			if det.Log != "" {
				ui.Column(c).Gap(5).Children(func() {
					bdFieldLabel(c, p, i18n.T("board.runs.verifyLog", "Verification Output"))
					ui.Scroll(c.Key("bd-log-scroll")).MaxHeight(190).Radius(8).Background(p.CodeBlockBg).Border(1, p.CodeBlockEdge).Padding(10, 12).Children(func() {
						cleanLog := strings.ReplaceAll(det.Log, "\t", "    ")
						ui.Text(c, cleanLog).Font(theme.FontMono).FontSize(11).LineHeight(1.48).TextColor(p.Foreground.Alpha(.82)).Selectable()
					})
				})
			}
		})
		g4DlgFooter(c, func() {
			ui.Spacer(c).Grow(1)
			if g4Btn(c.Key("bd-diff-close"), p, g4B{v: g4Outline, label: i18n.T("common.close", "Close")}).Clicked() {
				close()
			}
		})
	})
}

// bdOverviewView renders cross-project active work & runs across all boards (#1141).
func (a *App) bdOverviewView(c *ui.Context, p *theme.Palette) {
	st := a.bdSt()
	root := ui.Scroll(c.Key("bd-overview")).Grow(1).MinHeight(0).FillWidth()
	if g3Mounted(root) {
		a.bdFetchOverviewOf(st)
	}
	root.Children(func() {
		ui.Column(c.Key("bd-ov-in")).FillWidth().MaxWidth(980).AlignSelf(ui.Center).Gap(18).Padding(12, 24, 32, 24).Children(func() {
			ov := st.overview
			if ov == nil {
				ui.Text(c, i18n.T("common.loading", "Loading…")).FontSize(textSm).TextColor(p.MutedForeground)
				return
			}
			ui.Text(c, i18n.T("board.overview.title", "All boards overview")).FontSize(16).FontWeight(600).TextColor(p.Foreground)

			// 4-Card Summary KPI Strip
			ui.Row(c.Key("bd-ov-kpis")).FillWidth().Gap(12).Children(func() {
				kpiCard := func(key, label string, n int, dot ui.Color) {
					ui.Column(c.Key(key)).Grow(1).MinWidth(120).Padding(13, 15).Radius(10).Background(p.Card).Border(1, p.Border).Gap(6).Children(func() {
						ui.Row(c).Gap(6).AlignItems(ui.Center).Children(func() {
							ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(dot)
							ui.Text(c, label).FontSize(11.5).TextColor(p.MutedForeground).NoWrap()
						})
						ui.Text(c, strconv.Itoa(n)).FontSize(22).LineHeight(1.1).FontWeight(600).TextColor(p.Foreground).FontFeatures("tnum")
					})
				}
				kpiCard("ov-k-runs", i18n.T("board.view.runs", "Runs"), ov.Counts.ActiveRuns, bdKeptColor(p))
				kpiCard("ov-k-ny", i18n.T("board.needsYou", "Needs you"), ov.Counts.NeedsYou, hdsOrange500)
				kpiCard("ov-k-doing", i18n.T("board.column.doing", "In progress"), ov.Counts.Doing, p.Foreground.Alpha(.55))
				kpiCard("ov-k-boards", i18n.T("board.title", "Boards"), len(ov.Boards), p.MutedForeground.Alpha(.5))
			})

			// Active Autopilot Runs
			if len(ov.Runs) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, i18n.T("board.view.runs", "Runs")).FontSize(12.5).FontWeight(600).TextColor(p.Foreground).PaddingStart(2)
					for _, rs := range ov.Runs {
						rs := rs
						row := ui.ButtonBase(c.Key("ov-run:"+rs.CardID)).FillWidth().Padding(13, 16).Radius(10).
							Background(p.Card).Border(1, p.Border).Row().Gap(12).AlignItems(ui.Center).Label(rs.CardTitle)
						row.Children(func() {
							if rs.Status == "running" {
								hdsWorking(c, bdKeptColor(p), 9)
							} else {
								ui.Box(c).Size(6.5, 6.5).Radius(3.25).Background(bdKeptColor(p))
							}
							ui.Column(c).Grow(1).MinWidth(0).Gap(2).Children(func() {
								ui.Text(c, rs.CardTitle).FontSize(13).FontWeight(500).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
								meta := fmt.Sprintf("%d/%d %s", rs.KeptCount, rs.TotalAttempts, i18n.T("board.runs.kept", "kept"))
								if rs.ActiveTracks > 0 {
									meta += fmt.Sprintf(" · %d %s", rs.ActiveTracks, i18n.T("board.autopilot.tracks", "tracks"))
								}
								ui.Text(c, meta).FontSize(11).TextColor(p.MutedForeground).FontFeatures("tnum")
							})
							if rs.MetricName != "" && rs.BestMetric != nil {
								ui.Row(c).Gap(8).AlignItems(ui.Center).Shrink(0).Children(func() {
									if rs.BaselineMetric != nil {
										ui.Text(c, bdFormatMetricVal(*rs.BaselineMetric, rs.MetricUnit)+" → "+bdFormatMetricVal(*rs.BestMetric, rs.MetricUnit)).
											Font(theme.FontMono).FontSize(12).FontWeight(600).TextColor(p.Foreground)
										if pct, ok := bdMetricDeltaPct(rs.BaselineMetric, rs.BestMetric); ok {
											ui.Box(c).Height(20).Padding(0, 7).Radius(6).Background(bdKeptColor(p).Alpha(.13)).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
												ui.Text(c, pct).Font(theme.FontMono).FontSize(11).FontWeight(600).TextColor(bdKeptColor(p))
											})
										}
									} else {
										ui.Text(c, bdFormatMetricVal(*rs.BestMetric, rs.MetricUnit)).Font(theme.FontMono).FontSize(12).FontWeight(600).TextColor(p.Foreground)
									}
								})
							}
						})
						if row.Clicked() {
							a.bdSelect(rs.BoardID)
							a.bdOpenCardRuns(st, rs.CardID)
						}
					}
				})
			}

			if len(ov.NeedsYouCards) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, i18n.T("board.needsYou", "Needs you")).FontSize(12.5).FontWeight(600).TextColor(p.Foreground).PaddingStart(2)
					for _, cd := range ov.NeedsYouCards {
						cd := cd
						row := ui.ButtonBase(c.Key("ov-ny:"+cd.ID)).FillWidth().Padding(12, 15).Radius(10).
							Background(p.Card).Border(1, p.Border).Row().Gap(10).AlignItems(ui.Center).Label(cd.Title)
						row.Children(func() {
							ui.Box(c).Size(7, 7).Radius(3.5).Background(hdsOrange500).Shrink(0)
							ui.Box(c).Height(20).Padding(0, 7).Radius(5).Background(p.Secondary).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
								ui.Text(c, cd.BoardName).Font(theme.FontMono).FontSize(10.5).TextColor(p.SecondaryFg).NoWrap()
							})
							ui.Text(c, cd.Title).Grow(1).MinWidth(0).FontSize(13).FontWeight(500).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
						})
						if row.Clicked() {
							st.view = "board"
							a.bdSelect(cd.BoardID)
						}
					}
				})
			}

			if len(ov.ActiveCards) > 0 {
				ui.Column(c).FillWidth().Gap(8).Children(func() {
					ui.Text(c, i18n.T("board.column.doing", "In progress")).FontSize(12.5).FontWeight(600).TextColor(p.Foreground).PaddingStart(2)
					for _, cd := range ov.ActiveCards {
						cd := cd
						row := ui.ButtonBase(c.Key("ov-act:"+cd.ID)).FillWidth().Padding(11, 15).Radius(10).
							Background(p.Card).Border(1, p.Border).Row().Gap(10).AlignItems(ui.Center).Label(cd.Title)
						row.Children(func() {
							hdsWorking(c, p.MutedForeground, 9)
							ui.Box(c).Height(20).Padding(0, 7).Radius(5).Background(p.Secondary).AlignItems(ui.Center).Justify(ui.Center).Shrink(0).Children(func() {
								ui.Text(c, cd.BoardName).Font(theme.FontMono).FontSize(10.5).TextColor(p.SecondaryFg).NoWrap()
							})
							ui.Text(c, cd.Title).Grow(1).MinWidth(0).FontSize(13).TextColor(p.Foreground).MaxLines(1).Ellipsis("…")
							if cd.Chat != nil && cd.Chat.Progress != nil && cd.Chat.Progress.Tool != "" {
								pl := cd.Chat.Progress.Tool
								if cd.Chat.Progress.Target != "" {
									pl += " · " + cd.Chat.Progress.Target
								}
								ui.Text(c, pl).Font(theme.FontMono).FontSize(11).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").MaxWidth(240)
							}
						})
						if row.Clicked() {
							st.view = "board"
							a.bdSelect(cd.BoardID)
						}
					}
				})
			} else if len(ov.Runs) == 0 {
				ui.Box(c).FillWidth().Padding(32).Radius(12).Background(p.Card).Border(1, p.Border).AlignItems(ui.Center).Justify(ui.Center).Children(func() {
					ui.Text(c, i18n.T("board.overview.empty", "No cards in progress across your boards.")).FontSize(textSm).TextColor(p.MutedForeground)
				})
			}
		})
	})
}

// ── Verify & Autopilot Form Helpers (for bd_dialogs.go) ─────────────

func bdFillVerifyForm(f *bdForm, v *bdVerifySpec, pol *bdAutopilotPolicy, wtBase, wtMode string) {
	f.worktreeBase = wtBase
	f.worktreeMode = wtMode
	f.verifyMode = "auto"
	if v != nil {
		f.verifyGoal = v.Goal
		f.verifyCmd = v.Command
		if strings.TrimSpace(v.Command) != "" && !v.AutoGenerated {
			f.verifyMode = "custom"
		}
		f.frozenPaths = strings.Join(v.FrozenPaths, ", ")
		f.simplicityBias = v.SimplicityBias
		f.reviewGate = v.ReviewGate != nil && v.ReviewGate.Enabled
		if v.Metric != nil {
			f.metricName = v.Metric.Name
			f.metricUnit = v.Metric.Unit
			f.metricParser = v.Metric.Parser
			f.metricPattern = v.Metric.Pattern
			f.metricDir = v.Metric.Direction
			if v.Metric.Target != nil {
				f.metricTarget = strconv.FormatFloat(*v.Metric.Target, 'f', -1, 64)
			}
		}
	}
	if pol != nil {
		f.autopilotOn = pol.Enabled
		f.keepOrRevert = pol.KeepOrRevert != nil && *pol.KeepOrRevert
		f.tracksCount = len(pol.Tracks)
		if f.tracksCount <= 0 {
			f.tracksCount = 1
		}
		f.syncMode = pol.SyncMode
		if pol.MaxAttempts > 0 {
			f.maxAttempts = strconv.Itoa(pol.MaxAttempts)
		}
		if pol.MaxWallMinutes > 0 {
			f.maxWallMin = strconv.Itoa(pol.MaxWallMinutes)
		}
		if pol.MaxCostUSD > 0 {
			f.maxCostUSD = strconv.FormatFloat(pol.MaxCostUSD, 'f', -1, 64)
		}
	}
}

func bdFormVerifySpec(f *bdForm) *bdVerifySpec {
	goal := strings.TrimSpace(f.verifyGoal)
	cmd := strings.TrimSpace(f.verifyCmd)
	if f.verifyMode == "auto" {
		cmd = ""
	}
	hasExtra := goal != "" || f.reviewGate || strings.TrimSpace(f.frozenPaths) != "" || strings.TrimSpace(f.metricName) != "" || f.simplicityBias
	if cmd == "" && !hasExtra {
		return nil
	}
	v := &bdVerifySpec{
		Goal:           goal,
		Command:        cmd,
		SimplicityBias: f.simplicityBias,
	}
	if fp := strings.TrimSpace(f.frozenPaths); fp != "" {
		for _, part := range strings.Split(fp, ",") {
			if t := strings.TrimSpace(part); t != "" {
				v.FrozenPaths = append(v.FrozenPaths, t)
			}
		}
	}
	if f.reviewGate {
		v.ReviewGate = &bdReviewSpec{Enabled: true}
	}
	if mn := strings.TrimSpace(f.metricName); mn != "" {
		dir := f.metricDir
		if dir != "higher" {
			dir = "lower"
		}
		parser := f.metricParser
		if parser == "" {
			parser = "regex"
		}
		m := &bdMetricSpec{
			Name:      mn,
			Unit:      strings.TrimSpace(f.metricUnit),
			Parser:    parser,
			Pattern:   strings.TrimSpace(f.metricPattern),
			Direction: dir,
		}
		if tgt, err := strconv.ParseFloat(strings.TrimSpace(f.metricTarget), 64); err == nil {
			m.Target = &tgt
		}
		v.Metric = m
	}
	return v
}

func bdFormAutopilotPolicy(f *bdForm) *bdAutopilotPolicy {
	if !f.autopilotOn {
		if strings.TrimSpace(f.verifyCmd) != "" || f.keepOrRevert || f.tracksCount > 1 {
			return &bdAutopilotPolicy{Enabled: false}
		}
		return nil
	}
	pol := &bdAutopilotPolicy{
		Enabled:  true,
		SyncMode: f.syncMode,
	}
	if f.keepOrRevert {
		k := true
		pol.KeepOrRevert = &k
	}
	if f.tracksCount > 1 {
		for i := 0; i < min(8, f.tracksCount); i++ {
			pol.Tracks = append(pol.Tracks, bdTrackSpec{ID: fmt.Sprintf("t%d", i+1)})
		}
	}
	if n, err := strconv.Atoi(strings.TrimSpace(f.maxAttempts)); err == nil && n > 0 {
		pol.MaxAttempts = n
	}
	if n, err := strconv.Atoi(strings.TrimSpace(f.maxWallMin)); err == nil && n > 0 {
		pol.MaxWallMinutes = n
	}
	if v, err := strconv.ParseFloat(strings.TrimSpace(f.maxCostUSD), 64); err == nil && v > 0 {
		pol.MaxCostUSD = v
	}
	return pol
}

// bdVerifyAutopilotGroups renders standard Alma Settings sGroup / sRow cards
// for Auto Verification (AI-driven by default, optional custom override) and
// Autopilot Policy (used in Board Settings Autopilot tab and Card Details).
func (a *App) bdVerifyAutopilotGroups(c *ui.Context, p *theme.Palette, st *bdState, f *bdForm, keyPrefix string, dir, boardID string) {
	a.bdFetchVerifyPresets(st, f, dir, boardID)
	mode := f.verifyMode
	if mode == "" {
		if strings.TrimSpace(f.verifyCmd) != "" {
			mode = "custom"
		} else {
			mode = "auto"
		}
		f.verifyMode = mode
	}

	sGroup(c, p, i18n.T("board.verify.groupTitle", "Auto verification"), func() {
		sRowOf(c, p, sRowSpec{
			title: i18n.T("board.verify.mode", "Verification"),
			desc: func() string {
				if mode == "auto" {
					return i18n.T("board.verify.autoDesc", "AI automatically chooses and dry-runs the right check for each task")
				}
				return i18n.T("board.verify.commandDesc", "Executed directly by the host to judge each attempt")
			}(),
			control: func() {
				opts := []selOpt{
					{value: "auto", label: i18n.T("board.verify.modeAuto", "AI Auto")},
					{value: "custom", label: i18n.T("board.verify.modeCustom", "Custom")},
				}
				if next, ok := sSegmented(c, p, keyPrefix+"-vmode", mode, opts); ok {
					f.verifyMode = next
					if next == "auto" {
						f.verifyCmd = ""
					}
				}
			},
			below: func() {
				if mode == "auto" {
					g3Input(c.Key(keyPrefix+"-verify-goal"), p, &f.verifyGoal, i18n.T("board.verify.goalPh", "Optional: describe in plain language what counts as passing"))
					ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Center).Margin(4, 0, 0, 0).Children(func() {
						if f.verifyProbeCmd != "" {
							ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 9).Radius(7).Background(p.CodeBlockBg).Border(1, p.CodeBlockEdge).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Box(c).Size(6, 6).Radius(3).Background(bdKeptColor(p)).Shrink(0)
								ui.Text(c, f.verifyProbeCmd).Font(theme.FontMono).FontSize(11).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Grow(1).MinWidth(0)
								if f.verifyProbeDurMs > 0 {
									ui.Text(c, fmt.Sprintf("%.1fs", float64(f.verifyProbeDurMs)/1000.0)).Font(theme.FontMono).FontSize(10).TextColor(p.MutedForeground).NoWrap()
								}
							})
						} else if f.verifyProbeErr != "" {
							ui.Text(c, f.verifyProbeErr).Grow(1).MinWidth(0).FontSize(11).TextColor(p.Destructive).MaxLines(1).Ellipsis("…")
						} else if len(f.verifyPresets) > 0 {
							ui.Row(c).Grow(1).MinWidth(0).Height(26).Padding(0, 9).Radius(7).Background(p.Foreground.Alpha(.03)).Border(1, p.Border).Gap(6).AlignItems(ui.Center).Children(func() {
								ui.Text(c, f.verifyPresets[0].Verify.Command).Font(theme.FontMono).FontSize(11).TextColor(p.MutedForeground).MaxLines(1).Ellipsis("…").Grow(1).MinWidth(0)
							})
						} else {
							ui.Spacer(c).Grow(1)
						}
						if g4Btn(c.Key(keyPrefix+"-ai-probe"), p, g4B{
							v: g4Outline, sm: true, spin: f.verifyProbeBusy,
							label: i18n.T("board.verify.probeBtn", "Preview & test"),
						}).Clicked() {
							a.bdProbeVerifyWithAI(st, f, dir, boardID, f.name, f.body)
						}
					})
					return
				}

				in := g3Input(c.Key(keyPrefix+"-verify-cmd"), p, &f.verifyCmd, i18n.T("board.verify.commandPh", "e.g. go test ./... or pnpm test"))
				in.Font(theme.FontMono)
				if len(f.verifyPresets) > 0 && strings.TrimSpace(f.verifyCmd) == "" {
					ui.Row(c).Gap(6).Wrap().Margin(4, 0, 0, 0).Children(func() {
						for _, pr := range f.verifyPresets {
							pr := pr
							pb := ui.ButtonBase(c.Key(keyPrefix+"-pr:"+pr.ID)).Height(22).Padding(0, 8).Radius(6).
								Background(p.Secondary).Border(1, p.Border).AlignItems(ui.Center).Label(pr.Label)
							pb.Children(func() {
								ui.Text(c, pr.Label).Font(theme.FontMono).FontSize(10.5).TextColor(p.SecondaryFg).NoWrap()
							})
							if pb.Clicked() {
								f.verifyCmd = pr.Verify.Command
								f.simplicityBias = pr.Verify.SimplicityBias
								f.frozenPaths = strings.Join(pr.Verify.FrozenPaths, ", ")
								if pr.Verify.Metric != nil {
									f.metricName = pr.Verify.Metric.Name
									f.metricUnit = pr.Verify.Metric.Unit
									f.metricParser = pr.Verify.Metric.Parser
									f.metricPattern = pr.Verify.Metric.Pattern
									f.metricDir = pr.Verify.Metric.Direction
								}
							}
						}
					})
				}
			},
		})
		if mode == "custom" {
			sRow(c, p, i18n.T("board.verify.metricShort", "Target metric"), i18n.T("board.verify.metricDesc", "Optional benchmark metric and goal"), func() {
				ui.Row(c).Gap(6).AlignItems(ui.Center).Shrink(0).Children(func() {
					in1 := g3Input(c.Key(keyPrefix+"-m-name"), p, &f.metricName, "p99_ms")
					in1.Font(theme.FontMono).Width(116)
					in2 := g3Input(c.Key(keyPrefix+"-m-tgt"), p, &f.metricTarget, "40")
					in2.Font(theme.FontMono).Width(68)
				})
			})
			sRow(c, p, i18n.T("board.verify.frozenShort", "Frozen paths"), i18n.T("board.verify.frozenDesc", "Files agents must not edit"), func() {
				in := g3Input(c.Key(keyPrefix+"-frozen"), p, &f.frozenPaths, "*_test.go, go.mod")
				in.Font(theme.FontMono).Width(190)
			})
		}
	})

	sGroup(c, p, i18n.T("board.autopilot.groupTitle", "Autopilot policy"), func() {
		apLabel := i18n.T("board.autopilot.enableShort", "Autopilot")
		sRow(c, p, apLabel, i18n.T("board.autopilot.enableDesc", "Iterate unattended until verification passes"), func() {
			if cmpSwitch(c, p, apLabel, f.autopilotOn, false) {
				f.autopilotOn = !f.autopilotOn
				if f.tracksCount <= 0 {
					f.tracksCount = 1
				}
			}
		})
		if f.autopilotOn {
			korLabel := i18n.T("board.autopilot.keepOrRevertShort", "Keep or revert")
			sRow(c, p, korLabel, i18n.T("board.autopilot.keepOrRevert", "Keep improvements, undo regressions"), func() {
				if cmpSwitch(c, p, korLabel, f.keepOrRevert, false) {
					f.keepOrRevert = !f.keepOrRevert
				}
			})
			rgLabel := i18n.T("board.autopilot.reviewGate", "Independent code review")
			sRow(c, p, rgLabel, i18n.T("board.autopilot.reviewGateDesc", "Independent reviewer checks each diff"), func() {
				if cmpSwitch(c, p, rgLabel, f.reviewGate, false) {
					f.reviewGate = !f.reviewGate
				}
			})
			sRow(c, p, i18n.T("board.autopilot.tracks", "Parallel branches"), i18n.T("board.autopilot.tracksDesc", "Explore ideas simultaneously in separate worktrees"), func() {
				if f.tracksCount < 1 {
					f.tracksCount = 1
				}
				bdStepper(c, p, keyPrefix+"-tr", &f.tracksCount, 1, 8)
			})
		}
	})
}
