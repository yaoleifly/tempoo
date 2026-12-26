package app

import (
	"testing"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

func TestMonkSignatureThemesRegistered(t *testing.T) {
	darkList := tcThemesOf("dark")
	if len(darkList) == 0 || darkList[0].name != monkThemeObsidian {
		t.Fatalf("expected %q first in dark themes, got %+v", monkThemeObsidian, darkList[:min(2, len(darkList))])
	}
	lightList := tcThemesOf("light")
	if len(lightList) == 0 || lightList[0].name != monkThemePaper {
		t.Fatalf("expected %q first in light themes, got %+v", monkThemePaper, lightList[:min(2, len(lightList))])
	}

	a := New()
	a.settingsTree = map[string]any{
		"themeConfig": map[string]any{
			"darkTheme":  monkThemeObsidian,
			"lightTheme": monkThemePaper,
		},
	}
	pDark, _ := a.tcPalette(true)
	if pDark == nil || pDark.Background != ui.Hex("#07080b") || pDark.Primary != ui.Hex("#f97316") {
		t.Fatalf("unexpected monk-obsidian palette: %+v", pDark)
	}
	pLight, _ := a.tcPalette(false)
	if pLight == nil || pLight.Background != ui.Hex("#faf8f4") || pLight.Primary != ui.Hex("#ea580c") {
		t.Fatalf("unexpected monk-paper palette: %+v", pLight)
	}
}

func TestMonkDefaultPalettes(t *testing.T) {
	light := theme.Light()
	if light.Background != ui.Hex("#faf8f4") || light.Primary != ui.Hex("#ea580c") {
		t.Fatalf("Light() = bg %v primary %v", light.Background, light.Primary)
	}
	dark := theme.Dark()
	if dark.Background != ui.Hex("#141519") || dark.Primary != ui.Hex("#f97316") {
		t.Fatalf("Dark() = bg %v primary %v", dark.Background, dark.Primary)
	}
	soft := theme.SoftDark()
	if soft.Background != ui.Hex("#1c1d22") || soft.Primary != ui.Hex("#f97316") {
		t.Fatalf("SoftDark() = bg %v primary %v", soft.Background, soft.Primary)
	}
}
