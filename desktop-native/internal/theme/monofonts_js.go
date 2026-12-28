package theme

import (
	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/webfiles"
)

// registerMonoFonts has the browser fetch the monospaced faces when text
// first uses them: files beside the page (internal/webfiles), 4.4 MB that
// most first visits don't need.
func registerMonoFonts() {
	for _, f := range []struct {
		file, family string
		weight       int
	}{
		{"ioskeley-mono-regular.ttf", FontMono, 400},
		{"ioskeley-mono-bold.ttf", FontMono, 700},
		{"jetbrains-mono-regular.ttf", FontTerminal, 400},
		{"jetbrains-mono-bold.ttf", FontTerminal, 700},
	} {
		if url := webfiles.URL(f.file); url != "" {
			_ = ui.RegisterFontURL(url, f.family, f.weight, func() { webfiles.Arrived() })
		}
	}
}
