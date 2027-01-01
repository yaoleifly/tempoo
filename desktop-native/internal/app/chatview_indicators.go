package app

import (
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The chat view's indicators above the composer: TodoListIndicator,
// PlanWeaveIndicator, GoalLoopIndicator and FocusActivityCard (the
// banners and the suggestion dialog are chatview_banners.go).

// cvIndPulseStill holds every animate-pulse at opacity .5 (the e2e shots;
// Electron's CSS pulse runs on its own clock).
var cvIndPulseStill bool

const (
	cvIndPlanDedupe = 5 * time.Second  // useSWR dedupingInterval
	cvIndGLPoll     = 10 * time.Second // refreshInterval
	cvIndGLDedupe   = 3 * time.Second
	cvIndCollapseD  = 200 * time.Millisecond
)

var (
	cvIndCollapseEase = ui.CubicBezier(.33, 1, .68, 1)
	cvIndPulseEase    = ui.Bounce(ui.CubicBezier(.4, 0, .6, 1))
)

type (
	cvIndMountKey   struct{}
	cvIndGLMountKey struct{}
	cvIndSpinKey    struct{}
	cvIndPulseKey   struct{}
	cvIndChevKey    struct{}
	cvIndColHKey    struct{}
	cvIndColOKey    struct{}
	cvIndColStKey   struct{}
)

// cvIndT is one thread's indicator and banner state.
type cvIndT struct {
	// useThreadTodos: the TodoWrite parts' list, and the realtime one.
	sig      [3]int
	msgCount int
	msgTodos []api.CVIndTodo
	rt       []api.CVIndTodo
	hasRT    bool

	todoOpen, todoAll, todoSeen bool
	planOpen, planAll, planSeen bool

	// The step each open list last brought into view ("" while closed).
	todoAt, planStep string

	plan     *api.CVIndPlan
	planAt   int64
	planBusy bool

	goal   *api.CVIndGoal
	loop   *api.CVIndLoop
	glAt   int64
	glBusy bool
	// The poll's next fetch is armed (cvIndGLArm), and the frame that last
	// showed the indicator: the poll runs while it shows, off the build.
	glArmed bool
	glSeen  uint64

	editing   bool
	editFocus bool
	editDraft string

	recipes []api.CVBannerRecipe
	sugg    *api.CVBannerSuggestion
	dlgOpen bool
	dlgPres presence
	dlg     cvSuggDlg
}

type cvIndState struct {
	th      map[string]*cvIndT
	cleared map[string]bool // clearTodos' global cleared set
}

var cvIndStates = map[*App]*cvIndState{}

func (a *App) cvInd() *cvIndState {
	s := cvIndStates[a]
	if s == nil {
		s = &cvIndState{th: map[string]*cvIndT{}, cleared: map[string]bool{}}
		cvIndStates[a] = s
	}
	return s
}

func (a *App) cvIndThread(id string) *cvIndT {
	s := a.cvInd()
	t := s.th[id]
	if t == nil {
		t = &cvIndT{}
		s.th[id] = t
	}
	return t
}

// cvIndAbove builds what Chat.tsx stacks over the composer, in its order:
// the plan, the todo list, the recipe banner and the project suggestion
// banner (with its dialog).
func (a *App) cvIndAbove(c *ui.Context, p *theme.Palette, ts *threadState) {
	if ts == nil || ts.id == "" {
		return
	}
	id := ts.id
	t := a.cvIndThread(id)
	w := ui.Column(c.Key("cvind-" + id)).Shrink(0)
	mounted := false
	ui.Local(w, cvIndMountKey{}, func() bool { mounted = true; return true })
	if mounted {
		a.cvIndMount(id, t)
	}
	w.Children(func() {
		generating := a.generating[id]
		if t.plan != nil && t.plan.Exists && t.plan.Progress.Total > 0 {
			a.cvPlanWeave(c, p, t, generating)
		}
		if todos := a.cvIndTodos(ts, t); len(todos) > 0 {
			a.cvTodoList(c, p, id, t, todos, generating)
		}
		a.cvRecipeBanner(c, p, id, t)
		a.cvSuggestionBanner(c, p, id, t)
		a.ssBanner(c, p, id)   // ss_scheduled_send.go: Sends “继续” at 15:00 · Send now
		a.ux28Banner(c, p, id) // ux28_snooze.go: Snoozed until … · Wake now
		a.ux38Banner(c, p, id) // ux38_archive.go: Archived · Unarchive
		a.bgRunBanner(c, p, id) // ux_bg_runs.go: Background session · Keep in sidebar
	})
}

// cvIndMount is the components' thread-entry effects: the realtime todos
// and the banners reset, and every source refetches.
func (a *App) cvIndMount(id string, t *cvIndT) {
	t.rt, t.hasRT = nil, false
	t.todoSeen, t.planSeen = false, false
	t.todoAt, t.planStep = "", ""
	t.recipes, t.sugg, t.dlgOpen = nil, nil, false
	a.cvIndFetchPlan(id, false)
	a.cvBannerFetch(id)
}

// ---- useThreadTodos ----

// cvIndTodoSig is a cheap fingerprint of the thread's TodoWrite parts, so
// the list is decoded only when one of them changes.
func cvIndTodoSig(msgs []api.Message) [3]int {
	var n, size int
	for i := range msgs {
		if msgs[i].Role() != "assistant" {
			continue
		}
		for j := range msgs[i].Message.Parts {
			pt := &msgs[i].Message.Parts[j]
			if pt.Type == "tool-TodoWrite" {
				n++
				size += len(pt.Input)*31 + len(pt.Output)
			}
		}
	}
	return [3]int{len(msgs), n, size}
}

// cvIndTodosOf is the newest assistant TodoWrite part's todos (output's,
// else input's), the way useThreadTodos scans.
func cvIndTodosOf(msgs []api.Message) []api.CVIndTodo {
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role() != "assistant" {
			continue
		}
		parts := msgs[i].Message.Parts
		for j := len(parts) - 1; j >= 0; j-- {
			if parts[j].Type != "tool-TodoWrite" {
				continue
			}
			var v struct {
				Todos []api.CVIndTodo `json:"todos"`
			}
			if len(parts[j].Output) > 0 && json.Unmarshal(parts[j].Output, &v) == nil && len(v.Todos) > 0 {
				return v.Todos
			}
			v.Todos = nil
			if len(parts[j].Input) > 0 && json.Unmarshal(parts[j].Input, &v) == nil && len(v.Todos) > 0 {
				return v.Todos
			}
		}
	}
	return nil
}

