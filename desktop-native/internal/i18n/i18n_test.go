package i18n

import (
	"bytes"
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func TestT(t *testing.T) {
	if got := T("settings.general.title", ""); got != "General" {
		t.Errorf("general = %q", got)
	}
	SetLanguage("zh-CN")
	defer SetLanguage("en")
	if got := T("settings.general.title", ""); got == "General" || got == "" {
		t.Errorf("zh general = %q", got)
	}
	if got := T("no.such.key", "Fallback"); got != "Fallback" {
		t.Errorf("fallback = %q", got)
	}
}

func TestVietnamese(t *testing.T) {
	SetLanguage("vi-VN")
	defer SetLanguage("en")
	if Language() != "vi" {
		t.Fatalf("language %q", Language())
	}
	if got := T("settings.general.title", ""); got == "General" || got == "" {
		t.Errorf("vi general = %q", got)
	}
}

// The embedded copies must match the renderer's (scripts/sync-locales.sh).
func TestLocalesInSync(t *testing.T) {
	for _, f := range []string{"en", "ja", "zh", "zh-TW", "ru", "ko", "vi", "tr"} {
		src, err := os.ReadFile("../../../shared/locales/" + f + ".json")
		if err != nil {
			t.Skip("renderer sources not present")
		}
		own, _ := files.ReadFile("locales/" + f + ".json")
		if !bytes.Equal(src, own) {
			t.Errorf("%s.json differs from shared/locales; run scripts/sync-locales.sh", f)
		}
	}
}

// A string without Korean falls back to English, as in every language; the
// ones it has keep the placeholders.
func TestKoreanFitsEnglish(t *testing.T) {
	marks := func(s string) []string {
		m := regexp.MustCompile(`\{\{[^}]*\}\}`).FindAllString(s, -1)
		slices.Sort(m)
		return slices.Compact(m)
	}
	en, ko := load("en"), load("ko")
	for k, s := range en {
		if own, ok := ko[k]; ok && !slices.Equal(marks(own), marks(s)) {
			t.Errorf("%s: %q has other placeholders than %q", k, own, s)
		}
	}
	for k := range ko {
		if _, ok := en[k]; !ok {
			t.Errorf("%s: Korean only", k)
		}
	}
	SetLanguage("ko-KR")
	defer SetLanguage("en")
	if got := T("herdr.sidebar.panes_one", "", "count", 1); Language() != "ko" || got != "Pane 1개" {
		t.Errorf("%s: one pane = %q", Language(), got)
	}
}

// A new worktree chat that starts from the Default base branch setting calls
// it what Settings does.
func TestWorktreeNamesTheBaseBranchSetting(t *testing.T) {
	zh := load("zh")
	name := zh["workspace.autoWorktreeBaseBranch"]
	for _, key := range []string{"settings.git.defaultBaseBranch", "herdr.worktree.fromSetting", "herdr.worktree.readySetting"} {
		if name == "" || !strings.Contains(zh[key], name) {
			t.Errorf("%s = %q, without %q", key, zh[key], name)
		}
	}
}

// A base branch left blank is the Default base branch setting's when there is
// one, so the Worktree… dialog does not call it the default branch.
func TestWorktreeBlankBaseIsAutomatic(t *testing.T) {
	for lang, want := range map[string]string{"en": "Automatic", "ja": "自動", "ru": "Автоматически", "zh": "自动"} {
		if got := load(lang)["herdr.worktree.basePlaceholder"]; got != want {
			t.Errorf("%s: %q, want %q", lang, got, want)
		}
	}
}

// Russian picks one, few or many by the count, as i18next does with
// CLDR, whichever form the caller asked for (yetone/alma-releases#961).
func TestRussianPlurals(t *testing.T) {
	SetLanguage("ru-RU")
	defer SetLanguage("en")
	if Language() != "ru" {
		t.Fatalf("language %q", Language())
	}
	want := map[int]string{1: "_one", 21: "_one", 2: "_few", 24: "_few", 5: "_many", 11: "_many", 12: "_many", 25: "_many", 0: "_many", 111: "_many"}
	for n, form := range want {
		key := "herdr.sidebar.wsTabs_other"
		if n == 1 {
			key = "herdr.sidebar.wsTabs_one"
		}
		got := T(key, "", "count", strconv.Itoa(n))
		exp := strings.ReplaceAll(load("ru")["herdr.sidebar.wsTabs"+form], "{{count}}", strconv.Itoa(n))
		if got != exp || exp == "" {
			t.Errorf("%d: %q, want %q", n, got, exp)
		}
	}
	if got, exp := T("herdr.sidebar.wsTabs_other", ""), load("ru")["herdr.sidebar.wsTabs_other"]; got != exp {
		t.Errorf("no count: %q, want %q", got, exp)
	}
	if got := T("settings.general.title", ""); got == "General" || got == "" {
		t.Errorf("ru general = %q", got)
	}
}

// Traditional Chinese has its own catalogue, while Language stays "zh" for
// what both scripts share; a key it lacks is read from Simplified Chinese.
func TestTraditionalChinese(t *testing.T) {
	defer SetLanguage("en")
	for tag, want := range map[string]string{
		"zh": "zh", "zh-CN": "zh", "zh-Hans-TW": "zh", "zh-TW": "zh-TW", "zh_TW": "zh-TW",
		"zh-Hant": "zh-TW", "zh-Hant-HK": "zh-TW", "zh-HK": "zh-TW", "zh-MO": "zh-TW", "ja": "ja", "fr": "en",
	} {
		SetLanguage(tag)
		if got := Catalog(); got != want {
			t.Errorf("%s: catalogue %q, want %q", tag, got, want)
		}
	}
	SetLanguage("zh-TW")
	if Language() != "zh" {
		t.Errorf("language %q", Language())
	}
	if got := T("settings.title", ""); got != "設定" {
		t.Errorf("settings.title = %q", got)
	}
	load("zh")["test.onlySimplified"] = "简体"
	defer delete(load("zh"), "test.onlySimplified")
	if got := T("test.onlySimplified", "English"); got != "简体" {
		t.Errorf("missing key = %q", got)
	}
}

// Every {{name}} of the Traditional Chinese text is one its English or
// Simplified Chinese text has, so none is shown unfilled.
func TestTraditionalChinesePlaceholders(t *testing.T) {
	names := func(s string) map[string]bool {
		out := map[string]bool{}
		for _, p := range strings.Split(s, "{{")[1:] {
			if n, _, ok := strings.Cut(p, "}}"); ok {
				out[strings.TrimSpace(n)] = true
			}
		}
		return out
	}
	en, zh := load("en"), load("zh")
	for k, s := range load("zh-TW") {
		if _, ok := en[k]; !ok {
			t.Errorf("%s is not an English key", k)
		}
		known, simplified := names(en[k]), names(zh[k])
		for n := range names(s) {
			if !known[n] && !simplified[n] {
				t.Errorf("%s: unknown {{%s}} in %q", k, n, s)
			}
		}
	}
}
