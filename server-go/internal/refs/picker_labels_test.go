package refs

import "testing"

// The @ picker's own words follow ?lang= (Discord: humorce).
func TestPickerLabelsFollowLang(t *testing.T) {
	if got := pickerLang("en-US"); got != "en" {
		t.Fatalf("pickerLang(en-US) = %q", got)
	}
	if got := pickerLang("fr"); got != "" {
		t.Fatalf("pickerLang(fr) = %q", got)
	}
	if got := defaultDateName("en", 2); got != "Next Monday" {
		t.Fatalf("en date name = %q", got)
	}
	if got := defaultDateName("", 0); got != "今天" {
		t.Fatalf("default date name = %q", got)
	}
	if w := crystalLabels["en"]; w.formal != "Formal" || w.dormant != "Dormant" || w.types["concept"] != "Concept" {
		t.Fatalf("en crystal words = %+v", w)
	}
	if w := crystalLabels[pickerLang("ko-KR")]; w.formal != "정식" || w.types["concept"] != "개념" {
		t.Fatalf("ko crystal words = %+v", w)
	}
	if w := crystalLabels[""]; w.formal != "正式" || w.types != nil {
		t.Fatalf("default crystal words = %+v", w)
	}
}
