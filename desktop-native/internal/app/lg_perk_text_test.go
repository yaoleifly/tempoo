package app

import (
	"os"
	"regexp"
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Every ability the server can hand out reads in the app's language, not in
// the English it is stored in (Discord: manyu).
func TestLegionPerkTexts(t *testing.T) {
	defer i18n.SetLanguage(i18n.Language())
	b, err := os.ReadFile("../../../server-go/internal/legion/battle.go")
	if err != nil {
		t.Skip("the server's source isn't here")
	}
	_, src, _ := strings.Cut(string(b), "var perks = map[string][]perk{")
	src, _, _ = strings.Cut(src, "\n}\n")
	perks := regexp.MustCompile(`\{"([a-z-]+)", "([^"]+)", "`).FindAllStringSubmatch(src, -1)
	if len(perks) < 18 {
		t.Fatalf("read %d abilities", len(perks))
	}
	for _, lang := range []string{"en", "ja", "ko", "ru", "tr", "vi", "zh", "zh-TW"} {
		i18n.SetLanguage(lang)
		for _, m := range perks {
			got := lgPerkText(m[1], "")
			if got == "" || strings.HasPrefix(got, "legion.") {
				t.Errorf("%s: no text for %s", lang, m[1])
			}
			if (lang == "en") != (got == m[2]) {
				t.Errorf("%s: %s reads %q", lang, m[1], got)
			}
		}
	}
	// One a newer server made up is shown as it came.
	if got := lgPerkText("from-later", "Does it later."); got != "Does it later." {
		t.Errorf("unknown ability: %q", got)
	}
}
