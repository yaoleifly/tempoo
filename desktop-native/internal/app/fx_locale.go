package app

import (
	"encoding/json"
	"fmt"
	"log"
	"os"
	"strings"
	"time"

	"github.com/egoist/mygo"
	mi18n "github.com/egoist/mygo/i18n"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// The two locales Electron's renderer formats with:
//
//   - the app language (getCurrentLanguage(), i18next's i18n.language):
//     the message footer's time and its full-date tooltip;
//   - Chromium's own locale where origin passes `undefined`
//     (toLocaleTimeString(undefined, …), <input type="time">): app.getLocale(),
//     the first of the system's preferred languages Chromium ships a pak
//     for. On macOS Chromium ignores the region's format settings, so the
//     language alone decides (en-US, en-GB, zh-CN, zh-TW, ja, …).
//
// fxSysLocale is the second, read from the OS through mygo
// (App.PreferredLanguages: AppleLanguages on macOS, the display languages
// on Windows, LANGUAGE / LC_ALL / LC_MESSAGES / LANG on Linux).

// fxSysLocaleOverride replaces the system's preferred languages (tests).
var fxSysLocaleOverride string

// fxSysLanguages is the system's preferred languages, most preferred first.
func fxSysLanguages() []string {
	if fxSysLocaleOverride != "" {
		return strings.Split(fxSysLocaleOverride, ",")
	}
	if mygo.App.IsReady() {
		if l := mygo.App.PreferredLanguages(); len(l) > 0 {
			return l
		}
	}
	// Before the app runs (or headless): the POSIX locale, as Chromium on
	// Linux reads it.
	for _, k := range []string{"LANGUAGE", "LC_ALL", "LC_MESSAGES", "LANG"} {
		if v := os.Getenv(k); v != "" && v != "C" && v != "POSIX" {
			v = strings.SplitN(strings.SplitN(v, ":", 2)[0], ".", 2)[0]
			return []string{strings.ReplaceAll(v, "_", "-")}
		}
	}
	return []string{"en-US"}
}

// fxChromiumLocale maps a BCP 47 tag to the locale Chromium runs in for
// it (l10n_util's pak names): zh by script or region to zh-CN / zh-TW,
// en to en-GB for the Commonwealth regions Chromium translates and en-US
// otherwise, es / pt by region, the language alone for the rest.
func fxChromiumLocale(tag string) string {
	tag = strings.ReplaceAll(strings.TrimSpace(tag), "_", "-")
	parts := strings.Split(tag, "-")
	lang := strings.ToLower(parts[0])
	script, region := "", ""
	for _, p := range parts[1:] {
		switch {
		case len(p) == 4 && script == "":
			script = strings.ToLower(p)
		case (len(p) == 2 || len(p) == 3) && region == "":
			region = strings.ToUpper(p)
		}
	}
	switch lang {
	case "", "c", "posix", "und":
		return "en-US"
	case "zh":
		if script == "hant" || (script == "" && (region == "TW" || region == "HK" || region == "MO")) {
			return "zh-TW"
		}
		return "zh-CN"
	case "en":
		switch region {
		case "GB", "AU", "NZ", "IE", "IN", "ZA", "SG", "HK":
			return "en-GB"
		}
		return "en-US"
	case "es":
		if region != "" && region != "ES" {
			return "es-419"
		}
		return "es"
	case "pt":
		if region == "PT" {
			return "pt-PT"
		}
		return "pt-BR"
	case "nb", "no":
		return "nb"
	}
	return lang
}

// fxSysLocale is Chromium's locale: Intl's default, `undefined`'s locale.
func fxSysLocale() string {
	return fxChromiumLocale(fxSysLanguages()[0])
}

// fxSysTime is toLocaleTimeString(undefined, {hour: 'numeric', minute: '2-digit'}).
func fxSysTime(t time.Time) string {
	return mi18n.FormatDate(fxSysLocale(), t, mi18n.DateOptions{Skeleton: "jm"})
}

// fxSysMonthDay is toLocaleDateString(undefined, {month: 'short', day: 'numeric'}).
func fxSysMonthDay(t time.Time) string {
	return mi18n.FormatDate(fxSysLocale(), t, mi18n.DateOptions{Skeleton: "MMMd"})
}

// fxAppLocale is getCurrentLanguage() as Intl reads it.
func fxAppLocale() string {
	if tag := i18n.Tag(); tag != "" && i18n.Code(tag) == i18n.Language() {
		return tag
	}
	return i18n.Language()
}

// fxSentAtFull is the footer time's tooltip: toLocaleString(locale,
// {dateStyle: 'full', timeStyle: 'medium'}) in the app language, "" for a
// time that does not parse.
func fxSentAtFull(ts string) string {
	t, err := time.Parse(time.RFC3339Nano, ts)
	if err != nil {
		return ""
	}
	return mi18n.FormatDate(fxAppLocale(), t.Local(), mi18n.DateOptions{Date: mi18n.FullStyle, Time: mi18n.MediumStyle})
}

// <input type="time"> shows the locale's short time with every field two
// digits wide (Chromium's DateTimeEditBuilder pads the hour): "03:00 AM",
// "03:00", "上午03:00".
var fxOneDigitHour = lazyre.New(`(^|[^0-9])([0-9])([:.])`)

// fxMemTimeLabel renders HH:MM as Chromium's time input in the system locale.
func fxMemTimeLabel(v string) (string, bool) {
	t, err := time.Parse("15:04", v)
	if err != nil {
		return "", false
	}
	s := mi18n.FormatDate(fxSysLocale(), t, mi18n.DateOptions{Time: mi18n.ShortStyle})
	return fxOneDigitHour.ReplaceAllString(s, "${1}0${2}${3}"), true
}

// fxMemParseTime reads back what fxMemTimeLabel wrote (the label shown,
// edited in place), as a time of the day HH:MM.
func fxMemParseTime(s string) (string, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return "", false
	}
	for h := range 24 {
		for m := range 60 {
			v := fmt.Sprintf("%02d:%02d", h, m)
			if l, ok := fxMemTimeLabel(v); ok && strings.EqualFold(l, s) {
				return v, true
			}
		}
	}
	return "", false
}

