package turnprompt

import (
	"os"
	"regexp"
	"strings"
	"testing"
)

// moodTexts is mood/texts.go's constants (their generated source: the
// package keeps them to itself).
func moodTexts(t *testing.T) map[string]string {
	t.Helper()
	b, err := os.ReadFile("../mood/texts.go")
	if err != nil {
		t.Fatal(err)
	}
	src := strings.ReplaceAll(strings.ReplaceAll(string(b), "\r\n", "\n"), "` + \"`\" + `", "\x00")
	out := map[string]string{}
	for _, m := range regexp.MustCompile("(?s)const (\\w+) = `([^`]*)`").FindAllStringSubmatch(src, -1) {
		out[m[1]] = strings.ReplaceAll(m[2], "\x00", "`")
	}
	return out
}

// Every text the mood package can send leaves only its state in the
// message, and loses nothing: a reworded one must not go back to being
// repeated with every message (#745).
func TestSplitMoodTakesEveryText(t *testing.T) {
	texts := moodTexts(t)
	how := texts["emotionHowTo"]
	if how == "" {
		t.Fatal("no emotionHowTo in mood/texts.go")
	}
	const now = "\n\nEMOTION SYSTEM — x\nCurrent state:\n- BLENDED: calm"
	levels := 0
	for name, text := range texts {
		if !strings.HasPrefix(name, "fatigue") {
			continue
		}
		levels++
		text = strings.Replace(text, "${fatigue}", "63.5", 1)
		state, once := splitMood(now+how, text, "")
		if len(once) != 2 || !strings.HasPrefix(once[0], "<emotion_rules>\nHOW TO USE") || !strings.HasPrefix(once[1], "<fatigue_rules>\n") {
			t.Fatalf("%s: %q", name, once)
		}
		fatigue, ok := strings.CutPrefix(state, now)
		if !ok || !strings.Contains(fatigue, "63.5/100)") || len(fatigue) > 160 {
			t.Errorf("%s: state %q", name, state)
		}
		inner := func(s string) string { return s[strings.Index(s, "\n")+1 : strings.LastIndex(s, "\n")] }
		if inner(once[0]) != strings.TrimSpace(how) || fatigue+text[len(fatigue):] != text || inner(once[1]) != strings.TrimSpace(text[len(fatigue):]) {
			t.Errorf("%s: text lost: %q", name, once)
		}
	}
	if levels != 4 {
		t.Errorf("%d fatigue texts, want 4", levels)
	}
}

func TestSplitMoodOddTexts(t *testing.T) {
	for _, tc := range []struct{ name, emotion, fatigue, selfie, state, once string }{
		{"nothing", "", "", "", "", ""},
		{"no rules to take out", "\n\nMOOD", "\n\nFATIGUE", "", "\n\nMOOD\n\nFATIGUE", ""},
		{"a mood that quotes the rules", "\n\nMOOD" + emotionRulesHead + " (5/100) x" + emotionRulesHead + "):\nr", "", "", "\n\nMOOD" + emotionRulesHead + " (5/100) x", "<emotion_rules>\nHOW TO USE (CRITICAL):\nr\n</emotion_rules>"},
		{"only the level", "", "\n\nF (fatigue: 5/100).", "", "\n\nF (fatigue: 5/100).", ""},
		{"selfies", "", "", "\n\nALBUM\n", "", "<selfie_album>\nALBUM\n</selfie_album>"},
	} {
		if state, once := splitMood(tc.emotion, tc.fatigue, tc.selfie); state != tc.state || strings.Join(once, "|") != tc.once {
			t.Errorf("%s: %q / %q", tc.name, state, once)
		}
	}
}
