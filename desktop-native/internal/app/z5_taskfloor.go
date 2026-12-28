package app

// useLiveHeightFloor(scrollAreaRef, scrollContentRef, isOpen && (isStreaming
// || asyncRunning), { release: 'instant' }) on the Task card's scroll area
// (task-tool.tsx): while the subagent works, the scroll area never gets
// shorter than the tallest its content has been (capped at its own max
// height), so the card and the thread under it only grow while the
// subagent's activity rail swaps phases. A drop bigger than 40% of the
// viewport brings the floor to content + that slack. When the run ends the
// floor goes at once.

import "github.com/egoist/mygo/ui"

type z5TaskFloorBox struct {
	box   ui.Element
	live  bool
	cap   float32
	floor float32
}

var z5TaskFloors = map[*App]map[string]*z5TaskFloorBox{}

// z5TaskFloor is the scroll area whose height is held; cap is its max
// height.
func (a *App) z5TaskFloor(key string, live bool, maxH float32, box ui.Element) ui.Element {
	m := z5TaskFloors[a]
	if !live {
		if m != nil {
			delete(m, key)
		}
		return box
	}
	if m == nil {
		m = map[string]*z5TaskFloorBox{}
		z5TaskFloors[a] = m
	}
	f := m[key]
	if f == nil {
		f = &z5TaskFloorBox{}
		m[key] = f
	}
	f.box, f.live, f.cap = box, true, maxH
	if f.floor > 0 {
		box.MinHeight(f.floor)
	}
	return box
}

// z5TaskFloorContent is the content inside the scroll area: it moves the
// floor.
func (a *App) z5TaskFloorContent(c *ui.Context, key string, content ui.Element) ui.Element {
	f := z5TaskFloors[a][key]
	if f == nil || !f.live || f.box == (ui.Element{}) {
		return content
	}
	box := f.box
	f.box = ui.Element{}
	h := min(content.Bounds().H, f.cap)
	if h <= 0 {
		return content
	}
	if h > f.floor || a.w5FloorByHand(c) {
		f.floor = h
	} else if slack := w5FloorSlack * a.z5TaskVP(); f.floor-h > slack {
		f.floor = h + slack
	}
	box.MinHeight(f.floor)
	return content
}

func (a *App) z5TaskVP() float32 {
	if ts := a.states[a.current]; ts != nil {
		if _, _, v := ts.list.Metrics(); v > 0 {
			return float32(v)
		}
	}
	return float32(a.w5().winH)
}
