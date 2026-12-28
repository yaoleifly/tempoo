package herdrtranscript

import (
	"strings"
	"testing"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// The settings of an OpenCode chat: its last switch counts over the replies
// before it, a level left out is none, and whose model it is is said.
func TestOpencodeSettings(t *testing.T) {
	switched := func(model, provider, effort string) string {
		return `{"type":"system","subtype":"model_switched","uuid":"u","cwd":"/w","model":"` + model + `","provider":"` + provider + `","effort":"` + effort + `"}`
	}
	reply := func(model, extra string) string {
		return `{"type":"assistant","uuid":"u","cwd":"/w","message":{"role":"assistant","model":"` + model + `","content":[{"type":"text","text":"hi"}]}` + extra + `}`
	}
	for _, c := range []struct{ name, lines, want string }{
		{"started on a model", switched("a", "p", "high-Fast"), `"model":"a","effort":"high-fast"|"modelProvider":"p"`},
		{"switched after a reply", switched("a", "p", "low") + "\n" + reply("a", `,"provider":"p","effort":"low"`) + "\n" + switched("b", "q", ""), `"model":"b","effort":null|"modelProvider":"q"`},
		{"replied after a switch", switched("b", "q", "") + "\n" + reply("b", `,"provider":"q","effort":"high"`), `"model":"b","effort":"high"|"modelProvider":"q"`},
		{"an old copy", reply("a", ""), `"model":"a","effort":null`},
	} {
		read, err := ReadAgentSettings([]byte(c.lines + "\n"))
		if err != nil {
			t.Fatal(err)
		}
		got := jsonx.MarshalString(read.JS(nil))
		for _, want := range strings.Split(c.want, "|") {
			if !strings.Contains(got, want) {
				t.Errorf("%s: %s lacks %s", c.name, got, want)
			}
		}
		if !strings.Contains(c.want, "modelProvider") && strings.Contains(got, "modelProvider") {
			t.Errorf("%s: %s", c.name, got)
		}
	}
}
