package app

import (
	"errors"
	"sync"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// A message sent while the connection to the server is down waits for the
// next one (api.Socket.SendWait) instead of coming back with an error
// (Discord: 毛丁). Its bubble is in the chat meanwhile, with Stop in the
// composer: Stop then takes the message back, as there is no turn to stop.

// heldSends are the messages on their way out, by thread.
type heldSends struct {
	mu sync.Mutex
	m  map[string]map[chan struct{}]bool
}

// hold notes a message of thread key. back is closed when it is taken back;
// done says it went out, or did not.
func (h *heldSends) hold(key string) (back <-chan struct{}, done func()) {
	ch := make(chan struct{})
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.m == nil {
		h.m = map[string]map[chan struct{}]bool{}
	}
	if h.m[key] == nil {
		h.m[key] = map[chan struct{}]bool{}
	}
	h.m[key][ch] = true
	return ch, func() {
		h.mu.Lock()
		defer h.mu.Unlock()
		delete(h.m[key], ch)
		if len(h.m[key]) == 0 {
			delete(h.m, key)
		}
	}
}

// takeBack takes back every message of thread key that still waits.
func (h *heldSends) takeBack(key string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for ch := range h.m[key] {
		close(ch)
	}
	delete(h.m, key)
}

// sendFailedToast says that a message did not go out, and why; nothing for
// one the user took back.
func (a *App) sendFailedToast(err error) *toastItem {
	if errors.Is(err, api.ErrTakenBack) {
		return nil
	}
	return a.pushToast(toastError, i18n.T("chat.sendFailed", "Couldn't send message"), sendWhy(err))
}

// sendWhy is a failed send's reason in the user's words.
func sendWhy(err error) string {
	if errors.Is(err, api.ErrNotConnected) {
		return i18n.T("chat.notConnectedYet", "Not connected to the Alma server yet")
	}
	return err.Error()
}
