package turns

import "testing"

func TestWithMonkDefaultHeaders(t *testing.T) {
	got := withMonkDefaultHeaders(nil, "https://monk.party/v1")
	m := map[string]any{}
	for _, e := range got {
		m[e.name] = e.value
	}
	if m["X-Monk-Web-Search"] != "off" || m["X-Monk-Agent"] != "tempoo" {
		t.Fatalf("unexpected defaults: %#v", m)
	}

	// User overrides (case-insensitive) must win.
	override := []headerEntry{{name: "x-monk-web-search", value: "on"}, {name: "X-Monk-Agent", value: "custom"}}
	got2 := withMonkDefaultHeaders(override, "https://api.monk.party/v1")
	if len(got2) != 2 || got2[0].value != "on" || got2[1].value != "custom" {
		t.Fatalf("overrides were not preserved: %#v", got2)
	}

	// Non-monk hosts must stay untouched.
	got3 := withMonkDefaultHeaders(nil, "https://api.openai.com/v1")
	if len(got3) != 0 {
		t.Fatalf("non-monk host modified: %#v", got3)
	}
}
