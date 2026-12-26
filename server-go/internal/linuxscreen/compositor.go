// Package linuxscreen is screen-linux.ts: a Linux computer's own screen
// and input for the phone's Screen tab (Hyprland, Sway, niri and other
// wlroots compositors through grim and their IPC, X11, the desktop portal).
//
// This file is what the compositors say: their outputs, workspaces, the
// focused window and the cursor, read from hyprctl, swaymsg and niri.
package linuxscreen

import (
	"errors"
	"math"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Rect is a region of the compositor's logical layout.
type Rect struct{ X, Y, Width, Height float64 }

// CompositorOutput is a monitor as the compositor reports it, in its
// logical layout. Scale is 0 where the compositor does not say (otherwise
// the real one, fractional on Hyprland/Sway); Dpms is nil where it does not
// say whether the monitor is powered.
type CompositorOutput struct {
	Name        string
	Description string
	X, Y        float64
	Width       float64
	Height      float64
	Focused     bool
	Scale       float64
	Dpms        *bool
}

// Workspace is a workspace on the shown monitor, as the phone's switcher
// draws it: ID is what switching to it takes; Apps its windows' apps, most
// recently used first, each once.
type Workspace struct {
	ID     string
	Name   string
	Active bool
	Apps   []string
}

// JSON is the workspace as the phone gets it.
func (w Workspace) JSON() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("id", w.ID)
	o.Set("name", w.Name)
	o.Set("active", w.Active)
	apps := make([]any, len(w.Apps))
	for i, a := range w.Apps {
		apps[i] = a
	}
	o.Set("apps", apps)
	return o
}

// ActiveWindow is the focused window as the compositor names it.
type ActiveWindow struct{ AppName, Title string }

var errNotJSON = errors.New("not JSON")

func parse(s string) (any, error) {
	v, err := jsonx.Parse([]byte(s))
	if err != nil {
		return nil, errNotJSON
	}
	return v, nil
}

// num is Number(o[key]): NaN when it is not there.
func num(o *jsonx.Object, key string) float64 {
	v, ok := o.Get(key)
	if !ok {
		return math.NaN()
	}
	return jsonx.ToNumber(v)
}

// numOr0 is Number(v) || 0.
func numOr0(o *jsonx.Object, key string) float64 {
	n := num(o, key)
	if math.IsNaN(n) {
		return 0
	}
	return n
}

func str(o *jsonx.Object, key string) (string, bool) {
	s, ok := o.Val(key).(string)
	return s, ok
}

// jsRound is Math.round.
func jsRound(x float64) float64 { return math.Floor(x + 0.5) }

func objects(v any) []*jsonx.Object {
	list, _ := v.([]any)
	out := make([]*jsonx.Object, 0, len(list))
	for _, e := range list {
		if o, _ := jsonx.AsObject(e); o != nil {
			out = append(out, o)
		}
	}
	return out
}

func boolPtr(v any) *bool {
	if b, ok := v.(bool); ok {
		return &b
	}
	return nil
}

// makeModel is [make, model] without the unknowns, joined.
func makeModel(o *jsonx.Object) string {
	var parts []string
	for _, k := range []string{"make", "model"} {
		if s, ok := str(o, k); ok && s != "" && s != "Unknown" {
			parts = append(parts, s)
		}
	}
	return strings.Join(parts, " ")
}

// ParseHyprMonitors is `hyprctl -j monitors`: x/y are logical,
// width/height the mode's pixels before scale and rotation.
func ParseHyprMonitors(js string) ([]CompositorOutput, error) {
	v, err := parse(js)
	if err != nil {
		return nil, err
	}
	var out []CompositorOutput
	for _, m := range objects(v) {
		name, ok := str(m, "name")
		if jsonx.Truthy(m.Val("disabled")) || !ok {
			continue
		}
		scale := 1.0
		if n := num(m, "scale"); n > 0 {
			scale = n
		}
		turned := math.Mod(num(m, "transform"), 2) == 1
		wk, hk := "width", "height"
		if turned {
			wk, hk = "height", "width"
		}
		desc, _ := str(m, "description")
		out = append(out, CompositorOutput{
			Name:        name,
			Description: desc,
			X:           numOr0(m, "x"),
			Y:           numOr0(m, "y"),
			Width:       jsRound(numOr0(m, wk) / scale),
			Height:      jsRound(numOr0(m, hk) / scale),
			Scale:       scale,
			Focused:     m.Val("focused") == true,
			Dpms:        boolPtr(m.Val("dpmsStatus")),
		})
	}
	return out, nil
}