func (a *App) cvIndTodos(ts *threadState, t *cvIndT) []api.CVIndTodo {
	var msgs []api.Message
	if ts.data != nil {
		msgs = a.shownMsgs(ts)
	}
	if sig := cvIndTodoSig(msgs); sig != t.sig {
		t.sig = sig
		next := cvIndTodosOf(msgs)
		// A new TodoWrite part (or message) supersedes the realtime list.
		if (len(msgs) != t.msgCount || len(next) != len(t.msgTodos)) && len(next) > 0 {
			t.rt, t.hasRT = nil, false
		}
		t.msgCount, t.msgTodos = len(msgs), next
	}
	if a.cvInd().cleared[ts.id] {
		return nil
	}
	if t.hasRT {
		return t.rt
	}
	return t.msgTodos
}

// ---- shared pieces ----

// cvIndSpin is a Loader2 turning as animate-spin does.
func cvIndSpin(c *ui.Context, p *theme.Palette, size float32) {
	ic := ui.Icon(c, cviiLoaderCircle).Size(size, size).TextColor(p.MutedForeground).Shrink(0)
	if !cvCrewSpinStill {
		ic.Spinning(cvIndSpinKey{}, time.Second)
	}
}

// cvIndPulse is animate-pulse: opacity 1 -> .5 -> 1 over 2s, painted
// alone (d1PaintPulse), not built.
func cvIndPulse(c *ui.Context, e ui.Element) {
	if cvIndPulseStill {
		e.Opacity(0.5)
		return
	}
	d1PaintPulse(c, e, cvIndPulseKey{}, d1AnimatePulse(cvIndPulseEase))
}

// cvIndChevron is ChevronUp turned 180° while collapsed on mcSpringSnappy.
func cvIndChevron(c *ui.Context, p *theme.Palette, expanded bool) {
	ch := ui.Icon(c, cviiChevronUp).Size(13, 13).TextColor(p.MutedForeground).Shrink(0)
	mcChevron(c, ch, !expanded)
}

type cvIndColSt struct {
	h      float32
	open   bool
	moving bool
}

// cvIndCollapse reveals or hides a card body between height 0 and auto using
// mcSpringSoft with an asymmetric fade so rapid toggles stay continuous.
func cvIndCollapse(c *ui.Context, key string, open bool, fn func()) {
	outer := ui.Column(c.Key(key)).Shrink(0).Clip()
	st := ui.Local(outer, cvIndColStKey{}, func() cvIndColSt { return cvIndColSt{open: open} })
	if st.open != open {
		st.open, st.moving = open, true
	}
	var inner ui.Element
	outer.Children(func() {
		inner = ui.Column(c).Shrink(0)
		inner.Children(fn)
	})
	if h := inner.LayoutBounds().H; h > 0 {
		st.h = h
	}
	target, op := st.h*boolf(open), boolf(open)
	snap := !st.moving || c.Preferences().ReduceMotion || w3On()
	if snap {
		outer.Jump(cvIndColHKey{}, target)
		outer.Jump(cvIndColOKey{}, op)
		st.moving = false
		if !open {
			outer.Height(0).Opacity(0)
		}
		return
	}
	od := 130 * time.Millisecond
	if open {
		od = 200 * time.Millisecond
	}
	h := outer.Spring(cvIndColHKey{}, target, mcSpringSoft)
	o := outer.AnimateWith(cvIndColOKey{}, op, od, hdcEaseOut)
	outer.Height(max(0, h)).Opacity(min(max(o, 0), 1))
	if st.h > 0 && h < st.h {
		inner.Translate(0, -3*(1-min(max(h/st.h, 0), 1)))
	}
	if outer.Settled(cvIndColHKey{}) && outer.Settled(cvIndColOKey{}) {
		st.moving = false
	}
}

