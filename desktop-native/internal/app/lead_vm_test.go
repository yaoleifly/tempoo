package app

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/herdr"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func leadTestKid(ref, state string, archived bool) api.LeadChild {
	return api.LeadChild{Ref: ref, Agent: "claude", Kind: "herdr", State: state, Archived: archived}
}

func TestLeadRefs(t *testing.T) {
	if got := leadAlmaRef("t1"); got != "alma:t1" {
		t.Fatalf("alma ref %q", got)
	}
	if leadAlmaRef("") != "" || leadHerdrRef("local", false, "") != "" || leadSelRef(nil) != "" {
		t.Fatal("empty refs")
	}
	if got := leadHerdrRef("local", false, "w1:p3"); got != "herdr:w1:p3" {
		t.Fatalf("local herdr ref %q", got)
	}
	if got := leadHerdrRef("ab12", true, "w1:p3"); got != "herdr:ab12/w1:p3" {
		t.Fatalf("remote herdr ref %q", got)
	}
	sel := &hdcSel{HostID: "ab12", Remote: true}
	sel.Pane.ID = "w2:p1"
	if got := leadSelRef(sel); got != "herdr:ab12/w2:p1" {
		t.Fatalf("sel ref %q", got)
	}

	if tid, host, pane := leadOpenTarget(api.LeadOpen{ThreadID: "t2"}); tid != "t2" || host != "" || pane != "" {
		t.Fatalf("open thread: %q %q %q", tid, host, pane)
	}
	if _, host, pane := leadOpenTarget(api.LeadOpen{Pane: "w1:p3"}); host != "local" || pane != "w1:p3" {
		t.Fatalf("open local pane: %q %q", host, pane)
	}
	if _, host, pane := leadOpenTarget(api.LeadOpen{Pane: "w1:p3", Computer: &api.LeadComputer{ID: "ab12"}}); host != "ab12" || pane != "w1:p3" {
		t.Fatalf("open remote pane: %q %q", host, pane)
	}
	if tid, _, pane := leadOpenTarget(api.LeadOpen{}); tid != "" || pane != "" {
		t.Fatal("open nothing")
	}

	for ref, want := range map[string]bool{"alma:t1": true, "herdr:w1:p3": true, "herdr:hc:7": true, "herdr:ab12/w1:p3": false, "herdr:": false, "": false} {
		if leadModeRef(ref) != want {
			t.Errorf("leadModeRef(%q) = %v", ref, !want)
		}
	}
}

func TestLeadStripModel(t *testing.T) {
	i18n.SetLanguage("en")
	l := &api.LeadLinks{Lead: &api.LeadInfo{Ref: "alma:t1", Active: true}, Children: []api.LeadChild{
		leadTestKid("a", "working", false),
		leadTestKid("b", "needs_you", false),
		leadTestKid("c", "done", false),
		leadTestKid("d", "starting", false),
		leadTestKid("e", "done", true),
	}}
	live, archived := leadKids(l)
	if len(live) != 4 || len(archived) != 1 || archived[0].Ref != "e" || live[3].Ref != "d" {
		t.Fatalf("kids: %v / %v", live, archived)
	}
	if !leadStripShown(l) {
		t.Fatal("strip hidden over a lead with threads")
	}
	if leadStripShown(&api.LeadLinks{Children: l.Children}) {
		t.Fatal("strip shown without a lead")
	}
	idle := &api.LeadInfo{Ref: "alma:t1"}
	if leadStripShown(&api.LeadLinks{Lead: idle, Children: archived}) {
		t.Fatal("strip shown with every thread archived, lead mode off")
	}
	if !leadStripShown(&api.LeadLinks{Lead: l.Lead}) {
		t.Fatal("strip hidden in lead mode before the first thread")
	}
	if s, _ := leadStripText(leadCount(nil)); s != "Lead mode" {
		t.Fatalf("empty strip says %q", s)
	}
	if leadStripShown(nil) {
		t.Fatal("strip shown with no links")
	}

	n := leadCount(live)
	if n != (leadCounts{total: 4, working: 2, needsYou: 1, done: 1}) {
		t.Fatalf("counts %+v", n)
	}
	cases := []struct {
		n              leadCounts
		summary, needs string
	}{
		{n, "4 threads · 2 working", "1 needs you"},
		{leadCounts{total: 1, done: 1}, "1 thread · all done", ""},
		{leadCounts{total: 3, done: 1, needsYou: 2}, "3 threads · 1 done", "2 needs you"},
		{leadCounts{total: 2, stopped: 2}, "2 threads", ""},
		{leadCounts{total: 3, review: 2, done: 1}, "3 threads · 2 in review", ""},
		{leadCounts{total: 3, working: 1, review: 2}, "3 threads · 1 working", ""},
	}
	for _, tc := range cases {
		s, nd := leadStripText(tc.n)
		if s != tc.summary || nd != tc.needs {
			t.Fatalf("%+v: %q / %q, want %q / %q", tc.n, s, nd, tc.summary, tc.needs)
		}
	}
}

