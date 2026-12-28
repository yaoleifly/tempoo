package app

import (
	"testing"
	"time"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/i18n"
)

func TestKoreanOutsideTheCatalogue(t *testing.T) {
	fxWithLang(t, "ko-KR")
	at := time.Date(2026, 11, 2, 15, 4, 5, 0, time.Local)
	next := time.Date(2027, 1, 3, 9, 5, 0, 0, time.Local)
	readyTitle, _ := a2ReadyCopy("ko", "1.2.3")
	silentTitle, _ := a2SilentCopy("ko-KR", "")
	_, mail, cta := qwNtMailCopy("ko", "일", [][2]string{{"a@b.c", "x"}, {"Kim <k@b.c>", "y"}})
	lang, fonts := cgDocFont("Inter")
	for _, c := range [][2]string{
		{czTimeHM(at), "오후 03:04"},
		{czTimeSec(at), "오후 3:04:05"},
		{czDateTime(at), "2026. 11. 2. 오후 3:04:05"},
		{czLongWeekday(at), "11월 2일 월요일"},
		{czDayHM(at, true), "2026년 11월 2일 오후 03:04"},
		{sxFormatDay(at, false, true), "11월 2일 (월)"},
		{sxMonthTitle(at), "2026년 11월"},
		{sxLocaleDate(at), "2026. 11. 2."},
		{sxWeekdayNarrow(6), "토"},
		{msgLongDate(at), "2026년 11월 2일"},
		{sbLocaleString(at), "2026. 11. 2. 오후 3:04:05"},
		{fxPaMonthShort(time.March), "3월"},
		{hdsClock(next), "오전 9:05"},
		{hdsWeekday(at, true), "월요일"},
		{hdsMonthTitle(at, true), "11월"},
		{hdsMonthTitle(at, false), "2026년 11월"},
		{hdsFormatTarget(at, at), "오후 3:04"},
		{hdsFormatTarget(next, at), "1월 3일 오전 9:05"},
		{sbDistTok("aboutXHours", 3), "약 3시간"},
		{mobileRelayLastSeen(time.Now().Add(-5*time.Minute).UnixMilli(), ""), "5분 전"},
		{mobileRelayLastSeen(time.Now().Add(-24*time.Hour).UnixMilli(), ""), "어제"},
		{readyTitle, "Alma v1.2.3 버전이 준비됐어요"},
		{silentTitle, "Alma 업데이트 중"},
		{mail, "새 메일 2개, 최근 발신자: Kim"},
		{cta, "설정에서 보기"},
		{gd1LaunchCopy("ko-KR").cannotReach("mini"), "mini에 연결할 수 없어요"},
		{tgsPick(api.ToolGroupSummaryText{En: "Run tests", Ko: "테스트 실행"}, "ko"), "테스트 실행"},
		{tgsPick(api.ToolGroupSummaryText{En: "Run tests"}, "ko"), "Run tests"},
		{lang, "ko"},
		{fonts, "Inter, " + cgDocFonts["ko"]},
	} {
		if c[0] != c[1] {
			t.Errorf("got %q, want %q", c[0], c[1])
		}
	}
	if szPaDateOrder() != [3]int{2, 0, 1} || sxFirstWeekday() != 0 {
		t.Error("a Korean date reads year, month, day, and its week starts on Sunday")
	}
	if fxChromiumLocale("ko-KR") != "ko" {
		t.Error("a Korean system starts in Korean")
	}
}

func TestKoreanCounts(t *testing.T) {
	fxWithLang(t, "ko")
	if got := cvMetaCountText(3); got != "3개 메시지" {
		t.Errorf("the title counts %q", got)
	}
	i18n.SetLanguage("en")
	if got := cvMetaCountText(3); got != "3 messages" {
		t.Errorf("the title counts %q in English", got)
	}
}
