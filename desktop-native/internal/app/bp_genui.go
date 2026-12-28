package app

// Generative UI (src/components/generative-ui): the registry of tools whose
// calls render as UI instead of a tool block (widgetRenderer, pieChart,
// barChart), and GenerativeUIBlock, which hands the tool's input to the
// component with isStreaming.

import (
	"bytes"
	"encoding/json"
	"math"
	"strconv"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// bpgTools is the registry setupDefaultGenerativeUIComponents fills.
var bpgTools = map[string]bool{"widgetRenderer": true, "pieChart": true, "barChart": true}

// bpgIsTool is isGenerativeUITool for a part's tool name.
func bpgIsTool(name string) bool { return bpgTools[name] }

// bpgDatum is one plottable chart point.
type bpgDatum struct {
	label string
	value float64
	text  string // the value as JS prints it
}

const (
	bpgMaxInputs  = 128
	bpgMaxHeights = 512
)

// bpgInput is a tool part's parsed input, kept while its bytes hold.
type bpgInput struct {
	raw      []byte
	title    string
	desc     string
	html     string
	cardID   string
	version  int
	seamless bool
	data     []bpgDatum
	pie      *bpgPie // derived by bpChartPie
	bar      *bpgBar // derived by bpChartBar
	used     uint64
}

// bpgState is the generative UI state of an App (UI thread only).
type bpgState struct {
	seq        uint64
	inputs     map[string]*bpgInput
	widgets    map[string]*bpgWidget
	sweep      bool
	heights    map[string]float32 // ux_genuiheight.go: each page's last height, outliving its widget
	heightUsed map[string]uint64
}

var bpgStates = map[*App]*bpgState{}

func (a *App) bpg() *bpgState {
	st := bpgStates[a]
	if st == nil {
		st = &bpgState{
			inputs:     map[string]*bpgInput{},
			widgets:    map[string]*bpgWidget{},
			heights:    map[string]float32{},
			heightUsed: map[string]uint64{},
		}
		bpgStates[a] = st
	}
	return st
}

func (st *bpgState) setHeight(key string, h float32) {
	if st.heights == nil {
		st.heights = map[string]float32{}
	}
	if st.heightUsed == nil {
		st.heightUsed = map[string]uint64{}
	}
	st.seq++
	st.heights[key] = h
	st.heightUsed[key] = st.seq
	for len(st.heights) > bpgMaxHeights {
		var oldest string
		var oldestUsed uint64
		first := true
		for k := range st.heights {
			if k == key {
				continue
			}
			u := st.heightUsed[k]
			if first || u < oldestUsed {
				oldest, oldestUsed, first = k, u, false
			}
		}
		if first {
			break
		}
		delete(st.heights, oldest)
		delete(st.heightUsed, oldest)
	}
}

// bpgStreaming is isToolStreaming: the input is not complete yet.
func bpgStreaming(pt *api.Part) bool {
	return pt.State != "output-available" && pt.State != "output-error" && pt.State != "output-denied"
}

// bpgPartKey identifies a tool part across frames: its message, its place
// in it and its call id. A call id alone is not unique: DeepSeek numbers
// its calls per response (call_0, call_1, ...), so a later turn's widget
// took an earlier one's web view, height and load, and the two loaded
// each other's page by turns: one stuck loading, the other laid out at
// 1px with its page showing under the text that followed.
func bpgPartKey(m *api.Message, pt *api.Part) string {
	k := m.ID + "/" + pt.Type
	for i := range m.Message.Parts {
		if &m.Message.Parts[i] == pt {
			k += "/" + strconv.Itoa(i)
			break
		}
	}
	if pt.ToolCallID != "" {
		k += "/" + pt.ToolCallID
	}
	return k
}

// bpgParse is extractToolInput plus usePlottable, cached per part while
// its input bytes do not change.
func (a *App) bpgParse(key string, pt *api.Part) *bpgInput {
	raw := []byte(pt.Input)
	if len(bytes.TrimSpace(raw)) == 0 || bytes.Equal(bytes.TrimSpace(raw), []byte("null")) {
		raw = nil
	}
	if raw == nil && len(pt.Raw) > 0 {
		var r struct {
			Args json.RawMessage `json:"args"`
		}
		if json.Unmarshal(pt.Raw, &r) == nil {
			raw = r.Args
		}
	}
	st := a.bpg()
	if in := st.inputs[key]; in != nil && bytes.Equal(in.raw, raw) {
		st.seq++
		in.used = st.seq
		return in
	}
	in := &bpgInput{raw: append([]byte(nil), raw...)}
	var obj map[string]json.RawMessage
	if json.Unmarshal(raw, &obj) == nil {
		in.title = bpgStr(obj["title"])
		in.desc = bpgStr(obj["description"])
		in.html = bpgStr(obj["html"])
		in.cardID = bpgStr(obj["cardId"])
		if v, ok := obj["version"]; ok {
			var n float64
			if json.Unmarshal(v, &n) == nil && n > 0 {
				in.version = int(n)
			}
		}
		if v, ok := obj["seamless"]; ok {
			var b bool
			if json.Unmarshal(v, &b) == nil {
				in.seamless = b
			}
		}
		var items []json.RawMessage
		if json.Unmarshal(obj["data"], &items) == nil {
			for _, it := range items {
				var o map[string]any
				if json.Unmarshal(it, &o) != nil {
					continue
				}
				label, _ := o["label"].(string)
				v, txt, ok := bpgNumber(o["value"])
				if label == "" || !ok {
					continue
				}
				in.data = append(in.data, bpgDatum{label: label, value: v, text: txt})
			}
		}
	}
	st.seq++
	in.used = st.seq
	st.inputs[key] = in
	for len(st.inputs) > bpgMaxInputs {
		var oldest string
		var oldestUsed uint64
		first := true
		for k, v := range st.inputs {
			if k == key {
				continue
			}
			var u uint64
			if v != nil {
				u = v.used
			}
			if first || u < oldestUsed {
				oldest, oldestUsed, first = k, u, false
			}
		}
		if first {
			break
		}
		delete(st.inputs, oldest)
	}
	return in
}

func bpgStr(r json.RawMessage) string {
	var s string
	if json.Unmarshal(r, &s) != nil {
		return ""
	}
	return s
}

// bpgNumber is usePlottable's Number(value) with the finite check.
func bpgNumber(v any) (float64, string, bool) {
	var f float64
	switch x := v.(type) {
	case float64:
		f = x
	case string:
		s := bytes.TrimSpace([]byte(x))
		if len(s) == 0 {
			f = 0
		} else {
			p, err := strconv.ParseFloat(string(s), 64)
			if err != nil {
				return 0, "", false
			}
			f = p
		}
	default:
		return 0, "", false
	}
	if math.IsNaN(f) || math.IsInf(f, 0) {
		return 0, "", false
	}
	return f, bpgNum(f), true
}

// bpgNum prints a number as JS's String(n) does for ordinary values.
func bpgNum(f float64) string {
	if f == math.Trunc(f) && math.Abs(f) < 1e21 {
		return strconv.FormatFloat(f, 'f', -1, 64)
	}
	return strconv.FormatFloat(f, 'g', -1, 64)
}

// bpGenUI renders pt as its generative UI component, reporting whether it
// is one (msgToolCard's hook). GenerativeUIBlock's my-2 wrapper collapses
// into the components' own my-3, so it adds no margin here.
func (a *App) bpGenUI(c *ui.Context, p *theme.Palette, m *api.Message, pt *api.Part) bool {
	name := msgToolName(pt)
	if !bpgIsTool(name) {
		return false
	}
	key := bpgPartKey(m, pt)
	in := a.bpgParse(key, pt)
	streaming := bpgStreaming(pt)
	top, bottom := azBpgMargins(m, pt) // az_genui.go
	ui.Column(c.Key("bpg-"+key)).Margin(top, 0, bottom, 0).Children(func() {
		switch name {
		case "pieChart":
			bpChartPie(c, p, in)
		case "barChart":
			bpChartBar(c, p, in)
		case "widgetRenderer":
			a.bpWidget(c, p, key, in, streaming)
		}
	})
	return true
}
