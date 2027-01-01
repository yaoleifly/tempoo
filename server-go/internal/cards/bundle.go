package cards

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"html"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/yetone/alma/server-go/internal/genui"
)

const (
	// MaxHTMLBytes is the maximum HTML size allowed for a card (2 MiB).
	MaxHTMLBytes = 2 << 20
	// MaxBundleBytes is the maximum total size of HTML plus all assets (15 MiB).
	MaxBundleBytes = 15 << 20
	// MaxAssets is the maximum number of companion assets per card.
	MaxAssets = 32
)

// BundledAsset holds one resolved companion asset ready for local snapshot or
// remote upload.
type BundledAsset struct {
	Name   string
	MIME   string
	SHA256 string
	Data   []byte
}

// Bundle is a normalized HTML fragment plus its deduplicated local assets.
type Bundle struct {
	HTML        string
	Assets      []BundledAsset
	CoverAsset  string
	ContentHash string
	TotalBytes  int64
}

var allowedAssetMIME = map[string]string{
	".png":   "image/png",
	".jpg":   "image/jpeg",
	".jpeg":  "image/jpeg",
	".gif":   "image/gif",
	".webp":  "image/webp",
	".avif":  "image/avif",
	".svg":   "image/svg+xml",
	".mp3":   "audio/mpeg",
	".wav":   "audio/wav",
	".ogg":   "audio/ogg",
	".m4a":   "audio/mp4",
	".mp4":   "video/mp4",
	".webm":  "video/webm",
	".json":  "application/json",
	".csv":   "text/csv; charset=utf-8",
	".woff2": "font/woff2",
	".woff":  "font/woff",
	".ttf":   "font/ttf",
}

var coverExts = map[string]bool{
	".png":  true,
	".jpg":  true,
	".jpeg": true,
	".webp": true,
	".gif":  true,
}

var (
	reAttrRef   = regexp.MustCompile(`(?i)\b(src|poster)\s*=\s*(?:"([^"]*)"|'([^']*)')`)
	reCSSURLRef = regexp.MustCompile(`(?i)url\(\s*(?:"([^"]*)"|'([^']*)'|([^)\s'"]+))\s*\)`)
	reAssetHref = regexp.MustCompile(`\./assets/([a-zA-Z0-9._-]+)`)
)

