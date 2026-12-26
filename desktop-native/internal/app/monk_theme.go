package app

// monk_theme.go registers Tempoo's signature Monk Universe color schemes
// (Monk Obsidian and Monk Paper) into Alma's built-in theme registry without
// editing upstream settings_themeconfig_themes.json or settings_themeconfig_data.go.

const (
	monkThemeObsidian = "monk-obsidian"
	monkThemePaper    = "monk-paper"
)

func init() {
	registerMonkThemes()
}

func registerMonkThemes() {
	if _, exists := tcThemes[monkThemeObsidian]; !exists {
		tcThemes[monkThemeObsidian] = &tcBase46{
			Name: monkThemeObsidian,
			Type: "dark",
			Base30: map[string]string{
				"white":         "#f3efe8",
				"darker_black":  "#050608",
				"black":         "#07080b",
				"black2":        "#101218",
				"one_bg":        "#07080b",
				"one_bg2":       "#161922",
				"one_bg3":       "#1d202b",
				"grey":          "#262934",
				"grey_fg":       "#585c6a",
				"grey_fg2":      "#8a8780",
				"light_grey":    "#9a968e",
				"red":           "#f28b82",
				"baby_pink":     "#fda4af",
				"pink":          "#fb7185",
				"line":          "#1e212b",
				"green":         "#34d399",
				"vibrant_green": "#10b981",
				"nord_blue":     "#60a5fa",
				"blue":          "#f97316",
				"yellow":        "#f59e0b",
				"sun":           "#fbbf24",
				"purple":        "#c084fc",
				"dark_purple":   "#a855f7",
				"teal":          "#2dd4bf",
				"orange":        "#f97316",
				"cyan":          "#38bdf8",
				"statusline_bg": "#0b0d12",
				"lightbg":       "#181b24",
				"pmenu_bg":      "#f97316",
				"folder_bg":     "#f97316",
			},
			Base16: map[string]string{
				"base00": "#07080b", "base01": "#101218", "base02": "#1a1d26", "base03": "#585c6a",
				"base04": "#8a8780", "base05": "#f3efe8", "base06": "#faf8f4", "base07": "#ffffff",
				"base08": "#f28b82", "base09": "#f97316", "base0A": "#f59e0b", "base0B": "#34d399",
				"base0C": "#38bdf8", "base0D": "#fb923c", "base0E": "#c084fc", "base0F": "#ea580c",
			},
		}
	}
	if _, exists := tcThemes[monkThemePaper]; !exists {
		tcThemes[monkThemePaper] = &tcBase46{
			Name: monkThemePaper,
			Type: "light",
			Base30: map[string]string{
				"white":         "#1c1917",
				"darker_black":  "#f2efe9",
				"black":         "#faf8f4",
				"black2":        "#ebe6dd",
				"one_bg":        "#f5f2ec",
				"one_bg2":       "#ece7de",
				"one_bg3":       "#e4ded3",
				"grey":          "#d6cfc3",
				"grey_fg":       "#a8a29e",
				"grey_fg2":      "#78716c",
				"light_grey":    "#57534e",
				"red":           "#d64545",
				"baby_pink":     "#f43f5e",
				"pink":          "#e11d48",
				"line":          "#e7e2d8",
				"green":         "#15803d",
				"vibrant_green": "#16a34a",
				"nord_blue":     "#2563eb",
				"blue":          "#ea580c",
				"yellow":        "#b45309",
				"sun":           "#d97706",
				"purple":        "#7c3aed",
				"dark_purple":   "#6d28d9",
				"teal":          "#0f766e",
				"orange":        "#ea580c",
				"cyan":          "#0284c7",
				"statusline_bg": "#f2efe9",
				"lightbg":       "#ebe6dd",
				"pmenu_bg":      "#ea580c",
				"folder_bg":     "#ea580c",
			},
			Base16: map[string]string{
				"base00": "#faf8f4", "base01": "#f2efe9", "base02": "#e7e2d8", "base03": "#a8a29e",
				"base04": "#78716c", "base05": "#1c1917", "base06": "#292524", "base07": "#0c0a09",
				"base08": "#dc2626", "base09": "#ea580c", "base0A": "#b45309", "base0B": "#15803d",
				"base0C": "#0284c7", "base0D": "#c2410c", "base0E": "#7c3aed", "base0F": "#9a3412",
			},
		}
	}

	// Exact calibrated surface overrides (applied by tcLayColors in settings_themeconfig.go).
	poiColors[monkThemeObsidian] = map[string]string{
		"background": "#07080b", "foreground": "#f3efe8",
		"card": "#101218", "cardForeground": "#f3efe8",
		"popover": "#141720", "popoverForeground": "#f3efe8",
		"primary": "#f97316", "primaryForeground": "#0c0a09",
		"secondary": "#171a23", "secondaryForeground": "#c5c1b8",
		"muted": "#171a23", "mutedForeground": "#8a8780",
		"accent": "#1e222e", "accentForeground": "#f3efe8",
		"destructive": "#f28b82", "border": "#232631", "input": "#232631", "ring": "#f97316",
		"sidebar": "#07080b", "sidebarForeground": "#c5c1b8",
		"sidebarAccent": "#12141c", "sidebarAccentForeground": "#f3efe8", "sidebarBorder": "#232631",
		"chatUserBg": "#12141c", "chatUserForeground": "#f3efe8", "codeBlockBg": "#0d0f14",
	}
	poiColors[monkThemePaper] = map[string]string{
		"background": "#faf8f4", "foreground": "#1c1917",
		"card": "#ffffff", "cardForeground": "#1c1917",
		"popover": "#ffffff", "popoverForeground": "#1c1917",
		"primary": "#ea580c", "primaryForeground": "#ffffff",
		"secondary": "#f2efe9", "secondaryForeground": "#44403c",
		"muted": "#f2efe9", "mutedForeground": "#78716c",
		"accent": "#ebe6dd", "accentForeground": "#1c1917",
		"destructive": "#d64545", "border": "#e7e2d8", "input": "#e7e2d8", "ring": "#ea580c",
		"sidebar": "#f5f2ec", "sidebarForeground": "#44403c",
		"sidebarAccent": "#ffffff", "sidebarAccentForeground": "#1c1917", "sidebarBorder": "#e7e2d8",
		"chatUserBg": "#f2efe9", "chatUserForeground": "#1c1917", "codeBlockBg": "#f7f4ee",
	}

	// Prepend both Monk signature themes so they lead the Dark and Light galleries.
	hasObsidian, hasPaper := false, false
	for _, t := range tcThemeList {
		if t.name == monkThemeObsidian {
			hasObsidian = true
		}
		if t.name == monkThemePaper {
			hasPaper = true
		}
	}
	var head []tcThemeInfo
	if !hasObsidian {
		head = append(head, tcThemeInfo{monkThemeObsidian, "Monk Obsidian", "dark"})
	}
	if !hasPaper {
		head = append(head, tcThemeInfo{monkThemePaper, "Monk Paper", "light"})
	}
	if len(head) > 0 {
		tcThemeList = append(head, tcThemeList...)
	}
}
