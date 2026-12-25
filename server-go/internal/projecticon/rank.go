// Package projecticon is electron/herdr/project-icon.ts: a workspace's own
// logo, found in its folder, for the card on the Agents screen in place of
// the name's first letter (GET /api/herdr/workspace-icons).
//
// The folder is the git checkout its panes are in. Every image tracked
// there (git ls-files; a shallow walk where there is no git) is ranked by
// where it is and what it is called. The best few are decoded, the wide
// ones (wordmarks) and the tiny ones sink, and the winner comes back as a
// small square PNG. A pane on another of herdr-core's machines has its
// folder read through hc's machine.exec.
package projecticon

import (
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// IconPx is ICON_PX: the edge of the PNG sent.
const IconPx = 96

var (
	imageRe = lazyre.New(`(?i)\.(png|svg|ico|jpe?g|webp)$`)
	// skipDir is SKIP_DIR: folders whose images are never the project's logo.
	skipDir = lazyre.New(`^(node_modules|vendor|vendors|third_party|third-party|thirdparty|deps|external|pods|carthage|\.git|\.next|\.nuxt|\.svelte-kit|\.turbo|\.cache|dist|out|target|coverage|deriveddata|tmp|temp|__fixtures__|fixtures?|testdata|test|tests|__tests__|e2e|spec|specs|__snapshots__|snapshots|mocks?|__mocks__|examples?|samples?|demos?|screenshots?|playground|benchmarks?|locales?|i18n|emoji|emojis|flags|avatars?|stickers?|wallpapers?|backgrounds?|textures?|sprites?|fonts?|node|site-packages|\.venv|venv)$`)
	// artDir is ART_DIR: folders that hold a project's own artwork.
	artDir = lazyre.New(`^(public|static|assets|asset|build|buildresources|resources|res|app|images|image|img|imgs|media|branding|brand|logo|logos|icon|icons|art|artwork|\.github|docs|doc|web|www|site|src-tauri|electron)$`)

	scaleSuffix = lazyre.New(`@\dx$`)
	stemOnce    = lazyre.New(`[-_.]?(\d+x\d+|\d{2,4}(px)?|x?x?x?hdpi|mdpi|ldpi|dark|light|white|black|color|colour|mono|default|round|rounded|square|filled|transparent|bg|nobg|original|full|large|small)$`)
	stemTwice   = lazyre.New(`[-_.]?(\d+x\d+|\d{2,4}(px)?|dark|light|white|black|color|colour|mono|default|round|rounded|square|filled|transparent)$`)
	nameSeps    = lazyre.New(`[-_ .]`)

	reAppIconStem = lazyre.New(`^(app)?icon`)
	reDarkTinted  = lazyre.New(`(dark|tinted)`)
	reAppIcon     = lazyre.New(`^app[-_ ]?icon$`)
	reLogoMark    = lazyre.New(`^logo[-_ ]?(mark|icon|symbol|square|only)$`)
	reMark        = lazyre.New(`^(mark|symbol)$`)
	reIconOnly    = lazyre.New(`^icon[-_ ]?(only|mark)$`)
	reLauncher    = lazyre.New(`^ic_launcher$`)
	reChrome      = lazyre.New(`^android-chrome$`)
	reLogoDash    = lazyre.New(`^logo[-_ ]`)
	reWordy       = lazyre.New(`(text|word|type|full|horizontal|banner|wide|long|name|lockup)`)
	reIconLogo    = lazyre.New(`(icon|logo)`)
	reForeground  = lazyre.New(`^ic_launcher_foreground$`)
	reSizedName   = lazyre.New(`^(icon)?[-_]?$`)
	reDigits      = lazyre.New(`\d{2,4}`)
	reSize        = lazyre.New(`(?i)(\d{2,4})(?:x\d+)?(?:@(\d)x)?\.[a-z]+$`)
)

// jsLen is a string's .length (UTF-16 code units).
func jsLen(s string) int { return len(utf16.Encode([]rune(s))) }

// stem is a name without its size or density suffixes: "icon-256@2x" → "icon".
func stem(base string) string {
	s := strings.ToLower(base)
	s = imageRe.ReplaceAllString(s, "")
	s = scaleSuffix.ReplaceAllString(s, "")
	s = stemOnce.ReplaceAllString(s, "")
	return stemTwice.ReplaceAllString(s, "")
}

// nameForms is how a project's name may be written in a file name.
func nameForms(project string) []string {
	p := strings.ToLower(project)
	var forms []string
	for _, f := range []string{p, nameSeps.ReplaceAllString(p, ""), nameSeps.ReplaceAllString(p, "-"), nameSeps.ReplaceAllString(p, "_")} {
		if !slices.Contains(forms, f) && jsLen(f) >= 2 {
			forms = append(forms, f)
		}
	}
	return forms
}

// extname is path.extname: "" for a dot file's name alone.
func extname(file string) string {
	i := strings.LastIndexByte(file, '.')
	if i <= 0 {
		return ""
	}
	return file[i:]
}

// RankIconPath is rankIconPath: how likely a path (relative,
// `/`-separated) is the project's logo, false when it can't be. project is
// the folder's name.
func RankIconPath(rel, project string) (int, bool) {
	if !imageRe.MatchString(rel) {
		return 0, false
	}
	parts := strings.Split(rel, "/")
	file := parts[len(parts)-1]
	dirs := make([]string, 0, len(parts)-1)
	for _, d := range parts[:len(parts)-1] {
		dirs = append(dirs, strings.ToLower(d))
	}
	if slices.ContainsFunc(dirs, func(d string) bool { return skipDir.MatchString(d) || strings.HasPrefix(d, ".") && d != ".github" }) {
		return 0, false
	}
	ext := strings.ToLower(extname(file))
	s := stem(file)
	names := nameForms(project)
	anyName := func(f func(n string) bool) bool { return slices.ContainsFunc(names, f) }
	inAppIconSet := slices.ContainsFunc(dirs, func(d string) bool { return strings.HasSuffix(d, ".appiconset") })
	inIconComposer := slices.ContainsFunc(dirs, func(d string) bool { return strings.HasSuffix(d, ".icon") })
	inMipmap := slices.ContainsFunc(dirs, func(d string) bool { return strings.HasPrefix(d, "mipmap") })
	// An icon set (lucide, flags, file types…) is many small pictures of
	// other things: inside an icons/ folder only the app's own names count.
	inIconsDir := slices.ContainsFunc(dirs, func(d string) bool { return d == "icons" || d == "icon" })
	hasName := func(n string) bool { return strings.Contains(s, n) }

	var score int
	switch {
	case inAppIconSet:
		score = 92
		if reAppIconStem.MatchString(s) {
			score += 2
		}
		if reDarkTinted.MatchString(strings.ToLower(file)) {
			score -= 2
		}
	case inIconComposer:
		score = 84
		if anyName(hasName) {
			score = 90
		}
	case reAppIcon.MatchString(s):
		score = 90
	case slices.Contains(names, s):
		score = 86
	case anyName(func(n string) bool {
		return s == n+"-icon" || s == n+"_icon" || s == n+"icon" || s == n+"-logo" || s == n+"_logo" || s == n+"logo"
	}):
		score = 88
	case s == "logo" || reLogoMark.MatchString(s) || reMark.MatchString(s):
		score = 85
	case s == "icon" || s == "app" || reIconOnly.MatchString(s):
		score = 82
	case inMipmap && reLauncher.MatchString(s):
		score = 80
	case s == "favicon" || s == "apple-touch-icon" || reChrome.MatchString(s):
		score = 72
	case reLogoDash.MatchString(s) && !reWordy.MatchString(s):
		score = 66
	case anyName(func(n string) bool { return strings.HasPrefix(s, n) }) && reIconLogo.MatchString(s):
		score = 70
	case reForeground.MatchString(s):
		score = 55
	// A browser extension's or a web app's sizes: icons/128.png.
	case inIconsDir && reSizedName.MatchString(s) && reDigits.MatchString(file):
		score = 82
	default:
		return 0, false
	}

	if inIconsDir && !inAppIconSet && score < 82 && !anyName(hasName) {
		return 0, false
	}

	// Near the top, or in a folder for artwork; a picture deep in a module
	// is more likely one of its own.
	depth := len(dirs)
	score -= max(0, depth-1) * 3
	if depth == 0 {
		score += 6
	} else if artDir.MatchString(dirs[0]) || slices.ContainsFunc(dirs, func(d string) bool { return d == "src-tauri" || d == "build" }) {
		score += 4
	}
	// A folder named for the project's own app or the project, over a module's.
	if slices.ContainsFunc(dirs, func(d string) bool { return slices.Contains(names, d) }) {
		score += 2
	}

	switch ext {
	case ".svg":
		score += 2
	case ".ico":
		score -= 4
	case ".jpg", ".jpeg":
		score -= 8
	}
	// The bigger of a set of sizes (icon-1024 over icon-16).
	if m := reSize.FindStringSubmatch(file); m != nil {
		px, _ := strconv.Atoi(m[1])
		if m[2] != "" {
			k, _ := strconv.Atoi(m[2])
			px *= k
		}
		switch {
		case px >= 512:
			score += 2
		case px >= 128:
			score++
		case px < 48:
			score -= 3
		}
	}
	return score, true
}

// Candidate is IconCandidate.
type Candidate struct {
	Rel   string
	Score int
}

// RankIconPaths is rankIconPaths: the paths most likely the logo, best first.
func RankIconPaths(files []string, project string, keep int) []Candidate {
	var ranked []Candidate
	for _, rel := range files {
		if score, ok := RankIconPath(rel, project); ok {
			ranked = append(ranked, Candidate{rel, score})
		}
	}
	slices.SortStableFunc(ranked, func(a, b Candidate) int {
		if a.Score != b.Score {
			return b.Score - a.Score
		}
		return jsLen(a.Rel) - jsLen(b.Rel)
	})
	if len(ranked) > keep {
		ranked = ranked[:keep]
	}
	return ranked
}

// tooWide is a root that is no project: home, /, or a folder home is in.
func tooWide(root, home string) bool {
	norm := func(p string) string {
		p = path.Clean(strings.ReplaceAll(p, `\`, "/"))
		p = strings.TrimRight(p, "/")
		return p
	}
	r := norm(root)
	if r == "" {
		r = "/"
	}
	if r == "/" || len(r) == 2 && r[1] == ':' && (r[0]|0x20) >= 'a' && (r[0]|0x20) <= 'z' {
		return true
	}
	if home == "" {
		return false
	}
	h := norm(home)
	return r == h || strings.HasPrefix(h, r+"/")
}