func TestLeadDots(t *testing.T) {
	want := map[string]leadDot{
		"working":   {role: "working", breathe: true},
		"starting":  {role: "starting", breathe: true},
		"needs_you": {role: "primary"},
		"done":      {role: "done", check: true},
		"error":     {role: "error", ring: true},
		"stopped":   {role: "faint"},
		"missing":   {role: "faint"},
		"idle":      {role: "muted"},
		"review":    {role: "done"},
		"merging":   {role: "merging"},
		"settled":   {role: "faint", check: true},
	}
	for state, d := range want {
		if got := leadDotFor(state); got != d {
			t.Fatalf("%s: %+v, want %+v", state, got, d)
		}
	}
	// Only needs-you takes the primary color.
	for state := range want {
		if (leadDotFor(state).role == "primary") != (state == "needs_you") {
			t.Fatalf("%s in primary", state)
		}
	}
}

// A stopped thread says where its work stands; one at work doesn't, and one
// whose pull request's CI still fails is counted, sorted and drawn as
// waiting for the user.
func TestLeadStands(t *testing.T) {
	i18n.SetLanguage("en")
	kid := func(ref, state, phase string) api.LeadChild {
		ch := leadTestKid(ref, state, false)
		ch.Phase = phase
		return ch
	}
	for _, tc := range []struct{ state, phase, want, label string }{
		{"done", "", "done", "Done"},
		{"idle", "", "idle", "Idle"},
		{"done", "review", "review", "In review"},
		{"idle", "merging", "merging", "Merging"},
		{"done", "settled", "settled", "Settled"},
		{"idle", "ci_failed", "needs_you", "Needs you"},
		{"done", "of a newer server", "done", "Done"},
		{"working", "review", "working", "Working"},
		{"needs_you", "review", "needs_you", "Needs you"},
		{"error", "ci_failed", "error", "Error"},
	} {
		ch := kid("a", tc.state, tc.phase)
		if got := leadStands(&ch); got != tc.want {
			t.Errorf("%s/%s stands %q, want %q", tc.state, tc.phase, got, tc.want)
		}
		if _, s, _ := leadMeta(ch, time.Now()); s != tc.label {
			t.Errorf("%s/%s says %q, want %q", tc.state, tc.phase, s, tc.label)
		}
		if leadCIFailed(&ch) != (tc.phase == "ci_failed" && tc.state != "error") {
			t.Errorf("%s/%s: CI failed %v", tc.state, tc.phase, leadCIFailed(&ch))
		}
	}

	kids := []api.LeadChild{
		kid("settled", "done", "settled"), kid("merging", "done", "merging"), kid("done", "done", ""), kid("review", "idle", "review"),
		kid("working", "working", ""), kid("ci", "done", "ci_failed"),
	}
	if n := leadCount(kids); n != (leadCounts{total: 6, working: 1, needsYou: 1, review: 1, done: 3}) {
		t.Errorf("counts %+v", n)
	}
	leadSortInPlace(kids, leadSortRunning)
	var got []string
	for _, ch := range kids {
		got = append(got, ch.Ref)
	}
	if s := strings.Join(got, " "); s != "ci working review done merging settled" {
		t.Errorf("sorted %s", s)
	}
}

