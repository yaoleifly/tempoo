package app

import (
	"encoding/json"
	"fmt"
)

// Gd1LaunchTheme takes general.theme from the settings row read before the
// first window (Gd1Prefetch), so the window opens in Alma's theme. Until
// now it waited for the backend's settings: the window's background and
// first frames followed the system appearance, and a dark theme on a
// light-mode Windows flashed white for a second at launch.
func (a *App) Gd1LaunchTheme(settingsJSON string) {
	if settingsJSON == "" {
		return
	}
	var s struct {
		General struct {
			Theme string `json:"theme"`
		} `json:"general"`
	}
	var tree map[string]any
	if json.Unmarshal([]byte(settingsJSON), &s) != nil || json.Unmarshal([]byte(settingsJSON), &tree) != nil || tree == nil {
		return
	}
	w7NormalizeTree(tree)
	switch s.General.Theme {
	case "dark", themeSoftDark, "light", "system":
		a.themeSetting = s.General.Theme
	}
	// The color theme too, so a window in Dracula doesn't open in One Dark
	// and turn a moment later. And the text size, fonts and the rest of the
	// interface's settings.
	a.gd1TakeTree(tree)
}

// The theme.Light and theme.Dark backgrounds (Monk warm palette).
const (
	gd1BgLight = "#faf8f4"
	gd1BgDark  = "#141519"
	// theme.SoftDark's.
	gd1BgSoftDark = "#1c1d22"
)

// WindowBackground is the main window's background before its view paints:
// the theme setting's, or the system appearance's.
func (a *App) WindowBackground() string {
	darkDef := gd1BgDark
	if a.themeSetting == themeSoftDark {
		darkDef = gd1BgSoftDark
	}
	light, dark := a.gd1Bg(false, gd1BgLight), a.gd1Bg(true, darkDef)
	if d, forced := themeForced(a.themeSetting); forced {
		if d {
			return dark
		}
		return light
	}
	return "light-dark(" + light + ", " + dark + ")"
}

// gd1Bg is the background of the built-in color theme picked for the
// mode, or def.
func (a *App) gd1Bg(dark bool, def string) string {
	if a.settingsTree == nil && a.launchTC == nil {
		return def
	}
	pal, _ := a.tcPalette(dark)
	if pal == nil {
		return def
	}
	c := pal.Background
	return fmt.Sprintf("#%02x%02x%02x", c.R, c.G, c.B)
}