// cvIndListMax is the most an open list takes over the composer: a plan of
// a hundred steps scrolls in it, and the chat keeps the rest of the window.
func cvIndListMax(c *ui.Context) float32 {
	_, wh := c.Size()
	return min(max(wh*0.32, 96), 300)
}

// cvIndAhead is how many steps after the current one come into view with
// it.
const cvIndAhead = 2

// cvIndBring is whether an open list has a new current step to bring into
// view: on opening, and as the work moves on, but not under the pointer of
// someone reading the list.
func cvIndBring(at *string, open bool, cur string, list ui.Element) bool {
	if !open {
		*at = ""
		return false
	}
	if cur == "" || cur == *at || (*at != "" && list.Hovered()) {
		return false
	}
	*at = cur
	return true
}

// cvIndCard is rounded-lg border border-border/50 bg-muted/30
// overflow-hidden mb-2.
func cvIndCard(c *ui.Context, p *theme.Palette, key string) ui.Element {
	return ui.Column(c.Key(key)).Shrink(0).Radius(8.125).Border(1, p.Border.Alpha(0.5)).Background(p.Muted.Alpha(0.3)).
		Clip().Margin(0, 0, 6.5, 0)
}

func cvIndText(c *ui.Context, s string, size, lh float32, col ui.Color) ui.Element {
	return ui.Text(c, s).FontSize(size).LineHeight(lh / size).TextColor(col)
}

// ---- TodoListIndicator ----

