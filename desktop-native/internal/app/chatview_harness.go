package app

import (
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// HarnessTimelineView: a sprint-harness mission inside the crew panel —
// phase, sprint progress and one expandable card per sprint with its
// contract criteria and evaluation attempts.

const (
	cvHarnessText10  = 10
	cvHarnessLh10    = 1.4
	cvHarnessExpand  = 300 * time.Millisecond
	cvHarnessRotate  = 200 * time.Millisecond
	cvHarnessBarDur  = 1000 * time.Millisecond
	cvHarnessAttDur  = 700 * time.Millisecond
	cvHarnessSpacing = 0.5 // tracking-wider at 10px
	cvHarnessWidest  = 1.0 // tracking-widest at 10px
)

type cvHarnessMV struct {
	title    string
	phase    string // phaseLabel, upper-cased for the badge
	phaseRaw string
	progress string // "1/3 sprints"
	active   string // "Generating: S2", or ""
	ratio    float32
	sprints  []cvHarnessSprintMV
}

type cvHarnessSprintMV struct {
	s        *api.CVHarnessSprint
	num      string // "S1"
	badge    string // "PASSED"
	sub      string // "3 criteria · 2 attempts", or ""
	contract *api.CVHarnessContract
	crit     []cvHarnessCritMV
	evals    []cvHarnessEvalMV
	run      *api.CVCrewRun // the latest run, what the card jumps to
	expandK  string
}

type cvHarnessCritMV struct{ id, desc, thr string }

type cvHarnessEvalMV struct {
	e      *api.CVHarnessEvaluation
	label  string // "Attempt 1"
	count  string // "2/3"
	ratio  float32
	grades []cvHarnessGradeMV
	key    string
}

type cvHarnessGradeMV struct{ id, feedback, score string }

func cvHarnessPhase(phase string) string {
	switch phase {
	case "planning":
		return i18n.T("chat.crew.planning", "Planning")
	case "contracting":
		return i18n.T("chat.crew.contracting", "Contracting")
	case "generating":
		return i18n.T("chat.crew.generating", "Building")
	case "evaluating":
		return i18n.T("chat.crew.evaluating", "Evaluating")
	case "completed":
		return i18n.T("chat.crew.completed", "Done")
	case "failed":
		return i18n.T("chat.crew.failed", "Failed")
	}
	return i18n.T("chat.crew.running", "Running")
}

func cvHarnessNum(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }

func cvHarnessPrepare(m *api.CVCrewMission) cvHarnessMV {
	label := cvHarnessPhase(m.CurrentPhase)
	h := cvHarnessMV{title: m.Title, phase: strings.ToUpper(label), phaseRaw: m.CurrentPhase}
	passed := 0
	latest := map[string]*api.CVCrewRun{}
	for i := range m.Runs {
		r := &m.Runs[i]
		if r.SprintID == "" {
			continue
		}
		if prev := latest[r.SprintID]; prev == nil || r.CreatedAt >= prev.CreatedAt {
			latest[r.SprintID] = r
		}
	}
	for i := range m.Sprints {
		s := &m.Sprints[i]
		if s.Status == "passed" {
			passed++
		}
		if s.Status == "active" && h.active == "" {
			h.active = label + ": S" + strconv.Itoa(s.SprintNumber)
		}
		sv := cvHarnessSprintMV{s: s, num: "S" + strconv.Itoa(s.SprintNumber), badge: strings.ToUpper(s.Status), run: latest[s.ID], expandK: "s" + s.ID}
		for j := range m.Contracts {
			ct := &m.Contracts[j]
			if ct.SprintID != s.ID {
				continue
			}
			if sv.contract == nil || (ct.Status == "agreed" && sv.contract.Status != "agreed") {
				sv.contract = ct
			}
		}
		if sv.contract != nil {
			for _, cr := range sv.contract.Criteria {
				sv.crit = append(sv.crit, cvHarnessCritMV{id: cr.ID, desc: cr.Description, thr: "≥" + cvHarnessNum(cr.Threshold)})
			}
		}
		for j := range m.Evaluations {
			e := &m.Evaluations[j]
			if e.SprintID != s.ID {
				continue
			}
			ev := cvHarnessEvalMV{e: e, key: "e" + e.ID,
				label: i18n.T("chat.crew.attempt", "Attempt") + " " + strconv.Itoa(e.AttemptNumber)}
			np := 0
			for _, g := range e.Grades {
				if g.Passed {
					np++
				}
				ev.grades = append(ev.grades, cvHarnessGradeMV{id: g.CriterionID, feedback: cvCrewTrim(g.Feedback, 100), score: cvHarnessNum(g.Score)})
			}
			ev.count = strconv.Itoa(np) + "/" + strconv.Itoa(len(e.Grades))
			if len(e.Grades) > 0 {
				ev.ratio = float32(np) / float32(len(e.Grades))
			}
			sv.evals = append(sv.evals, ev)
		}
		if n := len(sv.crit); n > 0 {
			sv.sub = i18n.Counted(strconv.Itoa(n), i18n.T("chat.crew.criteria", "criteria"))
			if k := len(sv.evals); k > 0 {
				sv.sub += " · " + strconv.Itoa(k) + " attempt"
				if k > 1 {
					sv.sub += "s"
				}
			}
		}
		h.sprints = append(h.sprints, sv)
	}
	h.progress = strconv.Itoa(passed) + "/" + strconv.Itoa(len(m.Sprints)) + " sprints"
	if len(m.Sprints) > 0 {
		h.ratio = max(float32(passed)/float32(len(m.Sprints)), 0.02)
	}
	return h
}

// cvHarnessView is HarnessTimelineView.
func (a *App) cvHarnessView(c *ui.Context, p *theme.Palette, mv *cvCrewMV) {
	h := &mv.h
	muted7 := p.MutedForeground.Alpha(0.7)
	head := ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Start).Gap(9.75)
	a.cvCrewFadeIn(c, head, 0)
	head.Children(func() {
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
			ui.Text(c, i18n.T("chat.crew.harnessMode", "Sprint Harness")).FontSize(cvCrewText11).LineHeight(cvCrewLh11).FontWeight(500).TextColor(muted7)
			ui.Text(c, h.title).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground).Margin(3.25, 0, 0, 0)
		})
		tone := p.MutedForeground
		if h.phaseRaw == "failed" {
			tone = cvCrewRed(p)
		}
		ui.Row(c).Shrink(0).Padding(3.25, 8.125).Radius(11.25).Border(1, p.Border.Alpha(0.6)).Children(func() {
			ui.Text(c, h.phase).FontSize(cvHarnessText10).LineHeight(cvHarnessLh10).FontWeight(600).LetterSpacing(cvHarnessSpacing).TextColor(tone)
		})
	})
	if len(h.sprints) > 0 {
		prog := ui.Column(c).Margin(9.75, 0, 0, 0)
		a.cvCrewFadeIn(c, prog, 100*time.Millisecond)
		prog.Children(func() {
			ui.Row(c).Justify(ui.SpaceBetween).AlignItems(ui.Baseline).Margin(0, 0, 4.875, 0).Children(func() {
				ui.Text(c, h.progress).FontSize(cvCrewText11).LineHeight(cvCrewLh11).FontWeight(500).TextColor(muted7)
				if h.active != "" {
					ui.Text(c, h.active).FontSize(cvCrewText11).LineHeight(cvCrewLh11).TextColor(p.MutedForeground)
				}
			})
			bar := ui.Box(c).Height(4.875).Radius(2.4375).Background(p.Muted.Alpha(0.4)).Clip()
			bar.Children(func() {
				w := bar.Bounds().W * h.ratio
				f := ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Radius(2.4375).Background(p.Foreground.Alpha(0.7))
				if a.crew.fresh || bar.Bounds().W == 0 {
					f.Width(f.Jump(cvCrewBarKey{}, w))
				} else {
					f.Width(f.AnimateWith(cvCrewBarKey{}, w, cvHarnessBarDur, twEaseOut))
				}
			})
		})
	}
	if len(h.sprints) > 0 {
		ui.Column(c).Margin(13, 0, 0, 0).Children(func() {
			for i := range h.sprints {
				a.cvHarnessSprint(c, p, mv, &h.sprints[i], i, i == len(h.sprints)-1)
			}
		})
	}
	if len(h.sprints) == 0 && h.phaseRaw == "planning" {
		e := ui.Row(c).Margin(13, 0, 0, 0).Justify(ui.Center).AlignItems(ui.Center).Gap(6.5).Padding(19.5, 0).Radius(13).
			Border(1, p.Border.Alpha(0.4)).BorderStyle(ui.BorderDashed)
		a.cvCrewFadeIn(c, e, 200*time.Millisecond)
		e.Children(func() {
			col := p.MutedForeground.Alpha(0.6)
			cvCrewSpin(ui.Icon(c, cvciLoader2).Size(11.375, 11.375).TextColor(col))
			ui.Text(c, i18n.T("chat.crew.planning", "Planning")+"...").FontSize(textXs).LineHeight(lhXs).TextColor(col)
		})
	}
}

