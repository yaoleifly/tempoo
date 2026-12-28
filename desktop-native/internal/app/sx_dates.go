package app

import (
	"strconv"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Dates as Chromium's Intl formats them for the renderer's language
// (getCurrentLanguage: en, ja, zh-CN, ko). Time clues and the project
// chronology used to print English whatever the language.

var sxWeekdayJa = [7]string{"日", "月", "火", "水", "木", "金", "土"}
var sxWeekdayZh = [7]string{"日", "一", "二", "三", "四", "五", "六"}
var sxWeekdayKo = [7]string{"일", "월", "화", "수", "목", "금", "토"}

// sxFormatDay is Intl.DateTimeFormat(locale, { month: 'short', day:
// 'numeric' } + year: 'numeric' + weekday: 'short').
func sxFormatDay(t time.Time, withYear, weekday bool) string {
	switch i18n.Language() {
	case "ja", "zh":
		s := strconv.Itoa(int(t.Month())) + "月" + strconv.Itoa(t.Day()) + "日"
		if withYear {
			s = strconv.Itoa(t.Year()) + "年" + s
		}
		if weekday {
			if i18n.Language() == "ja" {
				s += "(" + sxWeekdayJa[t.Weekday()] + ")"
			} else {
				s += czZhTWWeek() + sxWeekdayZh[t.Weekday()] // zh-TW: " 週" (cz_dates.go)
			}
		}
		return s
	case "ko":
		s := strconv.Itoa(int(t.Month())) + "월 " + strconv.Itoa(t.Day()) + "일"
		if withYear {
			s = strconv.Itoa(t.Year()) + "년 " + s
		}
		if weekday {
			s += " (" + sxWeekdayKo[t.Weekday()] + ")"
		}
		return s
	}
	f := "Jan 2"
	if withYear {
		f += ", 2006"
	}
	if weekday {
		f = "Mon, " + f
	}
	return t.Format(f)
}

// sxMonthTitle is { month: 'long', year: 'numeric' }.
func sxMonthTitle(t time.Time) string {
	switch i18n.Language() {
	case "ja", "zh":
		return strconv.Itoa(t.Year()) + "年" + strconv.Itoa(int(t.Month())) + "月"
	case "ko":
		return strconv.Itoa(t.Year()) + "년 " + strconv.Itoa(int(t.Month())) + "월"
	}
	return t.Format("January 2006")
}

// sxWeekdayNarrow is { weekday: 'narrow' } for weekday d (Sunday = 0).
func sxWeekdayNarrow(d int) string {
	d = (d%7 + 7) % 7
	switch i18n.Language() {
	case "ja":
		return sxWeekdayJa[d]
	case "zh":
		return sxWeekdayZh[d]
	case "ko":
		return sxWeekdayKo[d]
	}
	return [7]string{"S", "M", "T", "W", "T", "F", "S"}[d]
}

// sxFirstWeekday is RangeCalendar's firstWeekday (Sunday = 0): Chromium's
// Intl.Locale getWeekInfo().firstDay — Sunday for en (US), ja and ko, Monday
// for zh-CN.
func sxFirstWeekday() int {
	if i18n.Language() == "zh" && !czZhTW() { // zh-TW starts on Sunday
		return 1
	}
	return 0
}

// sxLocaleDate is toLocaleDateString(locale): en-US 11/2/2026, ja and
// zh-CN 2026/11/2, ko 2026. 11. 2.
func sxLocaleDate(t time.Time) string {
	switch i18n.Language() {
	case "ja", "zh":
		return t.Format("2006/1/2")
	case "ko":
		return t.Format("2006. 1. 2.")
	}
	return t.Format("1/2/2006")
}

// sxLocaleDateTime is toLocaleString(locale).
func sxLocaleDateTime(t time.Time) string {
	return czDateTime(t) // ja's hour unpadded, zh-TW's 上午/下午 (cz_dates.go)
}
