package herdr

// A workspace whose last tab was closed.
//
// Closing it dropped the workspace from the window, so the next chat there
// meant adding the folder again (Discord: INNOKSADK, Ian); a terminal opened
// in its place came back each time it was closed (Discord: xiaoyumuxi). With
// keep_workspace the workspace stays in the window doc with no tabs, marked,
// and the snapshot lists it until workspace.close. The mark tells it from a
// workspace that has no tabs because nothing ever opened in it.

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

const (
	// KeepWorkspaceParam is tab.close's flag: the workspace stays when this
	// was its last tab.
	KeepWorkspaceParam = "keep_workspace"
	// KeptSpaceMark is the mark on the workspace: { machine, folder } when
	// its terminals ran on another machine over ssh, else {}.
	KeptSpaceMark = "alma_kept"
)

// keptEmpty is whether a workspace stays listed though no tab is in it.
func keptEmpty(space *jsonx.Object) bool {
	tabs, _ := val(space, "tabs").([]any)
	return len(tabs) == 0 && objOf(val(space, KeptSpaceMark)) != nil
}

// keptMachine is the machine an emptied workspace was on ("" for this
// computer) and its folder there: no terminal is left to say it.
func keptMachine(space *jsonx.Object) (machine, folder string) {
	if !keptEmpty(space) {
		return "", ""
	}
	mark := objOf(val(space, KeptSpaceMark))
	machine, _ = strAt(mark, "machine")
	folder, _ = strAt(mark, "folder")
	return machine, folder
}

// keptDistro is the WSL distro an emptied workspace was in ("" for none).
func keptDistro(space *jsonx.Object) string {
	if !keptEmpty(space) {
		return ""
	}
	d, _ := strAt(objOf(val(space, KeptSpaceMark)), "distro")
	return d
}

// keptSpace is space as it stays once the tab holding these terminals, its
// last, is closed; nil when it has no id to stay under.
func (s *CoreSource) keptSpace(space *jsonx.Object, addresses []string) *jsonx.Object {
	id, _ := strAt(space, "id")
	if id == "" {
		return nil
	}
	mark := jsonx.NewObject()
	folder, _ := strAt(space, "folder")
	live, _ := s.liveTerminals()
	for _, t := range live {
		if firstIndex(addresses, addressOf(t)) < 0 {
			continue
		}
		// The folder the list showed for it, so its name doesn't change.
		if f, _ := resolveSpaceFolder(space, []*jsonx.Object{t}, s.home); f != "" {
			folder = f
		} else {
			folder = s.hostFolder(t)
		}
		if name := MachineOf(addressOf(t)); name != "" {
			m := s.machineTarget(func(m *jsonx.Object) bool { return val(m, "name") == name })
			if !strings.HasPrefix(targetOf(m), "wsl.exe -d ") {
				mark = obj("machine", name, "folder", coreTerminalFolder(t, s.home))
			} else if d := wslDistroOf(m); d != "" {
				mark = obj("distro", d)
			}
		}
		break
	}
	name, _ := strAt(space, "name")
	stay := obj("id", id, "folder", "", "name", name, "tabs", []any{}, KeptSpaceMark, mark)
	if folder != "" {
		stay.Set("folder", folder)
	}
	return stay
}

// markKept leaves sp in the window as stay.
func markKept(sp, stay *jsonx.Object) {
	if f := val(stay, "folder"); f != nil {
		sp.Set("folder", f)
	}
	sp.Set(KeptSpaceMark, val(stay, KeptSpaceMark))
}
