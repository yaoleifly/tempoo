package app

// run_script (PTC): the inner tool calls live while the script runs
// (ptc_inner_call), the persisted ScriptResultView once it is done, and
// tool image results (extractToolImagePayload).

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"

	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// msgPtcCall is PtcInnerCall.
type msgPtcCall struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	OK            *bool    `json:"ok"`
	Status        string   `json:"status"`
	DurationMs    *float64 `json:"durationMs"`
	Error         string   `json:"error"`
	Args          string   `json:"args"`
	ResultPreview string   `json:"resultPreview"`
	ResultTokens  int      `json:"resultTokens"`
}

func (k *msgPtcCall) state() string {
	switch {
	case k.Status != "":
		return k.Status
	case k.OK != nil && !*k.OK:
		return "error"
	}
	return "completed"
}

const msgPtcMaxParents = 64

// msgPtcOnEvent upserts one inner call by id under its run_script call.
func (a *App) msgPtcOnEvent(data json.RawMessage) {
	var d struct {
		ParentToolCallID string     `json:"parentToolCallId"`
		Call             msgPtcCall `json:"call"`
	}
	if json.Unmarshal(data, &d) != nil || d.ParentToolCallID == "" {
		return
	}
	s := a.msgTools()
	calls, seen := s.ptc[d.ParentToolCallID]
	if !seen {
		s.ptcOrder = append(s.ptcOrder, d.ParentToolCallID)
		for len(s.ptcOrder) > msgPtcMaxParents {
			delete(s.ptc, s.ptcOrder[0])
			s.ptcOrder = s.ptcOrder[1:]
		}
	}
	for i := range calls {
		if d.Call.ID != "" && calls[i].ID == d.Call.ID {
			calls[i] = d.Call
			s.ptc[d.ParentToolCallID] = calls
			return
		}
	}
	s.ptc[d.ParentToolCallID] = append(calls, d.Call)
}

func msgFmtDur(ms *float64) string {
	if ms == nil {
		return ""
	}
	// Rounded first, so 999.6ms reads "1.0s", not "1000ms" (after T3Code #29377).
	if math.Round(*ms) < 1000 {
		return fmt.Sprintf("%.0fms", *ms)
	}
	return fmt.Sprintf("%.1fs", *ms/1000)
}

func msgCallsLabel(n int) string {
	if n == 1 {
		return "1 tool call"
	}
	return fmt.Sprintf("%d tool calls", n)
}

// msgPtcLive is PtcLiveCalls: `px-4 pt-2`, the count, then the list.
func (a *App) msgPtcLive(c *ui.Context, p *theme.Palette, callID string) {
	calls := a.msgTools().ptc[callID]
	if len(calls) == 0 {
		return
	}
	ui.Column(c).Padding(6.5, 13, 0, 13).Gap(3.25).Children(func() {
		ui.Text(c, strings.ToUpper(msgCallsLabel(len(calls)))).FontSize(11).LineHeight(1.4).FontWeight(500).
			LetterSpacing(11 * .025).TextColor(p.MutedForeground.Alpha(.6)).Unselectable()
		a.msgPtcList(c, p, "live:"+callID, calls)
	})
}

// msgPtcList is PtcInnerCallList: `rounded-md border-muted bg-muted/30
// divide-y divide-muted/60`.
func (a *App) msgPtcList(c *ui.Context, p *theme.Palette, key string, calls []msgPtcCall) {
	ui.Column(c).Radius(radiusMd).Border(1, p.Muted).Background(p.Muted.Alpha(.3)).Clip().Children(func() {
		for i := range calls {
			k := &calls[i]
			id := k.ID
			if id == "" {
				id = fmt.Sprint(i)
			}
			row := ui.Column(c.Key(key + ":" + id))
			if i > 0 {
				row.BorderWidth(1, 0, 0, 0).BorderColor(p.Muted.Alpha(.6))
			}
			row.Children(func() { a.msgPtcRow(c, p, key+":"+id, k) })
		}
	})
}

func msgAmber() ui.Color { return ui.Hex("#c8a986").Alpha(.8) }

