package app

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// fxNorm folds the narrow and plain no-break spaces CLDR writes to spaces.
func fxNorm(s string) string {
	return strings.NewReplacer(" ", " ", " ", " ").Replace(s)
}

func fxWithSys(t *testing.T, langs string) {
	t.Helper()
	old := fxSysLocaleOverride
	fxSysLocaleOverride = langs
	t.Cleanup(func() { fxSysLocaleOverride = old })
}

func fxWithLang(t *testing.T, lang string) {
	t.Helper()
	old := i18n.Tag()
	i18n.SetLanguage(lang)
	t.Cleanup(func() { i18n.SetLanguage(old) })
}

func TestFxChromiumLocale(t *testing.T) {
	for in, want := range map[string]string{
		"zh-Hant-TW": "zh-TW", "zh-Hant-HK": "zh-TW", "zh-HK": "zh-TW", "zh_TW": "zh-TW",
		"zh-Hans-CN": "zh-CN", "zh": "zh-CN", "zh-Hans-TW": "zh-CN",
		"en-GB": "en-GB", "en-CN": "en-US", "en": "en-US", "ja-JP": "ja", "de-DE": "de",
		"es-MX": "es-419", "pt-PT": "pt-PT", "pt": "pt-BR", "C": "en-US",
	} {
		if got := fxChromiumLocale(in); got != want {
			t.Errorf("fxChromiumLocale(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestFxResetTime(t *testing.T) {
	now := time.Date(2026, 3, 10, 9, 0, 0, 0, time.Local)
	at := func(d, h, m int) string {
		return time.Date(2026, 3, d, h, m, 0, 0, time.Local).Format(time.RFC3339Nano)
	}
	fxWithSys(t, "en-US")
	if got := fxNorm(brOaResetTime(at(10, 15, 7), now)); got != "3:07 PM" {
		t.Errorf("today en-US = %q", got)
	}
	if got := fxNorm(brOaResetTime(at(12, 15, 7), now)); got != "Mar 12, 3:07 PM" {
		t.Errorf("later en-US = %q", got)
	}
	if got := brOaResetTime("nope", now); got != "nope" {
		t.Errorf("invalid = %q", got)
	}
	fxWithSys(t, "en-GB")
	if got := fxNorm(brOaResetTime(at(12, 15, 7), now)); got != "12 Mar, 15:07" {
		t.Errorf("later en-GB = %q", got)
	}
	fxWithSys(t, "zh-Hans-CN")
	if got := brOaResetTime(at(12, 15, 7), now); got != "3月12日, 15:07" {
		t.Errorf("later zh-CN = %q", got)
	}
	fxWithSys(t, "zh-Hant-TW,en-US")
	if got := brOaResetTime(at(10, 15, 7), now); got != "下午3:07" {
		t.Errorf("today zh-TW = %q", got)
	}
	fxWithSys(t, "ja-JP")
	if got := brOaResetTime(at(12, 15, 7), now); got != "3月12日, 15:07" {
		t.Errorf("later ja = %q", got)
	}
}

func TestFxMemTimeLabel(t *testing.T) {
	for _, c := range []struct{ sys, v, want string }{
		{"en-US", "03:00", "03:00 AM"},
		{"en-US", "15:30", "03:30 PM"},
		{"en-GB", "03:00", "03:00"},
		{"zh-Hans-CN", "15:30", "15:30"},
		{"ja-JP", "03:00", "03:00"},
		{"de-DE", "15:30", "15:30"},
	} {
		fxWithSys(t, c.sys)
		got := fxNorm(memTimeLabel(c.v))
		if got != c.want {
			t.Errorf("%s memTimeLabel(%s) = %q, want %q", c.sys, c.v, got, c.want)
		}
		// What is shown reads back as the same time.
		if back, ok := memParseTime(memTimeLabel(c.v)); !ok || back != c.v {
			t.Errorf("%s memParseTime(%q) = %q %v", c.sys, memTimeLabel(c.v), back, ok)
		}
	}
	fxWithSys(t, "zh-Hant-TW")
	l := memTimeLabel("15:30")
	if !strings.Contains(l, "03:30") || !strings.Contains(l, "下午") {
		t.Errorf("zh-TW memTimeLabel = %q", l)
	}
	if back, ok := memParseTime(l); !ok || back != "15:30" {
		t.Errorf("zh-TW memParseTime(%q) = %q %v", l, back, ok)
	}
	// Typed forms still read.
	fxWithSys(t, "en-US")
	for in, want := range map[string]string{"3:05 pm": "15:05", "0905": "09:05", "21:00": "21:00"} {
		if got, ok := memParseTime(in); !ok || got != want {
			t.Errorf("memParseTime(%q) = %q %v, want %q", in, got, ok, want)
		}
	}
}

func TestFxSentAtFull(t *testing.T) {
	ts := time.Date(2026, 1, 5, 13, 7, 9, 0, time.Local).Format(time.RFC3339Nano)
	fxWithLang(t, "en")
	if got := fxNorm(fxSentAtFull(ts)); got != "Monday, January 5, 2026 at 1:07:09 PM" {
		t.Errorf("en = %q", got)
	}
	fxWithLang(t, "zh")
	if got := fxSentAtFull(ts); got != "2026年1月5日星期一 13:07:09" {
		t.Errorf("zh = %q", got)
	}
	fxWithLang(t, "zh-TW")
	if got := fxSentAtFull(ts); !strings.HasPrefix(got, "2026年1月5日 星期一") || !strings.Contains(got, "1:07:09") {
		t.Errorf("zh-TW = %q", got)
	}
	fxWithLang(t, "ja")
	if got := fxSentAtFull(ts); got != "2026年1月5日月曜日 13:07:09" {
		t.Errorf("ja = %q", got)
	}
	if fxSentAtFull("") != "" {
		t.Error("empty time has a tooltip")
	}
}

func TestFxLanguage(t *testing.T) {
	fxWithLang(t, "en")
	fxWithSys(t, "zh-Hant-TW,en-US")
	i18n.SetLanguage(fxDetectLanguage())
	if i18n.Language() != "zh" || i18n.Tag() != "zh-TW" || cgDocLang() != "zh-TW" {
		t.Errorf("detected, system zh-Hant-TW: %s %s %s", i18n.Language(), i18n.Tag(), cgDocLang())
	}
	if !strings.Contains(cgDocFonts[cgDocLang()], "PingFang TC") {
		t.Errorf("zh-TW font stack: %q", cgDocFonts[cgDocLang()])
	}
	fxApplyLanguage(json.RawMessage(`{"language":"zh"}`))
	if cgDocLang() != "zh-CN" {
		t.Errorf("zh: doc lang %s", cgDocLang())
	}
	// No language key, an empty one, "auto" and "system" all follow the
	// system language (the Language setting's System default).
	for _, general := range []string{`{"theme":"dark"}`, `{}`, `{"language":""}`, `{"language":"auto"}`, `{"language":"system"}`} {
		fxApplyLanguage(json.RawMessage(general))
		if i18n.Tag() != "zh-TW" || cgDocLang() != "zh-TW" {
			t.Errorf("%s: language %s, doc lang %s, want system zh-TW", general, i18n.Tag(), cgDocLang())
		}
	}
	// A stored language stays fixed, whatever the system prefers.
	fxApplyLanguage(json.RawMessage(`{"language":"en"}`))
	if i18n.Language() != "en" || i18n.Tag() != "en" {
		t.Errorf("stored en: %s %s", i18n.Language(), i18n.Tag())
	}
	fxApplyLanguage(json.RawMessage(`{"language":"ja"}`))
	if i18n.Language() != "ja" || i18n.Tag() != "ja" {
		t.Errorf("stored ja: %s %s", i18n.Language(), i18n.Tag())
	}
	// The first navigator language wins even without a catalog: English
	// text, the tag kept for Intl.
	fxWithSys(t, "fr-FR,ja-JP")
	if got := fxDetectLanguage(); got != "fr" {
		t.Errorf("detect, system fr then ja = %s", got)
	}
	fxApplyLanguage(nil) // fresh profile: no general at all
	if i18n.Language() != "en" || cgDocLang() != "en" || fxAppLocale() != "fr" {
		t.Errorf("system fr: %s %s %s", i18n.Language(), cgDocLang(), fxAppLocale())
	}
	fxWithSys(t, "en-GB")
	if got := fxDetectLanguage(); got != "en-GB" {
		t.Errorf("detect, system en-GB = %s", got)
	}
	fxApplyLanguage(json.RawMessage(`{"language":"zh-TW"}`))
	if cgDocLang() != "zh-TW" || czLang() != "zh-TW" {
		t.Errorf("zh-TW: %s %s", cgDocLang(), czLang())
	}
}

// A fresh profile (no general.language stored) follows the system language
// once settings load, instead of the old default "en".
func TestFxFreshProfileFollowsSystem(t *testing.T) {
	fxWithSys(t, "zh-Hans-CN")
	fxWithLang(t, "en")
	fxApplyLanguage(nil) // no settings row yet
	if i18n.Language() != "zh" || i18n.Tag() != "zh-CN" || cgDocLang() != "zh-CN" {
		t.Errorf("fresh profile zh system: %s %s %s", i18n.Language(), i18n.Tag(), cgDocLang())
	}
	fxApplyLanguage(json.RawMessage(`{}`))
	if i18n.Language() != "zh" {
		t.Errorf("empty settings: %s", i18n.Language())
	}
	// An explicit stored language wins over the system.
	fxApplyLanguage(json.RawMessage(`{"language":"en"}`))
	if i18n.Language() != "en" || i18n.Tag() != "en" {
		t.Errorf("stored en: %s %s", i18n.Language(), i18n.Tag())
	}
}

// The Language setting's System option is the default; picking it follows
// the system language, picking a language fixes it to that language.
func TestUILanguageSystemOption(t *testing.T) {
	fxWithSys(t, "zh-Hans-CN")
	fxWithLang(t, "en")
	if v := settingsDefaults["general.language"]; v != "" {
		t.Fatalf("default general.language = %#v, want \"\" (System)", v)
	}
	if got := uiLanguageStored(uiLanguageSystem); got != "" {
		t.Errorf("uiLanguageStored(System) = %q, want \"\"", got)
	}
	if got := uiLanguageStored("zh"); got != "zh" {
		t.Errorf("uiLanguageStored(zh) = %q", got)
	}
	a := &App{}
	a.settingsTree = map[string]any{"general": map[string]any{"theme": "dark"}}
	a.sw.local = map[string]any{"general": map[string]any{"theme": "dark"}}
	if got := a.uiLanguageValue(); got != uiLanguageSystem {
		t.Errorf("fresh profile row value = %q, want System", got)
	}
	// Picking System follows the system language and stores no explicit one.
	a.setUILanguage(uiLanguageSystem)
	if i18n.Language() != "zh" || i18n.Tag() != "zh-CN" {
		t.Errorf("System: %s %s, want zh zh-CN", i18n.Language(), i18n.Tag())
	}
	if g, _ := a.sw.local["general"].(map[string]any); g["language"] != "" {
		t.Errorf("System stored %#v, want \"\"", g["language"])
	}
	if got := a.uiLanguageValue(); got != uiLanguageSystem {
		t.Errorf("row value after System = %q", got)
	}
	// Picking a language fixes it to that language.
	a.setUILanguage("ja")
	if i18n.Language() != "ja" || i18n.Tag() != "ja" {
		t.Errorf("explicit ja: %s %s", i18n.Language(), i18n.Tag())
	}
	if g, _ := a.sw.local["general"].(map[string]any); g["language"] != "ja" {
		t.Errorf("explicit stored %#v, want ja", g["language"])
	}
	if got := a.uiLanguageValue(); got != "ja" {
		t.Errorf("row value after ja = %q", got)
	}
	// Existing stored languages keep their value; "auto"/"system" show System.
	for stored, want := range map[string]string{"en": "en", "zh-TW": "zh-TW", "zh-CN": "zh", "zh-Hant-HK": "zh-TW", "auto": uiLanguageSystem, "system": uiLanguageSystem, "": uiLanguageSystem} {
		a.sw.local = map[string]any{"general": map[string]any{"language": stored}}
		if got := a.uiLanguageValue(); got != want {
			t.Errorf("stored %q: row value %q, want %q", stored, got, want)
		}
	}
	// A stored language wins over the system on load.
	fxApplyLanguage(json.RawMessage(`{"language":"en"}`))
	if i18n.Language() != "en" {
		t.Errorf("stored en after System: %s", i18n.Language())
	}
}

// Every locale file can be picked in Settings → General, and picking it
// reads that file.
func TestEveryLocaleIsOffered(t *testing.T) {
	files, err := os.ReadDir("../i18n/locales")
	if err != nil {
		t.Fatal(err)
	}
	offered := map[string]bool{}
	for _, o := range uiLanguages {
		offered[o.value] = true
		if got := i18n.CatalogOf(o.value); got != o.value {
			t.Errorf("%s (%s) reads %s.json", o.value, o.label, got)
		}
	}
	for _, f := range files {
		if l := strings.TrimSuffix(f.Name(), ".json"); !offered[l] {
			t.Errorf("%s has a locale file and is not in the Language row", l)
		}
	}
	if len(files) != len(uiLanguages) {
		t.Errorf("%d locale files, %d languages", len(files), len(uiLanguages))
	}
}

// System mode does not leave a cached first-frame language behind, so the
// next start detects the system's language again.
func TestFxSystemClearsCachedLanguage(t *testing.T) {
	t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
	oldOnSet := i18n.OnSet
	x1LocaleInTests = true
	t.Cleanup(func() {
		x1LocaleInTests = false
		i18n.OnSet = oldOnSet
	})
	fxWithSys(t, "zh-Hans-CN")
	fxWithLang(t, "en")
	x1InitLanguage()
	var cached string
	if !artPrefGet(x1LangKey, &cached) || cached != "zh-CN" {
		t.Fatalf("detected language not cached: %q", cached)
	}
	fxApplyLanguage(nil) // System
	if i18n.Language() != "zh" {
		t.Errorf("System: %s, want zh", i18n.Language())
	}
	if artPrefGet(x1LangKey, &cached) {
		t.Errorf("System left cached language %q", cached)
	}
	fxApplyLanguage(json.RawMessage(`{"language":"ja"}`))
	if !artPrefGet(x1LangKey, &cached) || cached != "ja" {
		t.Errorf("explicit language not cached: %q", cached)
	}
}
