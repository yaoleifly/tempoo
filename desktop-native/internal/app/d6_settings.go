package app

import (
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// PersonalAgentSettings.tsx: what background runs (routines, dispatched
// work, routed messages) may do, the daily budget, and one place to see
// every background run and every request waiting for the user's OK. The
// settings live in the personal agent's own state (/api/personal), not in
// AppSettings, so every control saves at once.

func init() { settingsPages["personal"] = (*App).d6Settings }

// d6Dedupe is both useSWR calls' dedupingInterval.
const d6Dedupe = 2 * time.Second

type d6State struct {
	ov      *api.D6PersonalOverview
	ovErr   bool
	ovIn    bool
	ovAt    time.Time
	ovStale bool // personal_state_changed: mutate() ignores the dedupe

	runs     *api.D6Runs
	runsIn   bool
	runsAt   time.Time
	runsStal bool

	budgetDraft  string
	budgetSynced string // the dailyBudgetUsd the draft last took (useEffect dep)
	budgetSeen   bool
	budgetFocus  bool
	budgetBind   int // FocusBind: 1 while the field has focus; 0 blurs it (Enter)

	// The notification name filters' drafts (n2_personal_notif.go).
	nameFields map[string]*n2NameDraft
	// openChats: the apps whose chat list is open in notification routing.
	openChats map[string]bool

	deciding string // the approval id being decided

	// How SOUL.md grows by itself (d6_growth.go); nil on a server without it.
	growth   *api.SoulGrowth
	growthIn bool
	growthAt time.Time

	// The runs list's filter (Discord DM: Been): quiet hides the runs that
	// had nothing to report; runQ matches title, summary, error and kind.
	runQuiet bool
	runQ     string
}

// d6RunsFetch is how many runs the page asks for: more than it shows, so
// hiding the quiet ones still leaves a page of runs.
const (
	d6RunsFetch = 200
	d6RunsShown = 60
)

// d6QuietRun is a run that ended with nothing to say (personalAgent.ts
// finishes such a run "done" with "Nothing to report").
func d6QuietRun(r *api.D6BackgroundRun) bool {
	if r.Status != "done" || r.Error != "" {
		return false
	}
	t := strings.TrimSpace(r.Summary)
	return t == "" || strings.EqualFold(t, "Nothing to report")
}

// d6FilterRuns is the runs the filter lets through, newest first as they
// came, at most d6RunsShown.
func d6FilterRuns(runs []api.D6BackgroundRun, quiet bool, q string) []api.D6BackgroundRun {
	q = strings.ToLower(strings.TrimSpace(q))
	out := make([]api.D6BackgroundRun, 0, min(len(runs), d6RunsShown))
	for i := range runs {
		r := &runs[i]
		if quiet && d6QuietRun(r) {
			continue
		}
		if q != "" {
			hay := strings.ToLower(r.Title + "\n" + r.Summary + "\n" + r.Error + "\n" + r.Kind + "\n" + d6KindLabel(r.Kind) + "\n" + d6StatusLabel(r.Status))
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, *r)
		if len(out) == d6RunsShown {
			break
		}
	}
	return out
}

// d6Fetch is the two useSWR hooks: revalidate on mount (past the dedupe),
// and at once after a personal_state_changed.
func (a *App) d6Fetch(st *d6State, mounted bool) {
	client := a.client
	if client == nil {
		return
	}
	now := time.Now()
	if !st.ovIn && (st.ovAt.IsZero() || st.ovStale || mounted && now.Sub(st.ovAt) >= d6Dedupe) {
		st.ovIn, st.ovAt, st.ovStale = true, now, false
		go func() {
			d, err := client.PersonalOverview(a.ctx)
			a.update(func() {
				st.ovIn = false
				if err != nil {
					st.ovErr = st.ov == nil
					return
				}
				st.ov, st.ovErr = d, false
			})
		}()
	}
	if !st.runsIn && (st.runsAt.IsZero() || st.runsStal || mounted && now.Sub(st.runsAt) >= d6Dedupe) {
		st.runsIn, st.runsAt, st.runsStal = true, now, false
		go func() {
			d, err := client.PersonalRuns(a.ctx, d6RunsFetch)
			a.update(func() {
				st.runsIn = false
				if err == nil {
					st.runs = d
				}
			})
		}()
	}
}

// d6OnEvent: the server broadcasts personal_state_changed whenever a run,
// an approval or the settings change, from any client.
func (a *App) d6OnEvent(ev api.Event) {
	if ev.Type != "personal_state_changed" {
		return
	}
	a.sb.pers.stale = true     // the sidebar's card: a new main thread (sidebar_personal.go)
	a.sb.pers.pastStale = true // and the ones before it (d6_persona.go)
	a.tdInvalidate()           // Today (td_today.go)
	if st, ok := a.sw.pages["personal"].(*d6State); ok {
		st.ovStale, st.runsStal = true, true
	}
}

// d6Save is save(patch): the answer replaces the overview.
func (a *App) d6Save(st *d6State, patch map[string]any) {
	client := a.client
	if client == nil {
		return
	}
	go func() {
		d, err := client.UpdatePersonalSettings(a.ctx, patch)
		if err == nil {
			a.update(func() { st.ov, st.ovErr = d, false })
		}
	}()
}

// d6Decide is decide(a, decision) on the settings page.
func (a *App) d6Decide(st *d6State, id, decision string) {
	client := a.client
	if client == nil {
		return
	}
	st.deciding = id
	go func() {
		_, _ = client.PersonalDecide(a.ctx, id, decision)
		a.update(func() {
			st.deciding = ""
			st.ovStale, st.runsStal = true, true
		})
	}()
}

// d6OpenThread is settingsWindow.navigateToThread: settings closes, the
// main window comes forward and enters the thread.
func (a *App) d6OpenThread(id string) {
	if id == "" {
		return
	}
	a.closeSettings()
	a.navigate(id)
	a.menusShowWindow()
}

// d6Money is money(v).
func d6Money(v float64) string {
	if v > 0 && v < 0.01 {
		return "$" + strconv.FormatFloat(v, 'f', 3, 64)
	}
	return "$" + strconv.FormatFloat(v, 'f', 2, 64)
}

// d6When is when(iso): the time today, else "Nov 3".
func d6When(iso string) string {
	t, err := time.Parse(time.RFC3339Nano, iso)
	if err != nil {
		return iso
	}
	t = t.Local()
	ny, nm, nd := time.Now().Date()
	if y, m, d := t.Date(); y == ny && m == nm && d == nd {
		return fxSysTimeHM2(t)
	}
	return fxSysShortDay(t, false)
}

func d6BudgetString(v *float64) string {
	if v == nil {
		return ""
	}
	return g3FormatNum(*v)
}

// d6Amber is text-amber-600 dark:text-amber-400.
func d6Amber(p *theme.Palette) ui.Color {
	if p.Dark {
		return ui.Hex("#d3bb93")
	}
	return ui.Hex("#b28a71")
}

// d6SmButton is Button size="sm" in any variant: h-8 (26), px-3.
func d6SmButton(c *ui.Context, p *theme.Palette, v btnVariant, label string, disabled bool) ui.Element {
	return mgBtn(c, p, btnOpt{V: v, Sm: true, Label: label, Disabled: disabled})
}

func d6CategoryLabel(cat string) string {
	T := i18n.T
	switch cat {
	case "web":
		return T("settings.personal.cat.web", "Search and read the web")
	case "browser":
		return T("settings.personal.cat.browser", "Use the browser")
	case "files":
		return T("settings.personal.cat.files", "Change files and run commands")
	case "send":
		return T("settings.personal.cat.send", "Send messages as you")
	case "spend":
		return T("settings.personal.cat.spend", "Buy, pay or book")
	}
	return cat
}

func d6KindLabel(kind string) string {
	switch kind {
	case "routine":
		return i18n.T("settings.personal.kind.routine", "Routine")
	case "dispatch":
		return i18n.T("settings.personal.kind.dispatch", "Dispatched")
	case "inbound":
		return i18n.T("settings.personal.kind.inbound", "Message")
	}
	return kind
}

func d6StatusLabel(status string) string {
	switch status {
	case "running":
		return i18n.T("settings.personal.status.running", "Running")
	case "waiting":
		return i18n.T("settings.personal.status.waiting", "Waiting for you")
	case "done":
		return i18n.T("settings.personal.status.done", "Done")
	case "failed":
		return i18n.T("settings.personal.status.failed", "Failed")
	case "skipped":
		return i18n.T("settings.personal.status.skipped", "Skipped")
	}
	return status
}

// small text helpers: text-sm, text-xs muted, h3 text-sm font-medium.
func d6Sm(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textSm).LineHeight(lhSm).TextColor(p.Foreground)
}

