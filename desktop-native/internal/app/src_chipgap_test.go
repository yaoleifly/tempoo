package app

import (
	"bytes"
	"encoding/json"
	"image/png"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"
	"github.com/egoist/mygo/ui/markdown/parser"

	"github.com/yetone/alma/desktop-native/internal/api"
)

const chipGapURI = "alma://provider/magpie"

// What a bubble shows around its chips: the text as typed, "◆" for a chip.
// The space the composer puts after a chip was trimmed away, so the chip's
// edge stood against the next word, and so was a line break beside it.
func TestUserChipKeepsTheTextAroundIt(t *testing.T) {
	a := &App{}
	chip := "@[Magpie](" + chipGapURI + ")"
	for _, c := range []struct{ typed, shown, touch string }{
		{chip + " 是啥", "◆ 是啥", ""},
		{chip + "是啥", "◆是啥", "r"},
		{"看看" + chip + "是啥", "看看◆是啥", "lr"},
		{"看看 " + chip + " 是啥", "看看 ◆ 是啥", ""},
		{chip + ", what?", "◆, what?", "r"},
		{chip, "◆", ""},
		{"好，" + chip + "，好", "好，◆，好", "r"},
		{"（" + chip + "（", "（◆（", "l"},
		{"第一行\n" + chip + "\n第三行", "第一行\n◆\n第三行", ""},
		{"第一行\n\n      " + chip + " 是啥", "第一行\n   ◆ 是啥", ""},
		{chip + " " + chip, "◆ ◆", ","},
		{chip + chip + "好", "◆◆好", "r,r"},
	} {
		d := parser.New(mzUserExtensions(parser.Default))
		d.Set(a.mzUserSource("m1", c.typed))
		var lines, touch []string
		for j := 1; j < d.Len(); j++ {
			if k := d.Block(j).Kind; k != parser.Paragraph {
				t.Errorf("%q reads as a block of kind %v", c.typed, k)
				continue
			}
			var sb strings.Builder
			in := d.Inlines(j)
			for k := 0; k < len(in); k++ {
				switch in[k].Kind {
				case parser.Text, parser.Code:
					sb.WriteString(in[k].Text)
				case parser.SoftBreak, parser.LineBreak:
					sb.WriteByte('\n')
				case parser.Link:
					_, uri, side, ok := mzURef(in[k].Dest)
					if !ok || uri != chipGapURI {
						t.Errorf("%q: link to %q", c.typed, in[k].Dest)
					}
					sb.WriteString("◆")
					touch = append(touch, side)
					k = in[k].Next - 1
				}
			}
			lines = append(lines, sb.String())
		}
		if got := strings.Join(lines, "\n"); got != c.shown {
			t.Errorf("%q shows %q, want %q", c.typed, got, c.shown)
		}
		if got := strings.Join(touch, ","); got != c.touch {
			t.Errorf("%q: chips touch text on %q, want %q", c.typed, got, c.touch)
		}
	}
}

// A reply's chips, by the sides that touch text.
func TestReplyChipTouch(t *testing.T) {
	a := &App{}
	link := "[Magpie](" + chipGapURI + ")"
	for _, c := range []struct{ text, touch string }{
		{"看看" + link + "是啥", "lr"},
		{"See " + link + " there", ""},
		{"See " + link + ".", "r"},
		{"看看**" + link + "**是啥", "lr"},
		{"See **" + link + "** there", ""},
		{"- " + link + "\n- " + link, ","},
		{link + link, "r,"},
		{"看<" + chipGapURI + ">吧", "lr"},
		{`看[a \[b\] [c]](` + chipGapURI + ")", "l"},
	} {
		out := a.mzTagAlma(c.text, "m1.0")
		var got []string
		for rest := out; ; {
			i := strings.Index(rest, mzOccScheme)
			if i < 0 {
				break
			}
			rest = rest[i:]
			end := strings.IndexAny(rest, ")>")
			dest := rest[:end]
			if _, uri := mzOccSplit(dest); uri != chipGapURI {
				t.Errorf("%q: link to %q", c.text, uri)
			}
			got = append(got, mzOccTouch(dest))
			rest = rest[end:]
		}
		if g := strings.Join(got, ","); g != c.touch {
			t.Errorf("%q: chips touch text on %q, want %q", c.text, g, c.touch)
		}
	}
	if got := mzOccTouch(chipGapURI); got != "" {
		t.Errorf("an untagged link touches %q", got)
	}
}

// The gap is room in the line, on the side that touches only, and the chip
// itself keeps its size.
func TestChipRoom(t *testing.T) {
	for _, c := range []struct {
		touch string
		x, w  float32
	}{{"", 10, 40}, {"l", 10 + srcChipGap, 40 + srcChipGap}, {"r", 10, 40 + srcChipGap}, {"lr", 10 + srcChipGap, 40 + 2*srcChipGap}} {
		var at ui.Rect
		o := srcChipRoom(markdown.InlineObject{Width: 40, Draw: func(_ *ui.Painter, r ui.Rect) { at = r }}, c.touch)
		o.Draw(nil, ui.Rect{X: 10, W: o.Width, H: 20})
		if o.Width != c.w || at.X != c.x || at.W != 40 {
			t.Errorf("%q: %v wide, the chip at %v, %v wide", c.touch, o.Width, at.X, at.W)
		}
	}
}