// cvHarnessExpanded reads a sprint's or attempt's open state, seeding it
// as the component's useState would on mount.
func (a *App) cvHarnessSprintOpen(sv *cvHarnessSprintMV) bool {
	s := &a.crew
	if s.sprintOpen == nil {
		s.sprintOpen = map[string]bool{}
	}
	v, ok := s.sprintOpen[sv.s.ID]
	if !ok {
		v = sv.s.Status == "active"
		s.sprintOpen[sv.s.ID] = v
	}
	return v
}

func (a *App) cvHarnessAttempt(sv *cvHarnessSprintMV) int {
	s := &a.crew
	if s.attemptOpen == nil {
		s.attemptOpen = map[string]int{}
	}
	v, ok := s.attemptOpen[sv.s.ID]
	if !ok {
		v = -1
		if n := len(sv.evals); n > 0 {
			v = sv.evals[n-1].e.AttemptNumber
		}
		s.attemptOpen[sv.s.ID] = v
	}
	return v
}

// cvHarnessCollapse is the grid-rows 0fr <-> 1fr transition: the content's
// height animates over 300ms ease-out; at rest open it takes its own.
func (a *App) cvHarnessCollapse(c *ui.Context, key string, open bool, fn func()) {
	s := &a.crew
	if s.expandH == nil {
		s.expandH = map[string]float32{}
	}
	outer := ui.Column(c.Key(key)).Clip()
	v := outer.AnimateWith(cvCrewOpenKey{}, boolf(open), cvHarnessExpand, twEaseOut)
	if !open && v <= 0 {
		outer.Height(0)
		return
	}
	if !(open && v >= 1) {
		outer.Height(v * s.expandH[key])
	}
	outer.Children(func() {
		inner := ui.Column(c).Shrink(0)
		if hh := inner.Bounds().H; hh > 0 {
			s.expandH[key] = hh
		}
		inner.Children(fn)
	})
}