func TestLeadCardText(t *testing.T) {
	i18n.SetLanguage("en")
	now := time.UnixMilli(1_700_000_000_000)
	ago := func(d time.Duration) int64 { return now.Add(-d).UnixMilli() }
	for _, tc := range []struct {
		ms   int64
		want string
	}{
		{0, ""}, {ago(20 * time.Second), "now"}, {ago(3 * time.Minute), "3m"},
		{ago(2*time.Hour + 5*time.Minute), "2h"}, {ago(50 * time.Hour), "2d"},
	} {
		if got := leadAgo(now, tc.ms); got != tc.want {
			t.Fatalf("ago %d: %q, want %q", tc.ms, got, tc.want)
		}
	}

	ch := api.LeadChild{Agent: "claude", State: "needs_you", UpdatedAt: ago(3 * time.Minute), Computer: &api.LeadComputer{ID: "ab12", Label: "Mac mini"}}
	if b, s, a := leadMeta(ch, now); b != "Claude Code · Mac mini · " || s != "Needs you" || a != " · 3m" {
		t.Fatalf("meta %q %q %q", b, s, a)
	}
	ch = api.LeadChild{Agent: "alma", State: "working"}
	if b, s, a := leadMeta(ch, now); b != "Alma · " || s != "Working" || a != "" {
		t.Fatalf("meta here %q %q %q", b, s, a)
	}
	if leadTitle("  ") != "Untitled" || leadTitle(" Fix ") != "Fix" {
		t.Fatal("title")
	}
	if !leadCoding("claude") || leadCoding("alma") || leadCoding("") {
		t.Fatal("coding")
	}
}

func TestLeadBanners(t *testing.T) {
	i18n.SetLanguage("en")
	l := &api.LeadLinks{
		Ref:         "alma:t2",
		LedBy:       &api.LeadInfo{Ref: "alma:t1", Title: "Ship 1.2", Open: api.LeadOpen{ThreadID: "t1"}},
		HandoffFrom: &api.LeadLinkRef{Agent: "codex", Title: "", Open: api.LeadOpen{Pane: "w2:p7"}},
		HandoffTo: []api.LeadLinkRef{
			{Agent: "claude", Title: "Fix build", Computer: &api.LeadComputer{ID: "ab12", Label: "Mac mini"}, Open: api.LeadOpen{Pane: "w1:p4"}},
			{Agent: "alma", Title: "Notes", Open: api.LeadOpen{ThreadID: "t9"}},
		},
	}
	bs := leadBanners(l)
	want := []string{"Led by Ship 1.2", "Continued from Untitled", "Continued in Fix build · Claude Code on Mac mini", "Continued in Notes · Alma"}
	if len(bs) != len(want) {
		t.Fatalf("banners %+v", bs)
	}
	for i, b := range bs {
		if b.text != want[i] {
			t.Fatalf("banner %d: %q, want %q", i, b.text, want[i])
		}
	}
	if bs[0].open.ThreadID != "t1" || bs[2].open.Pane != "w1:p4" || bs[2].key == bs[3].key {
		t.Fatalf("banner targets %+v", bs)
	}
	// A lead is not "Led by" itself.
	if got := leadBanners(&api.LeadLinks{Ref: "alma:t1", LedBy: &api.LeadInfo{Ref: "alma:t1"}}); len(got) != 0 {
		t.Fatalf("self banner %+v", got)
	}
	if leadBanners(nil) != nil {
		t.Fatal("nil links")
	}
}