func (a *App) cvTodoList(c *ui.Context, p *theme.Palette, id string, t *cvIndT, todos []api.CVIndTodo, generating bool) {
	done, at := 0, -1
	var current *api.CVIndTodo
	for i := range todos {
		switch todos[i].Status {
		case "completed":
			done++
		case "in_progress":
			if current == nil {
				current, at = &todos[i], i
			}
		}
	}
	all := done == len(todos)
	// useState(!allCompleted) + the effect re-running on allCompleted.
	if !t.todoSeen || t.todoAll != all {
		t.todoSeen, t.todoAll, t.todoOpen = true, all, !all
	}
	open := t.todoOpen
	cvIndCard(c, p, "cvind-todo").Children(func() {
		ui.Row(c).AlignItems(ui.Center).Justify(ui.SpaceBetween).Padding(9.75, 13).Children(func() {
			b := ui.ButtonBase(c.Key("cvind-todo-head")).Grow(1).Shrink(1).MinWidth(0).AlignItems(ui.Center).Justify(ui.Start).
				Margin(0, -6.5).Padding(3.25, 6.5).Radius(3.25).Label(i18n.T("chat.todo.progress", "{{completed}} out of {{total}} tasks completed",
				"completed", strconv.Itoa(done), "total", strconv.Itoa(len(todos))))
			if b.Hovered() {
				b.Background(rowHover(p))
			}
			b.Transition(colorFade(hoverDuration))
			if b.Clicked() {
				t.todoOpen = !t.todoOpen
			}
			b.Children(func() {
				if !open && current != nil {
					ui.Row(c).AlignItems(ui.Center).Gap(8.125).MinWidth(0).Shrink(1).Children(func() {
						if generating {
							cvIndSpin(c, p, 13)
						} else {
							ui.Icon(c, cviiCircle).Size(13, 13).TextColor(p.MutedForeground.Alpha(0.5)).Shrink(0)
						}
						s := current.ActiveForm
						if s == "" {
							s = current.Content
						}
						lbl := cvIndText(c.Key("cur"), s, textSm, 16.25, p.Foreground).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
						mcBlurSettle(c, lbl, s, true)
						mgRoll(c, "todo-ratio", "("+strconv.Itoa(done)+"/"+strconv.Itoa(len(todos))+")", textSm, 16.25/textSm, p.MutedForeground)
					})
					return
				}
				ui.Row(c).AlignItems(ui.Center).Gap(8).Children(func() {
					cvIndChevron(c, p, open)
					progText := i18n.T("chat.todo.progress", "{{completed}} out of {{total}} tasks completed",
						"completed", strconv.Itoa(done), "total", strconv.Itoa(len(todos)))
					mgRoll(c, "todo-prog", progText, textSm, 16.25/textSm, p.Foreground)
				})
			})
			ui.Row(c).AlignItems(ui.Center).Gap(6.5).Margin(0, 0, 0, 6.5).Shrink(0).Children(func() {
				trackA := float32(0.20)
				if p.Dark {
					trackA = 0.24
				}
				mcProgressRing(c, "todo-ring", 16, done, len(todos), p.Foreground.Alpha(trackA), p.Foreground.Alpha(0.84), msgGreen(p))
				x := ui.ButtonBase(c.Key("cvind-todo-clear")).Size(19.5, 19.5).Radius(3.25).Justify(ui.Center).AlignItems(ui.Center).
					Shrink(0).Label(i18n.T("chat.todo.clear", "Clear todo list")).Tooltip(i18n.T("chat.todo.clear", "Clear todo list"))
				fg := p.MutedForeground
				if x.Hovered() {
					x.Background(rowHover(p))
					fg = p.Foreground
				}
				x.Transition(colorFade(hoverDuration))
				x.Children(func() { ui.Icon(c, cviiX).Size(13, 13).TextColor(fg) })
				if x.Clicked() {
					a.cvInd().cleared[id] = true
				}
			})
		})
		cvIndCollapse(c, "cvind-todo-list", open, func() {
			list := ui.Scroll(c.Key("cvind-todo-sc")).MaxHeight(cvIndListMax(c)).Padding(0, 9.75, 9.75, 9.75).Gap(2.5)
			cur := ""
			if at >= 0 {
				cur = strconv.Itoa(at)
			}
			bring := cvIndBring(&t.todoAt, open, cur, list)
			list.Children(func() {
				for i := range todos {
					td := &todos[i]
					active := td.Status == "in_progress"
					row := ui.Row(c.Key(i)).AlignItems(ui.Start).Gap(6.5).Padding(3, 5).Radius(radiusSm).Shrink(0)
					if bring && (i == at || i == min(at+cvIndAhead, len(todos)-1)) {
						row.ScrollIntoView()
					}
					if active {
						row.Background(p.Foreground.Alpha(0.045))
					}
					row.Transition(colorFade(hoverDuration))
					row.Children(func() {
						col, s := p.MutedForeground, td.Content
						icon, iconCol, spin := cviiCircle, p.MutedForeground.Alpha(0.5), time.Duration(0)
						switch td.Status {
						case "completed":
							icon, iconCol = cviiCircleCheck, msgGreen(p)
						case "in_progress":
							if generating {
								icon, iconCol = cviiLoaderCircle, p.MutedForeground
								if !cvCrewSpinStill {
									spin = time.Second
								}
							}
							col = p.Foreground
							if td.ActiveForm != "" {
								s = td.ActiveForm
							}
						}
						mcIconSwap(c, "st", icon, 13, iconCol, 0, 0, spin)
						tx := cvIndText(c, s, textSm, textSm*1.25, col).Shrink(1)
						if td.Status == "completed" {
							tx.Strikethrough()
						}
					})
				}
			})
		})
	})
}

// ---- PlanWeaveIndicator ----

func (a *App) cvIndFetchPlan(id string, force bool) {
	t := a.cvIndThread(id)
	if t.planBusy || (!force && t.planAt > 0 && nowMs()-t.planAt < cvIndPlanDedupe.Milliseconds()) {
		return
	}
	t.planBusy = true
	go func() {
		pl, err := a.client.CVIndPlan(a.ctx, id)
		a.update(func() {
			t.planBusy = false
			if err != nil {
				return
			}
			t.plan, t.planAt = pl, nowMs()
		})
	}()
}

func cvIndAmber(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#d3bb93")
	}
	return ui.Hex("#cba887")
}

func cvIndRed(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#c28e8b").Alpha(0.7)
	}
	return ui.Hex("#b37c77").Alpha(0.8)
}

