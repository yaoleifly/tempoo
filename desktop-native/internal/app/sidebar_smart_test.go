package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func TestSbSmartBuildGroupsAndUncategorized(t *testing.T) {
	a := &App{
		sidebarMode: "smart",
		threads: []api.Thread{
			{ID: "t1", Title: "Fix WS bug"},
			{ID: "t2", Title: "Build iOS view"},
			{ID: "t3", Title: "Unassigned chat"},
		},
	}
	a.sbInit()
	a.sb.smart.state = api.SmartCategoriesState{
		Version: 1,
		Categories: []api.SmartCategory{
			{ID: "cat_ui", Name: "UI Polish", Icon: "palette", Order: 1},
			{ID: "cat_bug", Name: "Bug Fixes", Icon: "bug", Order: 0},
		},
		Assignments: map[string]api.SmartAssignment{
			"t1": {CategoryID: "cat_bug"},
			"t2": {CategoryID: "cat_ui"},
		},
	}
	a.sb.smart.rev++

	a.sbSmartBuild()

	// Expect: header(cat_bug), row(t1), header(cat_ui), row(t2), header(__uncategorized__), row(t3)
	if len(a.sb.smart.items) != 6 {
		t.Fatalf("want 6 items, got %d: %+v", len(a.sb.smart.items), a.sb.smart.items)
	}
	if a.sb.smart.items[0].kind != sbSMHeader || a.sb.smart.items[0].cat.ID != "cat_bug" {
		t.Fatalf("item[0] want cat_bug header, got %+v", a.sb.smart.items[0])
	}
	if a.sb.smart.items[1].kind != sbSMRow || a.threads[a.sb.smart.items[1].ti].ID != "t1" {
		t.Fatalf("item[1] want t1 row, got %+v", a.sb.smart.items[1])
	}
	if a.sb.smart.items[2].kind != sbSMHeader || a.sb.smart.items[2].cat.ID != "cat_ui" {
		t.Fatalf("item[2] want cat_ui header, got %+v", a.sb.smart.items[2])
	}
	if a.sb.smart.items[4].kind != sbSMHeader || !a.sb.smart.items[4].uncat {
		t.Fatalf("item[4] want uncategorized header, got %+v", a.sb.smart.items[4])
	}
	if a.sb.smart.items[5].kind != sbSMRow || a.threads[a.sb.smart.items[5].ti].ID != "t3" {
		t.Fatalf("item[5] want t3 row, got %+v", a.sb.smart.items[5])
	}

	// Collapsing cat_bug hides t1 while keeping header.
	a.sb.smart.collapsed = map[string]bool{"cat_bug": true}
	a.sb.smart.rev++
	a.sbSmartBuild()
	if len(a.sb.smart.items) != 5 {
		t.Fatalf("after collapse want 5 items, got %d", len(a.sb.smart.items))
	}
}
