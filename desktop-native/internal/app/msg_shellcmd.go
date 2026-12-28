package app

// Which command a BashOutput reads (Discord: xiaoyumuxi). Its row said
// only "查看 shell 输出" and its card "运行中 · 无输出", so a turn that
// started several background shells gave no way to tell which one was
// read. The shell was started by a Bash call with run_in_background, whose
// result carries {bash_id, command, description}: the row names that
// shell by its description (or command), and the card shows its command.

import (
	"encoding/json"
	"sync"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// msgShellCmd is a background shell's start: Bash's command and description.
type msgShellCmd struct{ command, description string }

var msgShells struct {
	sync.Mutex
	byID map[string]msgShellCmd // bash_id →
	seen map[string]bool        // Bash calls read, by tool call id
}

// msgNoteShells records the background shells m's Bash calls started.
// Each finished call is decoded once.
func (a *App) msgNoteShells(m *api.Message) {
	if m == nil {
		return
	}
	if a.msgPass.m == m {
		if a.msgPass.shells {
			return // read for an earlier step of the reply being drawn
		}
		a.msgPass.shells = true
	}
	msgShells.Lock()
	defer msgShells.Unlock()
	for i := range m.Message.Parts {
		pt := &m.Message.Parts[i]
		if !pt.IsTool() || pt.ToolCallID == "" || msgToolName(pt) != "Bash" || len(pt.Output) == 0 || msgShells.seen[pt.ToolCallID] {
			continue
		}
		if msgShells.seen == nil {
			msgShells.seen, msgShells.byID = map[string]bool{}, map[string]msgShellCmd{}
		}
		msgShells.seen[pt.ToolCallID] = true
		var out struct {
			BashID      string `json:"bash_id"`
			Command     string `json:"command"`
			Description string `json:"description"`
		}
		if json.Unmarshal(pt.Output, &out) != nil || out.BashID == "" {
			continue
		}
		cmd := msgShellCmd{command: out.Command, description: out.Description}
		in := msgInput(pt)
		if cmd.command == "" {
			cmd.command = msgStr(in["command"])
		}
		if cmd.description == "" {
			cmd.description, _ = in["description"].(string)
		}
		msgShells.byID[out.BashID] = cmd
	}
}

// msgShellCmdOf is the shell a BashOutput part reads, if its start was seen.
func msgShellCmdOf(pt *api.Part) (msgShellCmd, bool) {
	id, _ := msgInput(pt)["bash_id"].(string)
	if id == "" {
		return msgShellCmd{}, false
	}
	msgShells.Lock()
	defer msgShells.Unlock()
	cmd, ok := msgShells.byID[id]
	return cmd, ok
}