func d6Xs(c *ui.Context, p *theme.Palette, s string) ui.Element {
	return ui.Text(c, s).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground)
}

func (a *App) d6Settings(c *ui.Context, p *theme.Palette) {
	T := i18n.T
	st := pageState[d6State](&a.sw, "personal")
	page := ui.Column(c.Key("d6-page")).Gap(sgCardGap)
	mounted := g3Mounted(page)
	a.d6Fetch(st, mounted)
	a.persPastFetch(mounted)

	if st.ovErr {
		page.Children(func() {
			sGroup(c.Key("d6-unavailable"), p, "", func() {
				sEmptyRow(c, p, T("settings.personal.unavailable", "The personal agent is not available. Restart Alma and try again."), "")
			})
		})
		return
	}
	ov := st.ov
	if ov == nil {
		return
	}
	set := ov.Settings
	// useEffect([settings.dailyBudgetUsd]): the draft follows the saved value.
	if b := d6BudgetString(set.DailyBudgetUsd); !st.budgetSeen || b != st.budgetSynced {
		st.budgetDraft, st.budgetSynced, st.budgetSeen = b, b, true
	}
	var approvals []api.D6Approval
	var runs []api.D6BackgroundRun
	if st.runs != nil {
		approvals, runs = st.runs.Approvals, st.runs.Runs
	}

	page.Children(func() {
		if len(approvals) > 0 {
			sGroup(c.Key("d6-approvals"), p, T("settings.personal.waiting", "Waiting for your OK"), func() {
				for i := range approvals {
					a.d6ApprovalRow(c, p, st, &approvals[i])
				}
			})
		}
		a.d6MainGroup(c, p, st, ov)
		a.d6PastList(c, p) // d6_persona.go
		sGroup(c.Key("d6-rules"), p, T("settings.personal.rules", "What background runs may do"), func() {
			a.d6RuleRows(c, p, st, set.Permissions)
			a.d6BudgetRow(c, p, st, ov)
		})
		sGroup(c.Key("d6-routing"), p, T("settings.personal.routing", "Goes to the main chat first"), func() {
			email := T("settings.personal.routeEmail", "New email")
			if sSwitchRow(c.Key("d6-email"), p, email, "", set.Routing.Email, false) {
				a.d6Save(st, map[string]any{"routing": map[string]any{"email": !set.Routing.Email, "autoHandle": set.Routing.AutoHandle}})
			}
			a.n2PersonalRouting(c, p, st, ov) // n2_personal_notif.go (3c5d82f4)
			if sSwitchRow(c.Key("d6-auto"), p, T("settings.personal.autoHandle", "Let these messages start work"),
				T("settings.personal.autoHandleHint", "When off, they are only noted"), set.Routing.AutoHandle, false) {
				a.d6Save(st, map[string]any{"routing": map[string]any{"email": set.Routing.Email, "autoHandle": !set.Routing.AutoHandle}})
			}
		})
		a.n2PersonalNotifApps(c, p, st, ov)
		a.d6PersonaCard(c, p, st, mounted) // d6_persona.go
		sGroup(c.Key("d6-runs"), p, T("settings.personal.runs", "Recent background runs"), func() { a.d6RunRows(c, p, st, runs) })
	})
}

