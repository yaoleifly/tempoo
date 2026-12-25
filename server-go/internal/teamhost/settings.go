package teamhost

// G22: readTeamHostSettings (electron/server.ts) from the stored settings,
// for the idle team status.

import (
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/htmlmd"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/mobilerelay"
)

// DefaultPort is DEFAULT_TEAM_PORT (team/api.ts).
const DefaultPort = 23111

var relayCodeRe = lazyre.New(`^[A-Za-z0-9_-]{16,128}$`)

// HostSettings is readTeamHostSettings() over the stored settings st (nil:
// no row): {enabled, port, name, teamName, email, avatar, relay,
// relayCode}. ok=false for a value this port would read differently.
func HostSettings(st *jsonx.Object) (*jsonx.Object, bool) {
	o, why := HostSettingsWhy(st)
	return o, why == ""
}

// HostSettingsWhy is HostSettings with the step it could not take, a fixed
// phrase (G432: "host settings" said nothing more).
func HostSettingsWhy(st *jsonx.Object) (*jsonx.Object, string) {
	host := jsonx.NewObject()
	if tm, ok := jsonx.AsObject(field(st, "team")); ok {
		if h, ok := jsonx.AsObject(tm.Val("host")); ok {
			host = h
		}
	}
	// Number(host.port): integers in (0, 65536), else the default.
	port := float64(DefaultPort)
	switch v := host.Val("port").(type) {
	case nil:
	case float64:
		if v == float64(int64(v)) && v > 0 && v < 65536 {
			port = v
		}
	case bool:
		if v {
			port = 1
		}
	default:
		return nil, "port" // Number() of a string or an object
	}
	name := ""
	if n, ok := host.Val("name").(string); ok && jsonx.TrimJS(n) != "" {
		name = jsonx.TrimJS(n)
		if strings.ContainsRune(name, utf8.RuneError) {
			return nil, "name"
		}
	} else {
		u, err := osUserName()
		if err != nil {
			return nil, "user name"
		}
		name = u
	}
	teamName := ""
	if v, ok := host.Val("teamName").(string); ok {
		t, ok := htmlmd.UTF16Prefix(jsonx.TrimJS(v), 64)
		if !ok || strings.ContainsRune(t, utf8.RuneError) {
			return nil, "team name"
		}
		teamName = t
	}
	email := ""
	if e, ok := host.Val("email").(string); ok {
		email = jsonx.TrimJS(e)
	}
	source := email
	if source == "" {
		e, ok := mobilerelay.StoredAccountEmail(st)
		if !ok {
			return nil, "relay account"
		}
		source = e
	}
	avatar, ok := gravatarHash(source)
	if !ok {
		return nil, "email not ASCII"
	}
	relayCode := ""
	if v, ok := host.Val("relayCode").(string); ok && relayCodeRe.MatchString(v) {
		relayCode = v
	}
	o := jsonx.NewObject()
	o.Set("enabled", host.Val("enabled") == true)
	o.Set("port", port)
	o.Set("name", name)
	o.Set("teamName", teamName)
	o.Set("email", email)
	o.Set("avatar", avatar)
	o.Set("relay", host.Val("relay") != false)
	o.Set("relayCode", relayCode)
	return o, ""
}

func field(o *jsonx.Object, k string) any {
	if o == nil {
		return nil
	}
	return o.Val(k)
}