// msgPtcRow is PtcCallRow: the status mark, the name, the duration and
// tokens, a truncated error, and the chevron; open, the args and result.
func (a *App) msgPtcRow(c *ui.Context, p *theme.Palette, key string, k *msgPtcCall) {
	s := a.msgTools()
	open := s.open[key]
	has := k.Args != "" || k.ResultPreview != "" || k.Error != ""
	b := ui.ButtonBase(c).Padding(4.875, 9.75).Gap(6.5).AlignItems(ui.Center).Label(k.Name)
	if has && b.Hovered() {
		b.Background(rowHover(p))
	}
	if has && b.Clicked() {
		a.w5FloorLetGo(c)
		s.open[key] = !open
	}
	b.Children(func() {
		switch k.state() {
		case "running":
			dot := ui.Box(c).Size(6.5, 6.5).Radius(99).Background(msgAmber())
			// animate-pulse: opacity 1 → .5 → 1 over 2s.
			g5PaintPulse(dot) // d4: cubic-bezier(.4,0,.6,1), not linear
		case "error":
			ui.Icon(c, msgIcCircleX).Size(9.75, 9.75).TextColor(msgRed(p))
		default:
			ui.Icon(c, msgIcCircleCheck).Size(9.75, 9.75).TextColor(msgEmerald(p))
		}
		ui.Text(c, k.Name).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).TextColor(p.Foreground.Alpha(.9)).NoWrap()
		if d := msgFmtDur(k.DurationMs); d != "" {
			ui.Text(c, d).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(.7)).NoWrap()
		}
		if k.ResultTokens > 0 {
			ui.Text(c, msgThousands(k.ResultTokens)+" tok").FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").TextColor(p.MutedForeground.Alpha(.5)).NoWrap()
		}
		if k.Error != "" && !open {
			ui.Text(c, k.Error).FontSize(textXs).LineHeight(lhXs).TextColor(msgRed(p).Alpha(.9)).MaxLines(1).Grow(1).Shrink(1).MinWidth(0)
		} else {
			ui.Box(c).Grow(1)
		}
		if has {
			ic := ui.Icon(c, msgIcChevronDown).Size(9.75, 9.75).TextColor(p.MutedForeground.Alpha(.6))
			ic.Rotate(-90 * (1 - ic.AnimateWith("rot", boolf(open), hoverDuration, twDefault)))
		}
	})
	if !open || !has {
		return
	}
	md := a.msgMarkdown(p)
	ui.Column(c).Padding(0, 9.75, 6.5, 9.75).Gap(4.875).Children(func() {
		sec := func(label, code string) {
			lang := "plaintext"
			if json.Valid([]byte(strings.TrimSpace(code))) {
				lang = "json"
			}
			ui.Column(c.Key(label)).Gap(1.625).Children(func() {
				ui.Text(c, strings.ToUpper(label)).FontSize(10).LineHeight(1.4).LetterSpacing(10 * .025).TextColor(p.MutedForeground.Alpha(.6)).Unselectable()
				ui.Column(c).Radius(radiusXs).Border(1, p.Muted).Background(p.Muted.Alpha(.4)).Clip().Children(func() {
					ui.Scroll(c).MaxHeight(156).Children(func() { markdown.View(c, msgFence(code, lang), &md.code) })
				})
			})
		}
		if k.Args != "" {
			sec("args", k.Args)
		}
		if k.ResultPreview != "" {
			sec("result", k.ResultPreview)
		}
		if k.Error != "" {
			ui.Text(c, k.Error).Font(theme.FontMono).FontSize(11).LineHeight(1.4).TextColor(p.Destructive).
				Padding(4.875, 6.5).Radius(radiusXs).Border(1, p.Destructive.Alpha(.4)).Background(p.Destructive.Alpha(.1)).Selectable()
		}
	})
}

// msgScriptRes is ScriptResult.
type msgScriptRes struct {
	Success     *bool        `json:"success"`
	Stdout      string       `json:"stdout"`
	Stderr      string       `json:"stderr"`
	ExitCode    *int         `json:"exitCode"`
	Error       string       `json:"error"`
	ToolCalls   []msgPtcCall `json:"toolCalls"`
	SavedTokens int          `json:"savedTokens"`
}

