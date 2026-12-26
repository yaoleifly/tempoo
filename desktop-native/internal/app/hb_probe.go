package app

// Hummingbird pre-warmed screen context for Quick Chat: the portable half
// of electron/services/focusedWindowProbe.ts + focusedWindowParsers.ts and
// main.ts's kickoffQuickChatCapture. The moment Quick Chat opens (before it
// takes focus) the frontmost app is probed, its focused window's AX tree is
// walked, and the pair ships with each generate_response as
// hummingbirdContext. The probe itself (a Swift helper compiled with
// swiftc) is macOS only (hb_probe_darwin.go); elsewhere there is no chip,
// as in Electron.

import (
	"encoding/json"
	"log"
	"net/url"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/lazyre"
)

// hbFocused is FrontAppContext.focusedElement.
type hbFocused struct {
	Value         *string `json:"value"`
	TextSelection *string `json:"textSelection"`
}

// hbFrontApp is FrontAppContext.
type hbFrontApp struct {
	Pid              *int       `json:"pid"`
	AppName          *string    `json:"appName"`
	BundleID         *string    `json:"bundleId"`
	AppPath          *string    `json:"appPath"`
	WindowTitle      *string    `json:"windowTitle"`
	URL              *string    `json:"url"`
	FocusedElement   *hbFocused `json:"focusedElement"`
	PermissionDenied bool       `json:"permissionDenied"`
	DurationMs       int64      `json:"durationMs"`
}

// hbTraversal is TraversalResult.
type hbTraversal struct {
	Pid         int     `json:"pid"`
	WindowTitle *string `json:"windowTitle"`
	Content     string  `json:"content"`
	Truncated   bool    `json:"truncated"`
	Source      string  `json:"source"` // "ax" | "empty"
	DurationMs  int64   `json:"durationMs"`
}

const (
	hbFrontTimeoutMs    = 250  // kickoffQuickChatCapture
	hbTraverseTimeoutMs = 1000 // traverseApp in kickoffQuickChatCapture
	hbMaxChars          = 5000
)

func hbLog(s string) { log.Println("[hummingbird] " + s) }

func hbStr(s string) *string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	return &s
}

func hbDeref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// hbProbeFront is the `probe front` line.
type hbProbeFront struct {
	OK           bool   `json:"ok"`
	Pid          int    `json:"pid"`
	AppName      string `json:"appName"`
	BundleID     string `json:"bundleId"`
	AppPath      string `json:"appPath"`
	WindowTitle  string `json:"windowTitle"`
	FocusedValue string `json:"focusedValue"`
	SelectedText string `json:"selectedText"`
}

// hbParseFront turns `probe front` stdout into a FrontAppContext as
// getFrontAppContext does (trimmed strings, empty → null, focusedElement
// only when there is a value or a selection). nil when the probe did not
// answer ok; the caller then reports the all-null context.
func hbParseFront(out []byte) *hbFrontApp {
	var r hbProbeFront
	if json.Unmarshal(hbLastJSONLine(out), &r) != nil || !r.OK {
		return nil
	}
	pid := r.Pid
	f := &hbFrontApp{
		Pid:         &pid,
		AppName:     hbStr(r.AppName),
		BundleID:    hbStr(r.BundleID),
		AppPath:     hbStr(r.AppPath),
		WindowTitle: hbStr(r.WindowTitle),
	}
	v, s := hbStr(r.FocusedValue), hbStr(r.SelectedText)
	if v != nil || s != nil {
		f.FocusedElement = &hbFocused{Value: v, TextSelection: s}
	}
	return f
}

// hbLastJSONLine is the probe's single JSON line (the last non-empty one).
func hbLastJSONLine(out []byte) []byte {
	lines := strings.Split(strings.TrimSpace(string(out)), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); strings.HasPrefix(l, "{") {
			return []byte(l)
		}
	}
	return nil
}

