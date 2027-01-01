package app

import (
	"testing"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A skill's name and what it does are two lines, one under the other: a
// line height given as a factor where g4Text takes points drew them on
// top of each other.
func TestSkillRowLinesDoNotOverlap(t *testing.T) {
	p := theme.Light()
	a, st := &App{}, &skState{}
	tt := ui.NewTester(func(c *ui.Context) {
		sGroup(c, p, "", func() {
			a.skRow(c, p, st, api.SKSkill{ID: "1", Name: "Weather", Description: "Says if it will rain", Enabled: true})
		})
	}, 800, 300)
	for range 4 {
		tt.Frame()
	}
	name, ok1 := tt.Find("Weather")
	desc, ok2 := tt.Find("Says if it will rain")
	if !ok1 || !ok2 {
		t.Fatal("the row is missing its name or description")
	}
	if name.H < textSm || desc.H < textXs || name.Y+name.H > desc.Y {
		t.Fatalf("name %+v and description %+v overlap", name, desc)
	}
}
