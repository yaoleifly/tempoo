package app

// qq2006_sprites: original full-color pixel-art bitmaps for the QQ 2006 skin.
// Rendered as crisp 2x RGBA *ui.Bitmap textures (mygo's ui.Icon tints SVGs
// monochrome, so multi-color nostalgic sprites paint via ui.Image).

import (
	"image"
	"image/color"
	"sync"

	"github.com/egoist/mygo/ui"
)

func qqRGBA(hex uint32) color.NRGBA {
	return color.NRGBA{R: uint8(hex >> 16), G: uint8(hex >> 8), B: uint8(hex), A: 255}
}

// qqPixelArt builds a crisp 2x-scaled pixelated bitmap from a palette + ASCII grid.
func qqPixelArt(rows []string, pal map[byte]color.NRGBA) *ui.Bitmap {
	h := len(rows)
	w := 0
	for _, r := range rows {
		if len(r) > w {
			w = len(r)
		}
	}
	const scale = 2
	img := image.NewNRGBA(image.Rect(0, 0, w*scale, h*scale))
	for y, r := range rows {
		for x := 0; x < len(r); x++ {
			c, ok := pal[r[x]]
			if !ok {
				continue
			}
			for dy := 0; dy < scale; dy++ {
				for dx := 0; dx < scale; dx++ {
					img.SetNRGBA(x*scale+dx, y*scale+dy, c)
				}
			}
		}
	}
	return ui.NewBitmap(img).Pixelated()
}

type qq2006SpriteSet struct {
	buddy        *ui.Bitmap
	sun          *ui.Bitmap
	moon         *ui.Bitmap
	star         *ui.Bitmap
	drawerOpen   *ui.Bitmap
	drawerClosed *ui.Bitmap
	svcZone      *ui.Bitmap
	svcMail      *ui.Bitmap
	svcPet       *ui.Bitmap
	svcMusic     *ui.Bitmap
	svcGame      *ui.Bitmap
	shield       *ui.Bitmap
	face         *ui.Bitmap
	nudge        *ui.Bitmap
	skin         *ui.Bitmap
	horn         *ui.Bitmap
	soundOn      *ui.Bitmap
	soundOff     *ui.Bitmap
	search       *ui.Bitmap
	menuOrb      *ui.Bitmap
}