// hbParseTraverse is `probe traverse <pid>`: plain text, head-truncated.
func hbParseTraverse(out []byte, pid, maxChars int) *hbTraversal {
	var r struct {
		OK          bool   `json:"ok"`
		WindowTitle string `json:"windowTitle"`
		Text        string `json:"text"`
		Truncated   bool   `json:"truncated"`
	}
	if json.Unmarshal(hbLastJSONLine(out), &r) != nil || !r.OK {
		return hbEmptyTraversal(pid)
	}
	content := strings.TrimSpace(r.Text)
	truncated := r.Truncated
	if hbLen(content) > maxChars {
		content = hbHead(content, maxChars) + "\n…[truncated]"
		truncated = true
	}
	return hbMakeTraversal(pid, r.WindowTitle, content, truncated)
}

// hbNode is one `probe traverse-tree` node.
type hbNode struct {
	Role  string `json:"role"`
	Depth int    `json:"depth"`
	Text  string `json:"text"`
	URL   string `json:"url,omitempty"`
}

// hbParseTree is `probe traverse-tree <pid>` run through the app's parser;
// tail-truncated (the parsers keep the latest lines). nil when the tree
// fetch failed: traverseApp then falls back to the flat text.
func hbParseTree(out []byte, pid, maxChars int, parse func([]hbNode) string) *hbTraversal {
	var r struct {
		OK          bool     `json:"ok"`
		WindowTitle string   `json:"windowTitle"`
		Nodes       []hbNode `json:"nodes"`
		Truncated   bool     `json:"truncated"`
	}
	if json.Unmarshal(hbLastJSONLine(out), &r) != nil || !r.OK || r.Nodes == nil {
		return nil
	}
	content := parse(r.Nodes)
	truncated := r.Truncated
	if hbLen(content) > maxChars {
		content = hbTail(content, maxChars)
		truncated = true
	}
	return hbMakeTraversal(pid, r.WindowTitle, content, truncated)
}

func hbMakeTraversal(pid int, title, content string, truncated bool) *hbTraversal {
	src := "empty"
	if content != "" {
		src = "ax"
	}
	return &hbTraversal{Pid: pid, WindowTitle: hbStr(title), Content: content, Truncated: truncated, Source: src}
}

func hbEmptyTraversal(pid int) *hbTraversal {
	return &hbTraversal{Pid: pid, Source: "empty"}
}

// JS string lengths and slices count UTF-16 units; the probe's text is
// mostly BMP, so runes are close enough and never split a character.
func hbLen(s string) int { return utf8.RuneCountInString(s) }

func hbHead(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}

func hbTail(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[len(r)-n:])
}

// ---- focusedWindowParsers.ts ----

func hbDedupeAdjacent(lines []string) []string {
	var out []string
	for _, l := range lines {
		if len(out) > 0 && out[len(out)-1] == l {
			continue
		}
		out = append(out, l)
	}
	return out
}

// hbParseTerminal keeps the visible text runs of a terminal window.
func hbParseTerminal(nodes []hbNode) string {
	var lines []string
	for _, n := range nodes {
		if n.Role != "AXStaticText" && n.Role != "AXTextArea" && n.Role != "AXTextField" {
			continue
		}
		if hbLen(n.Text) < 2 {
			continue
		}
		lines = append(lines, n.Text)
	}
	return hbTail(strings.Join(hbDedupeAdjacent(lines), "\n"), hbMaxChars)
}

var hbWebChatNoise = []*lazyre.Regexp{
	lazyre.New(`(?i)^(Home|New chat|Library|Sora|GPTs|Projects|Explore|Settings|Log out|Upgrade|Help|Support|Feedback)$`),
	lazyre.New(`(?i)^(Send|Stop|Regenerate|Copy|Edit|Delete|Share|Save|Retry|Like|Dislike)$`),
	lazyre.New(`(?i)^(You said|ChatGPT said|Claude said|Assistant said)\s*$`),
	lazyre.New(`(?i)^[a-z0-9]+\.(com|ai|org)$`),
	lazyre.New(`(?i)^(\s*|·|•|—|-)$`),
}