// d6CommitBudget is commitBudget: empty is no limit; a bad or negative
// number puts the saved value back.
func (a *App) d6CommitBudget(st *d6State, saved *float64) {
	raw := strings.TrimSpace(st.budgetDraft)
	var value *float64
	if raw != "" {
		n, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(n) || math.IsInf(n, 0) || n < 0 {
			st.budgetDraft = d6BudgetString(saved)
			return
		}
		value = &n
	}
	same := value == nil && saved == nil || value != nil && saved != nil && *value == *saved
	if same {
		return
	}
	if value == nil {
		a.d6Save(st, map[string]any{"dailyBudgetUsd": nil})
	} else {
		a.d6Save(st, map[string]any{"dailyBudgetUsd": *value})
	}
}

// d6RunRow is one background run: a button (disabled without a thread)
// that opens the run's thread.

// d6RunRow is one background run; a click opens the thread it ran in.
func (a *App) d6RunRow(c *ui.Context, p *theme.Palette, r *api.D6BackgroundRun) {
	detail := r.Error
	if detail == "" {
		detail = r.Summary
	}
	row := sItemRow(c, p, "d6-run-"+r.ID, sItem{name: r.Title, sub: detail, subLines: 2, alert: r.Error != "",
		badges: func() {
			if r.Status != "done" {
				mgBadgeOf(c, p, mgB{label: d6StatusLabel(r.Status), bad: r.Status == "failed"})
			}
		},
		tail: func() {
			ui.Column(c).AlignItems(ui.End).Gap(sgTextY).Children(func() {
				d6Xs(c, p, d6When(r.StartedAt)).FontFeatures("tnum").MaxLines(1)
				line := d6KindLabel(r.Kind)
				if r.CostUsd > 0 {
					line += " · " + d6Money(r.CostUsd)
				}
				d6Xs(c, p, line).FontFeatures("tnum").MaxLines(1)
			})
		}})
	if r.ThreadID == "" {
		return
	}
	bg := ui.Transparent
	if row.Hovered() {
		bg = rowHover(p)
	}
	row.Background(bg).Transition(colorFade(hoverDuration)).Label(r.Title)
	if row.Clicked() {
		a.d6OpenThread(r.ThreadID)
	}
}

