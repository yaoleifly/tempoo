package mobilerelay

// Each relay has its own key (Discord: ianjoyce_). `mobileRelay.registrationKey`
// is the key of the relay in use. When Remote Access moves to another relay,
// that key is put away in `mobileRelay.registrationKeys` under the address it
// belongs to, and the new relay gets the key it was given before, if any.
// Without this a self-hosted relay's key went to relay.alma.now, which
// refused it (4401), and typing one threw the Alma account's token away.
//
// Twin of electron/mobile-relay-keys.ts.

import (
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// relayKeyAddress is the address a key is put away under.
func relayKeyAddress(serverURL string) string {
	u := strings.TrimRight(serverURL, "/")
	if u == "" || u == legacyRelayURL {
		return defaultRelayURL // an account signed in before a relay was chosen
	}
	return u
}

// keysForMove is the key to use at `to` and the keys put away, coming from
// the stored settings `st` read as `c`. given is a key that came with the
// move (nil: none did). The answer's map is nil when nothing is put away.
func keysForMove(c config, st *jsonx.Object, to string, given *string) (string, *jsonx.Object) {
	away := jsonx.NewObject()
	if relay, _ := relaySection(st); relay != nil {
		if o, ok := jsonx.AsObject(relay.Val("registrationKeys")); ok && o != nil {
			for _, k := range o.Keys() {
				if s, ok := o.Val(k).(string); ok && s != "" {
					away.Set(k, s)
				}
			}
		}
	}
	from, next := relayKeyAddress(c.serverURL), relayKeyAddress(to)
	key := c.registrationKey
	if from != next {
		key, _ = away.Val(next).(string)
		if c.registrationKey != "" {
			if key == "" && next == defaultRelayURL && isAccountToken(c.registrationKey) {
				// Stored before keys were kept apart: the Alma account's
				// token went along to the self-hosted relay. It is ours.
				key = c.registrationKey
				away.Delete(from)
			} else {
				away.Set(from, c.registrationKey)
			}
		}
	}
	away.Delete(next)
	if given != nil {
		key = *given
	}
	if len(away.Keys()) == 0 {
		away = nil
	}
	return key, away
}

// isAccountToken: a token the Alma account sign-in made (it names an email).
func isAccountToken(key string) bool {
	email, _ := accountEmail(key)
	s, _ := email.(string)
	return s != ""
}
