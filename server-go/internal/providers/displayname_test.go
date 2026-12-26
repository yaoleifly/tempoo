package providers

import "testing"

// The names Magpie wrote into Alma for three routing groups with no name
// of their own, beside a model's ordinary label (X: @Orz_C).
func TestModelDisplayNameNamesNamelessGroupsByID(t *testing.T) {
	cases := []struct {
		name any
		id   string
		want string
	}{
		{" · routing group", "group/fast", "fast · routing group"},
		{"· routing group", "group/cheap", "cheap · routing group"},
		{" · routing group", "auto/deepseek-flash", "deepseek-flash · routing group"},
		{"DeepSeek V4 Pro · OpenCode Go", "opencode-go/deepseek-v4-pro", "DeepSeek V4 Pro · OpenCode Go"},
		{"Fast · routing group", "group/fast", "Fast · routing group"},
		{"GPT-6 Sol", "gpt-6-sol", "GPT-6 Sol"},
		{"", "group/fast", "group/fast"},
		{"   ", "m", "m"},
		{nil, "m", "m"},
		{float64(3), "m", "m"},
		{" · ", "group/fast", "group/fast"},
		{" · OpenCode Go", "opencode-go/x", "opencode-go/x · OpenCode Go"},
	}
	for _, c := range cases {
		if got := modelDisplayName(c.name, c.id); got != c.want {
			t.Errorf("modelDisplayName(%q, %q) = %q, want %q", c.name, c.id, got, c.want)
		}
	}
}

// Discord (jjb): every row of a Fireworks provider read
// "accounts/fireworks/routers/deep…", so its models could not be told apart.
func TestModelDisplayNameDropsAResourcePath(t *testing.T) {
	for _, c := range []struct{ name, id, want string }{
		{"", "accounts/fireworks/models/deepseek-v4p1-flash-1017", "deepseek-v4p1-flash-1017"},
		{"", "accounts/fireworks/routers/deepseek-v4p1-flash-1017", "deepseek-v4p1-flash-1017 · router"},
		{"accounts/fireworks/models/kimi-k3", "accounts/fireworks/models/kimi-k3", "kimi-k3"},
		{"accounts/fireworks/models/kimi-k3 · Fireworks", "fireworks/kimi-k3", "kimi-k3 · Fireworks"},
		{" · Fireworks", "accounts/fireworks/models/kimi-k3", "kimi-k3 · Fireworks"},
		{"Kimi K3", "accounts/fireworks/models/kimi-k3", "Kimi K3"},
		{"", "accounts/me/models/my-tune", "me/my-tune"},
		{"", "accounts/me/models/a/b", "me/a/b"},
		{"", "accounts/fireworks", "accounts/fireworks"},
		{"", "accounts/fireworks/models/", "accounts/fireworks/models/"},
		{"", "accounts/fireworks/users/x", "accounts/fireworks/users/x"},
		{"", "deepseek/deepseek-v4", "deepseek/deepseek-v4"},
	} {
		if got := modelDisplayName(c.name, c.id); got != c.want {
			t.Errorf("modelDisplayName(%q, %q) = %q, want %q", c.name, c.id, got, c.want)
		}
	}
}
