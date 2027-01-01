package mobilerelay

import (
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// A relay that wants an Alma account token answers 4401 alike for no token,
// a bad one and an expired one ("Relay token required"). relay.alma.now's
// tokens last 60 days, so the day one runs out the Mac just stops reaching
// the relay, with nothing saying why (Discord: mamba). The client knows
// which token it sent; it says so in the log and, for an expired one, in the
// error Settings shows.

const (
	relayCloseBadToken = 4401
	relayCloseBadKey   = 4003 // a self-hosted relay's shared key did not match
)

// relayTokenExpiry is the exp of a relay token (an HS256 JWT), when it has one.
func relayTokenExpiry(key string) (time.Time, bool) {
	parts := strings.Split(key, ".")
	if len(parts) != 3 {
		return time.Time{}, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return time.Time{}, false
	}
	v, err := jsonx.Parse(raw)
	if err != nil {
		return time.Time{}, false
	}
	o, ok := jsonx.AsObject(v)
	if !ok {
		return time.Time{}, false
	}
	exp, ok := o.Val("exp").(float64)
	if !ok || exp <= 0 {
		return time.Time{}, false
	}
	return time.Unix(int64(exp), 0), true
}

func formatTokenTime(t time.Time) string { return t.UTC().Format("2006-01-02 15:04 UTC") }

// describeRelayToken says which token a register frame carried, for the log;
// never the token itself.
func describeRelayToken(key string, now time.Time) string {
	if key == "" {
		return "no Alma account token"
	}
	exp, ok := relayTokenExpiry(key)
	switch {
	case !ok:
		return fmt.Sprintf("an Alma account token without an expiry (%d characters)", len(key))
	case !exp.After(now):
		return "an Alma account token that expired " + formatTokenTime(exp)
	default:
		return "an Alma account token valid until " + formatTokenTime(exp)
	}
}

// ExpiredTokenMessage is the error for a relay that refused a token which
// had run out.
func ExpiredTokenMessage(exp time.Time) string {
	return "Your Alma account sign-in for this relay expired on " + formatTokenTime(exp) +
		". Sign in again in Settings → Remote Access."
}

// tokenRejection is what to show for the relay's refusal of the token: the
// expiry when the token sent had run out, else what the relay said.
func tokenRejection(key, relaySaid string, now time.Time) string {
	if exp, ok := relayTokenExpiry(key); ok && key != "" && !exp.After(now) {
		return ExpiredTokenMessage(exp)
	}
	return relaySaid
}
