package app

import (
	"image/png"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// A shut project keeps the open chat visible right under its header, so
// when only that open chat is busy, the header must not show a second
// working spinner above it. When a shut project does show a working
// spinner (for a hidden busy chat), it must line up vertically with the
// thread rows' spinners (and pinned rows' spinners) to the pixel.
func TestSbProjectHeaderWorkingAlignment(t *testing.T) {
	s := func(v string) *string { return &v }
	slot1 := 1
	now := time.Now().UTC()
	at := func(m int) string { return now.Add(-time.Duration(m) * time.Minute).Format(time.RFC3339) }

	newApp := func() (*App, *ui.Tester) {
		a, _ := liveApp()
		a.settingsTree = map[string]any{
			"ui": map[string]any{
				"projectSidebarSections": map[string]any{
					sbUncat: true,
					"p1":    true,
					"p2":    false,
				},
			},
		}
		a.sidebarMode = "project"
		a.sb.projFilter = map[string]uint8{}
		a.sb.workspaces = []api.Workspace{
			{ID: "p1", Name: "diag-test", Path: "/src/diag-test", ShowInList: true},
			{ID: "p2", Name: "xinjiangchangji_VR_with_a_long_name", Path: "/src/long", ShowInList: true},
		}
		a.threads = []api.Thread{
			{ID: "u1", Title: "思考过程不折叠讨论", UpdatedAt: at(1)},
			{ID: "u2", Title: "Hidden uncat chat", UpdatedAt: at(2)},
			{ID: "c1", Title: "Diag hidden busy", WorkspaceID: s("p1"), UpdatedAt: at(3)},
			{ID: "c2", Title: "Expanded busy chat", WorkspaceID: s("p2"), UpdatedAt: at(4)},
			{ID: "pin1", Title: "Pinned busy chat", WorkspaceID: s("p2"), UpdatedAt: at(5), SidebarPinSlot: &slot1},
		}
		a.current = "u1"
		a.sidebarShown = true
		a.sbTouch()
		tt := ui.NewTester(a.View, 1100, 760)
		tt.SetScale(2)
		tt.SetDark(true)
		for range 5 {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
		a.sb.projCollapsed = map[string]bool{sbUncat: true, "p1": true}
		a.sb.proj.rev++
		return a, tt
	}

	frames := func(tt *ui.Tester, n int) {
		for range n {
			tt.Advance(16 * time.Millisecond)
			tt.Frame()
		}
	}

	saveShot := func(tt *ui.Tester, name string) {
		dir := os.Getenv("SBWORK_SHOTS")
		if dir == "" {
			return
		}
		_ = os.MkdirAll(dir, 0o755)
		if f, err := os.Create(filepath.Join(dir, name)); err == nil {
			_ = png.Encode(f, tt.Image())
			_ = f.Close()
		}
	}

	widest := func(tt *ui.Tester, label string) ui.Rect {
		var best ui.Rect
		for _, r := range tt.FindAll(label) {
			if r.X < 400 && r.W > best.W {
				best = r
			}
		}
		return best
	}

	// Case 1: shut Uncategorized with only its visible open chat working ->
	// hidden chats stay collapsed, and there is ONLY ONE Working spinner
	// (on the open chat row, NOT a duplicate on Uncategorized's header).
	a, tt := newApp()
	a.generating = map[string]bool{"u1": true}
	a.sbTouch()
	frames(tt, 25)

	if !a.sb.projCollapsed[sbUncat] || !a.sb.projCollapsed["p1"] {
		t.Fatalf("expected Uncategorized and p1 collapsed, got %+v", a.sb.projCollapsed)
	}
	if tt.HasText("Hidden uncat chat") || tt.HasText("Diag hidden busy") {
		t.Fatalf("collapsed chats should be hidden; texts: %q", tt.Texts())
	}
	rowRect := widest(tt, "思考过程不折叠讨论")
	hdrRect := widest(tt, "Chats")
	if rowRect.W == 0 || hdrRect.W == 0 {
		t.Fatalf("missing open row %+v or header %+v", rowRect, hdrRect)
	}
	spinners := tt.FindAll("Working")
	if len(spinners) != 1 {
		t.Fatalf("want 1 Working spinner when only open chat is busy under shut project, got %d: %+v", len(spinners), spinners)
	}
	sp := spinners[0]
	if sp.Y < rowRect.Y-2 || sp.Y > rowRect.Y+rowRect.H+2 {
		t.Fatalf("spinner %+v is not on the open chat row %+v (header %+v)", sp, rowRect, hdrRect)
	}
	saveShot(tt, "single.png")

	// Same when the open chat is compacting rather than generating.
	a.generating = map[string]bool{}
	a.cvSetCompacting("u1", true)
	a.sbTouch()
	frames(tt, 10)
	spinners = tt.FindAll("Working")
	if len(spinners) != 1 {
		t.Fatalf("want 1 Working spinner while only open chat is compacting, got %d: %+v", len(spinners), spinners)
	}
	a.cvSetCompacting("u1", false)

	// Case 2: open chat u1 busy AND hidden chat u2 busy AND hidden chat c1
	// in shut p1 busy AND expanded chat c2 busy AND pinned chat pin1 busy ->
	// every right-edge Working spinner aligns on the exact same vertical column.
	a.generating = map[string]bool{"u1": true, "u2": true, "c1": true, "c2": true, "pin1": true}
	a.sbTouch()
	frames(tt, 25)

	spinners = tt.FindAll("Working")
	// Filter to right-edge spinners (sbStatusSection puts its spinner on the left).
	var rightEdge []ui.Rect
	for _, r := range spinners {
		if r.X > 150 {
			rightEdge = append(rightEdge, r)
		}
	}
	// Expect 6 right-edge spinners:
	// 1. Pinned pin1 row
	// 2. Shut diag-test header (hidden c1)
	// 3. Expanded p2 -> c2 row
	// 4. Expanded p2 -> pin1 row
	// 5. Shut Uncategorized header (hidden u2)
	// 6. Open u1 row under shut Uncategorized
	if len(rightEdge) != 6 {
		t.Fatalf("want 6 right-edge Working spinners (pinned, 2 shut headers, 3 rows), got %d: %+v (all: %+v)", len(rightEdge), rightEdge, spinners)
	}
	// Confirm both shut project headers actually carry a right-edge spinner.
	hasOnRow := func(row ui.Rect) bool {
		for _, r := range rightEdge {
			if r.Y >= row.Y-2 && r.Y+r.H <= row.Y+row.H+2 {
				return true
			}
		}
		return false
	}
	diagHdr := widest(tt, "diag-test")
	uncatHdr := widest(tt, "Chats")
	openRow := widest(tt, "思考过程不折叠讨论")
	if !hasOnRow(diagHdr) || !hasOnRow(uncatHdr) || !hasOnRow(openRow) {
		t.Fatalf("missing spinner on diagHdr=%+v uncatHdr=%+v openRow=%+v; rightEdge=%+v", diagHdr, uncatHdr, openRow, rightEdge)
	}
	ref := rightEdge[0]
	for i, r := range rightEdge[1:] {
		if math.Abs(float64(r.X-ref.X)) > 0.25 || math.Abs(float64((r.X+r.W)-(ref.X+ref.W))) > 0.25 {
			t.Errorf("spinner[%d] %+v does not vertically align with spinner[0] %+v", i+1, r, ref)
		}
	}
	saveShot(tt, "aligned.png")

	// Case 3: hovering the shut header fades in its Project card & New chat
	// buttons at the right edge, and unhovering restores the spinner.
	tt.Move(diagHdr.X+10, diagHdr.Y+diagHdr.H/2)
	frames(tt, 25)
	newLbl := i18n.T("chat.newChatDragHint", "New chat (drag onto a chat to split)")
	newBtn, ok := tt.Find(newLbl)
	if !ok {
		t.Fatalf("hovering shut project header %+v did not reveal New chat button %q; texts: %q", diagHdr, newLbl, tt.Texts())
	}
	cardBtn, ok := tt.Find(i18n.T("projectCard.open", "Project card"))
	if !ok {
		t.Fatalf("hovering shut project header did not reveal Project card button")
	}
	// The + (12px in a 20px button) ends where the spinners do (R - 8); the
	// button's wash reaches 4 past it, as every header's does.
	if plus := newBtn.X + newBtn.W - (newBtn.W-12)/2; math.Abs(float64(plus-(ref.X+ref.W))) > 0.25 {
		t.Errorf("New chat's + ends at %.2f, the spinners at %.2f", plus, ref.X+ref.W)
	}
	if cardBtn.X+cardBtn.W > newBtn.X {
		t.Errorf("Project card %+v overlaps New chat %+v", cardBtn, newBtn)
	}
	saveShot(tt, "hover.png")

	tt.Move(700, 400)
	frames(tt, 25)
	var afterUnhover []ui.Rect
	for _, r := range tt.FindAll("Working") {
		if r.X > 150 {
			afterUnhover = append(afterUnhover, r)
		}
	}
	if len(afterUnhover) != 6 {
		t.Fatalf("after unhover want 6 right-edge spinners, got %d: %+v", len(afterUnhover), afterUnhover)
	}

	// Case 4: hovering a narrow sidebar's long project name keeps the hover
	// buttons inside the header row without overflowing past its right edge.
	a.sb.width, a.sb.widthSaved = 200, 200
	a.sbTouch()
	frames(tt, 15)
	longHdr := widest(tt, "xinjiangchangji_VR_with_a_long_name")
	if longHdr.W == 0 {
		t.Fatalf("long project header not found")
	}
	tt.Move(longHdr.X+12, longHdr.Y+longHdr.H/2)
	frames(tt, 25)
	newBtn, ok = tt.Find(newLbl)
	if !ok {
		t.Fatalf("narrow long header did not reveal New chat button")
	}
	if newBtn.X+newBtn.W > longHdr.X+longHdr.W {
		t.Errorf("New chat button %+v overflows narrow header %+v", newBtn, longHdr)
	}
	saveShot(tt, "narrow-hover.png")
}