// hbParseWebChat keeps the conversation of ChatGPT / Claude style pages.
func hbParseWebChat(nodes []hbNode) string {
	var lines []string
outer:
	for _, n := range nodes {
		if n.Role != "AXStaticText" && n.Role != "AXTextArea" {
			continue
		}
		t := strings.TrimSpace(n.Text)
		if hbLen(t) < 6 {
			continue
		}
		for _, re := range hbWebChatNoise {
			if re.MatchString(t) {
				continue outer
			}
		}
		lines = append(lines, t)
	}
	return hbTail(strings.Join(hbDedupeAdjacent(lines), "\n\n"), hbMaxChars)
}

var (
	hbChatNoise = lazyre.New(`(?i)^(Sent|Delivered|Read|Typing|Online|Offline|Just now)$`)
	hbChatTime  = lazyre.New(`(?i)^\d{1,2}:\d{2}(\s?(AM|PM))?$`)
)

// hbParseChatApp keeps the messages of Messages / Slack / Discord style
// windows, with timestamps as separators.
func hbParseChatApp(nodes []hbNode) string {
	var lines []string
	for _, n := range nodes {
		if n.Role != "AXStaticText" {
			continue
		}
		t := strings.TrimSpace(n.Text)
		if t == "" || hbChatNoise.MatchString(t) {
			continue
		}
		if hbChatTime.MatchString(t) {
			lines = append(lines, "— "+t+" —")
			continue
		}
		lines = append(lines, t)
	}
	return hbTail(strings.Join(hbDedupeAdjacent(lines), "\n"), hbMaxChars)
}

var hbTerminalBundles = map[string]bool{
	"com.googlecode.iterm2":    true,
	"com.mitchellh.ghostty":    true,
	"com.apple.Terminal":       true,
	"com.github.wez.wezterm":   true,
	"dev.warp.Warp-Stable":     true,
	"net.kovidgoyal.kitty":     true,
	"org.alacritty":            true,
	"co.zeit.hyper":            true,
	"org.tabby":                true,
	"com.raphaelamorim.rio":    true,
	"dev.commandline.waveterm": true,
}

var hbWebChatBundles = map[string]bool{
	"com.openai.chat":                true,
	"com.anthropic.claudefordesktop": true,
	"com.openai.codex":               true, // ChatGPT / Codex unified app
	"com.google.GeminiMacOS":         true,
}

var hbChatAppBundles = map[string]bool{
	"com.apple.MobileSMS":       true,
	"com.tinyspeck.slackmacgap": true,
	"com.hnc.Discord":           true,
	"ru.keepcoder.Telegram":     true,
	"org.telegram.desktop":      true,
	"com.apple.iChat":           true,
	"com.tencent.xinWeChat":     true, // WeChat
	"com.electron.lark":         true, // Lark
	"com.bytedance.lark":        true, // Feishu
	"net.whatsapp.WhatsApp":     true,
	"com.microsoft.teams2":      true,
}

// hbBrowsers maps a browser's bundle id to its script family. Browsers are
// addressed by bundle id, never by name: a name that does not resolve opens a
// "Where is …?" chooser under Alma's identity.
var hbBrowsers = map[string]string{
	"com.google.Chrome":                 "chromium",
	"com.google.Chrome.canary":          "chromium",
	"com.google.Chrome.beta":            "chromium",
	"com.google.Chrome.dev":             "chromium",
	"org.chromium.Chromium":             "chromium",
	"com.microsoft.edgemac":             "chromium",
	"com.microsoft.edgemac.Beta":        "chromium",
	"com.microsoft.edgemac.Dev":         "chromium",
	"com.microsoft.edgemac.Canary":      "chromium",
	"com.brave.Browser":                 "chromium",
	"com.brave.Browser.beta":            "chromium",
	"com.brave.Browser.nightly":         "chromium",
	"company.thebrowser.Browser":        "chromium",
	"company.thebrowser.dia":            "chromium",
	"com.vivaldi.Vivaldi":               "chromium",
	"com.vivaldi.Vivaldi.snapshot":      "chromium",
	"com.operasoftware.Opera":           "chromium",
	"com.operasoftware.OperaGX":         "chromium",
	"com.openai.atlas":                  "chromium",
	"ai.perplexity.comet":               "chromium",
	"com.apple.Safari":                  "safari",
	"com.apple.SafariTechnologyPreview": "safari",
}