func (a *App) cvPlanWeave(c *ui.Context, p *theme.Palette, t *cvIndT, generating bool) {
	pl := t.plan
	done, total := pl.Progress.Done, pl.Progress.Total
	all := total > 0 && done == total
	if !t.planSeen || t.planAll != all {
		t.planSeen, t.planAll, t.planOpen = true, all, !all
	}
	open := t.planOpen
	current := ""
	if pl.Current != nil {
		if pl.Current.Kind == "feedback" {
			if pl.OpenFeedback != nil {
				current = i18n.T("chat.plan.rework", "Reworking feedback from {{ref}}", "ref", pl.OpenFeedback.SourceRef)
			}
		} else {
			current = pl.Current.ID
		outer:
			for i := range pl.Tasks {
				for j := range pl.Tasks[i].Blocks {
					if pl.Tasks[i].Blocks[j].Ref == pl.Current.ID {
						current = pl.Tasks[i].Blocks[j].Title
						break outer
					}
				}
			}
		}
	}
	cvIndCard(c, p, "cvind-plan").Children(func() {
		b := ui.ButtonBase(c.Key("cvind-plan-head")).AlignItems(ui.Center).Justify(ui.SpaceBetween).Padding(9.75, 13).Label(pl.Title)
		if b.Hovered() {
			b.Background(rowHover(p))
		}
		b.Transition(colorFade(hoverDuration))
		if b.Clicked() {
			t.planOpen = !t.planOpen
		}
		b.Children(func() {
			ui.Row(c).AlignItems(ui.Center).Gap(8.125).MinWidth(0).Shrink(1).Children(func() {
				ui.Icon(c, cviiWaypoints).Size(13, 13).TextColor(p.MutedForeground).Shrink(0)
				head := pl.Title
				weight := 500
				if !open && current != "" {
					head, weight = current, 400
				}
				lbl := cvIndText(c.Key("plan-lbl"), head, textSm, 16.25, p.Foreground).FontWeight(weight).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
				mcBlurSettle(c, lbl, head, true)
				mgRoll(c, "plan-ratio", "("+strconv.Itoa(done)+"/"+strconv.Itoa(total)+")", textSm, 16.25/textSm, p.MutedForeground)
			})
			ui.Row(c).AlignItems(ui.Center).Gap(6.5).Shrink(0).Children(func() {
				trackA := float32(0.20)
				if p.Dark {
					trackA = 0.24
				}
				mcProgressRing(c, "plan-ring", 16, done, total, p.Foreground.Alpha(trackA), p.Foreground.Alpha(0.84), msgGreen(p))
				cvIndChevron(c, p, open)
			})
		})
		if fb := pl.OpenFeedback; fb != nil {
			fg := ui.Hex("#b28a71")
			if p.Dark {
				fg = ui.Hex("#d3bb93").Alpha(0.9)
			}
			ui.Row(c).AlignItems(ui.Center).Gap(6.5).Padding(4.875, 13).BorderWidth(1, 0, 0, 0).BorderColor(p.Border.Alpha(0.3)).
				Background(ui.Hex("#cba887").Alpha(0.1)).Children(func() {
				ui.Icon(c, cviiTriangleAlert).Size(11.375, 11.375).TextColor(fg).Shrink(0)
				cvIndText(c, i18n.T("chat.plan.feedbackOpen", "Rework requested by review {{ref}}", "ref", fb.SourceRef), textXs, 13, fg).
					MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
			})
		}
		cvIndCollapse(c, "cvind-plan-graph", open, func() {
			list := ui.Scroll(c.Key("cvind-plan-sc")).MaxHeight(cvIndListMax(c)).Padding(3.25, 13, 9.75, 13).Gap(9.75)
			cur := ""
			if pl.Current != nil {
				cur = pl.Current.ID
			}
			var bring [2]*api.CVIndPlanBlock
			if cvIndBring(&t.planStep, open, cur, list) {
				bring = cvPlanNear(pl, cur)
			}
			list.Children(func() {
				for i := range pl.Tasks {
					a.cvPlanTask(c, p, &pl.Tasks[i], generating, bring)
				}
			})
		})
	})
}

// cvPlanNear is the plan's step ref and the one cvIndAhead after it (the
// last, when it has fewer), across its tasks.
func cvPlanNear(pl *api.CVIndPlan, ref string) (near [2]*api.CVIndPlanBlock) {
	left := -1
	for i := range pl.Tasks {
		for j := range pl.Tasks[i].Blocks {
			bl := &pl.Tasks[i].Blocks[j]
			switch {
			case left < 0 && bl.Ref == ref:
				near[0], left = bl, cvIndAhead
			case left > 0:
				near[1] = bl
				left--
			}
		}
	}
	return near
}

func (a *App) cvPlanTask(c *ui.Context, p *theme.Palette, task *api.CVIndPlanTask, generating bool, bring [2]*api.CVIndPlanBlock) {
	ui.Column(c).Shrink(0).Children(func() {
		ui.Row(c).AlignItems(ui.Center).Gap(6.5).Margin(0, 0, 4.875, 0).Children(func() {
			dot := ui.Box(c).Size(4.875, 4.875).Radius(2.4375).Shrink(0)
			switch task.Status {
			case "done":
				dot.Background(p.Primary)
			case "in_progress":
				dot.Background(ui.Hex("#cba887").Alpha(0.8))
				cvIndPulse(c, dot)
			case "ready":
				dot.Background(p.MutedForeground.Alpha(0.6))
			default:
				dot.Background(p.MutedForeground.Alpha(0.25))
			}
			fg := p.Foreground
			if task.Status == "pending" {
				fg = p.MutedForeground
			}
			cvIndText(c, task.Title, textSm, 16.25, fg).FontWeight(500).MaxLines(1).Ellipsis("…").Shrink(1).MinWidth(0)
			if len(task.Deps) > 0 && task.Status == "pending" {
				cvIndText(c, i18n.T("chat.plan.after", "after {{deps}}", "deps", strings.Join(task.Deps, ", ")), textXs, 13, p.MutedForeground.Alpha(0.6)).Shrink(0)
			}
		})
		ui.Column(c).Padding(0, 0, 0, 11.375).Gap(4.875).Children(func() {
			for j := range task.Blocks {
				row := a.cvPlanBlock(c, p, &task.Blocks[j], generating)
				if bl := &task.Blocks[j]; bl == bring[0] || bl == bring[1] {
					row.ScrollIntoView()
				}
			}
		})
	})
}

