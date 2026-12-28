package herdr

// Pseudo-terminals run out (PM-387).
//
// Every herdr chat's terminal holds a pty, a sleeping chat's too, and a
// resting one's (corerest.go: the rest script waits in the same terminal).
// macOS has 511 of them for the whole computer (kern.tty.ptmx_max). A
// person with ~480 chats had every pty taken, and each new chat, shell
// and Terminal window failed with "cannot start "/bin/zsh": Device not
// configured (os error 6)".
//
// herdr-core keeps a kept terminal's program running (it starts it again
// when it ends), so a chat's tab can't stay without its pty. A sleeping
// chat can be archived instead: its tab closes and Archive opens it again
// in the same session. So:
//   - each sweep keeps PtyReserve ptys free, archiving the sleeping chats
//     last used longest ago;
//   - a new tab that fails for want of a pty archives some at once and is
//     tried again; when none can go, its error says what to do.

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// PtyFreeMax is the most sleeping chats one call archives.
const PtyFreeMax = 32

// WindowsAsleepMax is how many sleeping chats keep their terminal on
// Windows. ConPTY has no limit to run into, but a sleeping chat's shell
// can't be put to rest there either (corerest.go is for Unix shells): each
// holds a PowerShell and an OpenConsole, about 40 MB, and herdr-core starts
// them all at once when it starts. 266 sleeping chats took 14 GB.
const WindowsAsleepMax = 40

// asleepMax is the limit on goos (0: none).
func asleepMax(goos string) int {
	if goos == "windows" {
		return WindowsAsleepMax
	}
	return 0
}

// PtyReserve is how many of the computer's max ptys the sweep keeps free
// for new chats, shells and other apps' terminals: a fifth, 96 at least
// (102 of macOS's 511).
func PtyReserve(max int) int {
	r := max / 5
	if r < 96 {
		r = 96
	}
	if r > max/2 {
		r = max / 2
	}
	return r
}

// PtysToFree is how many ptys must be freed so PtyReserve stay free.
func PtysToFree(used, max int) int {
	if max <= 0 {
		return 0
	}
	if n := used - (max - PtyReserve(max)); n > 0 {
		return n
	}
	return 0
}

// IsPtyExhausted is whether err is a terminal that couldn't start for want
// of a pty: macOS answers ENXIO ("Device not configured", os error 6) once
// kern.tty.ptmx_max are open, Linux ENOSPC once kernel.pty.max are.
func IsPtyExhausted(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	var re *RPCError
	if errors.As(err, &re) {
		msg = re.Code + ": " + re.Message
	}
	if !strings.Contains(msg, "spawn_failed") && !strings.Contains(msg, "cannot start") {
		return false
	}
	for _, s := range []string{"Device not configured", "os error 6)", "No space left on device", "os error 28)", "out of pty devices"} {
		if strings.Contains(msg, s) {
			return true
		}
	}
	return false
}

// ptyExhaustedError is the error a new tab answers when no pty could be
// freed for it.
func ptyExhaustedError(err error) error {
	used, max, ok := PtyUsage()
	what := "every pseudo-terminal this computer allows is in use"
	if ok {
		what = fmt.Sprintf("all %d pseudo-terminals this computer allows are in use (%d open)", max, used)
	}
	return &RPCError{
		Code:    "spawn_failed",
		Message: "No terminal left to open the chat in: " + what + ". Archive chats you no longer need, or close other terminal windows, then try again. (" + err.Error() + ")",
	}
}

// ptyCandidate is a sleeping chat FreePtys may archive.
type ptyCandidate struct {
	id   string
	last float64
}

// FreePtys archives up to need (PtyFreeMax at most) of the sleeping chats
// last used longest ago, and answers how many went. A chat someone has
// open, is typing into, is waking or closing, on another computer, or the
// last tab of its workspace (archiving it opens a shell to keep the
// workspace, so it frees nothing) stays.
func (w *SleepSweep) FreePtys(need int, why string) int {
	if w.Archive == nil || need <= 0 {
		return 0
	}
	if need > PtyFreeMax {
		need = PtyFreeMax
	}
	w.freeMu.Lock()
	defer w.freeMu.Unlock()
	c := w.Calls
	var snapshot any
	if c.Router.Snapshot != nil {
		if s := c.Router.Snapshot(); s != nil {
			snapshot = s
		}
	}
	panes := map[string]*jsonx.Object{}
	for _, v := range asAnyList(routeField(snapshot, "panes")) {
		if p := objOf(v); p != nil {
			if id, ok := p.Val("pane_id").(string); ok {
				panes[id] = p
			}
		}
	}
	var picks []ptyCandidate
	for _, e := range c.Asleep.List() {
		id, _ := e.Val("pane_id").(string)
		p := panes[id]
		if p == nil || !jsonx.Truthy(e.Val("asleep")) {
			continue
		}
		if c.Router.remoteAddress(id) != "" || has(w.Viewed, id) || has(w.Closing, id) || has(w.Restarting, id) ||
			has(w.AtTerminal, id) || c.Waking(id) || c.SleepOp(id) {
			continue
		}
		if KeepWorkspaceParams(snapshot, jsonx.ToString(p.Val("tab_id")), "") != nil {
			continue
		}
		last, _ := e.Val("slept_at").(float64)
		if w.LastActive != nil {
			if at, ok := w.LastActive(p); ok {
				last = math.Max(last, at)
			}
		}
		picks = append(picks, ptyCandidate{id, last})
	}
	sort.SliceStable(picks, func(i, j int) bool { return picks[i].last < picks[j].last })
	freed := 0
	for _, pick := range picks {
		if freed >= need {
			break
		}
		if err := w.Archive(pick.id); err != nil {
			w.warnf("[herdr] archive %s to free a pty: %s", pick.id, err.Error())
			continue
		}
		freed++
	}
	if freed > 0 {
		c.logf("[herdr] %s: archived %d sleeping chats to free their terminals (find them under Archive; opening one resumes it)", why, freed)
		c.kick()
	} else if len(picks) == 0 {
		w.warnf("[herdr] %s: no sleeping chat can be archived to free a terminal", why)
	}
	return freed
}

// limitAsleep is the sweep's part where sleeping shells can't rest: archives
// the sleeping chats over AsleepMax.
func (w *SleepSweep) limitAsleep() {
	if w.AsleepMax <= 0 {
		return
	}
	open := map[string]bool{}
	for _, v := range w.Calls.Router.currentPanes() {
		id, _ := routeField(v, "pane_id").(string)
		open[id] = true
	}
	n := 0
	for _, e := range w.Calls.Asleep.List() {
		id, _ := e.Val("pane_id").(string)
		if jsonx.Truthy(e.Val("asleep")) && open[id] && w.Calls.Router.remoteAddress(id) == "" {
			n++
		}
	}
	if n > w.AsleepMax {
		w.FreePtys(n-w.AsleepMax, fmt.Sprintf("%d sleeping chats keep a shell each", n))
	}
}

// makePtyRoom is the sweep's part: keeps PtyReserve ptys free.
func (w *SleepSweep) makePtyRoom() {
	if w.Ptys == nil {
		return
	}
	used, max, ok := w.Ptys()
	if !ok {
		return
	}
	if need := PtysToFree(used, max); need > 0 {
		w.FreePtys(need, fmt.Sprintf("%d of %d ptys in use", used, max))
	}
}