func validAssetName(name string) bool {
	if name == "" || len(name) > 160 || strings.Contains(name, "..") || strings.ContainsAny(name, `/\`) {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		if !((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func sanitizeBasename(name string) string {
	base := filepath.Base(name)
	var b strings.Builder
	for _, r := range base {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	s := strings.Trim(b.String(), ".")
	if s == "" {
		return "asset"
	}
	if len(s) > 80 {
		ext := filepath.Ext(s)
		s = s[:80-len(ext)] + ext
	}
	return s
}

func isBlockedSensitivePath(abs string) bool {
	clean := filepath.Clean(abs)
	if real, err := filepath.EvalSymlinks(clean); err == nil {
		clean = real
	}
	slash := strings.ToLower(filepath.ToSlash(clean))
	base := strings.ToLower(filepath.Base(clean))

	// Never bundle hidden credential files or dotfiles.
	if strings.HasPrefix(base, ".env") || base == ".netrc" || base == ".npmrc" || base == ".pypirc" ||
		base == "id_rsa" || base == "id_ed25519" || base == "id_ecdsa" || base == "credentials" {
		return true
	}

	home, _ := os.UserHomeDir()
	if home != "" {
		if realHome, err := filepath.EvalSymlinks(home); err == nil {
			home = realHome
		}
		hSlash := strings.ToLower(filepath.ToSlash(filepath.Clean(home)))
		blockedHome := []string{
			hSlash + "/.ssh",
			hSlash + "/.aws",
			hSlash + "/.gnupg",
			hSlash + "/.kube",
			hSlash + "/.config/gh",
			hSlash + "/.config/alma/selfies",
			hSlash + "/library/keychains",
		}
		for _, prefix := range blockedHome {
			if slash == prefix || strings.HasPrefix(slash, prefix+"/") {
				return true
			}
		}
	}
	for _, sys := range []string{"/etc", "/private/etc", "/var/db", "/proc", "/sys"} {
		if slash == sys || strings.HasPrefix(slash, sys+"/") {
			return true
		}
	}
	return false
}

func isInsideDir(path, dir string) bool {
	if dir == "" {
		return false
	}
	rel, err := filepath.Rel(dir, path)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel)
}

func canonicalDir(dir string) string {
	if dir == "" {
		return ""
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return ""
	}
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		return real
	}
	return abs
}

func canonicalFile(p string) (string, error) {
	if p == "" || strings.ContainsRune(p, 0) {
		return "", errors.New("invalid path")
	}
	if strings.HasPrefix(p, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			p = filepath.Join(home, p[2:])
		}
	}
	abs, err := filepath.Abs(p)
	if err != nil {
		return "", err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	return real, nil
}

// BundleFromHTML parses an HTML fragment, safely resolves any referenced local
// media assets (relative to htmlDir, in explicit extraAssets, or inside temp
// directories), copies their bytes into the bundle, and rewrites references to
// `./assets/<hash>-<name>`.
func BundleFromHTML(rawHTML, htmlDir string, extraAssets []string) (*Bundle, error) {
	if len(rawHTML) == 0 {
		return nil, errors.New("empty html")
	}
	if len(rawHTML) > MaxHTMLBytes {
		return nil, fmt.Errorf("html exceeds %d MB limit", MaxHTMLBytes>>20)
	}

	rootDir := canonicalDir(htmlDir)
	tempRoots := []string{}
	for _, cand := range []string{os.TempDir(), "/tmp", "/private/tmp"} {
		if c := canonicalDir(cand); c != "" {
			tempRoots = append(tempRoots, c)
		}
	}

	// Explicit --asset allowlist: map canonical path & lowercase basename -> canonical path.
	explicitByPath := map[string]string{}
	explicitByBase := map[string]string{}
	explicitOrder := []string{}
	for _, raw := range extraAssets {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		real, err := canonicalFile(raw)
		if err != nil {
			return nil, fmt.Errorf("asset not found: %s", raw)
		}
		if isBlockedSensitivePath(real) {
			return nil, fmt.Errorf("asset path not allowed: %s", filepath.Base(real))
		}
		ext := strings.ToLower(filepath.Ext(real))
		if _, ok := allowedAssetMIME[ext]; !ok {
			return nil, fmt.Errorf("unsupported asset type: %s", ext)
		}
		if _, seen := explicitByPath[real]; !seen {
			explicitByPath[real] = real
			explicitOrder = append(explicitOrder, real)
			base := strings.ToLower(filepath.Base(real))
			if _, exists := explicitByBase[base]; !exists {
				explicitByBase[base] = real
			}
		}
	}

	byRealPath := map[string]BundledAsset{}
	assets := []BundledAsset{}
	totalBytes := int64(len(rawHTML))
	coverAsset := ""
	var bundleErr error

	addAsset := func(real string) (string, bool) {
		if existing, ok := byRealPath[real]; ok {
			return "./assets/" + existing.Name, true
		}
		if isBlockedSensitivePath(real) {
			return "", false
		}
		ext := strings.ToLower(filepath.Ext(real))
		mimeType, ok := allowedAssetMIME[ext]
		if !ok {
			return "", false
		}
		st, err := os.Stat(real)
		if err != nil || !st.Mode().IsRegular() {
			return "", false
		}
		if len(assets) >= MaxAssets {
			bundleErr = fmt.Errorf("too many assets (max %d)", MaxAssets)
			return "", false
		}
		if totalBytes+st.Size() > MaxBundleBytes {
			bundleErr = fmt.Errorf("card bundle exceeds %d MB limit", MaxBundleBytes>>20)
			return "", false
		}
		data, err := os.ReadFile(real)
		if err != nil {
			return "", false
		}
		sum := sha256.Sum256(data)
		hexSum := hex.EncodeToString(sum[:])
		name := hexSum[:10] + "-" + sanitizeBasename(filepath.Base(real))
		a := BundledAsset{
			Name:   name,
			MIME:   mimeType,
			SHA256: hexSum,
			Data:   data,
		}
		byRealPath[real] = a
		assets = append(assets, a)
		totalBytes += int64(len(data))
		if coverAsset == "" && coverExts[ext] {
			coverAsset = name
		}
		return "./assets/" + name, true
	}

	resolveRef := func(ref string) (string, bool) {
		r := strings.TrimSpace(ref)
		if r == "" || strings.HasPrefix(r, "#") || strings.HasPrefix(r, "//") {
			return "", false
		}
		lower := strings.ToLower(r)
		if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") ||
			strings.HasPrefix(lower, "data:") || strings.HasPrefix(lower, "blob:") ||
			strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "mailto:") {
			return "", false
		}
		if strings.HasPrefix(r, "./assets/") || strings.HasPrefix(r, "/api/cards/") || strings.HasPrefix(r, "/api/attachments/") {
			return "", false
		}
		// Strip query/fragment when resolving a local path.
		cleanRef := r
		if idx := strings.IndexAny(cleanRef, "?#"); idx >= 0 {
			cleanRef = cleanRef[:idx]
		}
		if strings.HasPrefix(lower, "file://") {
			if u, err := url.Parse(cleanRef); err == nil && u.Path != "" {
				cleanRef = u.Path
			}
		} else if unescaped, err := url.PathUnescape(cleanRef); err == nil {
			cleanRef = unescaped
		}
		if cleanRef == "" {
			return "", false
		}

		// 1. Absolute path (only allowed if explicit --asset, inside htmlDir, or inside OS temp dir).
		if filepath.IsAbs(cleanRef) || strings.HasPrefix(cleanRef, "~/") {
			real, err := canonicalFile(cleanRef)
			if err != nil {
				return "", false
			}
			allowed := explicitByPath[real] != "" || isInsideDir(real, rootDir)
			if !allowed {
				for _, tr := range tempRoots {
					if isInsideDir(real, tr) {
						allowed = true
						break
					}
				}
			}
			if !allowed {
				return "", false
			}
			return addAsset(real)
		}

		// 2. Relative path: first check strictly inside htmlDir, then fallback to explicit --asset basename match.
		if rootDir != "" {
			cand := filepath.Join(rootDir, filepath.FromSlash(cleanRef))
			if real, err := canonicalFile(cand); err == nil && isInsideDir(real, rootDir) {
				return addAsset(real)
			}
		}
		if matched := explicitByBase[strings.ToLower(filepath.Base(cleanRef))]; matched != "" {
			return addAsset(matched)
		}
		return "", false
	}

	// Rewrite src="..." and poster="..." attributes.
	rewritten := reAttrRef.ReplaceAllStringFunc(rawHTML, func(m string) string {
		sub := reAttrRef.FindStringSubmatch(m)
		if len(sub) < 4 {
			return m
		}
		attr := sub[1]
		quote := `"`
		val := sub[2]
		if val == "" && sub[3] != "" {
			quote = `'`
			val = sub[3]
		}
		if next, ok := resolveRef(val); ok {
			return attr + "=" + quote + next + quote
		}
		return m
	})
	if bundleErr != nil {
		return nil, bundleErr
	}

	// Rewrite CSS url(...) references.
	rewritten = reCSSURLRef.ReplaceAllStringFunc(rewritten, func(m string) string {
		sub := reCSSURLRef.FindStringSubmatch(m)
		if len(sub) < 4 {
			return m
		}
		val := sub[1]
		if val == "" {
			val = sub[2]
		}
		if val == "" {
			val = sub[3]
		}
		if next, ok := resolveRef(val); ok {
			return `url("` + next + `")`
		}
		return m
	})
	if bundleErr != nil {
		return nil, bundleErr
	}

	// Ensure any explicit --asset files passed by the agent are also included
	// (e.g., for cover images or dynamic script loading).
	for _, real := range explicitOrder {
		if _, ok := byRealPath[real]; !ok {
			if _, ok := addAsset(real); !ok && bundleErr != nil {
				return nil, bundleErr
			}
		}
	}

	return &Bundle{
		HTML:        rewritten,
		Assets:      assets,
		CoverAsset:  coverAsset,
		ContentHash: computeBundleHash(rewritten, assets),
		TotalBytes:  totalBytes,
	}, nil
}