func (a *App) cvPlanBlock(c *ui.Context, p *theme.Palette, bl *api.CVIndPlanBlock, generating bool) ui.Element {
	return ui.Row(c).AlignItems(ui.Start).Gap(6.5).Children(func() {
		icon := func(svg *ui.SVG, col ui.Color) { ui.Icon(c, svg).Size(13, 13).TextColor(col).Shrink(0) }
		fg := p.MutedForeground
		switch bl.Status {
		case "done":
			if bl.Outcome == "max_cycles" {
				col := ui.Hex("#cba887").Alpha(0.8)
				if p.Dark {
					col = ui.Hex("#d3bb93").Alpha(0.7)
				}
				icon(cviiTriangleAlert, col)
			} else {
				icon(cviiCircleCheck, p.Primary)
			}
		case "in_progress":
			if generating {
				cvIndSpin(c, p, 13)
			} else {
				icon(cviiCircle, p.MutedForeground)
			}
			fg = p.Foreground
		case "blocked":
			icon(cviiBan, cvIndRed(p))
			fg = cvIndRed(p)
		case "ready":
			icon(cviiCircle, p.MutedForeground.Alpha(0.7))
		default:
			icon(cviiCircle, p.MutedForeground.Alpha(0.3))
		}
		tx := cvIndText(c, bl.Title, textSm, textSm*1.25, fg).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
		if bl.Status == "done" {
			tx.Strikethrough()
		}
		if bl.Type == "review" {
			ui.Row(c).AlignItems(ui.Center).Gap(3.25).Shrink(0).Height(13).Children(func() {
				col := p.MutedForeground.Alpha(0.6)
				ui.Icon(c, cviiShieldCheck).Size(9.75, 9.75).TextColor(col)
				if bl.Cycles > 0 {
					cvIndText(c, strconv.Itoa(bl.Cycles)+"/"+strconv.Itoa(bl.MaxReviewCycles), textXs, 13, col)
				}
			})
		}
	})
}

// ---- GoalLoopIndicator ----

func (a *App) cvIndFetchGL(id string, force bool) {
	t := a.cvIndThread(id)
	if t.glBusy || (!force && t.glAt > 0 && nowMs()-t.glAt < cvIndGLDedupe.Milliseconds()) {
		return
	}
	t.glBusy = true
	go func() {
		g, gerr := a.client.CVIndGoal(a.ctx, id)
		l, lerr := a.client.CVIndLoop(a.ctx, id)
		// An answer like the last one redraws nothing: the poll asks every
		// 10s, and the goal or loop is mostly as it was.
		a.updateIf(func() bool {
			t.glBusy = false
			t.glAt = nowMs()
			changed := false
			if gerr == nil && !cvIndSame(t.goal, g) {
				t.goal, changed = g, true
			}
			if lerr == nil && !cvIndSame(t.loop, l) {
				t.loop, changed = l, true
			}
			a.cvIndGLArm(id, cvIndGLPoll)
			return changed
		})
	}()
}

// cvIndSame is whether two answers say the same.
func cvIndSame[T comparable](x, y *T) bool {
	if x == nil || y == nil {
		return x == y
	}
	return *x == *y
}

// cvIndGLArm has the indicator's poll fetch again in d, from a timer
// rather than the build: a build-time timer built the whole window every
// 10s only to ask. The fetch runs only if the last frame still showed the
// indicator; one that didn't leaves the poll for its next mount.
func (a *App) cvIndGLArm(id string, d time.Duration) {
	t := a.cvIndThread(id)
	if t.glArmed {
		return
	}
	t.glArmed = true
	time.AfterFunc(d, func() {
		if a.ctx != nil && a.ctx.Err() != nil {
			return
		}
		a.updateIf(func() bool {
			t.glArmed = false
			if a.current == id && t.glSeen == a.picFrame.Load() {
				a.cvIndFetchGL(id, true)
			}
			return false
		})
	})
}

// cvIndGLAct is GoalLoopIndicator's act: run fn, then refetch.
func (a *App) cvIndGLAct(id string, fn func() error) {
	go func() {
		_ = fn()
		a.update(func() {
			t := a.cvIndThread(id)
			t.glAt = 0
			a.cvIndFetchGL(id, true)
		})
	}()
}

