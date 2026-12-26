// GET /api/workspaces/:id/favicon (server.ts getWorkspaceFavicon): the
// project's own icon, a favicon or app icon at a usual place, else the one
// index.html (or a root route) links. Answers {dataUrl}, null when there is
// none.
//
// Node's regexes run case-insensitively without the u flag, so only ASCII
// letters fold; Go matches against an ASCII-lowered copy instead of (?i),
// which would also fold U+017F and U+212A. LINK's lookaheads are spelled
// out: a greedy [^>]* before the href means the last href= before the tag's
// first '>' wins, and its value may run past that '>'. JS's \s is the
// Unicode whitespace set. Inputs Go would read differently defer: a
// relative workspace path (Node resolves it against its own cwd) and a
// source file that is not valid UTF-8 (Node decodes it with U+FFFD per
// maximal subpart).
package workspaces

import (
	"encoding/base64"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/router"
)

var faviconMIME = map[string]string{
	".svg":  "image/svg+xml",
	".ico":  "image/x-icon",
	".png":  "image/png",
	".jpg":  "image/jpeg",
	".jpeg": "image/jpeg",
	".webp": "image/webp",
}

var faviconCandidates = []string{
	"favicon.svg", "favicon.ico", "favicon.png",
	"public/favicon.svg", "public/favicon.ico", "public/favicon.png",
	"app/favicon.ico", "app/favicon.png", "app/icon.svg", "app/icon.png", "app/icon.ico",
	"src/favicon.ico", "src/favicon.svg",
	"src/app/favicon.ico", "src/app/icon.svg", "src/app/icon.png",
	"assets/icon.svg", "assets/icon.png", "assets/logo.svg", "assets/logo.png",
	".idea/icon.svg",
}

var faviconSources = []string{
	"index.html", "public/index.html", "src/index.html",
	"app/routes/__root.tsx", "src/routes/__root.tsx", "app/root.tsx", "src/root.tsx",
}

// jsSpace is JS's \s.
const jsSpace = `[\t\n\x{0B}\f\r \x{A0}\x{1680}\x{2000}-\x{200A}\x{2028}\x{2029}\x{202F}\x{205F}\x{3000}\x{FEFF}]`

// The patterns run on an ASCII-lowered copy (see the package comment).
var (
	favLinkOpen = lazyre.New(`<link`)
	favLinkRel  = lazyre.New(`rel=["'](?:icon|shortcut icon)["']`)
	favLinkHref = lazyre.New(`^href=["']([^"'?#]+)`)
	favRunRel   = lazyre.New(`\brel` + jsSpace + `*:` + jsSpace + `*["'](?:icon|shortcut icon)["']`)
	favRunHref  = lazyre.New(`\bhref` + jsSpace + `*:` + jsSpace + `*["']([^"'?#]+)`)
	favScheme   = lazyre.New(`^[a-z]+:`)
)

func asciiLower(s string) string {
	b := []byte(s)
	for i, c := range b {
		if 'A' <= c && c <= 'Z' {
			b[i] = c + 32
		}
	}
	return string(b)
}

func isWordByte(c byte) bool {
	return c == '_' || '0' <= c && c <= '9' || 'a' <= c && c <= 'z' || 'A' <= c && c <= 'Z'
}

// wordStart is \b before a word character at i.
func wordStart(s string, i int) bool { return i == 0 || !isWordByte(s[i-1]) }

// linkHref is LINK.exec(src)?.[1]; "" when it does not match.
func linkHref(src string) string {
	low := asciiLower(src)
	for _, m := range favLinkOpen.FindAllStringIndex(low, -1) {
		after := m[1]
		// <link\b
		if after < len(low) && isWordByte(low[after]) {
			continue
		}
		gt := strings.IndexByte(low[after:], '>')
		if gt < 0 {
			continue
		}
		region := low[after : after+gt]
		rel := false
		for _, r := range favLinkRel.FindAllStringIndex(region, -1) {
			if wordStart(low, after+r[0]) {
				rel = true
				break
			}
		}
		if !rel {
			continue
		}
		// The greedy [^>]* tries the rightmost href= first.
		for p := len(region) - 1; p >= 0; p-- {
			if !strings.HasPrefix(region[p:], "href=") || !wordStart(low, after+p) {
				continue
			}
			if loc := favLinkHref.FindStringSubmatchIndex(low[after+p:]); loc != nil && loc[0] == 0 {
				return src[after+p+loc[2] : after+p+loc[3]]
			}
		}
	}
	return ""
}