// BundleFromFile reads an HTML file on disk and bundles it with companion assets.
func BundleFromFile(filePath string, extraAssets []string) (*Bundle, string, error) {
	real, err := canonicalFile(filePath)
	if err != nil {
		return nil, "", fmt.Errorf("file not found: %s", filePath)
	}
	st, err := os.Stat(real)
	if err != nil {
		return nil, "", fmt.Errorf("file not found: %s", filePath)
	}
	if !st.Mode().IsRegular() {
		return nil, "", errors.New("not a regular file")
	}
	if st.Size() > MaxHTMLBytes {
		return nil, "", fmt.Errorf("widget HTML exceeds %d MB limit", MaxHTMLBytes>>20)
	}
	raw, err := os.ReadFile(real)
	if err != nil {
		return nil, "", err
	}
	b, err := BundleFromHTML(string(raw), filepath.Dir(real), extraAssets)
	if err != nil {
		return nil, "", err
	}
	return b, real, nil
}

// ContentHashHTML computes the canonical SHA-256 hex digest of a raw HTML
// widget without companion local assets, matching BundleFromHTML(raw, "", nil).
func ContentHashHTML(htmlContent string) string {
	sum := sha256.Sum256([]byte(htmlContent))
	return hex.EncodeToString(sum[:])
}

