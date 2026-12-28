package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
)

// A formula measured with the fonts there were is measured again once there
// are others, as those a page fetches, and only then.
func TestMathMeasuredAgainWithOtherFonts(t *testing.T) {
	const tex = `\hat Z_{73}=T_\theta(E_{[23,123)},Z_{50},Z_{100})`
	first, ok := mathLayout(tex, 14, false)
	if !ok {
		t.Fatal("the formula was not read")
	}
	if again, _ := mathLayout(tex, 14, false); again != first {
		t.Error("measured again with the same fonts")
	}
	if err := ui.RegisterFont(katexMainRegular, "Alma Math Test"); err != nil {
		t.Fatal(err)
	}
	now, _ := mathLayout(tex, 14, false)
	if now == first {
		t.Error("not measured again with other fonts")
	}
	if now.w != first.w || now.h != first.h {
		t.Errorf("%v by %v, was %v by %v", now.w, now.h, first.w, first.h)
	}
}