// runHref is the root-route lookup: the first '}'-run whose rel is an icon,
// and that run's first href.
func runHref(src string) string {
	for _, run := range strings.Split(src, "}") {
		low := asciiLower(run)
		if !favRunRel.MatchString(low) {
			continue
		}
		if loc := favRunHref.FindStringSubmatchIndex(low); loc != nil {
			return run[loc[2]:loc[3]]
		}
	}
	return ""
}

// jsTrim is String.prototype.trim.
func jsTrim(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch r {
		case '\t', '\n', 0x0B, '\f', '\r', ' ', 0xA0, 0x1680, 0x2028, 0x2029, 0x202F, 0x205F, 0x3000, 0xFEFF:
			return true
		}
		return r >= 0x2000 && r <= 0x200A
	})
}

// faviconRead is getWorkspaceFavicon's read(rel).
func faviconRead(root, rel string) string {
	file := rel
	switch {
	case runtime.GOOS == "windows" && rel != "" && os.IsPathSeparator(rel[0]):
		// path.win32.resolve: a rooted path takes the root's drive.
		file = filepath.VolumeName(root) + filepath.Clean(rel)
	case !filepath.IsAbs(rel):
		file = filepath.Join(root, rel)
	default:
		file = filepath.Clean(rel)
	}
	if file != root && !strings.HasPrefix(file, root+string(filepath.Separator)) {
		return ""
	}
	mime := faviconMIME[strings.ToLower(jsExtname(file))]
	if mime == "" {
		return ""
	}
	st, err := os.Stat(file)
	if err != nil || !st.Mode().IsRegular() || st.Size() == 0 || st.Size() > 512*1024 {
		return ""
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return ""
	}
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func (s *Service) favicon(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	db := s.db()
	if db == nil {
		return errDefer
	}
	ws, err := byID(r.Context(), db, router.Param(r, "id"))
	if err != nil {
		return err
	}
	answer := func(url string) error {
		var v any
		if url != "" {
			v = url
		}
		httpx.JSON(w, r, 200, obj("dataUrl", v))
		return nil
	}
	if ws == nil || ws.RemoteHostID() != "" {
		return answer("")
	}
	if !filepath.IsAbs(ws.Path()) {
		return errDefer
	}
	if _, err := os.Stat(ws.Path()); err != nil {
		return answer("")
	}
	root := filepath.Clean(ws.Path())
	if runtime.GOOS == "windows" && strings.HasPrefix(root, `\\`) && filepath.VolumeName(root) == root {
		// path.resolve keeps a share's root separator, so Node's
		// root + sep check never holds there: nothing is found.
		root += `\`
	}
	for _, rel := range faviconCandidates {
		if url := faviconRead(root, filepath.FromSlash(rel)); url != "" {
			return answer(url)
		}
	}
	for _, rel := range faviconSources {
		raw, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
		if err != nil {
			continue
		}
		if !utf8.Valid(raw) {
			return errDefer
		}
		src := string(raw)
		href := linkHref(src)
		if href == "" {
			href = runHref(src)
		}
		if href == "" || favScheme.MatchString(asciiLower(href)) {
			continue
		}
		clean := strings.TrimPrefix(jsTrim(href), "/")
		// A colon (a drive, a stream) or a UNC start is left to Node;
		// either separator is one, as in path.win32.
		if runtime.GOOS == "windows" && (strings.Contains(clean, ":") ||
			len(clean) >= 2 && os.IsPathSeparator(clean[0]) && os.IsPathSeparator(clean[1])) {
			return errDefer
		}
		dir := filepath.Dir(filepath.FromSlash(rel))
		for _, p := range []string{filepath.Join("public", clean), filepath.Join(dir, clean), clean} {
			if p == "" {
				p = "."
			}
			if url := faviconRead(root, p); url != "" {
				return answer(url)
			}
		}
	}
	return answer("")
}