func computeBundleHash(htmlContent string, assets []BundledAsset) string {
	if len(assets) == 0 {
		return ContentHashHTML(htmlContent)
	}
	h := sha256.New()
	_, _ = h.Write([]byte(htmlContent))
	names := make([]string, 0, len(assets))
	byName := make(map[string]string, len(assets))
	for _, a := range assets {
		names = append(names, a.Name)
		byName[a.Name] = a.SHA256
	}
	sort.Strings(names)
	for _, n := range names {
		_, _ = h.Write([]byte("\x00" + n + ":" + byName[n]))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// RewriteAssetBase replaces `./assets/<name>` with `<base>/<name>` for serving
// from a local or remote HTTP route.
func RewriteAssetBase(fragment, base string) string {
	if base == "" {
		return fragment
	}
	base = strings.TrimRight(base, "/")
	return reAssetHref.ReplaceAllStringFunc(fragment, func(m string) string {
		name := strings.TrimPrefix(m, "./assets/")
		if !validAssetName(name) {
			return m
		}
		return base + "/" + url.PathEscape(name)
	})
}

// AssembleInlineHTML returns the widget document rendered inside Alma's chat
// WebView, with local card assets rewritten to assetBaseURL.
func AssembleInlineHTML(fragment string, dark bool, assetBaseURL string) string {
	return genui.Assemble(RewriteAssetBase(fragment, assetBaseURL), dark)
}

const standaloneExtraCSS = `
<style id="alma-standalone">
@media (prefers-color-scheme: dark) {
  html:not([data-theme="light"]) {
    --background: #1e2128;
    --foreground: #e5e7eb;
    --card: #242830;
    --card-foreground: #e5e7eb;
    --popover: #242830;
    --popover-foreground: #e5e7eb;
    --primary: #61afef;
    --primary-foreground: #0c111a;
    --secondary: #343944;
    --secondary-foreground: #f2f4f8;
    --muted: #2e333d;
    --muted-foreground: #9ca3af;
    --accent: #343944;
    --accent-foreground: #f2f4f8;
    --destructive: #d97777;
    --border: #363c48;
    --input: #434a58;
    --ring: rgba(97, 175, 239, 0.28);
  }
}
html, body {
  min-height: 100%;
  background: var(--background);
  color: var(--foreground);
}
body {
  margin: 0;
  padding: 20px 24px 36px;
}
#content {
  max-width: 960px;
  margin: 0 auto;
}
body:has([data-fullbleed]) {
  padding: 0;
}
body:has([data-fullbleed]) #content {
  max-width: none;
}
#__alma_toast {
  position: fixed;
  left: 50%;
  bottom: 20px;
  transform: translateX(-50%) translateY(12px);
  background: var(--foreground);
  color: var(--background);
  font: 500 13px/1.4 var(--font-sans);
  padding: 8px 14px;
  border-radius: 999px;
  opacity: 0;
  pointer-events: none;
  transition: opacity 180ms ease, transform 180ms ease;
  z-index: 2147483647;
}
#__alma_toast.show {
  opacity: 0.94;
  transform: translateX(-50%) translateY(0);
}
</style>
`

const standaloneBridgeJS = `
<script>
(function() {
  function applyTheme(t) {
    var dark = t === 'dark' || (t === 'auto' && window.matchMedia && window.matchMedia('(prefers-color-scheme: dark)').matches);
    document.documentElement.setAttribute('data-theme', dark ? 'dark' : 'light');
    document.documentElement.classList.toggle('dark', dark);
  }
  window.addEventListener('message', function(e) {
    if (e.data && e.data.type === 'alma-set-theme' && typeof e.data.theme === 'string') {
      applyTheme(e.data.theme);
    }
  });
  function toast(msg) {
    var el = document.getElementById('__alma_toast');
    if (!el) {
      el = document.createElement('div');
      el.id = '__alma_toast';
      document.body.appendChild(el);
    }
    el.textContent = msg;
    el.classList.add('show');
    clearTimeout(el._t);
    el._t = setTimeout(function() { el.classList.remove('show'); }, 2400);
  }
  window.sendPrompt = function() {
    toast('Interactive chat action — open in Alma to send');
  };
  window.openLink = function(url) {
    if (typeof url === 'string' && /^https?:\/\//i.test(url)) {
      window.open(url, '_blank', 'noopener,noreferrer');
    }
  };
})();
</script>
`

// AssembleStandaloneHTML builds a self-contained HTML document suitable for
// opening in an external browser or publishing to share.alma.now. It strips
// Alma-internal chat bridges and supports live light/dark switching.
func AssembleStandaloneHTML(fragment, title string, darkDefault bool, assetBaseURL string) string {
	doc := genui.Assemble(RewriteAssetBase(fragment, assetBaseURL), darkDefault)
	titleTag := ""
	if t := strings.TrimSpace(title); t != "" {
		titleTag = "<title>" + html.EscapeString(t) + " — Alma</title>\n"
	} else {
		titleTag = "<title>Alma Card</title>\n"
	}
	if idx := strings.Index(doc, "</head>"); idx >= 0 {
		doc = doc[:idx] + titleTag + standaloneExtraCSS + doc[idx:]
	}
	if idx := strings.LastIndex(doc, "</body>"); idx >= 0 {
		doc = doc[:idx] + standaloneBridgeJS + doc[idx:]
	} else {
		doc += standaloneBridgeJS
	}
	return doc
}

// AssembleOfflineHTML builds a completely self-contained single HTML file with
// all companion assets inlined as data URIs.
func AssembleOfflineHTML(fragment, title string, darkDefault bool, assets []BundledAsset) string {
	byName := make(map[string]BundledAsset, len(assets))
	for _, a := range assets {
		byName[a.Name] = a
	}
	inlined := reAssetHref.ReplaceAllStringFunc(fragment, func(m string) string {
		name := strings.TrimPrefix(m, "./assets/")
		a, ok := byName[name]
		if !ok {
			return m
		}
		return "data:" + a.MIME + ";base64," + base64.StdEncoding.EncodeToString(a.Data)
	})
	return AssembleStandaloneHTML(inlined, title, darkDefault, "")
}