func msgScriptResultOf(pt *api.Part) (*msgScriptRes, bool) {
	if len(pt.Output) == 0 || pt.ErrorText != "" {
		return nil, false
	}
	var keys map[string]json.RawMessage
	if json.Unmarshal(pt.Output, &keys) != nil {
		return nil, false
	}
	_, a := keys["stdout"]
	_, b := keys["exitCode"]
	_, c := keys["toolCalls"]
	if !a && !b && !c {
		return nil, false
	}
	var r msgScriptRes
	if json.Unmarshal(pt.Output, &r) != nil {
		return nil, false
	}
	return &r, true
}

// msgScriptResult is ScriptResultView: the Result title, the Success/Exit
// pill, the calls toggle and the saved tokens; stdout as code; the error.
func (a *App) msgScriptResult(c *ui.Context, p *theme.Palette, pt *api.Part, r *msgScriptRes) {
	stdout := strings.TrimRight(r.Stdout, " \n\t")
	stderr := strings.TrimRight(r.Stderr, " \n\t")
	errS := strings.TrimSpace(r.Error)
	ok := (r.Success == nil || *r.Success) && (r.ExitCode == nil || *r.ExitCode == 0) && errS == ""
	s := a.msgTools()
	key := "calls:" + pt.ToolCallID
	show := s.open[key]
	md := a.msgMarkdown(p)
	ui.Column(c).Padding(13).Gap(6.5).Children(func() {
		ui.Row(c).Wrap().Gap(6.5).AlignItems(ui.Center).Children(func() {
			a.msgSectionTitle(c, p, "toolBlock.result", "Result")
			fg, bg, icon, label := msgEmerald(p), ui.Hex("#7ba791").Alpha(.1), msgIcCircleCheck, "Success"
			if !ok {
				code := 1
				if r.ExitCode != nil {
					code = *r.ExitCode
				}
				fg, bg, icon, label = msgRed(p), ui.Hex("#b17d78").Alpha(.1), msgIcCircleX, fmt.Sprintf("Exit %d", code)
			}
			ui.Row(c).Gap(3.25).AlignItems(ui.Center).Padding(1.625, 6.5).Radius(99).Background(bg).Children(func() {
				ui.Icon(c, icon).Size(9.75, 9.75).TextColor(fg)
				ui.Text(c, label).FontSize(11).LineHeight(1.4).FontWeight(500).TextColor(fg).Unselectable()
			})
			if n := len(r.ToolCalls); n > 0 {
				b := ui.ButtonBase(c).Gap(3.25).AlignItems(ui.Center).Label(msgCallsLabel(n))
				fgc := p.MutedForeground
				if b.Hovered() {
					fgc = p.Foreground
				}
				if b.Clicked() {
					a.w5FloorLetGo(c)
					s.open[key] = !show
				}
				b.Children(func() {
					ic := ui.Icon(c, msgIcChevronDown).Size(9.75, 9.75).TextColor(fgc)
					ic.Rotate(-90 * (1 - ic.AnimateWith("rot", boolf(show), hoverDuration, twDefault)))
					ui.Text(c, msgCallsLabel(n)).FontSize(11).LineHeight(1.4).TextColor(fgc).Unselectable()
				})
			}
			if r.SavedTokens > 0 {
				ui.Text(c, "~"+msgThousands(r.SavedTokens)+" tokens saved").FontSize(11).LineHeight(1.4).TextColor(p.MutedForeground.Alpha(.7))
			}
		})
		if show && len(r.ToolCalls) > 0 {
			a.msgPtcList(c, p, key, r.ToolCalls)
		}
		switch {
		case stdout != "":
			lang := "plaintext"
			if json.Valid([]byte(stdout)) {
				lang = "json"
			}
			ui.Column(c).Radius(radiusMd).Border(1, p.Muted).Background(p.Muted.Alpha(.4)).Clip().Children(func() {
				ui.Scroll(c).MaxHeight(468).Children(func() { markdown.View(c, msgFence(stdout, lang), &md.code) })
			})
		case errS == "" && stderr == "":
			ui.Text(c, i18n.T("toolBlock.noOutput", "No output")).FontSize(textXs).LineHeight(lhXs).Italic().TextColor(p.MutedForeground)
		}
		if e := errS; e != "" || stderr != "" {
			if e == "" {
				e = stderr
			}
			ui.Column(c).Radius(radiusMd).Border(1, p.Destructive.Alpha(.4)).Background(p.Destructive.Alpha(.1)).Padding(9.75, 13).Children(func() {
				ui.Text(c, e).Font(theme.FontMono).FontSize(textXs).LineHeight(1.625).TextColor(p.Destructive).Selectable()
			})
		}
	})
}