func TestLeadHandoffChoices(t *testing.T) {
	cwd := "/src/app"
	tg := &api.LeadTargets{
		Agents: []api.LeadTargetAgent{{ID: "alma", Installed: true}, {ID: "codex", Installed: false}, {ID: "claude", Installed: true}},
		Computers: []api.LeadTargetComputer{
			{ID: "local", Label: "This Mac"}, {ID: "", Label: "?"}, {ID: "ab12", Label: "Mac mini"},
		},
		Cwd:          &cwd,
		DefaultAgent: "codex", // not installed: the first installed one is chosen
	}
	ags := leadHandoffAgents(tg)
	if len(ags) != 2 || ags[0].ID != "alma" || ags[1].ID != "claude" {
		t.Fatalf("agents %+v", ags)
	}
	if pcs := leadHandoffComputers(tg); len(pcs) != 1 || pcs[0].ID != "ab12" {
		t.Fatalf("computers %+v", pcs)
	}
	if got := leadHandoffDefault(tg); got != "alma" {
		t.Fatalf("default %q", got)
	}
	tg.DefaultAgent = "claude"
	if got := leadHandoffDefault(tg); got != "claude" {
		t.Fatalf("default %q", got)
	}
	if to := leadHandoffTo("claude", "ab12", " /src/app "); to.Agent != "claude" || to.Computer != "ab12" || to.Cwd != "/src/app" {
		t.Fatalf("to %+v", to)
	}
	if to := leadHandoffTo("alma", "ab12", "/src/app"); to.Cwd != "" || to.Computer != "" { // an Alma chat runs here (Discord: jym)
		t.Fatalf("alma takes no folder: %+v", to)
	}
	if leadHandoffAgents(nil) != nil || leadHandoffComputers(nil) != nil {
		t.Fatal("nil targets")
	}
}

func TestLeadAllAgentsAndPerComputerChoices(t *testing.T) {
	wantLabels := map[string]string{
		"alma":      "Alma",
		"claude":    "Claude Code",
		"codex":     "Codex",
		"pi":        "pi",
		"omp":       "omp",
		"amp":       "Amp",
		"opencode":  "OpenCode",
		"devin":     "Devin",
		"hermes":    "Hermes",
		"agy":       "Antigravity",
		"grok":      "Grok Build",
		"codebuddy": "CodeBuddy Code",
	}
	for id, want := range wantLabels {
		if got := leadAgentLabel(id); got != want {
			t.Errorf("leadAgentLabel(%q) = %q, want %q", id, got, want)
		}
		if id != "alma" && !leadCoding(id) {
			t.Errorf("leadCoding(%q) = false, want true", id)
		}
	}
	if leadCoding("alma") {
		t.Fatal("leadCoding(alma) = true")
	}

	tg := &api.LeadTargets{
		Agents: []api.LeadTargetAgent{
			{ID: "alma", Label: "Alma", Installed: true},
			{ID: "claude", Label: "Claude Code", Installed: true},
			{ID: "omp", Label: "omp", Installed: true},
			{ID: "opencode", Label: "OpenCode", Installed: false},
		},
		Computers: []api.LeadTargetComputer{
			{
				ID: "pc1", Label: "Studio", State: "ready",
				Agents: []api.LeadTargetAgent{
					{ID: "claude", Label: "Claude Code", Installed: false},
					{ID: "opencode", Label: "OpenCode", Installed: true},
					{ID: "grok", Label: "Grok Build", Installed: true},
				},
			},
			{
				ID: "pc2", Label: "Empty Box", State: "ready",
				Agents: []api.LeadTargetAgent{
					{ID: "claude", Label: "Claude Code", Installed: false},
				},
			},
			{ID: "pc3", Label: "Unprobed", State: "offline"},
		},
		DefaultAgent: "claude",
	}
	// Remote computer uses its own installed coding agents plus Alma.
	gotPC1 := leadHandoffAgentsFor(tg, "pc1", nil)
	if len(gotPC1) != 3 || gotPC1[0].ID != "alma" || gotPC1[1].ID != "opencode" || gotPC1[2].ID != "grok" {
		t.Fatalf("pc1 agents = %+v", gotPC1)
	}
	// Reconciling from local coding agent "claude" to pc1 switches to pc1's coding agent "opencode".
	if got := leadHandoffReconcileAgent(tg, "claude", "pc1", nil); got != "opencode" {
		t.Fatalf("reconcile claude -> pc1 = %q, want opencode", got)
	}
	// Reconciling from "alma" to pc1 picks a coding agent on pc1 (since Alma runs locally).
	if got := leadHandoffReconcileAgent(tg, "alma", "pc1", nil); got != "opencode" {
		t.Fatalf("reconcile alma -> pc1 = %q, want opencode", got)
	}
	// Remote computer with no coding agents installed falls back to Alma.
	if got := leadHandoffReconcileAgent(tg, "opencode", "pc2", nil); got != "alma" {
		t.Fatalf("reconcile opencode -> pc2 = %q, want alma", got)
	}
	// Unprobed computer uses live herdr store's installed list when available, else falls back to local.
	gotPC3Store := leadHandoffAgentsFor(tg, "pc3", []herdr.AgentKind{"amp", "devin"})
	if len(gotPC3Store) != 3 || gotPC3Store[0].ID != "alma" || gotPC3Store[1].ID != "amp" || gotPC3Store[2].ID != "devin" {
		t.Fatalf("pc3 store fallback = %+v", gotPC3Store)
	}
	gotPC3Local := leadHandoffAgentsFor(tg, "pc3", nil)
	if len(gotPC3Local) != 3 || gotPC3Local[0].ID != "alma" || gotPC3Local[1].ID != "claude" || gotPC3Local[2].ID != "omp" {
		t.Fatalf("pc3 local fallback = %+v", gotPC3Local)
	}
}


