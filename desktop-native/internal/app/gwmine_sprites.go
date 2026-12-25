package app

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"
)

// The Minesweeper sprites of src/components/win98/minesweeperSprites.tsx,
// drawn in their own colours (ui.Image), and the 98 title-bar glyphs.

func gwmSVG(w, h int, viewBox, body string) *ui.SVG {
	return svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="` + strconv.Itoa(w) + `" height="` + strconv.Itoa(h) + `" viewBox="` + viewBox + `">` + body + `</svg>`)
}

const gwmMineBody = `<rect x="7" y="2.5" width="2" height="11" fill="#000"/>` +
	`<rect x="2.5" y="7" width="11" height="2" fill="#000"/>` +
	`<rect x="3.5" y="3.5" width="1.6" height="1.6" fill="#000" transform="rotate(45 4.3 4.3)"/>` +
	`<rect x="10.9" y="10.9" width="1.6" height="1.6" fill="#000" transform="rotate(45 11.7 11.7)"/>` +
	`<rect x="10.9" y="3.5" width="1.6" height="1.6" fill="#000" transform="rotate(45 11.7 4.3)"/>` +
	`<rect x="3.5" y="10.9" width="1.6" height="1.6" fill="#000" transform="rotate(45 4.3 11.7)"/>` +
	`<circle cx="8" cy="8" r="4.8" fill="#000"/>` +
	`<rect x="5.2" y="5.2" width="2" height="2" fill="#fff"/>`

var (
	gwmSprMine = gwmSVG(16, 16, "0 0 16 16", gwmMineBody)
	// WrongFlagIcon: the mine with a red cross over it.
	gwmSprWrongFlag = gwmSVG(16, 16, "0 0 16 16", gwmMineBody+`<path d="M2 2 L14 14 M14 2 L2 14" stroke="#f00" stroke-width="2"/>`)
	gwmSprFlag      = gwmSVG(16, 16, "0 0 16 16", `<path d="M8 3 L3 6 L8 9 Z" fill="#f00"/>`+
		`<rect x="8" y="3" width="1" height="8" fill="#000"/>`+
		`<rect x="5" y="11" width="7" height="1" fill="#000"/>`+
		`<rect x="4" y="12" width="9" height="2" fill="#000"/>`)
	gwmSprMineApp = gwmSVG(16, 16, "0 0 16 16", `<rect x="7" y="1.5" width="2" height="13" fill="#000"/>`+
		`<rect x="1.5" y="7" width="13" height="2" fill="#000"/>`+
		`<rect x="3" y="3" width="2" height="2" fill="#000" transform="rotate(45 4 4)"/>`+
		`<rect x="11" y="11" width="2" height="2" fill="#000" transform="rotate(45 12 12)"/>`+
		`<rect x="11" y="3" width="2" height="2" fill="#000" transform="rotate(45 12 4)"/>`+
		`<rect x="3" y="11" width="2" height="2" fill="#000" transform="rotate(45 4 12)"/>`+
		`<circle cx="8" cy="8" r="5" fill="#808080" stroke="#000" stroke-width="1"/>`+
		`<path d="M8 3.2 A4.8 4.8 0 0 1 12.8 8 A4.8 4.8 0 0 0 8 12.8 Z" fill="#404040"/>`+
		`<rect x="5.4" y="5.4" width="2.2" height="2.2" fill="#fff"/>`)
)

// Face moods: FaceIcon.
const (
	gwmMoodSmile = iota
	gwmMoodGasp
	gwmMoodDead
	gwmMoodCool
)

var gwmSprFace = func() [4]*ui.SVG {
	head := `<circle cx="8" cy="8" r="6.5" fill="#ff0" stroke="#000" stroke-width="1"/>`
	return [4]*ui.SVG{
		gwmMoodSmile: gwmSVG(16, 16, "0 0 16 16", head+`<rect x="4.6" y="5.4" width="1.8" height="2.2" fill="#000"/>`+
			`<rect x="9.6" y="5.4" width="1.8" height="2.2" fill="#000"/>`+
			`<path d="M5 10 Q8 12.6 11 10" stroke="#000" stroke-width="1.2" fill="none"/>`),
		gwmMoodGasp: gwmSVG(16, 16, "0 0 16 16", head+`<rect x="4.6" y="5" width="1.8" height="2.4" fill="#000"/>`+
			`<rect x="9.6" y="5" width="1.8" height="2.4" fill="#000"/>`+
			`<circle cx="8" cy="11" r="2" fill="#000"/>`),
		gwmMoodDead: gwmSVG(16, 16, "0 0 16 16", head+`<path d="M4 4.5 L6.6 7.1 M6.6 4.5 L4 7.1" stroke="#000" stroke-width="1"/>`+
			`<path d="M9.4 4.5 L12 7.1 M12 4.5 L9.4 7.1" stroke="#000" stroke-width="1"/>`+
			`<path d="M5 12 Q8 9 11 12" stroke="#000" stroke-width="1.2" fill="none"/>`),
		gwmMoodCool: gwmSVG(16, 16, "0 0 16 16", head+`<rect x="2.5" y="5" width="11" height="3" fill="#000"/>`+
			`<rect x="1.5" y="4.6" width="13" height="1" fill="#000"/>`+
			`<path d="M5 10.5 Q8 13 11 10.5" stroke="#000" stroke-width="1.2" fill="none"/>`),
	}
}()

// SevenSegment digits, one 13×23 sprite per character.
var gwmSegShapes = [7]string{
	"M3 2 L10 2 L8.5 3.5 L4.5 3.5 Z",
	"M10.5 2.5 L10.5 10 L9 11 L9 4 Z",
	"M10.5 12.5 L10.5 20 L9 19 L9 13.5 Z",
	"M3 20.5 L10 20.5 L8.5 19 L4.5 19 Z",
	"M2.5 12.5 L2.5 20 L4 19 L4 13.5 Z",
	"M2.5 2.5 L2.5 10 L4 11 L4 4 Z",
	"M3 11.25 L10 11.25 L8.5 12.5 L4.5 12.5 Z M3 11.25 L4.5 10 L8.5 10 L10 11.25 Z",
}

var gwmSegLit = map[byte]string{
	'0': "abcdef", '1': "bc", '2': "abdeg", '3': "abcdg", '4': "bcfg",
	'5': "acdfg", '6': "acdefg", '7': "abc", '8': "abcdefg", '9': "abcdfg",
	'-': "g", ' ': "",
}

var gwmSprDigits = func() map[byte]*ui.SVG {
	out := map[byte]*ui.SVG{}
	for ch, lit := range gwmSegLit {
		var b strings.Builder
		for i, d := range gwmSegShapes {
			fill := "#3b0000"
			if strings.IndexByte(lit, byte('a'+i)) >= 0 {
				fill = "#ff0000"
			}
			b.WriteString(`<path d="` + d + `" fill="` + fill + `"/>`)
		}
		out[ch] = gwmSVG(13, 23, "0 0 13 23", b.String())
	}
	return out
}()

// The game window's title-bar glyphs (8×8) and the shared close glyph.
var (
	gwmGlyphMin   = gwmSVG(8, 8, "0 0 8 8", `<rect x="1" y="5.5" width="6" height="1.6" fill="#000"/>`)
	gwmGlyphMax   = gwmSVG(8, 8, "0 0 8 8", `<rect x="0.5" y="0.5" width="7" height="7" fill="none" stroke="#808080" stroke-width="1"/><rect x="0.5" y="0.5" width="7" height="2" fill="#808080"/>`)
	gwmGlyphClose = gwmSVG(8, 8, "0 0 8 8", `<path d="M1 1 L7 7 M7 1 L1 7" stroke="#000" stroke-width="1.4"/>`)
)

// Win98WindowControls glyphs, in currentColor (#0a0a0a).
var (
	gwmW98Min   = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="8" height="7" viewBox="0 0 8 7"><rect x="0" y="5" width="6" height="2" fill="currentColor"/></svg>`)
	gwmW98Max   = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="9" height="8" viewBox="0 0 9 8"><path fill-rule="evenodd" d="M0 0h9v8H0V0zm1 3v4h7V3H1z" fill="currentColor"/></svg>`)
	gwmW98Close = svgLit(`<svg xmlns="http://www.w3.org/2000/svg" width="8" height="7" viewBox="0 0 8 7"><path d="M0.5 0.5l7 6M7.5 0.5l-7 6" stroke="currentColor" stroke-width="1.6" fill="none"/></svg>`)
)