// A skill's badge has the same room.
func TestSkillBadgeTouch(t *testing.T) {
	skills := map[string]bool{"pdf": true}
	for in, want := range map[string]string{
		"<pdf> 帮我看": "[pdf](w4-skill:pdf) 帮我看",
		"<pdf>帮我看":  "[pdf](w4-skill:pdf#r)帮我看",
		"用<pdf>看":   "用[pdf](w4-skill:pdf#lr)看",
		"<b>看":      "<b>看",
	} {
		if got := w4LinkRun(in, skills); got != want {
			t.Errorf("%q → %q, want %q", in, got, want)
		}
	}
}

// The bubble as it is drawn: a chip's edge keeps clear of the letters
// beside it, typed with a space or without one, and a chip that starts the
// message stays on the text's own edge.
func TestUserChipDrawsClearOfText(t *testing.T) {
	chip := "@[Magpie](" + chipGapURI + ")"
	texts := []string{
		chip + " 是啥",
		chip + "是啥",
		"看看" + chip + "是啥",
		"看看 " + chip + " 是啥",
		"compare " + chip + " " + chip + ", then" + chip + chip + "好",
		"第一行\n" + chip + "\n第三行",
		"用<pdf>看这份，<pdf> 再看一遍",
		"看看这一段比较长的话，长到要折行的时候，卡片" + chip + "在第二行，" + chip + "，再来一个" + chip + "看看",
	}
	for _, dark := range []bool{true, false} {
		a := New()
		a.themeSetting = "light"
		if dark {
			a.themeSetting = "dark"
		}
		skills := json.RawMessage(`{"slashSelectedSkills":[{"id":"s1","name":"pdf"}]}`)
		tt := ui.NewTester(func(c *ui.Context) {
			p := a.palette(c)
			a.srcS().ctx, a.srcS().pal = c, p
			ui.Column(c).Fill().Background(p.Background).Padding(20).Gap(12).AlignItems(ui.Start).Children(func() {
				for i, s := range texts {
					id := "u" + itoa(i)
					ui.Column(c.Key(id)).Background(p.ChatUserBg).Radius(16).Padding(9.75, 13).MaxWidth(420).Children(func() {
						a.mzUserMarkdown(c, p, &api.Message{ID: id, Message: api.UIMessage{ID: id, Role: "user", Metadata: skills}}, 0, 0, s)
					})
				}
				ui.Column(c.Key("reply")).MaxWidth(420).Children(func() {
					o := a.msgMarkdown(p)
					markdown.View(c, a.mzTagAlma("看看[Magpie]("+chipGapURI+")是啥，再看 [Magpie]("+chipGapURI+") 一眼，**[Magpie]("+chipGapURI+")**。", "r.0"), &o.prose)
				})
			})
			for k, l := range a.srcS().anchors { // as srcOverlays does
				a.srcS().rects[k] = l.Bounds()
			}
			clear(a.srcS().anchors)
		}, 480, 640)
		tt.SetScale(2)
		for i := 0; i < 4; i++ {
			tt.Frame()
			tt.Advance(100 * time.Millisecond)
		}
		img := tt.Image()
		if dir := os.Getenv("ALMA_CHIPGAP_SHOTS"); dir != "" {
			name := "light"
			if dark {
				name = "dark"
			}
			var b bytes.Buffer
			_ = png.Encode(&b, img)
			_ = os.WriteFile(dir+"/chipgap-"+name+".png", b.Bytes(), 0o644)
		}
		rects := a.srcS().rects
		first := map[string]ui.Rect{}
		for k, r := range rects {
			if id, _, ok := strings.Cut(strings.TrimPrefix(k, "u:"), ":"); ok && strings.HasSuffix(k, ":1") {
				first[id] = r
			}
		}
		for _, id := range []string{"u0", "u1", "u5"} {
			if first[id].W == 0 {
				t.Fatalf("no chip drawn in %s: %v", id, rects)
			}
			if first[id].X != first["u0"].X {
				t.Errorf("%s: a chip at a line's start is at %v, want %v", id, first[id].X, first["u0"].X)
			}
		}
		for id, gap := range map[string]float32{"u1": srcChipGap, "u2": 2 * srcChipGap, "u3": 0, "u5": 0} {
			if d := first[id].W - first["u0"].W - gap; d < -.6 || d > .6 {
				t.Errorf("%s: the chip takes %v, want %v and a gap of %v", id, first[id].W, first["u0"].W, gap)
			}
		}
	}
}
