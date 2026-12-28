package lead

import (
	"reflect"
	"testing"
)

// HerdrPairs names the herdr threads on a lead's list, each with the lead's
// pane: not an archived one, nor one on another computer, nor an Alma chat.
func TestHerdrPairs(t *testing.T) {
	s := &Service{
		order: []string{"herdr:w1:p1", "alma:lead1"},
		leads: map[string]*leadRec{
			"herdr:w1:p1": {Ref: "herdr:w1:p1", Children: []*childRec{
				{Ref: "herdr:w1:p2"},
				{Ref: "herdr:w1:p3", Archived: true},
				{Ref: "alma:t1"},
				{Ref: "herdr:w1:p1"},
			}},
			"alma:lead1": {Ref: "alma:lead1", Children: []*childRec{{Ref: "herdr:w1:p4"}}},
		},
	}
	got := map[string]string{"x": "y"}
	s.HerdrPairs(got)
	if want := map[string]string{"x": "y", "w1:p2": "w1:p1"}; !reflect.DeepEqual(got, want) {
		t.Fatal(got)
	}
}