func cvHarnessStatus(p *theme.Palette, status string) (*ui.SVG, ui.Color) {
	switch status {
	case "passed":
		return cvciCheckCircle2, p.MutedForeground
	case "failed":
		if p.Dark {
			return cvciXCircle, ui.Hex("#c2918e")
		}
		return cvciXCircle, ui.Hex("#b17d78")
	case "active":
		return cvciLoader2, p.MutedForeground
	case "skipped":
		return cvciSkipForward, p.MutedForeground.Alpha(0.4)
	}
	return cvciClock3, p.MutedForeground.Alpha(0.6)
}

func cvHarnessBadge(p *theme.Palette, status string) ui.Color {
	switch status {
	case "failed":
		return cvCrewRed(p)
	case "pending":
		return p.MutedForeground.Alpha(0.5)
	case "skipped":
		return p.MutedForeground.Alpha(0.3)
	}
	return p.MutedForeground
}

// cvHarnessSprint is SprintCard.
func (a *App) cvHarnessSprint(c *ui.Context, p *theme.Palette, mv *cvCrewMV, sv *cvHarnessSprintMV, index int, last bool) {
	expanded := a.cvHarnessSprintOpen(sv)
	jumpLabel := i18n.T("chat.crew.jumpToWork", "View in thread")
	row := ui.Row(c.Key(sv.s.ID)).Gap(9.75).AlignItems(ui.Stretch)
	a.cvCrewFadeIn(c, row, time.Duration(index)*80*time.Millisecond)
	red := ui.Hex("#b17d78")
	row.Children(func() {
		ui.Column(c).Shrink(0).AlignItems(ui.Center).Padding(1.625, 0, 0, 0).Children(func() {
			icon, col := cvHarnessStatus(p, sv.s.Status)
			ui.Box(c).Size(iconBtn, iconBtn).Radius(iconBtn/2).Background(p.Background).Shadow(0, 0, 0, 1, p.Border.Alpha(0.6)).
				Justify(ui.Center).AlignItems(ui.Center).Children(func() {
				ic := ui.Icon(c, icon).Size(iconSize, iconSize).TextColor(col)
				if sv.s.Status == "active" {
					cvCrewSpin(ic)
				}
			})
			if !last {
				ui.Box(c).Width(1).Grow(1).Margin(3.25, 0, 0, 0).Background(p.Border.Alpha(0.5))
			}
		})
		ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Margin(0, 0, 9.75, 0).Children(func() {
			hb := ui.ButtonBase(c).AlignItems(ui.Center).Gap(9.75).Padding(6.5).Radius(cvCrewRadiusLg)
			hov := hb.Hovered()
			if hov {
				hb.Background(rowHover(p))
			}
			hb.Transition(colorFade(hoverDuration))
			var jump ui.Element
			hb.Children(func() {
				ui.Column(c).Grow(1).Shrink(1).MinWidth(0).Children(func() {
					ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
						ui.Text(c, sv.num).FontSize(cvHarnessText10).LineHeight(cvHarnessLh10).FontWeight(700).LetterSpacing(cvHarnessWidest).
							TextColor(p.MutedForeground.Alpha(0.5)).Shrink(0)
						ui.Text(c, sv.s.Title).FontSize(textSm).LineHeight(lhSm).FontWeight(600).TextColor(p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
						if sv.s.AgentID != "" {
							ui.Row(c).Shrink(0).Padding(1.625, 4.875).Radius(radiusXs).Background(p.Muted.Alpha(0.5)).Children(func() {
								ui.Text(c, sv.s.AgentID).FontSize(cvHarnessText10).LineHeight(cvHarnessLh10).FontWeight(500).TextColor(p.MutedForeground)
							})
						}
					})
					if sv.sub != "" {
						ui.Text(c, sv.sub).FontSize(cvCrewText11).LineHeight(cvCrewLh11).TextColor(p.MutedForeground.Alpha(0.7)).Margin(1.625, 0, 0, 0)
					}
				})
				jump = ui.ButtonBase(c).Shrink(0).Padding(3.25).Radius(radiusXs).Label(jumpLabel)
				jh := jump.Hovered()
				fg := p.MutedForeground.Alpha(0.5)
				if jh {
					jump.Background(p.Muted.Alpha(0.6))
					fg = p.Foreground
				}
				jump.Opacity(fadeValue(jump, cvCrewFadeKey{}, boolf(hov), hoverDuration)).Transition(colorFade(hoverDuration))
				jump.Children(func() {
					ui.Icon(c, cvciArrowUpRight).Size(11.375, 11.375).TextColor(fg)
				})
				ui.Row(c).Shrink(0).Padding(1.625, 6.5).Radius(9.625).Border(1, p.Border.Alpha(0.5)).Children(func() {
					ui.Text(c, sv.badge).FontSize(cvHarnessText10).LineHeight(cvHarnessLh10).FontWeight(600).LetterSpacing(cvHarnessSpacing).
						TextColor(cvHarnessBadge(p, sv.s.Status))
				})
				ch := ui.Icon(c, cvciChevronDown).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(0.5))
				ch.Rotate(ch.AnimateWith(cvCrewRotKey{}, -90*(1-boolf(expanded)), cvHarnessRotate, twDefault))
			})
			switch {
			case jump.Valid() && jump.Clicked():
				a.cvCrewJump(mv.m, sv.run)
			case hb.Clicked():
				a.crew.sprintOpen[sv.s.ID] = !expanded
			}
			a.cvHarnessCollapse(c, sv.expandK, expanded, func() {
				ui.Column(c).Margin(3.25, 0, 0, 0).Padding(6.5, 6.5, 0, 6.5).Gap(9.75).Children(func() {
					if len(sv.crit) > 0 {
						ui.Column(c).Children(func() {
							cvHarnessSection(c, p, cvciTarget, i18n.T("chat.crew.contract", "Contract"))
							ui.Column(c).Gap(3.25).Children(func() {
								for k := range sv.crit {
									cr := &sv.crit[k]
									r := ui.ButtonBase(c.Key(cr.id)).AlignItems(ui.Start).Gap(6.5).Radius(radiusMd).Padding(1.625, 3.25).Label(jumpLabel)
									if r.Hovered() {
										r.Background(rowHover(p))
									}
									r.Transition(colorFade(hoverDuration))
									r.Children(func() {
										ui.Text(c, cr.id).Font(theme.FontMono).FontSize(cvCrewText11).LineHeight(cvCrewLh11).FontWeight(600).TextColor(p.MutedForeground).Shrink(0)
										ui.Text(c, cr.desc).FontSize(cvCrewText11).LineHeight(cvCrewLh11).TextColor(p.MutedForeground.Alpha(0.8)).Grow(1).Shrink(1).MinWidth(0)
										ui.Text(c, cr.thr).FontSize(cvCrewText11).LineHeight(cvCrewLh11).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(0.5)).Shrink(0)
									})
									if r.Clicked() {
										a.cvCrewJump(mv.m, sv.run)
									}
								}
							})
						})
					}
					if len(sv.evals) > 0 {
						open := a.cvHarnessAttempt(sv)
						ui.Column(c).Children(func() {
							cvHarnessSection(c, p, cvciFileText, i18n.T("chat.crew.evaluation", "Evaluations"))
							ui.Column(c).Gap(4.875).Children(func() {
								for k := range sv.evals {
									ev := &sv.evals[k]
									a.cvHarnessAttemptCard(c, p, sv, ev, open == ev.e.AttemptNumber, red)
								}
							})
						})
					}
					if sv.s.Status == "active" && len(sv.evals) == 0 {
						ui.Row(c).Gap(6.5).AlignItems(ui.Center).Children(func() {
							cvCrewSpin(ui.Icon(c, cvciLoader2).Size(9.75, 9.75).TextColor(p.MutedForeground))
							ui.Text(c, i18n.T("chat.crew.generating", "Building")+"...").FontSize(cvCrewText11).LineHeight(cvCrewLh11).TextColor(p.MutedForeground)
						})
					}
				})
			})
		})
	})
}

