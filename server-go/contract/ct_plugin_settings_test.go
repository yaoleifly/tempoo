//go:build contract

package contract

import (
	"encoding/json"
	"testing"
)

const ctSettingsPlugin = `export async function activate(context) {
  const heard = [];
  const watch = context.settings.onDidChange(e => { heard.push([e.key, e.oldValue ?? null, e.newValue, context.settings.get(e.key)]); });
  const d = context.commands.register('heard', async () => heard);
  return { dispose() { d.dispose(); watch.dispose(); } };
}
`

// A plugin that is running hears which of its settings the user changed.
func TestCtPluginSettingsReachThePlugin(t *testing.T) {
	c := newClient(t)
	id := ctPluginID("ct-set")
	ctInstallPlugin(t, c, id, nil, ctSettingsPlugin)
	path := "/api/plugins/" + esc(id) + "/settings"
	c.put(path, map[string]any{"url": "a", "group": 1}).Want(200)
	c.put(path, map[string]any{"url": "b", "group": 1}).Want(200)
	got, _ := json.Marshal(c.post("/api/plugins/execute-command", map[string]any{"commandId": id + ".heard", "args": []any{}}).Want(200).Obj()["result"])
	var heard [][]any
	if err := json.Unmarshal(got, &heard); err != nil {
		t.Fatalf("%s: %v", got, err)
	}
	seen := map[string]bool{}
	for _, h := range heard {
		b, _ := json.Marshal(h)
		seen[string(b)] = true
	}
	for _, want := range []string{`["url",null,"a","a"]`, `["group",null,1,1]`, `["url","a","b","b"]`} {
		if !seen[want] {
			t.Errorf("%s not heard: %s", want, got)
		}
	}
	if len(heard) != 3 {
		t.Errorf("heard %s", got)
	}
}
