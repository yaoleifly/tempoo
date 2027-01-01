package markdown

import (
	"github.com/egoist/mygo/ui"
	"github.com/egoist/mygo/ui/markdown/parser"
)

// tableState keeps a table's column widths, which only grow while the
// table is being written, so that its columns do not jump as its cells
// fill.
type tableState struct {
	widths []float32
	seen   bool
}

// table builds a table: rows of cells as wide as their column's widest,
// up to Theme.TableMaxColumn, which wrap beyond, scrolling sideways when
// wider than the view.
func (st *viewState) table(c *ui.Context, i int, base spanStyle) ui.Element {
	d := st.doc
	th := &st.th
	b := d.Block(i)
	if st.tables == nil {
		st.tables = map[int]*tableState{}
	}
	ts := st.tables[b.Start]
	if ts == nil {
		ts = &tableState{}
		st.tables[b.Start] = ts
	}
	ts.seen = true
	cols := len(b.Align)
	if th.TableFontSize > 0 {
		base.size = th.em(th.TableFontSize)
	}
	padX, padY := th.em(th.TableCellPadding[0]), th.em(th.TableCellPadding[1])
	// pads is the room at the start and end of column k's cells.
	pads := func(k int) (start, end float32) {
		start, end = padX, padX
		if th.TableFlush && k == 0 {
			start = 0
		}
		if th.TableFlush && k == cols-1 {
			end = 0
		}
		return start, end
	}
	maxW := th.em(th.TableMaxColumn)
	fill := th.TableFill || th.TableFit
	// The widths of the columns, from their cells' text, and, filling,
	// the least ones: their longest words, which every row's cell keeps
	// so that the rows' columns line up as they shrink (alma patch).
	widths, mins := make([]float32, cols), make([]float32, cols)
	if b.Open {
		copy(widths, ts.widths)
	}
	for r := i + 1; r < d.Block(i).Next; r = d.Block(r).Next {
		row := d.Block(r)
		k := 0
		for cell := r + 1; cell < d.Block(r).Next; cell = d.Block(cell).Next {
			if k >= cols {
				break
			}
			s := base
			if row.Header {
				st.headerStyle(&s)
			}
			p := st.para(cell, s)
			if !p.measured {
				p.width, p.minWidth, p.measured = 0, 0, true
				for _, pc := range p.pieces {
					pw, _ := c.MeasureText(0, pc.spans...)
					p.width += pw
					if fill {
						p.minWidth = max(p.minWidth, c.MeasureTextMin(pc.spans...))
					}
				}
			}
			start, end := pads(k)
			widths[k] = max(widths[k], min(p.width, maxW)+start+end+1)
			mins[k] = max(mins[k], min(p.minWidth, maxW)+start+end+1)
			k++
		}
	}
	ts.widths = append(ts.widths[:0], widths...)
	scroll := ui.ScrollHorizontal(c).AlignSelf(ui.Stretch)
	if fill {
		// The table fills its column: the room left over (or missing) is
		// shared among the columns by their widths, down to what their
		// cells' longest words take, past which it scrolls sideways, rows
		// and frame together, as Streamdown's overflow-x-auto w-full
		// table (alma patch).
		ui.ScrollFill(scroll)
	}
	return scroll.Children(func() {
		var grid ui.Element
		if th.TableFit {
			// As wide as its content, shrinking as a filling table
			// does when that is wider than the column.
			var sum, least float32
			for k := range widths {
				sum, least = sum+widths[k], least+mins[k]
			}
			grid = ui.Column(c).Grow(0).Basis(sum).Shrink(1).MinWidth(least).Role(ui.RoleTable)
		} else if th.TableFill {
			grid = ui.Column(c).Border(1, th.TableBorder).Grow(1).Shrink(1).Role(ui.RoleTable)
		} else {
			grid = ui.Column(c).Border(1, th.TableBorder).Radius(th.em(0.3)).Clip().Shrink(0).Role(ui.RoleTable)
		}
		if th.TableNoFrame {
			grid.Border(0, ui.Color{})
		} else if th.TableFit {
			grid.Border(1, th.TableBorder)
		}
		grid.Children(func() {
			n := 0
			for r := i + 1; r < d.Block(i).Next; r = d.Block(r).Next {
				row := d.Block(r)
				rowEl := ui.Row(c).Role(ui.RoleRow).AlignItems(ui.Stretch)
				if row.Header {
					rowEl.Background(th.TableHeader)
				} else if n%2 == 1 && th.TableStripe.A > 0 {
					rowEl.Background(th.TableStripe)
				} else if th.TableBody.A > 0 {
					rowEl.Background(th.TableBody)
				}
				if n > 0 {
					line := th.TableBorder
					if n == 1 && th.TableHeaderRule.A > 0 {
						line = th.TableHeaderRule
					}
					rowEl.BorderWidth(1, 0, 0, 0).BorderColor(line)
				}
				if st.fade != nil && b.Open {
					if a := st.fade(row.Start); a < 1 {
						rowEl.Opacity(a)
					}
				}
				if fill {
					top, bottom := padY, padY
					if th.TableFlush && th.TableNoFrame {
						if n == 0 {
							top = 0
						}
						if row.Next >= d.Block(i).Next {
							bottom = 0
						}
					}
					rowEl.Padding(top, 0, bottom, 0)
				}
				header := row.Header
				rowEl.Children(func() {
					k := 0
					for cell := r + 1; cell < d.Block(r).Next; cell = d.Block(cell).Next {
						if k >= cols {
							break
						}
						s := base
						role := ui.RoleCell
						if header {
							st.headerStyle(&s)
							role = ui.RoleColumnHeader
						}
						start, end := pads(k)
						box := ui.Column(c).Padding(padY, 0).PaddingStart(start).PaddingEnd(end).Role(role)
						ui.MarkBlock(box, header) // td; th is no block (alma patch)
						if th.TableFit {
							box.Grow(0).Basis(widths[k]).Shrink(widths[k]).MinWidth(mins[k]).PaddingY(0)
						} else if th.TableFill {
							// No Width: a set width is the cell's least
							// one too, which kept the row as wide as its
							// unwrapped text, past the table's frame; the
							// column's longest word is.
							box.Grow(widths[k]).Basis(widths[k]).Shrink(widths[k]).MinWidth(mins[k]).PaddingY(0)
						} else {
							box.Width(widths[k])
						}
						if k > 0 && !th.TableNoColumnLines {
							box.BorderWidth(0, 0, 0, 1).BorderColor(th.TableBorder)
						}
						align := ui.Start
						switch b.Align[k] {
						case parser.AlignCenter:
							align = ui.Center
						case parser.AlignRight:
							align = ui.End
						}
						box.Children(func() {
							el := st.paragraph(c, cell, s).TextAlign(align)
							if th.TableLineHeight > 0 {
								el.FontSize(s.size).LineHeight(th.TableLineHeight)
							}
						})
						k++
					}
				})
				n++
			}
			if st.o.Overlay != nil {
				st.o.Overlay(c, d, i, grid)
			}
		})
	})
}

// headerStyle sets s, a header cell's text, in the header's style.
func (st *viewState) headerStyle(s *spanStyle) {
	th := &st.th
	s.weight = th.StrongWeight
	if th.TableHeaderSize > 0 {
		s.size = th.em(th.TableHeaderSize)
	}
	if th.TableHeaderText.A > 0 {
		s.color = th.TableHeaderText
	}
}
