package app

import "testing"

// TestRetroSquareCorners: a retro Windows theme squares every corner
// (win98.css's family-wide border-radius:0); others keep their radii.
func TestRetroSquareCorners(t *testing.T) {
	for name, want := range map[string]bool{"win98": true, "winxp": true, "paper": false} {
		if tcThemes[name] == nil {
			t.Fatalf("no %s theme", name)
		}
		a := &App{settingsTree: map[string]any{"themeConfig": map[string]any{"lightTheme": name}}}
		_, u := a.tcPalette(false)
		if u == nil {
			t.Fatalf("%s: no theme", name)
		}
		if u.SquareCorners != want || (want && u.Radius != 0) {
			t.Errorf("%s: SquareCorners=%v Radius=%v", name, u.SquareCorners, u.Radius)
		}
	}
}

// TestThemePreviewOverride: another client's theme_preview wins over the
// saved theme until cleared; null previews the default theme.
func TestThemePreviewOverride(t *testing.T) {
	a := &App{settingsTree: map[string]any{"themeConfig": map[string]any{"lightTheme": "paper"}}}
	d := a.tcStore()
	w98 := "win98"
	d.preview, d.gen = &w98, d.gen+1
	if _, u := a.tcPalette(false); u == nil || !u.SquareCorners {
		t.Fatal("win98 preview not applied")
	}
	none := ""
	d.preview, d.gen = &none, d.gen+1
	if p, _ := a.tcPalette(false); p != nil {
		t.Fatal("null preview should be the built-in theme")
	}
	d.preview, d.gen = nil, d.gen+1
	if _, u := a.tcPalette(false); u == nil || u.SquareCorners {
		t.Fatal("saved paper theme not restored")
	}
}

// TestThemeStyleWearsRetroChrome: a modern scheme whose style picks a
// retro chrome is drawn as that chrome, square and in Tahoma, its bevels
// tinted from its own palette; a square-only style squares the corners
// and a font replaces the family.
func TestThemeStyleWearsRetroChrome(t *testing.T) {
	a := &App{settingsTree: map[string]any{"themeConfig": map[string]any{"lightTheme": "paper",
		"styles": map[string]any{"paper": map[string]any{"chrome": "win98"}}}}}
	if got := a.retroName(false); got != "win98" || !a.retroCustom(false) || !a.palRetro(false) {
		t.Fatalf("retroName=%q custom=%v", got, a.retroCustom(false))
	}
	p, u := a.tcPalette(false)
	if u == nil || !u.SquareCorners || u.Font != gwmTahoma {
		t.Fatalf("ui = %+v", u)
	}
	tok, sk := retroTinted("win98", p)
	if sk == nil || tok.surface != p.Background || tok == gwmRetroSets["win98"] {
		t.Fatalf("tokens not tinted: %+v", tok)
	}
	if sk.menuHi.Mix(p.Primary, 0) == w3Skins["win98"].menuHi {
		t.Errorf("menu highlight kept navy")
	}

	b := &App{settingsTree: map[string]any{"themeConfig": map[string]any{"lightTheme": "paper",
		"styles": map[string]any{"paper": map[string]any{"square": true, "font": "Menlo"}}}}}
	if b.retroName(false) != "" {
		t.Fatal("square-only style is not retro")
	}
	if _, u := b.tcPalette(false); u == nil || !u.SquareCorners || u.Font != "Menlo" {
		t.Fatalf("ui = %+v", u)
	}
	// A built-in retro scheme stays itself and untinted.
	c := &App{settingsTree: map[string]any{"themeConfig": map[string]any{"lightTheme": "win98"}}}
	if c.retroName(false) != "win98" || c.retroCustom(false) {
		t.Fatal("win98 itself")
	}
}
