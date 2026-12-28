package app

// One click folds or opens every tool call and every thinking block of a
// turn (Discord: lxcontract). The button sits on the user message's
// toolbar, after More, and shows there without hover whenever the replies
// to that message have any of them — one call included, so every turn that
// did something has it and none reads as missing (Discord: lxcontract):
// when anything of the turn is open
// it folds it all, else it opens it all — each activity rail as the
// timeline, every tool row's detail, and a reasoning-with-images block, in
// every assistant message up to the next user message. It only sets each
// item's state; their own toggles work as before. The regions snap rather
// than ease, so that a dozen of them don't slide at once, and the toolbar
// keeps its place on screen as the turn below it grows or shrinks.

import (
	"fmt"
	"strings"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

var (
	tfChevronsDownUp = lucide(`<path d="m7 20 5-5 5 5"></path><path d="m7 4 5 5 5-5"></path>`)
	tfChevronsUpDown = lucide(`<path d="m7 15 5 5 5-5"></path><path d="m7 9 5-5 5 5"></path>`)
)

// tfSnapFor is how long after a bulk toggle the turn's regions snap.
const tfSnapFor = 150 * time.Millisecond

// turnFold is what of a turn folds: its activity segments with their tool
// rows, and its reasoning-with-images blocks.
type turnFold struct {
	msg     string // the message's id
	segs    []turnFoldSeg
	reasons []string // w5 reasoning block keys
	tasks   []string // subagent (Task) card keys, as tkTaskBlock keys them
	units   int      // tool calls and thinking blocks
}

type turnFoldSeg struct {
	key  string
	rows []string
}

// turnFoldOf lists the turn's foldable blocks, keyed as msgActivity,
// msgPhaseBody and w5Reasoning key their state.
func turnFoldOf(m *api.Message, d *msgDerived) turnFold {
	f := turnFold{msg: m.ID}
	for gi := range d.groups {
		g := &d.groups[gi]
		switch g.kind {
		case msgGroupActivity:
			seg := turnFoldSeg{key: fmt.Sprintf("%s-activity-%d", m.ID, g.start)}
			for _, ph := range g.phases {
				if ph.kind == "thinking" {
					f.units++
					continue
				}
				for _, i := range ph.items {
					if m.Message.Parts[i].IsTool() {
						f.units++
						seg.rows = append(seg.rows, fmt.Sprintf("%s-row-%d", seg.key, i))
					}
				}
			}
			f.segs = append(f.segs, seg)
		case w5GroupReasoning:
			f.units++
			f.reasons = append(f.reasons, m.ID+":"+itoa(g.start))
		}
	}
	f.tasks = tkFoldKeys(m) // tkfold.go
	f.units += len(f.tasks)
	return f
}

// turnFoldFor is turnFoldOf, kept on the derived parts while they hold.
func turnFoldFor(m *api.Message, d *msgDerived) *turnFold {
	if d.fold == nil {
		f := turnFoldOf(m, d)
		d.fold = &f
	}
	return d.fold
}

// turnFoldAnyOpen is whether any of the turn's blocks shows open: a rail
// (the timeline or one phase), or a reasoning block. A row's detail inside
// a folded rail doesn't show, so it doesn't count.
//
// While the turn streams, its rails hold themselves open, so what counts is
// what each one showed last frame; one held by an approval can't fold, so it
// doesn't count, or the button would read Collapse all for good.
func (a *App) turnFoldAnyOpen(fs []turnFold, live bool) bool {
	s := a.msgState()
	segs := a.w5().act.segs
	for _, f := range fs {
		for _, seg := range f.segs {
			if sg := segs[seg.key]; live && sg != nil {
				if sg.shown && !sg.pinned {
					return true
				}
				continue
			}
			if st := s.segs[seg.key]; st != nil && (st.timeline || st.selected >= 0) {
				return true
			}
		}
		for _, k := range f.reasons {
			if b := a.w5().reason.blocks[k]; b != nil && b.open {
				return true
			}
		}
		if a.tkFoldAnyOpen(f.tasks) {
			return true
		}
	}
	return false
}

// turnFoldSet opens or folds every block of the turn.
func (a *App) turnFoldSet(fs []turnFold, open bool, now time.Time) {
	s := a.msgState()
	rs := &a.w5().reason
	if rs.blocks == nil {
		rs.blocks = map[string]*w5ReasonBlock{}
	}
	s.foldSnap, s.foldSnapUntil = s.foldSnap[:0], now.Add(tfSnapFor)
	a.w5().floor.hand = now // w5FloorLetGo
	for _, f := range fs {
		for _, seg := range f.segs {
			st := s.segs[seg.key]
			if st == nil {
				st = &msgSegState{selected: -1, hoverPhase: -1}
				s.segs[seg.key] = st
			}
			st.timeline, st.selected = open, -1
			// A rail of the streaming turn holds itself open: folding ends
			// the hold, as its own header does, and opening resumes it.
			sg := a.w5ActSeg(seg.key)
			if open {
				a.w5ActResume(seg.key)
			} else {
				a.w5ActLeave(seg.key, true, true)
			}
			sg.shown = open
			for _, r := range seg.rows {
				s.rows[r] = open
			}
		}
		for _, k := range f.reasons {
			b := rs.blocks[k]
			if b == nil {
				b = &w5ReasonBlock{}
				rs.blocks[k] = b
			}
			b.open, b.closeAt = open, time.Time{}
		}
		a.tkFoldSet(f.msg, f.tasks, open) // tkfold.go
		s.foldSnap = append(s.foldSnap, f.msg+"-activity-")
	}
}

// turnFoldSnaps is whether the collapse region key belongs to a turn just
// folded or opened at once, so it takes its end state without easing.
func (a *App) turnFoldSnaps(c *ui.Context, key string) bool {
	s := a.msgState()
	if len(s.foldSnap) == 0 {
		return false
	}
	if !c.Now().Before(s.foldSnapUntil) {
		s.foldSnap = s.foldSnap[:0]
		return false
	}
	for _, pre := range s.foldSnap {
		if strings.HasPrefix(key, pre) {
			return true
		}
	}
	return false
}

// turnFoldKey is the toolbar's scroll-anchor key (w5ActRoot).
func turnFoldKey(m *api.Message) string { return m.ID + "-fold" }

// userTurnFold is what folds of the replies to the user message at i: every
// assistant message after it up to the next user message. live is whether
// the turn's last reply is still streaming; its rails then hold themselves.
func (a *App) userTurnFold(ts *threadState, msgs []api.Message, i int) (fs []turnFold, units int, live bool) {
	gen := a.generating[ts.id]
	tail := n1LiveTailIndex(msgs, gen)
	for j := i + 1; j < len(msgs) && msgs[j].Role() != "user"; j++ {
		m := &msgs[j]
		if m.Role() != "assistant" || ryJoined(msgs, j) {
			continue
		}
		// ry_retrychain.go: a reply a retry resumed is one, as msgRow draws it
		end := ryChainEnd(msgs, j)
		if end > j {
			m = ryMerged(msgs, j, end)
		}
		streaming := gen && j <= tail && tail <= end // as chatList hands it to msgRow
		live = live || streaming
		f := turnFoldFor(m, a.msgDerive(m, streaming))
		if f.units > 0 {
			fs = append(fs, *f)
			units += f.units
		}
	}
	return fs, units, live
}

// turnFoldButton is the user toolbar's fold-all / open-all button for the
// replies to that message, nothing when they have no tool call or thinking
// to fold. A lone call has it too: it opens the rail and the call's detail
// in one click, and a turn without it read as a bug (Discord: lxcontract).
// It shows while the replies stream as well, so a long run can be folded
// as it goes (Discord: lxcontract).
func (a *App) turnFoldButton(c *ui.Context, p *theme.Palette, ts *threadState, msgs []api.Message, i int, btn ghostIcon) {
	fs, units, live := a.userTurnFold(ts, msgs, i)
	if units == 0 {
		return
	}
	open := a.turnFoldAnyOpen(fs, live)
	icon, label := tfChevronsUpDown, i18n.T("activity.expandAll", "Expand all")
	if open {
		icon, label = tfChevronsDownUp, i18n.T("activity.collapseAll", "Collapse all")
	}
	if turnFoldPill(c, p, btn, icon, label).Clicked() {
		a.w5ActAnchorStart(c, turnFoldKey(&msgs[i])) // keep the toolbar where it is
		a.turnFoldSet(fs, !open, c.Now())
	}
}

// turnFoldPill is the button: the chevrons and their words, since the bare
// icon at the toolbar's end went unnoticed (Discord: lxcontract).
func turnFoldPill(c *ui.Context, p *theme.Palette, g ghostIcon, icon *ui.SVG, label string) ui.Element {
	b := ui.ButtonBase(c).Height(g.w).Radius(g.radius).Label(label).Padding(0, 7).Gap(4).AlignItems(ui.Center)
	if b.Hovered() {
		b.Background(g.hoverBg)
	}
	b.Transition(colorFade(hoverDuration))
	return b.Children(func() {
		ui.Icon(c, icon).Size(g.icon, g.icon).TextColor(g.fg)
		ui.Text(c, label).FontSize(11).LineHeight(1.4).TextColor(g.fg).Unselectable()
	})
}