var hbWebChatURLs = []*lazyre.Regexp{
	lazyre.New(`(?i)^https?://(www\.)?chatgpt\.com/`),
	lazyre.New(`(?i)^https?://(www\.)?chat\.openai\.com/`),
	lazyre.New(`(?i)^https?://claude\.ai/`),
	lazyre.New(`(?i)^https?://gemini\.google\.com/`),
	lazyre.New(`(?i)^https?://(www\.)?perplexity\.ai/`),
}

// hbPickParser is pickParser: nil means plain `probe traverse`.
func hbPickParser(bundleID, pageURL string) func([]hbNode) string {
	switch {
	case bundleID == "":
		return nil
	case hbTerminalBundles[bundleID]:
		return hbParseTerminal
	case hbWebChatBundles[bundleID]:
		return hbParseWebChat
	case hbChatAppBundles[bundleID]:
		return hbParseChatApp
	}
	if _, ok := hbBrowsers[bundleID]; ok && pageURL != "" {
		for _, re := range hbWebChatURLs {
			if re.MatchString(pageURL) {
				return hbParseWebChat
			}
		}
	}
	return nil
}

// hbBrowserURLScript is the osascript getFrontAppContext runs for a known
// browser ("" when bundleID is not one). Inside `tell application …` a bare
// `tab` is the browser's tab class, so URL and title are joined with
// `character id 9`: `& tab &` put the word "tab" between them (#475).
func hbBrowserURLScript(bundleID string) string {
	family, ok := hbBrowsers[bundleID]
	if !ok {
		return ""
	}
	tabOf, titleOf := "active tab of front window", "title"
	if family == "safari" {
		tabOf, titleOf = "current tab of front window", "name"
	}
	return `
tell application id "` + bundleID + `"
    if it is running then
        try
            set theTab to ` + tabOf + `
            return (URL of theTab) & (character id 9) & (` + titleOf + ` of theTab)
        on error
            return ""
        end try
    end if
end tell
return ""
`
}

var hbHTTPURL = lazyre.New(`^https?://`)

// hbParseBrowserURL takes the URL half of the script's "url\ttitle".
func hbParseBrowserURL(out string) *string {
	first, _, _ := strings.Cut(strings.TrimSpace(out), "\n")
	u, _, _ := strings.Cut(strings.TrimSpace(first), "\t")
	u = strings.TrimSpace(u)
	if !hbHTTPURL.MatchString(u) {
		return nil
	}
	return &u
}

// hbIsOwnApp is kickoffQuickChatCapture's "the frontmost app is Alma
// itself" check: no context then.
func hbIsOwnApp(f *hbFrontApp, ownPid int) bool {
	if f == nil {
		return false
	}
	switch hbDeref(f.BundleID) {
	case "com.yetone.alma", "com.github.Electron", "com.electron.electron":
		return true
	}
	if f.Pid != nil && *f.Pid == ownPid {
		return true
	}
	return strings.EqualFold(hbDeref(f.AppName), "alma")
}

// ---- renderHummingbirdContext ----

var hbAttrEsc = strings.NewReplacer("&", "&amp;", `"`, "&quot;", "<", "&lt;", ">", "&gt;")
var hbXMLEsc = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")