func hasLockToken(v any) bool {
	switch x := v.(type) {
	case string:
		for _, tok := range strings.FieldsFunc(x, func(r rune) bool {
			return !((r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_')
		}) {
			if strings.EqualFold(tok, "LOCK") {
				return true
			}
		}
	case []any:
		for _, elem := range x {
			if hasLockToken(elem) {
				return true
			}
		}
	}
	return false
}

// HyprMonitorsLocked reports whether any enabled monitor in `hyprctl -j monitors`
// has direct scanout blocked by a session lock (`solitaryBlockedBy` containing
// `LOCK`), which Hyprland sets for ext-session-lock lockers (such as Omarchy's
// quickshell omarchy.lock) even when logind's LockedHint stays "no" (Discord: Alex).
func HyprMonitorsLocked(js string) bool {
	v, err := parse(js)
	if err != nil {
		return false
	}
	for _, m := range objects(v) {
		if jsonx.Truthy(m.Val("disabled")) {
			continue
		}
		if hasLockToken(m.Val("solitaryBlockedBy")) {
			return true
		}
	}
	return false
}

// ParseSwayOutputs is `swaymsg -r -t get_outputs`: rect is already logical.
func ParseSwayOutputs(js string) ([]CompositorOutput, error) {
	v, err := parse(js)
	if err != nil {
		return nil, err
	}
	var out []CompositorOutput
	for _, o := range objects(v) {
		name, ok := str(o, "name")
		rect, _ := jsonx.AsObject(o.Val("rect"))
		if o.Val("active") == false || !ok || !jsonx.Truthy(o.Val("rect")) {
			continue
		}
		c := CompositorOutput{Name: name, Description: makeModel(o), Focused: o.Val("focused") == true}
		if rect != nil {
			c.X, c.Y, c.Width, c.Height = numOr0(rect, "x"), numOr0(rect, "y"), numOr0(rect, "width"), numOr0(rect, "height")
		}
		if n := num(o, "scale"); n > 0 {
			c.Scale = n
		}
		// Sway 1.8+ says `power`; older ones `dpms`.
		if c.Dpms = boolPtr(o.Val("power")); c.Dpms == nil {
			c.Dpms = boolPtr(o.Val("dpms"))
		}
		out = append(out, c)
	}
	return out, nil
}

// ParseNiriOutputs is `niri msg --json outputs` (an object by connector
// name) with the focused output's name from `niri msg --json
// focused-output`. An output that is off has no `logical`.
func ParseNiriOutputs(js, focusedName string) ([]CompositorOutput, error) {
	v, err := parse(js)
	if err != nil {
		return nil, err
	}
	var list []*jsonx.Object
	if all, ok := jsonx.AsObject(v); ok && all != nil {
		for _, k := range all.Keys() {
			if o, _ := jsonx.AsObject(all.Val(k)); o != nil {
				list = append(list, o)
			}
		}
	} else {
		list = objects(v)
	}
	var out []CompositorOutput
	for _, o := range list {
		name, ok := str(o, "name")
		l, _ := jsonx.AsObject(o.Val("logical"))
		if !ok || l == nil {
			continue
		}
		c := CompositorOutput{Name: name, Description: makeModel(o),
			X: numOr0(l, "x"), Y: numOr0(l, "y"), Width: numOr0(l, "width"), Height: numOr0(l, "height"),
			Focused: focusedName != "" && name == focusedName}
		if n := num(l, "scale"); n > 0 {
			c.Scale = n
		}
		out = append(out, c)
	}
	return out, nil
}

// NiriFocusedName is the name in `niri msg --json focused-output`.
func NiriFocusedName(js string) string {
	v, err := parse(js)
	if err != nil {
		return ""
	}
	if o, _ := jsonx.AsObject(v); o != nil {
		if s, ok := str(o, "name"); ok {
			return s
		}
	}
	return ""
}

// AsleepOutputs are the outputs a capture region overlaps that are asleep.
func AsleepOutputs(outputs []CompositorOutput, r Rect) []CompositorOutput {
	var out []CompositorOutput
	for _, o := range outputs {
		if o.Dpms != nil && !*o.Dpms && o.X < r.X+r.Width && r.X < o.X+o.Width && o.Y < r.Y+r.Height && r.Y < o.Y+o.Height {
			out = append(out, o)
		}
	}
	return out
}

// AsleepMessage is DisplayAsleepError's: the monitors are off (DPMS) and
// couldn't be woken, so grim would only hang on them.
func AsleepMessage(names []string) string {
	return "The display is asleep (" + strings.Join(names, ", ") + " is powered off) and didn't wake up. " +
		"Wake it at the computer (move the mouse or press a key), then try again."
}

// HyprDpmsOnArgs is the `hyprctl dispatch` argv that powers one monitor on:
// the classic dispatcher, then the Lua one. A Hyprland running a Lua config
// (0.55+, Omarchy 4) parses every `dispatch` as Lua, so `dispatch dpms on
// DP-1` is a syntax error there. The Lua form must be a table: a bare
// `hl.dsp.dpms("on")` toggles.
func HyprDpmsOnArgs(name string) [][]string {
	return [][]string{
		{"dispatch", "dpms", "on", name},
		{"dispatch", "hl.dsp.dpms({ action = \"on\", monitor = " + jsonx.MarshalString(name) + " })"},
	}
}

// HyprWorkspaceArgs is the `hyprctl dispatch` argv that shows a workspace
// (an ID from ParseHyprWorkspaces), the classic then the Lua form.
func HyprWorkspaceArgs(id string) [][]string {
	lua := jsonx.MarshalString(id)
	if digits.MatchString(id) {
		lua = id
	}
	return [][]string{
		{"dispatch", "workspace", id},
		{"dispatch", "hl.dsp.focus({ workspace = " + lua + " })"},
	}
}

var digits = lazyre.New(`^\d+$`)

// Hyprctl runs hyprctl's dispatches in whichever form (classic or Lua)
// worked last: Run runs one command and gives its output ("ok" when the
// dispatch worked; a failed run's output and error joined).
type Hyprctl struct {
	Run func(args []string) (string, error)

	mu            sync.Mutex
	dpmsForm      int
	workspaceForm int
}

func (h *Hyprctl) try(forms [][]string, last *int) (bool, string) {
	h.mu.Lock()
	first := *last
	h.mu.Unlock()
	order := []int{first}
	for i := range forms {
		if i != first {
			order = append(order, i)
		}
	}
	tail := ""
	for _, f := range order {
		out, err := h.Run(forms[f])
		if err != nil {
			out = out + " " + err.Error()
		}
		if strings.TrimSpace(out) == "ok" {
			h.mu.Lock()
			*last = f
			h.mu.Unlock()
			return true, ""
		}
		tail = strings.TrimSpace(out)
	}
	return false, tail
}

// WakeOutputs powers Hyprland monitors on.
func (h *Hyprctl) WakeOutputs(names []string) error {
	for _, name := range names {
		if ok, last := h.try(HyprDpmsOnArgs(name), &h.dpmsForm); !ok {
			return errors.New("hyprctl couldn't power " + name + " on: " + last)
		}
	}
	return nil
}

// SwitchWorkspace shows a Hyprland workspace.
func (h *Hyprctl) SwitchWorkspace(id string) error {
	if ok, last := h.try(HyprWorkspaceArgs(id), &h.workspaceForm); !ok {
		return errors.New("hyprctl couldn't switch to workspace " + id + ": " + last)
	}
	return nil
}

// ParseHyprWorkspaces is `hyprctl -j workspaces`, `-j monitors` and `-j
// clients`: the workspaces on one monitor, by number, each with its apps.
// Named workspaces (negative ids) switch by `name:…`; the special
// (scratchpad) ones stay off the switcher, as on Hyprland's bar.
func ParseHyprWorkspaces(workspacesJSON, monitorsJSON, clientsJSON, output string) ([]Workspace, error) {
	lv, err := parse(workspacesJSON)
	if err != nil {
		return nil, err
	}
	mv, err := parse(monitorsJSON)
	if err != nil {
		return nil, err
	}
	cv, err := parse(clientsJSON)
	if err != nil {
		return nil, err
	}
	if _, ok := lv.([]any); !ok {
		return []Workspace{}, nil
	}
	var activeID any
	for _, m := range objects(mv) {
		if m.Val("name") == output {
			if aw, _ := jsonx.AsObject(m.Val("activeWorkspace")); aw != nil {
				activeID = aw.Val("id")
			}
			break
		}
	}
	type client struct {
		ws  float64
		app string
		at  float64
	}
	var windows []client
	for _, c := range objects(cv) {
		ws, _ := jsonx.AsObject(c.Val("workspace"))
		if c.Val("mapped") == false || ws == nil {
			continue
		}
		id, ok := ws.Val("id").(float64)
		if !ok {
			continue
		}
		app := ""
		for _, k := range []string{"class", "initialClass", "title"} {
			if v := c.Val(k); jsonx.Truthy(v) {
				app = jsonx.ToString(v)
				break
			}
		}
		windows = append(windows, client{id, app, numOr0(c, "focusHistoryID")})
	}
	sort.SliceStable(windows, func(i, j int) bool { return windows[i].at < windows[j].at })
	type ws struct {
		id   float64
		name string
	}
	var list []ws
	for _, w := range objects(lv) {
		id, ok := w.Val("id").(float64)
		name, nok := str(w, "name")
		if !ok || !nok || strings.HasPrefix(name, "special:") || w.Val("monitor") != output {
			continue
		}
		list = append(list, ws{id, name})
	}
	coll := collate.New(language.Und)
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		switch {
		case a.id > 0 && b.id > 0:
			return a.id < b.id
		case a.id > 0:
			return true
		case b.id > 0:
			return false
		}
		return coll.CompareString(a.name, b.name) < 0
	})
	out := make([]Workspace, 0, len(list))
	for _, w := range list {
		id := "name:" + w.name
		if w.id > 0 {
			id = jsonx.FormatNumber(w.id)
		}
		apps := []string{}
		for _, c := range windows {
			if c.ws == w.id && c.app != "" && !has(apps, c.app) {
				apps = append(apps, c.app)
			}
		}
		active := false
		if a, ok := activeID.(float64); ok && a == w.id {
			active = true
		}
		out = append(out, Workspace{ID: id, Name: w.name, Active: active, Apps: apps})
	}
	return out, nil
}

