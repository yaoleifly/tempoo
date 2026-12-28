package app

import "github.com/yetone/alma/desktop-native/internal/api"

// msgPass is what every part of a reply asks about the whole reply while
// it is drawn: read once for the reply, not once a part. A reply of a few
// hundred steps asked each of them in turn to read all the others, which
// made a frame's work grow with the square of its length (postmortem 690).
type msgPass struct {
	m      *api.Message  // the reply being drawn; nil between replies
	shells bool          // msgNoteShells has read it
	art    [2]msgPassArt // x1ArtRead's answer, [1] for the part being written
}

type msgPassArt struct {
	read, streaming bool
	e               *x1ArtCache
}

// msgPassFor starts drawing m; call what it returns when done. A reply
// drawn inside another (a sub-agent's) keeps its own.
func (a *App) msgPassFor(m *api.Message) func() {
	was := a.msgPass
	a.msgPass = msgPass{m: m}
	return func() { a.msgPass = was }
}
