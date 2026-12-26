package macnotify

import (
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// Notification is MacNotification.
type Notification struct {
	RecID int64
	// BundleID as macOS stores it (lowercased in the app table).
	BundleID    string
	App         string
	Title       string
	Subtitle    string
	Body        string
	DeliveredAt time.Time // zero: none
}

// Batch is NotificationBatch: one app's new notifications of a poll.
type Batch struct {
	BundleID string
	App      string
	Items    []Notification
}

var (
	darwinUserDirOnce sync.Once
	darwinUserDir     string
)

// DBCandidates is notificationDbCandidates: where Notification Center keeps
// its database, macOS 15+ first, then older releases.
func DBCandidates() []string {
	home, _ := os.UserHomeDir()
	out := []string{filepath.Join(home, "Library", "Group Containers", "group.com.apple.usernoted", "db2", "db")}
	darwinUserDirOnce.Do(func() {
		if b, err := exec.Command("/usr/bin/getconf", "DARWIN_USER_DIR").Output(); err == nil {
			darwinUserDir = jsonx.TrimJS(string(b))
		}
	})
	if darwinUserDir != "" {
		out = append(out, filepath.Join(darwinUserDir, "com.apple.notificationcenter", "db2", "db"))
	}
	return out
}

// Never routed: Alma's own banners (already about the main conversation) and
// system plumbing (Wi-Fi, Bluetooth, Screen Time…).
var alwaysSkipped = []*lazyre.Regexp{
	lazyre.New(`^com\.yetone\.alma`),
	lazyre.New(`^com\.github\.electron$`),
	lazyre.New(`^_system_center_:`),
	lazyre.New(`^com\.apple\.(screentime|wifi|bluetooth|btusernotifications|controlcenter|tccd|timezoneupdates|replaykit|cmio|universalcontrol)`),
}

// IsSystemApp is isSystemApp.
func IsSystemApp(bundleID string) bool {
	id := strings.ToLower(bundleID)
	for _, re := range alwaysSkipped {
		if re.MatchString(id) {
			return true
		}
	}
	return false
}

// IsSkippedApp is isSkippedApp: a system app or a muted one.
func IsSkippedApp(bundleID string, muted []string) bool {
	id := strings.ToLower(bundleID)
	if IsSystemApp(id) {
		return true
	}
	for _, m := range muted {
		if strings.ToLower(m) == id {
			return true
		}
	}
	return false
}

var appNames = map[string]string{
	"com.apple.mail":             "Mail",
	"com.apple.mobilesms":        "Messages",
	"com.apple.ichat":            "Messages",
	"com.apple.ical":             "Calendar",
	"com.apple.reminders":        "Reminders",
	"com.apple.facetime":         "FaceTime",
	"com.apple.mobilephone":      "Phone",
	"com.apple.findmy":           "Find My",
	"com.apple.home":             "Home",
	"com.apple.passbook":         "Wallet",
	"com.apple.notes":            "Notes",
	"com.apple.clock":            "Clock",
	"com.apple.testflight":       "TestFlight",
	"com.apple.appstore":         "App Store",
	"com.google.chrome":          "Chrome",
	"company.thebrowser.browser": "Arc",
	"com.apple.safari":           "Safari",
	"com.tinyspeck.slackmacgap":  "Slack",
	"ru.keepcoder.telegram":      "Telegram",
	"org.telegram.desktop":       "Telegram",
	"com.tencent.xinwechat":      "WeChat",
	"com.hnc.discord":            "Discord",
	"net.whatsapp.whatsapp":      "WhatsApp",
	"com.microsoft.teams2":       "Teams",
	"us.zoom.xos":                "Zoom",
	"com.raycast.macos":          "Raycast",
	"com.electron.lark":          "Lark",
	"com.bytedance.lark":         "Feishu",
}

// AppName is appName: a known app's name, else the bundle id's last part
// capitalized.
func AppName(bundleID string) string {
	id := strings.ToLower(bundleID)
	if n, ok := appNames[id]; ok {
		return n
	}
	last := id
	parts := strings.FieldsFunc(id, func(r rune) bool { return r == '.' || r == ':' })
	if len(parts) > 0 {
		last = parts[len(parts)-1]
	}
	if last == "" {
		return bundleID
	}
	r, size := utf8.DecodeRuneInString(last)
	return strings.ToUpper(string(r)) + last[size:]
}

// DecodeRecord is decodeRecord: one record row as a notification; ok false
// when it carries no text or is not a plist.
func DecodeRecord(recID int64, bundleID string, data []byte) (Notification, bool) {
	root, err := ParseBinaryPlist(data)
	if err != nil {
		return Notification{}, false
	}
	r, ok := root.(map[string]any)
	if !ok {
		return Notification{}, false
	}
	req, _ := r["req"].(map[string]any)
	str := func(v any) string {
		s, _ := v.(string)
		return jsonx.TrimJS(s)
	}
	title, subtitle, body := str(req["titl"]), str(req["subt"]), str(req["body"])
	if title == "" && body == "" {
		return Notification{}, false
	}
	app := str(r["app"])
	if app == "" {
		app = bundleID
	}
	n := Notification{RecID: recID, BundleID: strings.ToLower(app), App: AppName(app), Title: title, Subtitle: subtitle, Body: body}
	switch d := r["date"].(type) {
	case time.Time:
		n.DeliveredAt = d
	case float64:
		n.DeliveredAt = MacTime(d)
	}
	return n, true
}

// BatchByApp is batchByApp: notifications grouped per app, oldest first, at
// most perApp each (the newest).
func BatchByApp(items []Notification, perApp int) []Batch {
	sorted := append([]Notification(nil), items...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].RecID < sorted[j].RecID })
	var out []Batch
	at := map[string]int{}
	for _, n := range sorted {
		i, ok := at[n.BundleID]
		if !ok {
			i = len(out)
			at[n.BundleID] = i
			out = append(out, Batch{BundleID: n.BundleID, App: n.App})
		}
		out[i].Items = append(out[i].Items, n)
	}
	for i := range out {
		if len(out[i].Items) > perApp {
			out[i].Items = out[i].Items[len(out[i].Items)-perApp:]
		}
	}
	return out
}

