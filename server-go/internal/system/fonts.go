package system

import (
	"bytes"
	"context"
	"net/http"
	"os"
	"os/exec"
	"runtime"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/text/collate"
	"golang.org/x/text/language"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// fontCollator is localeCompare (ICU root order).
var fontCollator = collate.New(language.Und)

// fontsTimeout bounds the platform command (font-list has none; a hung
// command leaves the request to Node).
const fontsTimeout = 30 * time.Second

// darwinJXA is font-list's darwin/fontlist.m (NSFontManager's
// availableFontFamilies, one per line) in JavaScript for Automation, so no
// bundled binary is needed.
const darwinJXA = `ObjC.import("AppKit"); $.NSFontManager.sharedFontManager.availableFontFamilies.js.map(function (s) { return s.js }).join("\n")`

// winScript is font-list's win32/getByPowerShell.js command.
const winScript = `chcp 65001|Out-Null;Add-Type -AssemblyName PresentationCore;$families=[Windows.Media.Fonts]::SystemFontFamilies;foreach($family in $families){$name='';if(!$family.FamilyNames.TryGetValue([Windows.Markup.XmlLanguage]::GetLanguage('zh-cn'),[ref]$name)){$name=$family.FamilyNames[[Windows.Markup.XmlLanguage]::GetLanguage('en-us')]}echo $name}`

func helperEnv(base []string) []string {
	out := make([]string, 0, len(base))
	for _, kv := range base {
		if !strings.HasPrefix(kv, "__CFBundleIdentifier=") {
			out = append(out, kv)
		}
	}
	return out
}

func run(ctx context.Context, name string, args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(ctx, fontsTimeout)
	defer cancel()
	var out bytes.Buffer
	cmd := exec.CommandContext(ctx, name, args...)
	if runtime.GOOS == "darwin" {
		cmd.Env = helperEnv(os.Environ())
	}
	cmd.Stdout = &out
	if err := cmd.Run(); err != nil {
		return "", false
	}
	return out.String(), true
}

// platformFamilies is the platform getter of font-list's getFonts. Where
// Node would fall back to another source (system_profiler on macOS, VBS on
// Windows, the fc-list2 error on Linux) the request is left to Node.
func platformFamilies(ctx context.Context) ([]string, bool) {
	var lines []string
	switch runtime.GOOS {
	case "darwin":
		out, ok := run(ctx, "/usr/bin/osascript", "-l", "JavaScript", "-e", darwinJXA)
		if !ok {
			return nil, false
		}
		// getByExecFile: unique lines, without empties and "iconfont".
		for _, l := range strings.Split(out, "\n") {
			if l != "" && l != "iconfont" {
				lines = append(lines, l)
			}
		}
	case "linux":
		if _, err := exec.LookPath("fc-list"); err != nil {
			return nil, false
		}
		out, ok := run(ctx, "fc-list", "-f", `%{family[0]}\n`)
		if !ok {
			return nil, false
		}
		for _, l := range strings.Split(out, "\n") {
			if l != "" {
				lines = append(lines, l)
			}
		}
	case "windows":
		out, ok := runWindowsShell(ctx, `chcp 65001|powershell -command "`+winScript+`"`)
		if !ok {
			return nil, false
		}
		for _, l := range strings.Split(out, "\n") {
			if l = jsonx.TrimJS(l); l != "" {
				lines = append(lines, l)
			}
		}
	default:
		return nil, false
	}
	if len(lines) == 0 {
		return nil, false
	}
	return unique(lines), true
}

func unique(list []string) []string {
	seen := map[string]bool{}
	out := list[:0:0]
	for _, s := range list {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	return out
}

// escapedUnicode is standardize's /\\u([\da-f]{4})/gi.
var escapedUnicode = lazyre.New(`(?i)\\u[0-9a-f]{4}`)

// cleanFont is one name through font-list's standardize (quoted when it
// has whitespace, parentheses or a plus) and then the route's
// replace(/^["']|["']$/g, ”). ok=false for a name with a \uXXXX escape,
// which standardize decodes as UTF-16 code units.
func cleanFont(name string) (string, bool) {
	if escapedUnicode.MatchString(name) {
		return "", false
	}
	if !strings.HasPrefix(name, `"`) && strings.ContainsFunc(name, func(r rune) bool {
		return jsonx.IsJSSpace(r) || r == '(' || r == ')' || r == '+'
	}) {
		name = `"` + name + `"`
	}
	quote := func(c byte) bool { return c == '"' || c == '\'' }
	start, end := 0, len(name)
	if end > 0 && quote(name[0]) {
		start = 1
	}
	if end > start && quote(name[end-1]) {
		end--
	}
	return name[start:end], true
}

// sortFonts is sort((a, b) => a.localeCompare(b)), stable as V8's sort.
func sortFonts(list []string) {
	sort.SliceStable(list, func(i, j int) bool { return fontCollator.CompareString(list[i], list[j]) < 0 })
}

// fonts is GET /api/system/fonts.
func (s *Service) fonts(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	if s.Families == nil {
		return httpx.DeferBecause("no font source")
	}
	names, ok := s.Families(r.Context())
	if !ok {
		// font-list's fallback (system_profiler, VBS) is Node's (G437).
		return httpx.DeferBecause("font lookup")
	}
	list := make([]string, 0, len(names))
	for _, n := range names {
		c, ok := cleanFont(n)
		if !ok {
			return httpx.DeferBecause("font name escape")
		}
		list = append(list, c)
	}
	sortFonts(list)
	arr := make([]any, len(list))
	for i, f := range list {
		arr[i] = f
	}
	out := jsonx.NewObject()
	out.Set("fonts", arr)
	httpx.JSON(w, r, 200, out)
	return nil
}
