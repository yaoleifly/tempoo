package chromelive

import "strings"

// KeyEvents is a chord ("Enter", "cmd+shift+z") as the two
// Input.dispatchKeyEvent calls that press and let go of it, for the other
// driver of a browser (iabchrome).
func KeyEvents(s string) (down, up map[string]any) {
	c := chordOf(s)
	if c.modifiers&modShift != 0 && jsLen(c.key) == 1 {
		c.key = strings.ToUpper(c.key)
	}
	f := keyInfo(c.key)
	fields := func(typ string) map[string]any {
		return map[string]any{"type": typ, "key": f.key, "code": f.code, "windowsVirtualKeyCode": f.vk, "modifiers": c.modifiers}
	}
	down = fields("rawKeyDown")
	if f.text != "" && c.modifiers&^modShift == 0 {
		down["type"], down["text"] = "keyDown", f.text
	}
	if len(c.commands) > 0 {
		down["commands"] = c.commands
	}
	return down, fields("keyUp")
}