// bodySender is the sender at the start of a group message's body
// ("Name: text"), when it looks like a name.
func bodySender(body string) string {
	b := strings.TrimLeftFunc(body, jsonx.IsJSSpace)
	i := strings.IndexAny(b, ":：\n")
	if i <= 0 || b[i] == '\n' {
		return ""
	}
	name := b[:i]
	if utf8.RuneCountInString(name) > 40 {
		return ""
	}
	return jsonx.TrimJS(name)
}

// Matches is notificationMatches: a pattern is part of a chat or sender
// name, any case; blanks never match.
func Matches(n Notification, patterns []string) bool {
	var names []string
	for _, x := range []string{n.Title, n.Subtitle, bodySender(n.Body)} {
		if x = strings.ToLower(jsonx.TrimJS(x)); x != "" {
			names = append(names, x)
		}
	}
	for _, p := range patterns {
		q := strings.ToLower(jsonx.TrimJS(p))
		if q == "" {
			continue
		}
		for _, x := range names {
			if strings.Contains(x, q) {
				return true
			}
		}
	}
	return false
}

// FilterBatch is filterBatch: the notifications that may reach triage by
// chat or sender. Any matching ignore are left out, and when only has
// entries, so is any matching none of them (Discord: tangcuyu, Feishu
// groups on Linux).
func FilterBatch(b Batch, ignore, only []string) Batch {
	wanted := false
	for _, x := range only {
		if jsonx.TrimJS(x) != "" {
			wanted = true
		}
	}
	var items []Notification
	for _, n := range b.Items {
		if Matches(n, ignore) || (wanted && !Matches(n, only)) {
			continue
		}
		items = append(items, n)
	}
	if len(items) == len(b.Items) {
		return b
	}
	b.Items = items
	return b
}

// BatchText is batchText: the text triage reads for one app's batch, and the
// conversation it belongs to (the chat when every notification shares a
// title, else the app).
func BatchText(b Batch) (subject, text, threadKey string) {
	titles := map[string]bool{}
	var chat string
	for _, n := range b.Items {
		chat = strings.ToLower(jsonx.TrimJS(n.Title))
		titles[chat] = true
	}
	if len(titles) != 1 {
		chat = ""
	}
	threadKey = b.BundleID
	if chat != "" {
		threadKey = b.BundleID + ":" + chat
	}
	if len(b.Items) == 1 {
		n := b.Items[0]
		var parts []string
		for _, s := range []string{n.Subtitle, n.Body} {
			if s != "" {
				parts = append(parts, s)
			}
		}
		text = strings.Join(parts, "\n")
		if text == "" {
			text = n.Title
		}
		return n.Title, text, threadKey
	}
	lines := make([]string, len(b.Items))
	for i, n := range b.Items {
		lines[i] = "- " + line(n)
	}
	return strconv.Itoa(len(b.Items)) + " notifications", strings.Join(lines, "\n"), threadKey
}

func line(n Notification) string {
	sub, body := "", ""
	if n.Subtitle != "" && n.Subtitle != n.Title {
		sub = "(" + n.Subtitle + ")"
	}
	if n.Body != "" {
		body = ": " + n.Body
	}
	return jsonx.TrimJS(spaceColon(n.Title + " " + sub + " " + body))
}

// spaceColon is .replace(/\s+:/, ':'): the first run of spaces before a colon.
func spaceColon(s string) string {
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if !jsonx.IsJSSpace(r) {
			i += size
			continue
		}
		j := i
		for j < len(s) {
			r2, sz := utf8.DecodeRuneInString(s[j:])
			if !jsonx.IsJSSpace(r2) {
				break
			}
			j += sz
		}
		if j < len(s) && s[j] == ':' {
			return s[:i] + s[j:]
		}
		i = j
	}
	return s
}
