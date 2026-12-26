package api

import "strings"

// ModelDisplayName is the name a picker shows for a model of GET
// /api/models: name as the server lists it, or the model id in place of a
// blank one or of a name that is only the " · <source>" half. A Magpie
// routing group with no name of its own reached Alma as " · routing
// group", three groups as three identical rows (X: @Orz_C). A group shows
// its own id ("fast" of group/fast) before "· routing group". Mirrors
// electron/model-display-name.ts, which the server applies too; this
// covers a server from before it.
func ModelDisplayName(name, id string) string {
	n := strings.TrimSpace(name)
	if n == "" {
		return ShortModelName(id)
	}
	rest, ok := strings.CutPrefix(n, "·")
	if !ok {
		return ShortModelName(n)
	}
	source := strings.TrimSpace(rest)
	if source == "" {
		return ShortModelName(id)
	}
	base := ShortModelName(id)
	if slash := strings.LastIndex(id, "/"); strings.EqualFold(source, "routing group") && slash >= 0 && slash < len(id)-1 {
		base = id[slash+1:]
	}
	return base + " · " + source
}

// ShortModelName takes the resource path off a name: Fireworks lists its models
// as "accounts/fireworks/models/<name>" and its routers as
// "accounts/fireworks/routers/<name>", thirty characters that say nothing,
// so a narrow row was cut before the part that tells two models apart
// (Discord: jjb). A router says that it is one, as a model may have the same
// name; another account's model keeps the account ("me/my-tune"). Any other
// name is returned as it is.
func ShortModelName(name string) string {
	rest, ok := strings.CutPrefix(name, "accounts/")
	if !ok {
		return name
	}
	account, rest, _ := strings.Cut(rest, "/")
	kind, model, _ := strings.Cut(rest, "/")
	if account == "" || model == "" || kind != "models" && kind != "routers" {
		return name
	}
	if account != "fireworks" {
		model = account + "/" + model
	}
	if kind == "routers" {
		model += " · router"
	}
	return model
}
