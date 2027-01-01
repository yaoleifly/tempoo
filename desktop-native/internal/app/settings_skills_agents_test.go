package app

import (
	"bytes"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// An opened built-in skill has a "Coding agents" check after its path; a
// personal skill's and the four General already gives the agents have
// none (Discord: royce).
func TestSkillCardCodingAgentsCheck(t *testing.T) {
	a := New()
	defer a.cancel()
	p := theme.Light()
	for _, tc := range []struct {
		sk   api.SKSkill
		want bool
	}{
		{api.SKSkill{ID: "b", Name: "web-search", Source: "bundled", Path: "/app/skills/web-search", Enabled: true, Agents: true}, true},
		{api.SKSkill{ID: "l", Name: "lead", Source: "bundled", Path: "/app/skills/lead", Enabled: true}, false},
		{api.SKSkill{ID: "p", Name: "mine", Source: "personal", Path: "/home/.config/alma/skills/mine", Enabled: true}, false},
	} {
		st := &skState{expanded: tc.sk.ID}
		tt := ui.NewTester(func(c *ui.Context) {
			ui.Column(c).Width(560).Height(200).Background(p.Background).Children(func() {
				a.skRow(c, p, st, tc.sk)
			})
		}, 560, 200)
		tt.SetScale(2)
		tt.Frame()
		if dir := os.Getenv("ALMA_SHOTS"); dir != "" {
			var b bytes.Buffer
			_ = png.Encode(&b, tt.Image())
			_ = os.WriteFile(filepath.Join(dir, "sk-agents-"+tc.sk.ID+".png"), b.Bytes(), 0o644)
		}
		r, ok := tt.Find("Coding agents")
		if ok != tc.want {
			t.Fatalf("%s: check shown %v, want %v (%q)", tc.sk.Name, ok, tc.want, tt.Texts())
		}
		if ok {
			if pr, _ := tt.Find("/app/skills/web-search"); r.X < pr.X+pr.W {
				t.Errorf("the check %+v overlaps the path chip %+v", r, pr)
			}
		}
	}
}
