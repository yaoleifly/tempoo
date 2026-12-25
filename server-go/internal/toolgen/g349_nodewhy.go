package toolgen

import (
	"errors"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/providers"
)

// G349: an ErrNode says why the call is Node's, as a fixed phrase the
// Node wake reason can carry (never a key, a URL or an error's text).
type nodeWhy struct{ why string }

func (e *nodeWhy) Error() string { return ErrNode.Error() + ": " + e.why }
func (e *nodeWhy) Unwrap() error { return ErrNode }

func nodeBecause(why string) error { return &nodeWhy{why: why} }

// NodeWhy is why an ErrNode error leaves the call to Node ("" when unsaid).
func NodeWhy(err error) string {
	var w *nodeWhy
	if errors.As(err, &w) {
		return w.why
	}
	var u *errUnportedFetch
	if errors.As(err, &u) {
		if why := providers.UnportedWhy(u.err); why != "" {
			return "unported request: " + why
		}
		return "unported request"
	}
	return ""
}

// keepNode is ErrNode with err's why, without the rest of err's text.
func keepNode(err error) error {
	if why := NodeWhy(err); why != "" {
		return nodeBecause(why)
	}
	return ErrNode
}

var typeWordRE = lazyre.New(`^[a-z0-9][a-z0-9-]{0,31}$`)

// typeWord is a provider type as a wake reason may name it: the
// lower-case word a type is, else "other".
func typeWord(typ string) string {
	if typeWordRE.MatchString(typ) {
		return typ
	}
	return "other"
}