// cvGoalLoop is GoalLoopIndicator, mounted in the composer above the form
// on a thread page.
func (a *App) cvGoalLoop(c *ui.Context, p *theme.Palette, home bool) {
	id := a.current
	if home || id == "" {
		return
	}
	t := a.cvIndThread(id)
	w := ui.Column(c.Key("cvgl-" + id)).Shrink(0).Gap(4.875)
	mounted := false
	ui.Local(w, cvIndGLMountKey{}, func() bool { mounted = true; return true })
	t.glSeen = a.picFrame.Load()
	if mounted {
		t.editing = false
		a.cvIndFetchGL(id, false)
	}
	if !t.glBusy && !t.glArmed && t.glAt > 0 {
		if left := cvIndGLPoll.Milliseconds() - (nowMs() - t.glAt); left <= 0 {
			a.cvIndFetchGL(id, true)
		} else {
			a.cvIndGLArm(id, time.Duration(left)*time.Millisecond)
		}
	}
	goal, loop := t.goal, t.loop
	if goal != nil && goal.AchievedAt != 0 {
		goal = nil
	}
	if loop != nil && loop.StoppedAt != 0 {
		loop = nil
	}
	if goal == nil && loop == nil {
		return
	}
	w.Margin(0, 0, 6.5, 0)
	row := func(key string, fn func()) {
		ui.Row(c.Key(key)).AlignItems(ui.Center).Gap(6.5).Radius(8.125).Border(1, p.Border.Alpha(0.6)).Background(p.Muted.Alpha(0.4)).
			Padding(6.5, 9.75).Children(fn)
	}
	iconBtn := func(key string, svg *ui.SVG, title string) bool {
		b := ui.ButtonBase(c.Key(key)).Size(21.5, 21.5).Radius(3.25).Justify(ui.Center).AlignItems(ui.Center).Shrink(0).Label(title).Tooltip(title)
		fg := p.MutedForeground
		if b.Hovered() {
			b.Background(p.Muted)
			fg = p.Foreground
		}
		b.Children(func() { ui.Icon(c, svg).Size(15, 15).TextColor(fg) })
		return b.Clicked()
	}
	w.Children(func() {
		if goal != nil {
			paused := goal.PausedAt != 0
			row("cvgl-goal", func() {
				ic := ui.Icon(c, cviiTarget).Size(15, 15).TextColor(p.MutedForeground).Shrink(0)
				if !paused {
					cvIndPulse(c, ic)
				}
				label := i18n.T("chat.goalStrip.goalActive", "Goal in progress")
				if paused {
					label = i18n.T("chat.goalStrip.goalPaused", "Goal paused")
				}
				cvIndText(c, label, textSm, 16.25, p.Foreground).FontWeight(500).Shrink(0)
				if t.editing {
					in := ui.TextInputBase(c.Key("cvgl-edit"), &t.editDraft).Grow(1).Shrink(1).MinWidth(0).Radius(3.25).Border(1, p.Border).
						Background(p.Background).Padding(1.625, 6.5).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
					if !t.editFocus {
						in.Focus()
					}
					cancel := false
					in.OnTextKey(func(k ui.TextKey) bool {
						if k.Key == ui.KeyEscape {
							cancel = true
							return true
						}
						return false
					})
					focused := in.Focused()
					switch {
					case cancel:
						t.editing, t.editFocus = false, false
					case in.Submitted() || (t.editFocus && !focused):
						a.cvGoalSave(id, goal.Condition)
					default:
						t.editFocus = t.editFocus || focused
					}
				} else {
					tip := goal.LastReason
					if tip == "" {
						tip = goal.Condition
					}
					cvIndText(c, goal.Condition, textSm, 16.25, p.MutedForeground).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0).Tooltip(tip)
				}
				ui.Row(c).AlignItems(ui.Center).Gap(1.625).Shrink(0).Children(func() {
					svg, title := cviiPause, i18n.T("herdr.ongoing.pause", "Pause")
					if paused {
						svg, title = cviiPlay, i18n.T("herdr.ongoing.resume", "Resume")
					}
					if iconBtn("cvgl-pause", svg, title) {
						a.cvIndGLAct(id, func() error { return a.client.CVIndGoalPaused(a.ctx, id, !paused) })
					}
					if iconBtn("cvgl-edit-btn", cviiPencil, i18n.T("herdr.ongoing.edit", "Edit")) {
						t.editDraft, t.editing, t.editFocus = goal.Condition, true, false
					}
					if iconBtn("cvgl-del", cviiTrash2, i18n.T("herdr.ongoing.clear", "Clear goal")) {
						a.cvIndGLAct(id, func() error { return a.client.CVIndGoalClear(a.ctx, id) })
					}
				})
			})
		}
		if loop != nil {
			row("cvgl-loop", func() {
				ui.Icon(c, cviiRefreshCw).Size(15, 15).TextColor(p.MutedForeground).Shrink(0)
				cvIndText(c, i18n.T("chat.goalStrip.looping", "Looping"), textSm, 16.25, p.Foreground).FontWeight(500).Shrink(0)
				cvIndText(c, loop.Prompt, textSm, 16.25, p.MutedForeground).MaxLines(1).Ellipsis("…").Grow(1).Shrink(1).MinWidth(0)
				mins := strconv.Itoa(int(math.Round(loop.IntervalMs / 60000)))
				cvIndText(c, i18n.T("chat.goalStrip.loopMeta", "Every {{mins}} min · run {{count}}", "mins", mins, "count", strconv.Itoa(loop.Iterations)), textXs, 13, p.MutedForeground).Shrink(0)
				if iconBtn("cvgl-stop", cviiTrash2, i18n.T("herdr.ongoing.stop", "Stop loop")) {
					a.cvIndGLAct(id, func() error { return a.client.CVIndLoopStop(a.ctx, id) })
				}
			})
		}
	})
}