func cvHarnessSection(c *ui.Context, p *theme.Palette, icon *ui.SVG, label string) {
	col := p.MutedForeground.Alpha(0.5)
	ui.Row(c).Gap(4.875).AlignItems(ui.Center).Margin(0, 0, 4.875, 0).Children(func() {
		ui.Icon(c, icon).Size(9.75, 9.75).TextColor(col)
		ui.Text(c, strings.ToUpper(label)).FontSize(cvHarnessText10).LineHeight(cvHarnessLh10).FontWeight(700).LetterSpacing(cvHarnessWidest).TextColor(col)
	})
}

// cvHarnessAttemptCard is SprintAttemptCard.
func (a *App) cvHarnessAttemptCard(c *ui.Context, p *theme.Palette, sv *cvHarnessSprintMV, ev *cvHarnessEvalMV, expanded bool, red ui.Color) {
	ui.Column(c.Key(ev.key)).Children(func() {
		b := ui.ButtonBase(c).AlignItems(ui.Center).Gap(8.125).Padding(4.875, 3.25).Radius(radiusMd)
		if b.Hovered() {
			b.Background(rowHover(p))
		}
		b.Transition(colorFade(hoverDuration))
		b.Children(func() {
			ch := ui.Icon(c, cvciChevronRight).Size(9.75, 9.75).TextColor(p.MutedForeground).Shrink(0)
			ch.Rotate(ch.AnimateWith(cvCrewRotKey{}, 90*boolf(expanded), cvHarnessRotate, twDefault))
			ui.Text(c, ev.label).FontSize(textXs).LineHeight(lhXs).FontWeight(500).TextColor(p.Foreground)
			bar := ui.Box(c).Grow(1).Height(4.875).Margin(0, 3.25).Radius(2.4375).Background(p.Muted.Alpha(0.5)).Clip()
			bar.Children(func() {
				w := bar.Bounds().W * ev.ratio
				fill := p.MutedForeground.Alpha(0.4)
				if ev.e.OverallPassed {
					fill = p.Foreground.Alpha(0.6)
				}
				f := ui.Box(c).Absolute().Left(0).Top(0).Bottom(0).Radius(2.4375).Background(fill)
				if a.crew.fresh || bar.Bounds().W == 0 {
					f.Width(f.Jump(cvCrewBarKey{}, w))
				} else {
					f.Width(f.AnimateWith(cvCrewBarKey{}, w, cvHarnessAttDur, twEaseOut))
				}
			})
			ui.Text(c, ev.count).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground)
			if ev.e.OverallPassed {
				ui.Icon(c, cvciCheckCircle2).Size(11.375, 11.375).TextColor(p.MutedForeground.Alpha(0.6))
			} else {
				ui.Icon(c, cvciXCircle).Size(11.375, 11.375).TextColor(red)
			}
		})
		if b.Clicked() {
			if expanded {
				a.crew.attemptOpen[sv.s.ID] = -1
			} else {
				a.crew.attemptOpen[sv.s.ID] = ev.e.AttemptNumber
			}
		}
		a.cvHarnessCollapse(c, ev.key, expanded, func() {
			ui.Column(c).Padding(3.25, 0, 3.25, 22).Gap(1.625).Children(func() {
				for k := range ev.grades {
					g := &ev.grades[k]
					ui.Row(c).Gap(6.5).Padding(1.625, 0).AlignItems(ui.Center).Children(func() {
						if ev.e.Grades[k].Passed {
							ui.Icon(c, cvciCheckCircle2).Size(9.75, 9.75).TextColor(p.MutedForeground.Alpha(0.6)).Shrink(0)
						} else {
							ui.Icon(c, cvciXCircle).Size(9.75, 9.75).TextColor(red).Shrink(0)
						}
						ui.Text(c, g.id).Font(theme.FontMono).FontSize(cvCrewText11).LineHeight(cvCrewLh11).FontWeight(500).TextColor(p.MutedForeground)
						ui.Text(c, g.feedback).FontSize(cvCrewText11).LineHeight(cvCrewLh11).TextColor(p.MutedForeground.Alpha(0.7)).
							Grow(1).Shrink(1).MinWidth(0).MaxLines(1).Ellipsis("…")
						ui.Text(c, g.score).FontSize(cvCrewText11).LineHeight(cvCrewLh11).FontWeight(500).FontFeatures("tnum").TextColor(p.Foreground.Alpha(0.8)).Shrink(0)
					})
				}
				if s := ev.e.FeedbackSummary; s != "" {
					// mt-1.5 collapses with the last grade's space-y-0.5 margin.
					ui.Text(c, s).FontSize(cvCrewText11).LineHeight(13.0/cvCrewText11).Italic().TextColor(p.MutedForeground.Alpha(0.8)).Margin(4.875-1.625, 0, 0, 0)
				}
			})
		})
	})
}
