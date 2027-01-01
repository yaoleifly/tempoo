package app

// w5's state: renderers (markdown images, code blocks, mermaid morph,
// reasoning-with-images, the activity rail's hold and orb, the live height
// floor) and the timeline, end resources and selection toolbar.

// w5State is one window's w5 state.
type w5State struct {
	// winH is the window's height at the last frame (60vh images).
	winH float32
	// mdW is the fallback prose width; mdWByThread tracks each pane/thread's
	// prose width independently so split view and side chat never ping-pong
	// prose.Revision++ every frame.
	mdW         float32
	mdWByThread map[string]float32

	code   w5CodeState
	mer    w5MerState
	tl     w5TlState
	act    w5ActState
	floor  w5FloorState
	res    w5ResState
	reason w5ReasonState
	sel    w5SelState
}

var w5States = map[*App]*w5State{}

func (a *App) w5() *w5State {
	s := w5States[a]
	if s == nil {
		s = &w5State{mdW: 640}
		w5States[a] = s
	}
	return s
}