// hbRender is renderHummingbirdContext: "" when there is nothing to say.
func hbRender(f *hbFrontApp, t *hbTraversal) string {
	var parts []string
	if f != nil {
		var attrs []string
		add := func(k string, v *string) {
			if v != nil && *v != "" {
				attrs = append(attrs, k+`="`+hbAttrEsc.Replace(*v)+`"`)
			}
		}
		add("name", f.AppName)
		add("bundle-id", f.BundleID)
		add("window", f.WindowTitle)
		add("url", f.URL)
		if len(attrs) > 0 {
			parts = append(parts, "<front-app "+strings.Join(attrs, " ")+"/>")
		}
		if f.FocusedElement != nil && f.FocusedElement.TextSelection != nil {
			sel := *f.FocusedElement.TextSelection
			if hbLen(sel) > 1500 {
				sel = hbHead(sel, 1500) + "…"
			}
			parts = append(parts, "<text-selection>"+hbXMLEsc.Replace(sel)+"</text-selection>")
		}
	}
	if t != nil && t.Content != "" {
		parts = append(parts, "<context>\n"+t.Content+"\n</context>")
	}
	return strings.Join(parts, "\n")
}

// ---- Quick Chat state ----

// hbState is QuickChat.tsx's frontAppContext / traversalResult /
// appIconDataUrl / includeContext / needsAxPermission / axStatus. Only one
// Quick Chat window exists, so it is package state read by that App.
type hbState struct {
	mu       sync.Mutex
	seq      int
	front    *hbFrontApp
	trav     *hbTraversal
	icon     ui.ImageSource
	excluded bool // !includeContext (defaults to included)
	needsAx  bool
	axDenied bool // axStatus !== 'granted'
	// the modal
	opening    bool
	pollActive bool
}

var hbQc = &hbState{}

// hbSnapshot reads the chip's inputs.
func hbSnapshot() (f *hbFrontApp, t *hbTraversal, icon ui.ImageSource, included bool) {
	hbQc.mu.Lock()
	defer hbQc.mu.Unlock()
	return hbQc.front, hbQc.trav, hbQc.icon, !hbQc.excluded
}

// hbSetFront is the front-app-context push: a fresh capture clears the
// traversal and icon (they belong to the previous app).
func hbSetFront(seq int, f *hbFrontApp) bool {
	hbQc.mu.Lock()
	defer hbQc.mu.Unlock()
	if seq != hbQc.seq {
		return false
	}
	hbQc.front, hbQc.trav, hbQc.icon = f, nil, nil
	return true
}

func hbSetTraversal(seq int, t *hbTraversal) bool {
	hbQc.mu.Lock()
	defer hbQc.mu.Unlock()
	if seq != hbQc.seq {
		return false
	}
	hbQc.trav = t
	return true
}

func hbSetIcon(seq int, icon ui.ImageSource) bool {
	hbQc.mu.Lock()
	defer hbQc.mu.Unlock()
	if seq != hbQc.seq {
		return false
	}
	hbQc.icon = icon
	return true
}

// ---- the chip's text ----

// hbChipSubtitle is the chip's "· host" or the window title (60 chars).
func hbChipSubtitle(f *hbFrontApp) string {
	if f == nil {
		return ""
	}
	if u := hbDeref(f.URL); u != "" {
		if p, err := url.Parse(u); err == nil && p.Host != "" {
			return p.Host
		}
		return u
	}
	w := hbDeref(f.WindowTitle)
	if hbLen(w) > 60 {
		w = hbHead(w, 60) + "…"
	}
	return w
}

// hbChipSelection is the chip's quoted selection preview (80 chars).
func hbChipSelection(f *hbFrontApp) string {
	if f == nil || f.FocusedElement == nil || f.FocusedElement.TextSelection == nil {
		return ""
	}
	s := strings.TrimSpace(*f.FocusedElement.TextSelection)
	if s == "" {
		return ""
	}
	if hbLen(s) > 80 {
		s = hbHead(s, 80) + "…"
	}
	return "“" + s + "”"
}

// hbNeedsAx is the server's "nothing captured AND no AX trust" test for a
// pre-warmed context (server.ts generate_response, fromQuickChat).
func hbNeedsAx(f *hbFrontApp, t *hbTraversal) bool {
	if f == nil && t == nil {
		return false
	}
	empty := hbRender(f, t) == "" && (t == nil || t.Source == "empty")
	return empty && f != nil && f.PermissionDenied
}
