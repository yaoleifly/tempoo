// Package webfiles is the app's big files on the web: fonts, emoji and
// dictionaries that the desktop app has built in, and that a browser gets
// one by one, when something first needs them. Inside the page's
// WebAssembly they were a third of what every first visit waited for, and
// came again with every release, though they hardly ever change
// (GitHub #164).
package webfiles

// Paths are the files by name, each at its path from desktop-native.
// almapack puts them beside the page, named by their content, and lists
// those names in it (window.almaFiles).
var Paths = map[string]string{
	"twemoji.bin":                "internal/app/pol_twemoji/twemoji.bin",
	"cjdict.bin":                 "internal/app/z6w_cjdict.bin",
	"beautiful-mermaid.bin":      "internal/app/m2_bm.js.gz",
	"test-zh.wav":                "internal/app/speech_assets/test-zh.wav",
	"ioskeley-mono-regular.ttf":  "internal/theme/assets/IoskeleyMono-Regular.ttf",
	"ioskeley-mono-bold.ttf":     "internal/theme/assets/IoskeleyMono-Bold.ttf",
	"jetbrains-mono-regular.ttf": "internal/theme/assets/JetBrainsMonoNerdFontMono-Regular.ttf",
	"jetbrains-mono-bold.ttf":    "internal/theme/assets/JetBrainsMonoNerdFontMono-Bold.ttf",
}