func has(list []string, v string) bool {
	for _, e := range list {
		if e == v {
			return true
		}
	}
	return false
}

// ParseSwayWorkspaces is `swaymsg -r -t get_workspaces` and `-t get_tree`:
// the workspaces on one output, each with its apps (none when the tree is
// unreadable).
func ParseSwayWorkspaces(workspacesJSON, treeJSON, output string) ([]Workspace, error) {
	lv, err := parse(workspacesJSON)
	if err != nil {
		return nil, err
	}
	if _, ok := lv.([]any); !ok {
		return []Workspace{}, nil
	}
	apps := map[string][]string{}
	var collect func(n *jsonx.Object, into *[]string)
	collect = func(n *jsonx.Object, into *[]string) {
		kids := append(objects(n.Val("nodes")), objects(n.Val("floating_nodes"))...)
		if len(kids) == 0 && n.Val("type") != "workspace" {
			app, _ := str(n, "app_id")
			if app == "" {
				if wp, _ := jsonx.AsObject(n.Val("window_properties")); wp != nil {
					app, _ = str(wp, "class")
				}
			}
			if app != "" && !has(*into, app) {
				*into = append(*into, app)
			}
		}
		for _, k := range kids {
			collect(k, into)
		}
	}
	var walk func(n *jsonx.Object)
	walk = func(n *jsonx.Object) {
		if name, ok := str(n, "name"); ok && n.Val("type") == "workspace" {
			into := []string{}
			collect(n, &into)
			apps[name] = into
			return
		}
		for _, k := range objects(n.Val("nodes")) {
			walk(k)
		}
	}
	if tv, err := parse(treeJSON); err == nil {
		if t, _ := jsonx.AsObject(tv); t != nil {
			walk(t)
		}
	}
	type ws struct {
		o    *jsonx.Object
		name string
	}
	var list []ws
	for _, w := range objects(lv) {
		name, ok := str(w, "name")
		if !ok || strings.HasPrefix(name, "__i3") || w.Val("output") != output {
			continue
		}
		list = append(list, ws{w, name})
	}
	sort.SliceStable(list, func(i, j int) bool {
		a, b := num(list[i].o, "num"), num(list[j].o, "num")
		var d float64
		if a >= 0 && b >= 0 {
			d = a - b
		} else {
			d = b - a
		}
		return d < 0
	})
	out := make([]Workspace, 0, len(list))
	for _, w := range list {
		a := apps[w.name]
		if a == nil {
			a = []string{}
		}
		out = append(out, Workspace{ID: w.name, Name: w.name, Active: w.o.Val("visible") == true, Apps: a})
	}
	return out, nil
}