// fxDetectLanguage is i18next's navigator detection, kept as the tag
// i18n.language holds ("zh-TW").
func fxDetectLanguage() string {
	// z5: getBestMatchFromCodes with no supportedLngs takes the first
	// navigator language, one without a catalog too ("fr": English text,
	// French dates); navigator.languages starts with Chromium's locale.
	return fxSysLocale()
}

// fxApplyLanguage takes settings.general's language: useSettings'
// changeLanguage(language) when it names a language; when it is unset,
// empty, "auto" or "system" (the Language setting's System default) the
// UI follows the system language, as i18next's navigator detection does.
// A general with no language key at all is the same as System: a fresh
// profile has never picked a language.
func fxApplyLanguage(general json.RawMessage) {
	var g map[string]any
	if len(general) > 0 && json.Unmarshal(general, &g) != nil {
		return
	}
	s, _ := g["language"].(string)
	fxSetLanguage(s)
}

// fxSetLanguage applies a stored general.language: an explicit language
// tag is used as is; unset, "", "auto" and "system" follow the system.
func fxSetLanguage(s string) {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "auto", "system":
		fxFollowSystemLanguage()
		return
	}
	i18n.SetLanguage(s)
}

// fxFollowSystemLanguage applies the system's preferred language and keeps
// the cached first-frame language out of the way, so the next start
// detects the system's language again.
func fxFollowSystemLanguage() {
	detected := fxDetectLanguage()
	if i18n.Tag() != detected {
		i18n.SetLanguage(detected)
	}
	if i18n.OnSet != nil {
		artPrefDel(x1LangKey)
	}
}

// fxDocLang is documentLangFor(i18n.language) for zh: zh-TW for a
// traditional-Chinese tag, zh-CN else.
func fxDocLang() string {
	if czZhTW() {
		return "zh-TW"
	}
	return "zh-CN"
}

func init() {
	// index.css's :root:lang(zh-TW) --font-sans.
	cgDocFonts["zh-TW"] = "system-ui, PingFang TC, Hiragino Sans CNS, Microsoft JhengHei UI, Microsoft JhengHei, Noto Sans CJK TC, Noto Sans TC, Source Han Sans TC, sans-serif"
}

// setUILanguage is the Language row: the window's words change at once
// (changeLanguage) and the choice is kept as this computer's
// general.language. "system" follows the system language and is stored as
// "" (no explicit language). On a remote computer's settings page it was
// written to that computer instead, so the window here stayed in English,
// through a restart too (Discord: HuanCheng Bai).
func (a *App) setUILanguage(v string) {
	stored := uiLanguageStored(v)
	fxSetLanguage(stored)
	if !a.rcRemote() {
		a.sw.set("general.language", stored)
		return
	}
	a.rcRoot().putLanguage(stored)
}

// putLanguage writes general.language to this computer's backend at once,
// as a2PutTheme writes the theme, its own settings window kept in step.
func (a *App) putLanguage(v string) {
	tree := a.localTree()
	if tree == nil {
		return // not loaded: the cached language (x1_locale.go) still holds
	}
	g := map[string]any{}
	if cur, ok := tree["general"].(map[string]any); ok {
		for k, x := range cur {
			g[k] = x
		}
	}
	g["language"] = v
	a.localTreeSet("general", g)
	if s := &a.sw; s.saved != nil {
		sg, _ := s.saved["general"].(map[string]any)
		if sg == nil {
			sg = map[string]any{}
			s.saved["general"] = sg
		}
		sg["language"] = v
		if s.local != nil {
			s.set("general.language", v)
		}
	}
	write := a.settingsWrite(map[string]any{"general": g})
	if write == nil {
		return
	}
	go func() {
		if err := write(); err != nil {
			log.Printf("settings: language: %v", err)
		}
	}()
}