var qqSprites = sync.OnceValue(func() *qq2006SpriteSet {
	k := color.NRGBA{18, 32, 52, 255}
	w := color.NRGBA{255, 255, 255, 255}

	return &qq2006SpriteSet{
		// 16×16 cute retro pixel penguin mascot with bright red scarf & orange beak/feet.
		buddy: qqPixelArt([]string{
			".....kkkkkk.....",
			"....kBBBBBBk....",
			"...kBBBBBBBBk...",
			"...kBBwBBwBBk...",
			"...kBwkBBkwBk...",
			"...kBBooooBBk...",
			"...kBooooooBk...",
			"...krrrrrrrrk...",
			"..kBBrrrrrrBBk..",
			"..kBBwwrrwwBBk..",
			"..kBBwwrwwwBBk..",
			"..kBBwwwwwwBBk..",
			"...kBwwwwwwBk...",
			"...kOOkBBkOOk...",
			"..kOOOOkkOOOOk..",
			"................",
		}, map[byte]color.NRGBA{
			'k': k,
			'B': qqRGBA(0x223247),
			'w': w,
			'o': qqRGBA(0xf59e0b),
			'O': qqRGBA(0xf97316),
			'r': qqRGBA(0xdc2626),
		}),

		// 11×11 golden pixel Sun level icon.
		sun: qqPixelArt([]string{
			".....a.....",
			"..a..a..a..",
			"...ayyya...",
			"..ayYYyya..",
			".aayYYyyya.",
			"aaayyyyyyaa",
			".aayyyyyya.",
			"..ayyyyya..",
			"...ayyya...",
			"..a..a..a..",
			".....a.....",
		}, map[byte]color.NRGBA{
			'a': qqRGBA(0xd97706),
			'y': qqRGBA(0xfbbf24),
			'Y': qqRGBA(0xfef08a),
		}),

		// 11×11 golden pixel Moon level icon.
		moon: qqPixelArt([]string{
			"....aaaa...",
			"...ayyya...",
			"..ayYYa....",
			".ayYYa.....",
			".ayYa......",
			".ayYa......",
			".ayyya.....",
			"..ayyya....",
			"...ayyya...",
			"....aaaa...",
			"...........",
		}, map[byte]color.NRGBA{
			'a': qqRGBA(0xd97706),
			'y': qqRGBA(0xfbbf24),
			'Y': qqRGBA(0xfef08a),
		}),

		// 11×11 golden pixel Star level icon.
		star: qqPixelArt([]string{
			".....a.....",
			"....aya....",
			"....aya....",
			".aaayyyaaa.",
			"..ayYYyya..",
			"...ayyya...",
			"..ayyayya..",
			"..aya.aya..",
			".aa.....aa.",
			"...........",
			"...........",
		}, map[byte]color.NRGBA{
			'a': qqRGBA(0xd97706),
			'y': qqRGBA(0xfbbf24),
			'Y': qqRGBA(0xfef08a),
		}),

		// 13×13 glossy green circular accordion drawer icon (open: down arrow).
		drawerOpen: qqPixelArt([]string{
			"....ddddd....",
			"..ddLLLLLdd..",
			".dLLgggggLLd.",
			".dLgggggggLd.",
			"dLgggggggggLd",
			"dgwwwwwwwwwgd",
			"dg.wwwwwww.gd",
			"dg..wwwww..gd",
			"dG...www...Gd",
			".dG...w...Gd.",
			".dGGgggggGGd.",
			"..ddGGGGGdd..",
			"....ddddd....",
		}, map[byte]color.NRGBA{
			'd': qqRGBA(0x1f6e1d),
			'G': qqRGBA(0x2d8a2a),
			'g': qqRGBA(0x46b843),
			'L': qqRGBA(0x8be884),
			'w': w,
		}),

		// 13×13 glossy green circular accordion drawer icon (closed: right arrow).
		drawerClosed: qqPixelArt([]string{
			"....ddddd....",
			"..ddLLLLLdd..",
			".dLLgggggLLd.",
			".dLggwggggLd.",
			"dLgggwwggggLd",
			"dggggwwwggggd",
			"dggggwwwwgggd",
			"dggggwwwggggd",
			"dGgggwwggggGd",
			".dGggwggggGd.",
			".dGGgggggGGd.",
			"..ddGGGGGdd..",
			"....ddddd....",
		}, map[byte]color.NRGBA{
			'd': qqRGBA(0x1f6e1d),
			'G': qqRGBA(0x2d8a2a),
			'g': qqRGBA(0x46b843),
			'L': qqRGBA(0x8be884),
			'w': w,
		}),

		// 14×14 golden QZone star.
		svcZone: qqPixelArt([]string{
			"......oo......",
			".....oyyo.....",
			".....oyyo.....",
			"....oyYYyo....",
			".oooyYYYYyooo.",
			"..oyYYYYYYyo..",
			"...oyyyyyyo...",
			"...oyyyyyyo...",
			"..oyyyooyyyo..",
			"..oyyo..oyyo..",
			".oyyo....oyyo.",
			".ooo......ooo.",
			"..............",
			"..............",
		}, map[byte]color.NRGBA{
			'o': qqRGBA(0xb45309),
			'y': qqRGBA(0xf59e0b),
			'Y': qqRGBA(0xfef08a),
		}),

		// 14×14 golden-amber QQ Mail envelope.
		svcMail: qqPixelArt([]string{
			"..............",
			"..............",
			".oooooooooooo.",
			".oYYyyyyyyYYo.",
			".oYoYYYYYYoYo.",
			".oYYoYYYYoYYo.",
			".oYYYoYYoYYYo.",
			".oYYYYooYYYYo.",
			".oYYYoyyoYYYo.",
			".oYYoyyyyoyYo.",
			".oYyyyyyyyyYo.",
			".oooooooooooo.",
			"..............",
			"..............",
		}, map[byte]color.NRGBA{
			'o': qqRGBA(0xb45309),
			'y': qqRGBA(0xfde68a),
			'Y': qqRGBA(0xfffbeb),
		}),

		// 14×14 adorable golden pixel pet bear.
		svcPet: qqPixelArt([]string{
			"..ooo....ooo..",
			".oYYo....oYYo.",
			".oYooooooooYo.",
			"..oyYYYYYYyo..",
			".oyYYYYYYYYyo.",
			".oyYykYYkyYyo.",
			".oyYykYYkyYyo.",
			".oypYYYYYYpyo.",
			".oyYYyooYYyyo.",
			"..oyYYYYYYyo..",
			"...oyyyyyyo...",
			"....oooooo....",
			"..............",
			"..............",
		}, map[byte]color.NRGBA{
			'o': qqRGBA(0x9a3412),
			'y': qqRGBA(0xf59e0b),
			'Y': qqRGBA(0xfde68a),
			'p': qqRGBA(0xfb7185),
			'k': k,
		}),

		// 14×14 vibrant emerald QQ Music disc.
		svcMusic: qqPixelArt([]string{
			"....dddddd....",
			"..ddLLLLLLdd..",
			".dLLggggggLLd.",
			".dLggggwwwgLd.",
			"dLggggwggwgLLd",
			"dgggggwggwgggd",
			"dgggggwggwgggd",
			"dgggggwggwwggd",
			"dGggwwwggwwgGd",
			".dGgwwwggggGd.",
			".dGGggggggGGd.",
			"..ddGGGGGGdd..",
			"....dddddd....",
			"..............",
		}, map[byte]color.NRGBA{
			'd': qqRGBA(0x047857),
			'G': qqRGBA(0x059669),
			'g': qqRGBA(0x10b981),
			'L': qqRGBA(0x6ee7b7),
			'w': w,
		}),

		// 14×14 sky-blue QQ Game controller (launches Minesweeper).
		svcGame: qqPixelArt([]string{
			"..............",
			"..............",
			"...bbbbbbbb...",
			"..bLLLLLLLLb..",
			".bLbbbbbbbbLb.",
			".bbbwbbbbbybb.",
			".bbwwwbbbbrbb.",
			".bbbwbbbbbybb.",
			".bbbbbbbbbbbb.",
			".bbb......bbb.",
			"..b........b..",
			"..............",
			"..............",
			"..............",
		}, map[byte]color.NRGBA{
			'b': qqRGBA(0x1d4ed8),
			'L': qqRGBA(0x60a5fa),
			'w': w,
			'y': qqRGBA(0xfde047),
			'r': qqRGBA(0xf87171),
		}),

		// 12×12 bright green QQ security shield with white check.
		shield: qqPixelArt([]string{
			"....dddd....",
			"..ddLLLLdd..",
			".dLLggggLLd.",
			".dLggggggLd.",
			".dgggggwggd.",
			".dggwggwggd.",
			".dggwwwwwgd.",
			"..dGgwggGd..",
			"..dGGggGGd..",
			"...dGGGGd...",
			"....dGGd....",
			".....dd.....",
		}, map[byte]color.NRGBA{
			'd': qqRGBA(0x15803d),
			'G': qqRGBA(0x16a34a),
			'g': qqRGBA(0x4ade80),
			'L': qqRGBA(0x86efac),
			'w': w,
		}),

		// 14×14 classic bright yellow QQ smiley face.
		face: qqPixelArt([]string{
			"....oooooo....",
			"..ooYYYYYYoo..",
			".oYYyyyyyyYYo.",
			".oYyyyyyyyyYo.",
			"oYyykyyyykyyYo",
			"oYyykyyyykyyYo",
			"oyyyyyyyyyyyyo",
			"oyppyyyyyyppyo",
			"oyykyyyyyykyyo",
			".oyykkkkkkyyo.",
			".ooyyyyyyyyoo.",
			"..ooyyyyyyoo..",
			"....oooooo....",
			"..............",
		}, map[byte]color.NRGBA{
			'o': qqRGBA(0xb45309),
			'y': qqRGBA(0xfacc15),
			'Y': qqRGBA(0xfef08a),
			'p': qqRGBA(0xfb7185),
			'k': qqRGBA(0x713f12),
		}),

		// 14×14 classic QQ window nudge (shaking blue chat box with orange arcs).
		nudge: qqPixelArt([]string{
			"..............",
			"...bbbbbbbb...",
			"...bBBBBBBb...",
			".o.bBBBBBBb.o.",
			"o..bwwwwwwb..o",
			"o..bwwwwwwb..o",
			"o..bwwbbwwb..o",
			"o..bwwwwwwb..o",
			".o.bwwwwwwb.o.",
			"...bwwwwwwb...",
			"...bbbbbbbb...",
			"..............",
			"..............",
			"..............",
		}, map[byte]color.NRGBA{
			'b': qqRGBA(0x1d4ed8),
			'B': qqRGBA(0x3b82f6),
			'w': qqRGBA(0xeff6ff),
			'o': qqRGBA(0xea580c),
		}),

		// 14×14 sky-blue T-shirt theme/skin switcher icon.
		skin: qqPixelArt([]string{
			"..............",
			"...bb....bb...",
			"..bLLbbbbLLb..",
			".bLLLbbbbLLLb.",
			"bLLLLLLLLLLLLb",
			"bLLbLLLLLLbLLb",
			".bb.bLLLLb.bb.",
			"....bLLLLb....",
			"....bLLLLb....",
			"....bLLLLb....",
			"....bLLLLb....",
			"....bbbbbb....",
			"..............",
			"..............",
		}, map[byte]color.NRGBA{
			'b': qqRGBA(0x1d4ed8),
			'L': qqRGBA(0x93c5fd),
		}),

		// 14×14 retro blue horn/megaphone with orange alert waves.
		horn: qqPixelArt([]string{
			"..............",
			"........bb....",
			".......bLb....",
			"......bLLb.o..",
			".bbbbbLLLb..o.",
			".bLLLLLLLb..o.",
			".bBBBBBBBb..o.",
			".bBBBBBBBb..o.",
			".bbbbbBBBb.o..",
			"......bBBb....",
			".......bBb....",
			"........bb....",
			"..............",
			"..............",
		}, map[byte]color.NRGBA{
			'b': qqRGBA(0x1e40af),
			'B': qqRGBA(0x3b82f6),
			'L': qqRGBA(0x93c5fd),
			'o': qqRGBA(0xea580c),
		}),

		// 13×13 crisp blue speaker ON.
		soundOn: qqPixelArt([]string{
			"......bb.....",
			".....bLb.....",
			"....bLLb..b..",
			".bbbbLLb...b.",
			".bLLLLLb.b..b",
			".bBBBBBb..b.b",
			".bBBBBBb..b.b",
			".bBBBBBb.b..b",
			".bbbbBBb...b.",
			"....bBBb..b..",
			".....bBb.....",
			"......bb.....",
			".............",
		}, map[byte]color.NRGBA{
			'b': qqRGBA(0x1d4ed8),
			'B': qqRGBA(0x3b82f6),
			'L': qqRGBA(0x93c5fd),
		}),

		// 13×13 muted grey speaker with red X.
		soundOff: qqPixelArt([]string{
			"......gg.....",
			".....gLg.....",
			"....gLLg.....",
			".ggggLLg.r.r.",
			".gLLLLLg..r..",
			".gGGGGGg.r.r.",
			".gGGGGGg.....",
			".gGGGGGg.....",
			".ggggGGg.....",
			"....gGGg.....",
			".....gGg.....",
			"......gg.....",
			".............",
		}, map[byte]color.NRGBA{
			'g': qqRGBA(0x475569),
			'G': qqRGBA(0x64748b),
			'L': qqRGBA(0xcbd5e1),
			'r': qqRGBA(0xdc2626),
		}),

		// 14×14 classic QQ blue magnifying glass.
		search: qqPixelArt([]string{
			"..............",
			"...bbbbbb.....",
			"..bLLLLLLb....",
			".bLLwwwwLLb...",
			".bLwLLLLwLb...",
			".bLwLLLLwLb...",
			".bLLwwwwLLb...",
			"..bLLLLLLbb...",
			"...bbbbbbBbb..",
			".........bbBb.",
			"..........bbBb",
			"...........bb.",
			"..............",
			"..............",
		}, map[byte]color.NRGBA{
			'b': qqRGBA(0x1d4ed8),
			'B': qqRGBA(0x3b82f6),
			'L': qqRGBA(0xbfdbfe),
			'w': w,
		}),

		// 13×13 gleaming sky-blue orb on the green Menu button.
		menuOrb: qqPixelArt([]string{
			"....bbbbb....",
			"..bbwwwwwbb..",
			".bwwLLLLLwwb.",
			".bwLLLLLLLLb.",
			"bwLLBBBBBBLLb",
			"bLLBBBBBBBBbb",
			"bLBBBBBBBBBBb",
			"bLBBBBBBBBBBb",
			"bBBBBBddddBBb",
			".bBBBddddddbb",
			".bbBddddddbb.",
			"..bbbbbbbb...",
			"....bbbbb....",
		}, map[byte]color.NRGBA{
			'b': qqRGBA(0x0c4a6e),
			'd': qqRGBA(0x0284c7),
			'B': qqRGBA(0x38bdf8),
			'L': qqRGBA(0xbae6fd),
			'w': w,
		}),
	}
})
