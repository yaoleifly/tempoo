//go:build !js

package theme

import (
	_ "embed"

	"github.com/egoist/mygo/ui"
)

var (
	// Ioskeley Mono as the Electron renderer loads it from public/fonts,
	// converted from its woff2.
	//go:embed assets/IoskeleyMono-Regular.ttf
	ioskeley []byte
	//go:embed assets/IoskeleyMono-Bold.ttf
	ioskeleyBold []byte
	// JetBrains Mono as Nerd Fonts patched it, the faces iOS and Android
	// bundle for their terminals (prompt glyphs included).
	//go:embed assets/JetBrainsMonoNerdFontMono-Regular.ttf
	jetbrainsMono []byte
	//go:embed assets/JetBrainsMonoNerdFontMono-Bold.ttf
	jetbrainsMonoBold []byte
)

func registerMonoFonts() {
	_ = ui.RegisterFont(ioskeley, FontMono)
	_ = ui.RegisterFont(ioskeleyBold, FontMono)
	_ = ui.RegisterFont(jetbrainsMono, FontTerminal)
	_ = ui.RegisterFont(jetbrainsMonoBold, FontTerminal)
}
