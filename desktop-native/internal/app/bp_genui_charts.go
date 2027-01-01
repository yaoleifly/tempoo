package app

// charts/pie-chart.tsx and charts/bar-chart.tsx: the pieChart and barChart
// generative UI cards, drawn natively.

import (
	"fmt"
	"math"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// bpgChartColors is CHART_COLORS.
var bpgChartColors = []ui.Color{
	ui.Hex("#728aaf"), ui.Hex("#857daa"), ui.Hex("#b38094"), ui.Hex("#c8a986"),
	ui.Hex("#7ba791"), ui.Hex("#7aa9b6"), ui.Hex("#bf927c"),
}

// bpgPie is a pie's geometry and tooltips, derived once per input.
type bpgPie struct {
	stops []ui.GradientStop
	ends  []float64 // each slice's end, in fractions of the turn
	tips  []string
}

// bpgBar is a bar chart's scale and labels, derived once per input.
type bpgBar struct {
	ticks  [6]string // from 0 up
	hs     []float32
	values []string
}

// bpgPieOf derives slices as PieChart does: clockwise from the top.
func bpgPieOf(in *bpgInput) *bpgPie {
	total := 0.0
	for _, d := range in.data {
		total += d.value
	}
	if total == 0 {
		total = 1
	}
	pg := &bpgPie{}
	cum := 0.0
	for i, d := range in.data {
		col := bpgChartColors[i%len(bpgChartColors)]
		start := cum
		cum += d.value / total
		pg.stops = append(pg.stops, ui.GradientStop{Color: col, At: float32(start)}, ui.GradientStop{Color: col, At: float32(cum)})
		pg.ends = append(pg.ends, cum)
		pg.tips = append(pg.tips, fmt.Sprintf("%s: %s (%.1f%%)", d.label, d.text, d.value/total*100))
	}
	return pg
}

// The bar chart's plot: five steps of 36 over the baseline.
const (
	bpgPlotStep = 36
	bpgPlotH    = 5 * bpgPlotStep
	bpgTickH    = 13
	bpgBarMaxW  = 56
)

func bpgBarOf(in *bpgInput) *bpgBar {
	maxV := 0.0
	for _, d := range in.data {
		maxV = math.Max(maxV, d.value)
	}
	niceMax := math.Ceil(maxV/5) * 5
	if niceMax == 0 || math.IsNaN(niceMax) {
		niceMax = 5
	}
	b := &bpgBar{}
	for i := range b.ticks {
		b.ticks[i] = bpgNum(math.Round(niceMax / 5 * float64(i)))
	}
	for _, d := range in.data {
		b.hs = append(b.hs, max(0, float32(d.value/niceMax*bpgPlotH)))
		b.values = append(b.values, d.text)
	}
	return b
}

// bpgCard is a chart in the reply: its title and what it shows, in the
// reply's type, then the chart, all from the text's left edge. No frame, as
// an embedded page has none (bpCardFrame).
func bpgCard(c *ui.Context, p *theme.Palette, in *bpgInput, body func()) {
	e := ui.Column(c).FillWidth().Gap(chatBlock)
	e.Children(func() {
		if in.title != "" || in.desc != "" {
			ui.Column(c).FillWidth().Gap(chatTight).Children(func() {
				if in.title != "" {
					bpgTitle(c, p, in.title)
				}
				if in.desc != "" {
					bpgDesc(c, p, in.desc)
				}
			})
		}
		if len(in.data) == 0 {
			ui.Text(c, i18n.T("common.noData", "No data available")).FontSize(msgProseCodeSize).LineHeight(msgProseCodeLine).
				TextColor(p.MutedForeground)
			return
		}
		body()
	})
}

// bpChartPie is PieChart: the r=100 disc, the slice under the pointer as
// its tooltip, with the legend beside it, or under it in a narrow chat.
func bpChartPie(c *ui.Context, p *theme.Palette, in *bpgInput) {
	bpgCard(c, p, in, func() {
		if in.pie == nil {
			in.pie = bpgPieOf(in)
		}
		pg := in.pie
		ui.Row(c).FillWidth().Wrap().Gap(2 * chatBlock).AlignItems(ui.Center).Children(func() {
			ui.Box(c).Size(200, 200).Shrink(0).Children(func() {
				disc := ui.Box(c).Size(200, 200).Radius(100).ConicGradient(ui.ConicGradient{Stops: pg.stops})
				if x, y, ok := disc.PointerPosition(); ok {
					dx, dy := float64(x-100), float64(y-100)
					if dx*dx+dy*dy <= 100*100 {
						turn := math.Atan2(dx, -dy) / (2 * math.Pi)
						if turn < 0 {
							turn++
						}
						for i, end := range pg.ends {
							if turn <= end || i == len(pg.ends)-1 {
								disc.Tooltip(pg.tips[i])
								break
							}
						}
					}
				}
			})
			ui.Column(c).MinWidth(0).Shrink(1).Gap(chatStep).Children(func() {
				for i := range in.data {
					ui.Row(c.Key(i)).MinWidth(0).Gap(8).AlignItems(ui.Center).Children(func() {
						ui.Box(c).Size(9, 9).Shrink(0).Radius(3).Background(bpgChartColors[i%len(bpgChartColors)])
						ui.Text(c, in.data[i].label).FontSize(msgProseCodeSize).LineHeight(msgProseCodeLine).TextColor(p.Foreground).
							SingleLine().MinWidth(0).Ellipsis("…")
					})
				}
			})
		})
	})
}

// bpChartBar is BarChart: as wide as the text around it, the values up its
// left edge, a hairline for each. The bar under the pointer goes to 0.85
// with its value over it.
func bpChartBar(c *ui.Context, p *theme.Palette, in *bpgInput) {
	bpgCard(c, p, in, func() {
		if in.bar == nil {
			in.bar = bpgBarOf(in)
		}
		b := in.bar
		tick := func(s string) ui.Element {
			return ui.Text(c, s).FontSize(11).LineHeight(bpgTickH / 11.).TextColor(p.MutedForeground).SingleLine()
		}
		ui.Row(c).FillWidth().Gap(8).AlignItems(ui.Start).Children(func() {
			ui.Column(c.Key("ticks")).Shrink(0).AlignItems(ui.End).Gap(bpgPlotStep - bpgTickH).Children(func() {
				for i := len(b.ticks) - 1; i >= 0; i-- {
					tick(b.ticks[i])
				}
			})
			// Each value is centred on its line.
			ui.Column(c.Key("plot")).Grow(1).Basis(0).MinWidth(0).Gap(chatStep).Padding(bpgTickH/2, 0, 0, 0).Children(func() {
				hit := -1
				ui.Box(c.Key("bars")).FillWidth().Height(bpgPlotH).Children(func() {
					for i := range b.ticks {
						ui.Box(c.Key(i)).Absolute().Left(0).Right(0).Top(bpgPlotH - float32(i)*bpgPlotStep).Height(1).
							Background(p.Border.Alpha(.6 + .4*boolf(i == 0)))
					}
					ui.Row(c.Key("row")).Absolute().Left(0).Right(0).Top(0).Height(bpgPlotH).Gap(8).AlignItems(ui.Stretch).Children(func() {
						for i, h := range b.hs {
							cell := ui.Column(c.Key(i)).Grow(1).Basis(0).MinWidth(0).Justify(ui.End).AlignItems(ui.Center)
							over := cell.Hovered()
							if over {
								hit = i
							}
							cell.Children(func() {
								if h <= 0 {
									return
								}
								r := min(4, h/2)
								ui.Box(c.Key("bar")).FillWidth().MaxWidth(bpgBarMaxW).Height(h).Radius(r, r, 0, 0).
									Background(bpgChartColors[i%len(bpgChartColors)]).Opacity(1 - .15*boolf(over))
							})
						}
					})
					if hit >= 0 {
						ui.Row(c.Key("tip")).Absolute().Left(0).Right(0).Top(max(0, bpgPlotH-b.hs[hit]-26)).Gap(8).Children(func() {
							for i := range b.hs {
								ui.Row(c.Key(i)).Grow(1).Basis(0).MinWidth(0).Justify(ui.Center).Children(func() {
									if i != hit {
										return
									}
									ui.Text(c, b.values[i]).FontSize(11).LineHeight(16./11).FontWeight(500).Padding(3, 8).Radius(5).Shrink(0).
										Background(p.Foreground).TextColor(p.Background).SingleLine()
								})
							}
						})
					}
				})
				ui.Row(c.Key("labels")).FillWidth().Gap(8).Children(func() {
					for i := range in.data {
						ui.Row(c.Key(i)).Grow(1).Basis(0).MinWidth(0).Justify(ui.Center).Children(func() {
							tick(in.data[i].label).MinWidth(0).Ellipsis("…")
						})
					}
				})
			})
		})
	})
}
