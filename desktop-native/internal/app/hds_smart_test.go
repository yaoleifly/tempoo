package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/herdr"
)

func TestHdsSmartBuckets(t *testing.T) {
	u1 := hdsUnit{Lead: herdr.Conversation{Tab: herdr.Tab{ID: "t1"}}}
	u2 := hdsUnit{Lead: herdr.Conversation{Tab: herdr.Tab{ID: "t2"}}}
	u3 := hdsUnit{Lead: herdr.Conversation{Tab: herdr.Tab{ID: "t3"}}}

	sc := &herdr.SmartCategoriesState{
		Categories: []herdr.SmartCategory{
			{ID: "c2", Name: "Releases", Icon: "rocket", Order: 1},
			{ID: "c1", Name: "Bug Fixes", Icon: "bug", Order: 0},
		},
		Assignments: map[string]herdr.SmartAssignment{
			"t1": {CategoryID: "c1"},
			"t2": {CategoryID: "c2"},
		},
	}

	cats, byCat, uncat := hdsSmartBuckets(sc, []hdsUnit{u1, u2, u3})
	if len(cats) != 2 || cats[0].ID != "c1" || cats[1].ID != "c2" {
		t.Fatalf("unexpected category order: %+v", cats)
	}
	if len(byCat["c1"]) != 1 || byCat["c1"][0].Lead.Tab.ID != "t1" {
		t.Fatalf("unexpected c1 members: %+v", byCat["c1"])
	}
	if len(byCat["c2"]) != 1 || byCat["c2"][0].Lead.Tab.ID != "t2" {
		t.Fatalf("unexpected c2 members: %+v", byCat["c2"])
	}
	if len(uncat) != 1 || uncat[0].Lead.Tab.ID != "t3" {
		t.Fatalf("unexpected uncat: %+v", uncat)
	}
}