// ---- tool images ----

type msgToolImage struct {
	url  string // a data: URL or a persisted image URL
	mime string
}

type msgToolImagePayload struct {
	images  []msgToolImage
	caption string
}

// msgToolImages is extractToolImagePayload: the flat built-in shape, the
// hosted-tool URL shape, and the MCP content array.
func msgToolImages(out json.RawMessage) *msgToolImagePayload {
	if len(out) == 0 || out[0] != '{' {
		return nil
	}
	return ltDecodeOnce(out, "images", func() *msgToolImagePayload { return msgToolImagesOf(out) })
}

func msgToolImagesOf(out json.RawMessage) *msgToolImagePayload {
	var o map[string]any
	if json.Unmarshal(out, &o) != nil {
		return nil
	}
	str := func(keys ...string) string {
		for _, k := range keys {
			if s, ok := o[k].(string); ok && s != "" {
				return s
			}
		}
		return ""
	}
	mime := str("mime_type", "mediaType", "mimeType")
	if mime == "" {
		mime = "image/jpeg"
	}
	caption, _ := o["content"].(string)
	if b64 := str("image_base64", "thumbBase64"); len(b64) >= 16 {
		return &msgToolImagePayload{images: []msgToolImage{{url: "data:" + mime + ";base64," + b64, mime: mime}}, caption: caption}
	}
	if u := str("image_url", "imageUrl"); u != "" {
		if caption == "" {
			caption, _ = o["revised_prompt"].(string)
		}
		return &msgToolImagePayload{images: []msgToolImage{{url: u, mime: mime}}, caption: caption}
	}
	arr, _ := o["content"].([]any)
	var r msgToolImagePayload
	var texts []string
	for _, it := range arr {
		m, _ := it.(map[string]any)
		switch m["type"] {
		case "image":
			if d, _ := m["data"].(string); len(d) >= 16 {
				mt, _ := m["mimeType"].(string)
				if mt == "" {
					mt = "image/jpeg"
				}
				r.images = append(r.images, msgToolImage{url: "data:" + mt + ";base64," + d, mime: mt})
			}
		case "text":
			if t, _ := m["text"].(string); t != "" {
				texts = append(texts, t)
			}
		}
	}
	if len(r.images) == 0 {
		return nil
	}
	r.caption = strings.Join(texts, "\n\n")
	return &r
}

// msgToolImagesView is the Result section for an image result: each
// image `max-h-[60vh] rounded-lg border object-contain`, a click opens it
// in the lightbox, the caption under them.
func (a *App) msgToolImagesView(c *ui.Context, p *theme.Palette, pt *api.Part, img *msgToolImagePayload) {
	ui.Column(c).Padding(13).Gap(6.5).Children(func() {
		a.msgSectionTitle(c, p, "toolBlock.result", "Result")
		urls := make([]string, len(img.images))
		for i, im := range img.images {
			urls[i] = im.url
		}
		for i, im := range img.images {
			ui.Column(c.Key(fmt.Sprint("img", i))).AlignItems(ui.Start).MaxWidthPercent(100).Children(func() {
				a.msgImage(c, p, nil, im.url, "", 360, 8.125, true, msgImgSetOf(urls, i, ""))
			})
		}
		if img.caption != "" {
			ui.Text(c, img.caption).FontSize(textXs).LineHeight(lhXs).TextColor(p.MutedForeground).Selectable()
		}
	})
}