// d6ApprovalRow is a step a background run holds until it is decided.
func (a *App) d6ApprovalRow(c *ui.Context, p *theme.Palette, st *d6State, ap *api.D6Approval) {
	T := i18n.T
	sItemRow(c, p, "d6-ap-"+ap.ID, sItem{name: ap.Action, sub: d6CategoryLabel(ap.Category) + " · " + d6When(ap.CreatedAt), tail: func() {
		busy := st.deciding == ap.ID
		if sButton(c.Key("deny"), p, btnGhost, T("settings.personal.deny", "Decline"), busy).Clicked() && !busy {
			a.d6Decide(st, ap.ID, "deny")
		}
		if sButton(c.Key("approve"), p, btnPrimary, T("settings.personal.approve", "Approve"), busy).Clicked() && !busy {
			a.d6Decide(st, ap.ID, "approve")
		}
	}})
}

// d6MainGroup is the main conversation: opening it, starting another, and
// whether background runs report there.
func (a *App) d6MainGroup(c *ui.Context, p *theme.Palette, st *d6State, ov *api.D6PersonalOverview) {
	T := i18n.T
	sGroup(c.Key("d6-main"), p, "", func() {
		desc := ""
		has := ov.ThreadID != nil && *ov.ThreadID != ""
		if !has {
			desc = T("settings.personal.noMain", "Not set yet")
		}
		sRow(c.Key("main"), p, T("settings.personal.main", "Main chat"), desc, func() {
			busy := a.sb.pers.busy
			if sButton(c.Key("d6-new-main"), p, btnOutlineSm, T("settings.personal.newMain", "New chat"), busy).Clicked() && !busy {
				a.persNewMain(true) // d6_persona.go
			}
			if has && sButton(c.Key("d6-open-main"), p, btnOutlineSm, T("settings.personal.openMain", "Open"), false).Clicked() {
				a.d6OpenThread(*ov.ThreadID)
			}
		})
		on := ov.Settings.ReportResults
		if sSwitchRow(c.Key("d6-report"), p, T("settings.personal.report", "Report results to the main chat"), "", on, false) {
			a.d6Save(st, map[string]any{"reportResults": !on})
		}
	})
}