// SwayWorkspaceArgs is the `swaymsg` argv that shows a workspace by name.
func SwayWorkspaceArgs(name string) []string {
	r := strings.NewReplacer(`"`, `\"`, `\`, `\\`)
	return []string{"workspace", `"` + r.Replace(name) + `"`}
}

var cursorPos = lazyre.New(`^\s*(-?\d+(?:\.\d+)?)\s*,\s*(-?\d+(?:\.\d+)?)\s*$`)

// ParseCursorPos is `hyprctl cursorpos`: the cursor in the layout's
// logical pixels.
func ParseCursorPos(text string) (x, y float64, ok bool) {
	m := cursorPos.FindStringSubmatch(text)
	if m == nil {
		return 0, 0, false
	}
	x, _ = strconv.ParseFloat(m[1], 64)
	y, _ = strconv.ParseFloat(m[2], 64)
	return x, y, true
}

// Placed is a display where the platform puts it (the shim's bounds).
type Placed struct {
	ID   int64
	X, Y float64
}

// MatchOutputs says which compositor output each display is. By position
// first (both sides use the compositor's logical layout); when that leaves
// some unmatched and the counts agree, by layout order (left to right) for
// the rest.
func MatchOutputs(displays []Placed, outputs []CompositorOutput) map[int64]CompositorOutput {
	near := func(a, b float64) bool { return math.Abs(a-b) <= 2 }
	out := map[int64]CompositorOutput{}
	used := make([]bool, len(outputs))
	for _, d := range displays {
		for i, o := range outputs {
			if !used[i] && near(o.X, d.X) && near(o.Y, d.Y) {
				out[d.ID] = o
				used[i] = true
				break
			}
		}
	}
	if len(out) < len(displays) && len(displays) == len(outputs) {
		var restD []Placed
		for _, d := range displays {
			if _, ok := out[d.ID]; !ok {
				restD = append(restD, d)
			}
		}
		var restO []CompositorOutput
		for i, o := range outputs {
			if !used[i] {
				restO = append(restO, o)
			}
		}
		sort.SliceStable(restD, func(i, j int) bool {
			if restD[i].X != restD[j].X {
				return restD[i].X < restD[j].X
			}
			return restD[i].Y < restD[j].Y
		})
		sort.SliceStable(restO, func(i, j int) bool {
			if restO[i].X != restO[j].X {
				return restO[i].X < restO[j].X
			}
			return restO[i].Y < restO[j].Y
		})
		for i, d := range restD {
			if i < len(restO) {
				out[d.ID] = restO[i]
			}
		}
	}
	return out
}

// WlrootsCompositor names a Wayland session whose screen grim grabs and
// whose IPC names the focused window, neither asking at the computer:
// Hyprland, Sway, niri, or any other offering wlr-screencopy ("wlroots");
// "" for none. screencopy is the compositor's answer, nil before asking.
func WlrootsCompositor(getenv func(string) string, screencopy *bool) string {
	switch {
	case getenv("WAYLAND_DISPLAY") == "":
		return ""
	case getenv("HYPRLAND_INSTANCE_SIGNATURE") != "":
		return "hyprland"
	case getenv("SWAYSOCK") != "":
		return "sway"
	case screencopy != nil && *screencopy:
		if getenv("NIRI_SOCKET") != "" {
			return "niri"
		}
		return "wlroots"
	}
	return ""
}

// DetectDesktop identifies the Linux desktop / compositor environment for
// mobile shortcut presets ("omarchy", "hyprland", "sway", "niri", "gnome",
// "kde", or "" when unknown). dirExists is optional and used to spot Omarchy
// installs that don't export OMARCHY_PATH into the server's environment.
func DetectDesktop(getenv func(string) string, dirExists func(string) bool) string {
	xdg := strings.ToLower(getenv("XDG_CURRENT_DESKTOP"))
	if getenv("OMARCHY_PATH") != "" || strings.Contains(xdg, "omarchy") {
		return "omarchy"
	}
	if dirExists != nil {
		if home := getenv("HOME"); home != "" && dirExists(filepath.Join(home, ".local", "share", "omarchy")) {
			return "omarchy"
		}
		if dirExists("/usr/share/omarchy") {
			return "omarchy"
		}
	}
	switch {
	case getenv("HYPRLAND_INSTANCE_SIGNATURE") != "":
		return "hyprland"
	case getenv("SWAYSOCK") != "":
		return "sway"
	case getenv("NIRI_SOCKET") != "":
		return "niri"
	case strings.Contains(xdg, "hyprland"):
		return "hyprland"
	case strings.Contains(xdg, "sway"):
		return "sway"
	case strings.Contains(xdg, "niri"):
		return "niri"
	case strings.Contains(xdg, "gnome"):
		return "gnome"
	case strings.Contains(xdg, "kde"), strings.Contains(xdg, "plasma"):
		return "kde"
	}
	return ""
}

// ParseHyprActiveWindow is `hyprctl -j activewindow` ({} when nothing has
// focus).
func ParseHyprActiveWindow(js string) (*ActiveWindow, error) {
	v, err := parse(js)
	if err != nil {
		return nil, err
	}
	w, _ := jsonx.AsObject(v)
	if w == nil {
		return nil, nil
	}
	app, _ := str(w, "class")
	if app == "" {
		app, _ = str(w, "initialClass")
	}
	t, _ := str(w, "title")
	if app == "" && t == "" {
		return nil, nil
	}
	if app == "" {
		app = t
	}
	return &ActiveWindow{AppName: app, Title: t}, nil
}

// ParseSwayFocused is `swaymsg -r -t get_tree`: the focused node, when it
// is a window (not a workspace or output).
func ParseSwayFocused(js string) (*ActiveWindow, error) {
	v, err := parse(js)
	if err != nil {
		return nil, err
	}
	var find func(n *jsonx.Object) *jsonx.Object
	find = func(n *jsonx.Object) *jsonx.Object {
		if n == nil {
			return nil
		}
		if n.Val("focused") == true {
			return n
		}
		for _, k := range []string{"nodes", "floating_nodes"} {
			for _, c := range objects(n.Val(k)) {
				if f := find(c); f != nil {
					return f
				}
			}
		}
		return nil
	}
	root, _ := jsonx.AsObject(v)
	n := find(root)
	if n == nil {
		return nil, nil
	}
	app, _ := str(n, "app_id")
	if app == "" {
		if wp, _ := jsonx.AsObject(n.Val("window_properties")); wp != nil {
			app, _ = str(wp, "class")
		}
	}
	if app == "" {
		return nil, nil
	}
	t, _ := str(n, "name")
	return &ActiveWindow{AppName: app, Title: t}, nil
}

// ParseNiriFocusedWindow is `niri msg --json focused-window` (null when
// nothing has focus).
func ParseNiriFocusedWindow(js string) (*ActiveWindow, error) {
	v, err := parse(js)
	if err != nil {
		return nil, err
	}
	w, _ := jsonx.AsObject(v)
	if w == nil {
		return nil, nil
	}
	app, _ := str(w, "app_id")
	t, _ := str(w, "title")
	if app == "" && t == "" {
		return nil, nil
	}
	if app == "" {
		app = t
	}
	return &ActiveWindow{AppName: app, Title: t}, nil
}
