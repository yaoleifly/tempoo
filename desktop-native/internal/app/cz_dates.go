package app

// More of Intl's date and time formats for the renderer's language, next to
// sx_dates.go's. Chromium's ICU gives (checked with node on mac1):
//
//	                   en                  ja              zh(-CN)         zh-TW
//	hour+minute 2-dig  03:04 PM            15:04           15:04           下午03:04
//	toLocaleTimeStr    3:04:05 PM          9:04:05         09:04:05        上午9:04:05
//	toLocaleString     11/2/2026, 3:04:05 PM 2026/11/2 9:04:05 …09:04:05   2026/11/2 下午3:04:05
//	weekday+month long Monday, November 2  11月2日月曜日   11月2日星期一   11月2日 星期一
//	short weekday      Mon, Nov 2          11月2日(月)     11月2日周一     11月2日 週一
//
// zh-TW (and zh-Hant, zh-HK, zh-MO: lib/i18n.ts documentLangFor) is told
// apart by the language tag as set, which i18n.Language folds into "zh".

import (
	"strconv"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// czZhTW reports whether the language is Traditional Chinese.
func czZhTW() bool {
	return i18n.Traditional(i18n.Tag())
}

// czLang is en, ja, ko, zh or zh-TW.
func czLang() string {
	return i18n.Catalog()
}

// czAmPm is zh-TW's day period before a 12-hour time.
func czAmPm(t time.Time) string {
	if t.Hour() < 12 {
		return "上午"
	}
	return "下午"
}

func czAmPmKo(t time.Time) string {
	if t.Hour() < 12 {
		return "오전 "
	}
	return "오후 "
}

// czTimeHM is toLocaleTimeString(locale, {hour: '2-digit', minute: '2-digit'}).
func czTimeHM(t time.Time) string {
	switch czLang() {
	case "ja", "zh":
		return t.Format("15:04")
	case "zh-TW":
		return czAmPm(t) + t.Format("03:04")
	case "ko":
		return czAmPmKo(t) + t.Format("03:04")
	}
	return t.Format("03:04 PM")
}

// czTimeSec is toLocaleTimeString(locale).
func czTimeSec(t time.Time) string {
	switch czLang() {
	case "ja":
		return strconv.Itoa(t.Hour()) + t.Format(":04:05")
	case "zh":
		return t.Format("15:04:05")
	case "zh-TW":
		return czAmPm(t) + t.Format("3:04:05")
	case "ko":
		return czAmPmKo(t) + t.Format("3:04:05")
	}
	return t.Format("3:04:05 PM")
}

// czDateTime is toLocaleString(locale).
func czDateTime(t time.Time) string {
	switch czLang() {
	case "en":
		return t.Format("1/2/2006, 3:04:05 PM")
	case "ko":
		return sxLocaleDate(t) + " " + czTimeSec(t)
	}
	return t.Format("2006/1/2") + " " + czTimeSec(t)
}

// czLongWeekday is toLocaleDateString(locale, {weekday: 'long', month:
// 'long', day: 'numeric'}).
func czLongWeekday(t time.Time) string {
	md := strconv.Itoa(int(t.Month())) + "月" + strconv.Itoa(t.Day()) + "日"
	switch czLang() {
	case "ja":
		return md + [7]string{"日", "月", "火", "水", "木", "金", "土"}[t.Weekday()] + "曜日"
	case "zh":
		return md + "星期" + sxWeekdayZh[t.Weekday()]
	case "zh-TW":
		return md + " 星期" + sxWeekdayZh[t.Weekday()]
	case "ko":
		return sxFormatDay(t, false, false) + " " + sxWeekdayKo[t.Weekday()] + "요일"
	}
	return t.Format("Monday, January 2")
}

// czDayHM is toLocaleString(locale, {month: 'short', day: 'numeric',
// [year: 'numeric'], hour: '2-digit', minute: '2-digit'}).
func czDayHM(t time.Time, withYear bool) string {
	if czLang() == "en" {
		if withYear {
			return t.Format("Jan 2, 2006, 03:04 PM")
		}
		return t.Format("Jan 2, 03:04 PM")
	}
	return sxFormatDay(t, withYear, false) + " " + czTimeHM(t)
}

// czZhTWWeek is what goes before a short weekday in Chinese: "周", or
// " 週" in zh-TW.
func czZhTWWeek() string {
	if czZhTW() {
		return " 週"
	}
	return "周"
}