// d6RuleRows is each kind of step and whether a background run may take it.
func (a *App) d6RuleRows(c *ui.Context, p *theme.Palette, st *d6State, rules map[string]string) {
	T := i18n.T
	modes := []selOpt{
		{"allow", T("settings.personal.mode.allow", "Allow")},
		{"ask", T("settings.personal.mode.ask", "Ask first")},
		{"never", T("settings.personal.mode.never", "Never")},
	}
	for _, cat := range api.D6Categories {
		sRow(c.Key("d6-rule-"+cat), p, d6CategoryLabel(cat), "", func() {
			if v, ok := a.sw.rowSelect(c, p, "d6-rule-"+cat, rules[cat], modes); ok && v != rules[cat] {
				perms := map[string]any{}
				for k, m := range rules {
					perms[k] = m
				}
				perms[cat] = v
				a.d6Save(st, map[string]any{"permissions": perms})
			}
		})
	}
}

// d6BudgetRow is the most background runs may spend in a day; an empty
// field is no limit.
func (a *App) d6BudgetRow(c *ui.Context, p *theme.Palette, st *d6State, ov *api.D6PersonalOverview) {
	T := i18n.T
	spec := sRowSpec{title: T("settings.personal.budget", "Daily budget"),
		desc: T("settings.personal.spentToday", "Spent today: {{spent}}", "spent", d6Money(ov.Today.SpentUsd))}
	if ov.Today.Over {
		spec.alert = T("settings.personal.overBudget", "Background runs are paused until tomorrow.")
	}
	spec.control = func() {
		// Wide enough for "No limit" in any language.
		sNumUnit(c, p, "USD", 1e8, func() ui.Element {
			in := g3ShellInput(c.Key("d6-budget-in"), p, &st.budgetDraft, T("settings.personal.noLimit", "No limit")).Label(spec.title).FocusBind(&st.budgetBind, 1)
			focused := in.Focused()
			if in.Submitted() {
				st.budgetBind = 0 // onKeyDown Enter: blur(); the save rides onBlur below
			}
			if st.budgetFocus && !focused {
				a.d6CommitBudget(st, ov.Settings.DailyBudgetUsd)
			}
			st.budgetFocus = focused
			return in
		})
	}
	sRowOf(c.Key("d6-budget"), p, spec)
}

// d6RunRows is the runs so far: all, or only those that said something,
// and only what a search finds.
func (a *App) d6RunRows(c *ui.Context, p *theme.Palette, st *d6State, runs []api.D6BackgroundRun) {
	T := i18n.T
	if len(runs) == 0 {
		sEmptyRow(c, p, T("settings.personal.noRuns", "Nothing has run in the background yet."), "")
		return
	}
	sBlock(c.Key("find"), p, func() {
		ui.Row(c).Gap(sgInlineX).AlignItems(ui.Center).Children(func() {
			sSearchField(c, p, &st.runQ, T("settings.personal.runsSearch", "Search runs"))
			if sCheckChip(c.Key("d6-runs-said"), p, T("settings.personal.runsHideQuiet", "Only with news"), st.runQuiet) {
				st.runQuiet = !st.runQuiet
			}
		})
	})
	shown := d6FilterRuns(runs, st.runQuiet, st.runQ)
	if len(shown) == 0 {
		sEmptyRow(c, p, T("settings.personal.runsNoMatch", "No runs match."), "")
		return
	}
	for i := range shown {
		a.d6RunRow(c, p, &shown[i])
	}
}