// cvGoalSave is saveEdit: trimmed, and only a changed, non-empty
// condition is sent.
func (a *App) cvGoalSave(id, prev string) {
	t := a.cvIndThread(id)
	next := strings.TrimSpace(t.editDraft)
	t.editing, t.editFocus = false, false
	if next == "" || next == prev {
		return
	}
	a.cvIndGLAct(id, func() error { return a.client.CVIndGoalEdit(a.ctx, id, next) })
}

// ---- FocusActivityCard ----

type cvFocusSt struct{ expanded bool }

type cvFocusStKey struct{}

// cvFocusActivityCard is FocusActivityCard: what the turn is doing, over
// the floating composer in artifact focus mode. current is the running
// phase's label (empty shows nothing), recent the earlier ones, startedAt
// the turn's epoch ms (0 freezes the clock).
func (a *App) cvFocusActivityCard(c *ui.Context, p *theme.Palette, current string, recent []string, startedAt int64) {
	if current == "" {
		return
	}
	card := ui.Column(c.Key("cv-focus-activity")).Shrink(0).Margin(0, 0, 6.5, 0).Radius(16.25).Border(1, p.Border.Alpha(0.6)).
		Background(p.Background.Alpha(0.75)).BackdropBlur(24).Clip().Shadow(0, 25, 50, -12, ui.RGBA(0, 0, 0, 0.25))
	st := ui.Local(card, cvFocusStKey{}, func() cvFocusSt { return cvFocusSt{} })
	has := len(recent) > 0
	card.Children(func() {
		label := i18n.T("activity.focus.working", "Working")
		if startedAt > 0 {
			sec := max(0, (nowMs()-startedAt)/1000)
			label = i18n.T("activity.focus.workingForDuration", "Working for {{duration}}", "duration", fmtElapsed(sec))
			c.After(time.Duration(1000-(nowMs()-startedAt)%1000) * time.Millisecond)
		}
		b := ui.ButtonBase(c.Key("cv-focus-head")).AlignItems(ui.Center).Justify(ui.SpaceBetween).Gap(6.5).Padding(8.125, 13, 3.25, 13)
		if has {
			if st.expanded {
				b.Label(i18n.T("activity.focus.hideSteps", "Hide steps"))
			} else {
				b.Label(i18n.T("activity.focus.showSteps", "Show steps"))
			}
			if b.Clicked() {
				st.expanded = !st.expanded
			}
		}
		b.Children(func() {
			cvIndText(c, label, textXs, 13, p.MutedForeground).FontWeight(500)
			if has {
				ch := ui.Icon(c, cviiChevronDown).Size(11.375, 11.375).TextColor(p.MutedForeground).Shrink(0)
				ch.Rotate(ch.AnimateWith(cvIndChevKey{}, 180*boolf(st.expanded), 200*time.Millisecond, twDefault))
			}
		})
		if st.expanded && has {
			ui.Scroll(c.Key("cv-focus-steps")).MaxHeight(130).Padding(0, 13, 3.25, 13).Children(func() {
				for _, line := range recent {
					cvIndText(c, line, textSm, 16.25, p.MutedForeground.Alpha(0.7)).MaxLines(1).Ellipsis("…").Padding(1.625, 0)
				}
			})
		}
		// shimmer-text: a light band sweeping the label every 2s.
		if !cvIndPulseStill { // mp_shimmer.go: the 2s sweep
			m1ShimmerOn(c, p, ui.RichText(c, mpShimmer(c, p, []ui.Span{{Text: current, Size: textSm}})...).FontSize(textSm).LineHeight(16.25/textSm).
				MaxLines(1).Ellipsis("…").Padding(0, 13, 9.75, 13)) // m1_shimmer.go: the <p>'s padding box
		} else {
			cvIndText(c, current, textSm, 16.25, p.MutedForeground).MaxLines(1).Ellipsis("…").Padding(0, 13, 9.75, 13)
		}
	})
}
