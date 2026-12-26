package app

// The change breakdown (after T3Code #26566): hovering a change's +N −N
// shows how much of it is code, tests, test support (mocks, fixtures,
// snapshots), generated files (lockfiles, build output) and docs, so a
// reviewer sees how much of a change is logic. Files are sorted by their
// path alone, by common naming conventions (T3Code's changedFileKind).

import (
	"strconv"
	"strings"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// The kinds, in the order the breakdown lists them.
const (
	chgCode = iota
	chgTests
	chgMocks
	chgGenerated
	chgDocs
	chgKinds
)

var chgGeneratedFiles = map[string]bool{
	"bun.lock": true, "bun.lockb": true, "cargo.lock": true, "composer.lock": true, "deno.lock": true,
	"flake.lock": true, "gemfile.lock": true, "go.sum": true, "gradle.lockfile": true, "mix.lock": true,
	"npm-shrinkwrap.json": true, "package-lock.json": true, "packages.lock.json": true, "pipfile.lock": true,
	"pnpm-lock.yaml": true, "podfile.lock": true, "poetry.lock": true, "pubspec.lock": true, "uv.lock": true,
	"yarn.lock": true,
}

var (
	chgGeneratedName = lazyre.New(`(\.generated\.|\.gen\.|\.g\.dart$|\.pb\.go$|_pb2(_grpc)?\.py$|\.pb\.(cc|h)$|\.min\.(js|css)$|\.(js|css)\.map$)`)
	chgGeneratedDirs = map[string]bool{"__generated__": true, "_generated": true, "generated": true}
	chgMockName      = lazyre.New(`(\.snap$|\.(mocks?|fixtures?|stubs?|fakes?)\.[^.]+$|^(mocks?|fixtures?|stubs?|fakes?)([-_.A-Z]|$))`)
	chgMockDirs      = map[string]bool{"__fixtures__": true, "__mocks__": true, "__snapshots__": true, "fakes": true, "fixture": true,
		"fixtures": true, "mock": true, "mocks": true, "stubs": true, "testdata": true}
	chgTestName = lazyre.New(`(?i)(\.(test|spec|e2e|eval|stories)\.[^.]+$|_(test|spec)\.[^.]+$|^test_.+\.py$|^conftest\.py$|^(vitest|jest)\.setup\.[^.]+$)`)
	// Case-sensitive: FooTest.java is a test class, Latest.java is not.
	chgClassTestName = lazyre.New(`(Tests?|Spec)\.(java|kt|kts|scala|groovy|cs|php|swift|m)$`)
	chgTestDirs      = map[string]bool{"__tests__": true, "__test__": true, "cypress": true, "e2e": true, "evals": true,
		"spec": true, "specs": true, "test": true, "tests": true}
	chgDocsName = lazyre.New(`(?i)\.(md|mdx|markdown|rst|adoc|txt)$`)
	// Plain-text files that tools read as config or input, not prose.
	chgNotDocsName = lazyre.New(`(?i)^(requirements.*|constraints.*|CMakeLists|robots|llms)\.txt$`)
)

// chgKindOf sorts a changed file by its path.
func chgKindOf(path string) int {
	segs := strings.Split(strings.ReplaceAll(path, `\`, "/"), "/")
	name := segs[len(segs)-1]
	inDir := func(set map[string]bool) bool {
		for _, d := range segs[:len(segs)-1] {
			if set[strings.ToLower(d)] {
				return true
			}
		}
		return false
	}
	switch {
	case chgGeneratedFiles[strings.ToLower(name)] || chgGeneratedName.MatchString(name) || inDir(chgGeneratedDirs):
		return chgGenerated
	case chgMockName.MatchString(name) || inDir(chgMockDirs):
		return chgMocks
	case chgTestName.MatchString(name) || chgClassTestName.MatchString(name) || inDir(chgTestDirs):
		return chgTests
	case chgDocsName.MatchString(name) && !chgNotDocsName.MatchString(name):
		return chgDocs
	}
	return chgCode
}

// chgBreakdown is the lines added and removed per kind.
type chgBreakdown [chgKinds]struct{ add, del int }

// chgSummarize sums files' lines by kind.
func chgSummarize(files []hdcChangedFile) (b chgBreakdown) {
	for _, f := range files {
		k := chgKindOf(f.path)
		b[k].add += f.add
		b[k].del += f.del
	}
	return b
}

// mixed reports whether more than one kind changed: one kind alone says
// nothing the totals do not.
func (b *chgBreakdown) mixed() bool {
	n := 0
	for _, k := range b {
		if k.add > 0 || k.del > 0 {
			n++
		}
	}
	return n > 1
}

// chgKindLabel is a kind's name in the breakdown.
func chgKindLabel(k int) string {
	switch k {
	case chgTests:
		return i18n.T("artifactsUi.changeKind.tests", "Tests")
	case chgMocks:
		return i18n.T("artifactsUi.changeKind.mocks", "Mocks")
	case chgGenerated:
		return i18n.T("artifactsUi.changeKind.generated", "Generated")
	case chgDocs:
		return i18n.T("artifactsUi.changeKind.docs", "Docs")
	}
	return i18n.T("artifactsUi.changeKind.code", "Code")
}

// chgBreakdownGrid is the tooltip's grid: a row per kind that changed,
// then the total under a rule; the counts line up in their columns.
func chgBreakdownGrid(c *ui.Context, p *theme.Palette, b chgBreakdown, add, del int) {
	addW, delW := len(strconv.Itoa(add))+1, len(strconv.Itoa(del))+1
	for _, k := range b {
		addW, delW = max(addW, len(strconv.Itoa(k.add))+1), max(delW, len(strconv.Itoa(k.del))+1)
	}
	adv := artMonoAdvance() * textXs / artCodeSize
	// a zero reads muted: only a kind's real changes take colour
	tint := func(n int, col ui.Color) ui.Color {
		if n == 0 {
			return p.MutedForeground.Alpha(.6)
		}
		return col
	}
	row := func(key any, label string, a, d int, weight int) {
		ui.Row(c.Key(key)).Gap(13).AlignItems(ui.Baseline).Children(func() {
			ui.Text(c, label).FontSize(textXs).LineHeight(lhXs).FontWeight(weight).TextColor(p.PopoverForeground).NoWrap().MinWidth(58).TextAlign(ui.Start)
			ui.Text(c, "+"+strconv.Itoa(a)).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").
				TextColor(tint(a, msgGreen(p))).NoWrap().Width(float32(addW)*adv + 1).TextAlign(ui.End)
			ui.Text(c, "−"+strconv.Itoa(d)).Font(theme.FontMono).FontSize(textXs).LineHeight(lhXs).FontFeatures("tnum").
				TextColor(tint(d, msgRed(p))).NoWrap().Width(float32(delW)*adv + 1).TextAlign(ui.End)
		})
	}
	ui.Column(c.Key("chg-grid")).Gap(3.25).Padding(1.625, 0).Children(func() {
		for k, v := range b {
			if v.add > 0 || v.del > 0 {
				row(k, chgKindLabel(k), v.add, v.del, 400)
			}
		}
		ui.Box(c).FillWidth().Height(1).Background(p.Border)
		row("total", i18n.T("artifactsUi.changeKind.total", "Total"), add, del, 500)
	})
}
