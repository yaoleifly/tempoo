package app

import (
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/theme"

	"github.com/egoist/mygo/ui"
)

// Board settings can give each card a git worktree of its own (X:
// @ipsikent), and save sends the choice. Shots go to $HDS_SHOTS.
func TestBdWorktreesSwitch(t *testing.T) {
	for _, lang := range []string{"en", "zh"} {
		t.Run(lang, func(t *testing.T) {
			fxWithLang(t, lang)
			a := New()
			t.Cleanup(a.Close)
			a.post = func(func()) {} // no models to ask for here
			st := a.bdSt()
			st.boards = []bdBoard{{ID: "b1", Name: "Alma", Cwd: "/u/code/alma", Parallel: 5}}
			st.boardID = "b1"
			a.bdOpenSettings()
			if bdBoardBody(&st.form, "Alma", false, false)["worktrees"] != false {
				t.Fatal("on before anybody chose it")
			}
			p := theme.For(lang == "zh")
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Box(c).FillWidth().FillHeight().Background(p.Background).Children(func() { a.bdBoardDialog(c, p) })
			}, 900, 900)
			frames := func() {
				for range 40 {
					tt.Frame()
					tt.Advance(16 * time.Millisecond)
				}
			}
			frames()
			if err := tt.Click(map[string]string{"en": "Advanced", "zh": "高级"}[lang]); err != nil {
				t.Fatal(err)
			}
			frames()
			label := map[string]string{"en": "A Git worktree for each card", "zh": "每张卡片用独立的 Git 工作树"}[lang]
			r, ok := tt.Find(label)
			if !ok {
				t.Fatalf("no %q in %q", label, tt.Texts())
			}
			bdShot(t, tt, "board-worktrees-off-"+lang)
			x := float32(0)
			for i := r.X + r.W; i < 900 && !st.form.worktrees; i += 8 {
				tt.ClickAt(i, r.Y+r.H/2)
				tt.Frame()
				x = i
			}
			if !st.form.worktrees || bdBoardBody(&st.form, "Alma", false, false)["worktrees"] != true {
				t.Fatalf("the switch does nothing (last click at %v)", x)
			}
			frames()
			bdShot(t, tt, "board-worktrees-on-"+lang)
			st.boards[0].Worktrees = true
			a.bdOpenSettings()
			if !st.form.worktrees {
				t.Fatal("a board that has it on opens with it off")
			}
		})
	}
}
