package app

import (
	"strings"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

// Traditional Chinese is a language of its own in Settings → General, and
// the words written in Go (not in shared/locales) have it too.
func TestTraditionalChineseUI(t *testing.T) {
	defer i18n.SetLanguage(i18n.Tag())
	listed := map[string]string{}
	for _, o := range uiLanguages {
		listed[o.value] = o.label
	}
	for _, tag := range []string{"zh", "zh-CN", "zh-TW", "zh-HK"} {
		i18n.SetLanguage(tag)
		want := "简体中文"
		if i18n.Traditional(tag) {
			want = "繁體中文"
		}
		if got := listed[i18n.Catalog()]; got != want {
			t.Errorf("%s: the language row shows %q, want %q", tag, got, want)
		}
	}

	// Simplified to Traditional is a language change for what is cached.
	i18n.SetLanguage("zh")
	palLocalize()
	was := palLang
	i18n.SetLanguage("zh-TW")
	palLocalize()
	if palLang == was {
		t.Error("the palette kept its Simplified Chinese labels")
	}

	if got := sbDistTok("xMinutes", 5); got != "5 分鐘" {
		t.Errorf("distance = %q", got)
	}
	if ti, b := a2ReadyCopy("zh-TW", "1.2.3"); !strings.Contains(ti, "已下載") || !strings.Contains(b, "重新啟動") {
		t.Errorf("ready = %q %q", ti, b)
	}
	if ti, b := a2SilentCopy("zh-TW", "1.2.3"); !strings.Contains(ti, "v1.2.3") || !strings.Contains(b, "視窗") {
		t.Errorf("silent = %q %q", ti, b)
	}
	if got := gd1LaunchCopy("zh-Hant-TW").askTitle; got != "開啟 Alma" {
		t.Errorf("launch = %q", got)
	}
	if got := gd1LaunchCopy("zh-CN").askTitle; got != "打开 Alma" {
		t.Errorf("launch, Simplified = %q", got)
	}
	if _, m, cta := qwNtMailCopy("zh-TW", "W", [][2]string{{"a", ""}, {"Bob <b@x>", ""}}); m != "2 封新郵件，最新來自 Bob" || cta != "在設定中檢視" {
		t.Errorf("mail = %q %q", m, cta)
	}
}