// TestLeadHandoffRemoteFolder: a folder handed to another computer is the
// one that computer reads (~/… under home), and goes back as it was when
// this computer is chosen again; one typed stays (Discord: jym).
func TestLeadHandoffRemoteFolder(t *testing.T) {
	for _, c := range [][3]string{
		{"/Users/me/code/app", "/Users/me", "~/code/app"},
		{"/Users/me/code/app/", "/Users/me/", "~/code/app"},
		{"/Users/me", "/Users/me", "~"},
		{"/Users/meg/app", "/Users/me", "/Users/meg/app"},
		{"/opt/src", "/Users/me", "/opt/src"},
		{`C:\Users\Me\code\app`, `c:\users\me`, "~/code/app"},
		{"", "/Users/me", ""},
	} {
		if got := leadRemoteCwd(c[0], c[1]); got != c[2] {
			t.Errorf("leadRemoteCwd(%q, %q) = %q, want %q", c[0], c[1], got, c[2])
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip("no home")
	}
	local := filepath.Join(home, "code", "app")
	h := &leadHandoff{cwd: local, sourceCwd: local}
	h.setComputer("ab12")
	if h.computer != "ab12" || h.cwd != "~/code/app" {
		t.Fatalf("remote: %+v", h)
	}
	h.setComputer("")
	if h.computer != "" || h.cwd != local {
		t.Fatalf("back here: %+v", h)
	}
	h.setComputer("ab12")
	h.cwd = "~/work/app"
	h.setComputer("cd34")
	if h.cwd != "~/work/app" {
		t.Fatalf("typed folder kept: %q", h.cwd)
	}
}

// TestLeadHandoffSameComputerAndCwd: handing off a chat on a paired
// computer (herdr:<host>/<pane>) auto-selects that same computer and
// pre-fills its folder; switching to another computer maps home paths to
// ~/…, and switching back restores the exact source folder.
func TestLeadHandoffSameComputerAndCwd(t *testing.T) {
	if got := leadRefComputer("herdr:hq1234567890abcd/w1:p2"); got != "hq1234567890abcd" {
		t.Fatalf("leadRefComputer remote = %q", got)
	}
	if got := leadRefPane("herdr:hq1234567890abcd/w1:p2"); got != "w1:p2" {
		t.Fatalf("leadRefPane remote = %q", got)
	}
	if got := leadRefComputer("herdr:w1:p2"); got != "" {
		t.Fatalf("leadRefComputer local = %q", got)
	}
	if got := leadRefComputer("alma:t1"); got != "" {
		t.Fatalf("leadRefComputer alma = %q", got)
	}

	for _, c := range [][2]string{
		{"/Users/me/workspace/projects/alma", "~/workspace/projects/alma"},
		{"/Users/me", "~"},
		{"/home/me/src/alma/", "~/src/alma"},
		{`C:\Users\joe\code\app`, "~/code/app"},
		{"/Users/Shared/repo", "/Users/Shared/repo"},
		{`C:\Users\Public\docs`, `C:\Users\Public\docs`},
		{"/opt/src", "/opt/src"},
	} {
		if got := leadGuessHomeCwd(c[0]); got != c[1] {
			t.Errorf("leadGuessHomeCwd(%q) = %q, want %q", c[0], got, c[1])
		}
	}

	remoteDir := "/home/me/workspace/projects/alma"
	hq := "hq1234567890abcd"
	tg := &api.LeadTargets{
		Agents:       []api.LeadTargetAgent{{ID: "alma", Installed: true}, {ID: "pi", Installed: true}},
		Computers:    []api.LeadTargetComputer{{ID: hq, Label: "hq"}, {ID: "pc2", Label: "Studio"}},
		Computer:     &hq,
		Cwd:          &remoteDir,
		DefaultAgent: "pi",
	}
	h := &leadHandoff{from: "herdr:" + hq + "/w1:p2"}
	h.applyTargets(tg, "", "/Users/laptop")
	if h.computer != hq || h.fromComputer != hq || h.cwd != remoteDir {
		t.Fatalf("same remote computer not selected/filled: %+v", h)
	}
	// Switching from hq to This computer maps hq's home folder to ~/…
	h.setComputerWithHome("", "/Users/laptop")
	if h.computer != "" || h.cwd != "~/workspace/projects/alma" {
		t.Fatalf("switch to local: %+v", h)
	}
	// Switching back to hq restores hq's exact folder.
	h.setComputerWithHome(hq, "/Users/laptop")
	if h.computer != hq || h.cwd != remoteDir {
		t.Fatalf("switch back to hq: %+v", h)
	}
	// Switching to a third computer maps to ~/…
	h.setComputerWithHome("pc2", "/Users/laptop")
	if h.computer != "pc2" || h.cwd != "~/workspace/projects/alma" {
		t.Fatalf("switch to pc2: %+v", h)
	}

	// Fallback cwd when an older server returns nil cwd and nil computer.
	tgOld := &api.LeadTargets{
		Agents:       []api.LeadTargetAgent{{ID: "pi", Installed: true}},
		Computers:    []api.LeadTargetComputer{{ID: hq, Label: "hq"}},
		DefaultAgent: "pi",
	}
	h2 := &leadHandoff{from: "herdr:" + hq + "/w1:p2"}
	h2.applyTargets(tgOld, "/Users/me/workspace/alma", "/Users/laptop")
	if h2.computer != hq || h2.cwd != "/Users/me/workspace/alma" {
		t.Fatalf("fallback cwd + ref computer: %+v", h2)
	}
}

// TestHdsBrowseLoadOrHome: a folder that computer does not have lists its
// home instead, for the Hand off dialog's browser.
func TestHdsBrowseLoadOrHome(t *testing.T) {
	hdsListFoldersHook = func(dir string) (hdsFolderListing, error) {
		if dir == "" {
			return hdsFolderListing{Path: "/home/joe", Home: "/home/joe", Parent: "/home", Dirs: []string{"src"}}, nil
		}
		return hdsFolderListing{}, errors.New("no such folder")
	}
	defer func() { hdsListFoldersHook = nil }()
	var queued []func()
	var mu sync.Mutex
	a := &App{ctx: context.Background()}
	a.post = func(fn func()) { mu.Lock(); queued = append(queued, fn); mu.Unlock() }
	st := &herdr.Store{}
	for _, orHome := range []bool{true, false} {
		a.hds.browse = hdsBrowse{open: true}
		a.hdsBrowseLoad(st, "~/code/app", "", orHome)
		for i := 0; i < 100 && a.hds.browse.loading; i++ {
			time.Sleep(10 * time.Millisecond)
			mu.Lock()
			q := queued
			queued = nil
			mu.Unlock()
			for _, fn := range q {
				fn()
			}
		}
		b := a.hds.browse
		if orHome && (b.path != "/home/joe" || b.err != "") {
			t.Fatalf("home not listed: %+v", b)
		}
		if !orHome && b.err == "" {
			t.Fatalf("missing folder should fail without orHome: %+v", b)
		}
	}
}
