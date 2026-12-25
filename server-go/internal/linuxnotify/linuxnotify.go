// Package linuxnotify monitors Linux desktop notifications over the session
// D-Bus (org.freedesktop.Notifications.Notify and
// org.gtk.Notifications.AddNotification) for the personal agent.
//
// It never owns org.freedesktop.Notifications (which would conflict with mako,
// swaync, dunst, GNOME Shell, or KDE Plasma); instead it passively observes
// method calls via org.freedesktop.DBus.Monitoring.BecomeMonitor (required by
// dbus-broker on Arch/Omarchy and modern dbus-daemon) with a fallback to
// org.freedesktop.DBus.AddMatch eavesdrop=true on legacy daemons.
package linuxnotify

import (
	"html"
	"path"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/godbus/dbus/v5"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/macnotify"
)

// Watch statuses (shared with macnotify, plus Linux-specific D-Bus status).
const (
	StatusOff             = macnotify.StatusOff
	StatusOK              = macnotify.StatusOK
	StatusUnsupported     = macnotify.StatusUnsupported
	StatusError           = macnotify.StatusError
	StatusDBusUnavailable = "dbus_unavailable"
)

const (
	// DefaultBatchWindow is how long incoming notifications are coalesced into
	// per-app batches before reaching triage.
	DefaultBatchWindow = 2500 * time.Millisecond
	// DefaultDedupeWindow suppresses rapid exact duplicates (e.g. Electron or
	// portal bridges firing the same notification twice).
	DefaultDedupeWindow = 5 * time.Second
	// DefaultPollInterval checks Enabled() while idle or connected so settings
	// changes made without Poke()/check still take effect promptly.
	DefaultPollInterval = 5 * time.Second
	// DefaultReconnectMin / DefaultReconnectMax bound exponential reconnect
	// backoff when D-Bus is unavailable or restarts.
	DefaultReconnectMin = 2 * time.Second
	DefaultReconnectMax = 30 * time.Second
	// DefaultPerApp caps notifications per app per batch, matching macOS.
	DefaultPerApp = 10
)

// RawNotification is a decoded D-Bus notification before filtering and
// normalization into macnotify.Notification.
type RawNotification struct {
	AppName      string
	DesktopEntry string
	AppIcon      string
	ReplacesID   uint32
	NotifID      string // org.gtk.Notifications notification_id
	Sender       string // D-Bus unique sender name (e.g. ":1.42")
	Summary      string
	Body         string
	Category     string
	SyncTag      string // x-canonical-private-synchronous / synchronous / x-dunst-stack-tag
	Transient    bool
	HasValue     bool // hints["value"] present (volume/brightness slider OSD)
	ReceivedAt   time.Time
}

// DecodeMessage extracts a RawNotification from an observed D-Bus message.
// Supports org.freedesktop.Notifications.Notify and
// org.gtk.Notifications.AddNotification.
func DecodeMessage(msg *dbus.Message) (RawNotification, bool) {
	if msg == nil || msg.Type != dbus.TypeMethodCall {
		return RawNotification{}, false
	}
	iface := headerString(msg, dbus.FieldInterface)
	member := headerString(msg, dbus.FieldMember)
	dest := headerString(msg, dbus.FieldDestination)
	sender := headerString(msg, dbus.FieldSender)
	objPath := headerObjectPath(msg, dbus.FieldPath)

	switch {
	case member == "Notify" && (iface == "org.freedesktop.Notifications" || (iface == "" && (dest == "org.freedesktop.Notifications" || objPath == "/org/freedesktop/Notifications"))):
		if len(msg.Body) < 5 {
			return RawNotification{}, false
		}
		appName, _ := msg.Body[0].(string)
		replacesID, _ := toUint32(msg.Body[1])
		appIcon, _ := msg.Body[2].(string)
		summary, _ := msg.Body[3].(string)
		body, _ := msg.Body[4].(string)
		raw := RawNotification{
			AppName:    jsonx.TrimJS(appName),
			AppIcon:    jsonx.TrimJS(appIcon),
			ReplacesID: replacesID,
			Sender:     sender,
			Summary:    summary,
			Body:       body,
		}
		if len(msg.Body) >= 7 {
			if hints, ok := msg.Body[6].(map[string]dbus.Variant); ok {
				raw.DesktopEntry = stripDesktopSuffix(variantString(hints, "desktop-entry"))
				raw.Category = jsonx.TrimJS(variantString(hints, "category"))
				raw.Transient = variantBool(hints, "transient")
				for _, k := range []string{"x-canonical-private-synchronous", "synchronous", "x-dunst-stack-tag"} {
					if v := jsonx.TrimJS(variantString(hints, k)); v != "" {
						raw.SyncTag = v
						break
					}
				}
				if _, ok := hints["value"]; ok {
					raw.HasValue = true
				}
			}
		}
		return raw, true

	case member == "AddNotification" && (iface == "org.gtk.Notifications" || (iface == "" && (dest == "org.gtk.Notifications" || objPath == "/org/gtk/Notifications"))):
		if len(msg.Body) < 3 {
			return RawNotification{}, false
		}
		appID, _ := msg.Body[0].(string)
		notifID, _ := msg.Body[1].(string)
		props, _ := msg.Body[2].(map[string]dbus.Variant)
		entry := stripDesktopSuffix(appID)
		raw := RawNotification{
			AppName:      entry,
			DesktopEntry: entry,
			NotifID:      jsonx.TrimJS(notifID),
			Sender:       sender,
			Summary:      variantString(props, "title"),
			Body:         variantString(props, "body"),
			Category:     jsonx.TrimJS(variantString(props, "category")),
		}
		return raw, true

	default:
		return RawNotification{}, false
	}
}

func headerString(msg *dbus.Message, f dbus.HeaderField) string {
	v, ok := msg.Headers[f]
	if !ok {
		return ""
	}
	s, _ := v.Value().(string)
	return s
}

func headerObjectPath(msg *dbus.Message, f dbus.HeaderField) string {
	v, ok := msg.Headers[f]
	if !ok {
		return ""
	}
	switch p := v.Value().(type) {
	case dbus.ObjectPath:
		return string(p)
	case string:
		return p
	}
	return ""
}

func toUint32(v any) (uint32, bool) {
	switch n := v.(type) {
	case uint32:
		return n, true
	case int32:
		if n >= 0 {
			return uint32(n), true
		}
	case uint64:
		return uint32(n), true
	case int64:
		if n >= 0 {
			return uint32(n), true
		}
	case uint:
		return uint32(n), true
	case int:
		if n >= 0 {
			return uint32(n), true
		}
	}
	return 0, false
}

func variantString(m map[string]dbus.Variant, key string) string {
	if m == nil {
		return ""
	}
	v, ok := m[key]
	if !ok {
		return ""
	}
	s, _ := v.Value().(string)
	return s
}

func variantBool(m map[string]dbus.Variant, key string) bool {
	if m == nil {
		return false
	}
	v, ok := m[key]
	if !ok {
		return false
	}
	switch x := v.Value().(type) {
	case bool:
		return x
	case uint8:
		return x != 0
	case int32:
		return x != 0
	case uint32:
		return x != 0
	}
	return false
}

func stripDesktopSuffix(s string) string {
	s = jsonx.TrimJS(s)
	if len(s) <= len(".desktop") || !strings.EqualFold(s[len(s)-len(".desktop"):], ".desktop") {
		return s
	}
	prefix := s[:len(s)-len(".desktop")]
	// Keep 3-segment reverse-DNS IDs whose final segment is literally "desktop"
	// (e.g. "org.telegram.desktop", "com.bitwarden.desktop"), while stripping
	// ".desktop" file extensions ("alma.desktop", "com.slack.Slack.desktop",
	// "org.telegram.desktop.desktop").
	if strings.Count(prefix, ".") == 1 && looksReverseDNS(s) {
		return s
	}
	return jsonx.TrimJS(prefix)
}

var (
	blockBreakRE = lazyre.New(`(?i)<\s*(?:br\s*/?|/\s*(?:p|div|li|tr))\s*>`)
	imgAltRE     = lazyre.New(`(?i)<\s*img\b[^>]*\balt\s*=\s*(?:"([^"]*)"|'([^']*)')[^>]*/?\s*>`)
	htmlTagRE    = lazyre.New(`</?[a-zA-Z][^<>]*>`)
	multiNLRE    = lazyre.New(`\n{3,}`)
)

// StripMarkup removes freedesktop notification HTML subset tags (<b>, <i>, <u>,
// <a href=...>, <img ...>, <br/>, etc.) and unescapes HTML/XML entities while
// preserving plain text (including comparisons like "a < b").
func StripMarkup(s string) string {
	if s == "" {
		return ""
	}
	s = strings.ReplaceAll(s, "\r\n", "\n")
	s = strings.ReplaceAll(s, "\r", "\n")
	if strings.ContainsRune(s, '<') {
		s = blockBreakRE.ReplaceAllString(s, "\n")
		s = imgAltRE.ReplaceAllStringFunc(s, func(m string) string {
			sub := imgAltRE.FindStringSubmatch(m)
			if len(sub) >= 3 {
				if sub[1] != "" {
					return sub[1]
				}
				return sub[2]
			}
			return ""
		})
		s = htmlTagRE.ReplaceAllString(s, "")
	}
	if strings.ContainsRune(s, '&') {
		s = html.UnescapeString(s)
	}
	// Replace non-breaking spaces from &nbsp; with plain spaces before trimming.
	s = strings.ReplaceAll(s, "\u00a0", " ")
	s = multiNLRE.ReplaceAllString(s, "\n\n")
	return jsonx.TrimJS(s)
}

// IsOwnApp reports whether a notification came from Alma itself, so the
// personal agent never loops on its own desktop banners.
func IsOwnApp(raw RawNotification) bool {
	for _, cand := range []string{raw.DesktopEntry, raw.AppName, iconBase(raw.AppIcon)} {
		s := strings.ToLower(stripDesktopSuffix(cand))
		if s == "" {
			continue
		}
		if s == "alma" || s == "alma-desktop" || s == "alma desktop" || s == "alma-server" || s == "alma.appimage" || s == "com.github.electron" {
			return true
		}
		if strings.HasPrefix(s, "com.yetone.alma") || strings.HasPrefix(s, "me.yetone.alma") || strings.Contains(s, "yetone.alma") {
			return true
		}
	}
	return false
}

// iconBase returns an icon theme name when app_icon is not a raw path, or the
// filename stem when it is a file path (e.g. "/usr/share/icons/.../alma.png").
func iconBase(icon string) string {
	icon = jsonx.TrimJS(icon)
	if icon == "" {
		return ""
	}
	if strings.Contains(icon, "/") {
		base := path.Base(icon)
		if dot := strings.LastIndexByte(base, '.'); dot > 0 {
			base = base[:dot]
		}
		return base
	}
	return icon
}

// AppID picks a stable lowercase identifier for mute-list matching and
// per-app batching: desktop-entry first, then app_name, then icon theme name.
func AppID(raw RawNotification) string {
	if s := strings.ToLower(stripDesktopSuffix(raw.DesktopEntry)); s != "" {
		return s
	}
	if s := strings.ToLower(stripDesktopSuffix(raw.AppName)); s != "" {
		return s
	}
	if s := strings.ToLower(iconBase(raw.AppIcon)); s != "" && !strings.HasPrefix(s, "dialog-") && !strings.HasPrefix(s, "notification-") {
		return s
	}
	return "unknown"
}

var linuxAppNames = map[string]string{
	"org.telegram.desktop":      "Telegram",
	"telegram-desktop":          "Telegram",
	"telegram desktop":          "Telegram",
	"telegram":                  "Telegram",
	"discord":                   "Discord",
	"com.discordapp.discord":    "Discord",
	"discord-canary":            "Discord",
	"discord-ptb":               "Discord",
	"vesktop":                   "Vesktop",
	"dev.vencord.vesktop":       "Vesktop",
	"slack":                     "Slack",
	"com.slack.slack":           "Slack",
	"signal-desktop":            "Signal",
	"org.signal.signal":         "Signal",
	"signal":                    "Signal",
	"wechat":                    "WeChat",
	"wechat-universal":          "WeChat",
	"com.tencent.wechat":        "WeChat",
	"com.tencent.xinwechat":     "WeChat",
	"im.riot.riot":              "Element",
	"element-desktop":           "Element",
	"element":                   "Element",
	"firefox":                   "Firefox",
	"org.mozilla.firefox":       "Firefox",
	"firefox-esr":               "Firefox",
	"librewolf":                 "LibreWolf",
	"zen":                       "Zen",
	"zen-browser":               "Zen",
	"app.zen_browser.zen":       "Zen",
	"google-chrome":             "Chrome",
	"com.google.chrome":         "Chrome",
	"chromium":                  "Chromium",
	"org.chromium.chromium":     "Chromium",
	"brave-browser":             "Brave",
	"com.brave.browser":         "Brave",
	"vivaldi-stable":            "Vivaldi",
	"org.mozilla.thunderbird":   "Thunderbird",
	"thunderbird":               "Thunderbird",
	"org.gnome.geary":           "Geary",
	"org.gnome.evolution":       "Evolution",
	"org.gnome.calendar":        "Calendar",
	"spotify":                   "Spotify",
	"com.spotify.client":        "Spotify",
	"whatsapp":                  "WhatsApp",
	"whatsapp-for-linux":        "WhatsApp",
	"feishu":                    "Feishu",
	"bytedance-feishu":          "Feishu",
	"com.bytedance.lark":        "Feishu",
	"lark":                      "Lark",
	"com.electron.lark":         "Lark",
	"zoom":                      "Zoom",
	"us.zoom.zoom":              "Zoom",
	"teams-for-linux":           "Teams",
	"code":                      "VS Code",
	"code-oss":                  "VS Code",
	"com.visualstudio.code":     "VS Code",
	"cursor":                    "Cursor",
	"org.kde.kmail2":            "KMail",
	"org.kde.neochat":           "NeoChat",
	"com.github.alainm23.planify": "Planify",
}

// AppName returns a human-readable app display name for a Linux notification.
func AppName(raw RawNotification, bundleID string) string {
	id := strings.ToLower(bundleID)
	if n, ok := linuxAppNames[id]; ok {
		return n
	}
	rawName := jsonx.TrimJS(raw.AppName)
	if rawName != "" {
		if n, ok := linuxAppNames[strings.ToLower(rawName)]; ok {
			return n
		}
		if !looksReverseDNS(rawName) {
			if hasUpper(rawName) {
				return rawName
			}
			r, size := utf8.DecodeRuneInString(rawName)
			return strings.ToUpper(string(r)) + rawName[size:]
		}
	}
	return macnotify.AppName(id)
}

func looksReverseDNS(s string) bool {
	if strings.Count(s, ".") < 2 || strings.ContainsRune(s, ' ') {
		return false
	}
	low := strings.ToLower(s)
	for _, p := range []string{"org.", "com.", "net.", "io.", "dev.", "im.", "app.", "me.", "xyz.", "uk.", "de.", "fr.", "ru.", "cn."} {
		if strings.HasPrefix(low, p) {
			return true
		}
	}
	return false
}

func hasUpper(s string) bool {
	for _, r := range s {
		if unicode.IsUpper(r) {
			return true
		}
	}
	return false
}

// Obvious Linux system plumbing / OSD daemons whose notifications are never
// worth sending to the LLM. Anything not listed here stays visible in
// seenApps so the user can mute it with one click.
var systemApps = map[string]bool{
	"networkmanager":               true,
	"nm-applet":                    true,
	"nm-connection-editor":         true,
	"org.freedesktop.networkmanager": true,
	"connman":                      true,
	"iwd":                          true,
	"wifi":                         true,
	"blueman":                      true,
	"blueman-applet":               true,
	"blueberry":                    true,
	"bluedevil":                    true,
	"org.kde.bluedevil":            true,
	"org.bluez":                    true,
	"bluetooth":                    true,
	"udiskie":                      true,
	"udisks":                       true,
	"org.freedesktop.udisks2":      true,
	"upower":                       true,
	"org.freedesktop.upower":       true,
	"power-profiles-daemon":        true,
	"xfce4-power-manager":          true,
	"mate-power-manager":           true,
	"powerdevil":                   true,
	"org.kde.powerdevil":           true,
	"battery":                      true,
	"gnome-settings-daemon":        true,
	"kded5":                        true,
	"kded6":                        true,
	"org.kde.plasma.volume":        true,
	"org.kde.spectacle":            true,
	"swayosd":                      true,
	"avizo":                        true,
	"wob":                          true,
	"volnoti":                      true,
	"pa-applet":                    true,
	"pasystray":                    true,
	"volumeicon":                   true,
	"volume":                       true,
	"brightness":                   true,
	"backlight":                    true,
	"brightnessctl":                true,
	"pamixer":                      true,
	"wpctl":                        true,
	"playerctl":                    true,
	"hyprsunset":                   true,
	"flameshot":                    true,
	"spectacle":                    true,
	"grim":                         true,
	"grimblast":                    true,
	"hyprshot":                     true,
	"slurp":                        true,
	"screenshot":                   true,
	"org.gnome.screenshot":         true,
	"xfce4-screenshooter":          true,
	"fcitx":                        true,
	"fcitx5":                       true,
	"org.fcitx.fcitx5":             true,
	"ibus":                         true,
	"cliphist":                     true,
	"copyq":                        true,
	"wl-clipboard":                 true,
	"xclip":                        true,
	"systemd":                      true,
	"org.freedesktop.systemd1":     true,
	"polkit":                       true,
	"org.freedesktop.policykit":    true,
	"dunst":                        true,
	"mako":                         true,
	"swaync":                       true,
}

var osdTagPrefixes = []string{
	"volume", "audio", "mic", "microphone", "mute",
	"brightness", "backlight", "display-brightness", "keyboard-backlight", "kbd-backlight",
	"caps-lock", "capslock", "num-lock", "numlock", "scroll-lock",
	"touchpad", "airplane", "dnd", "do-not-disturb",
	"battery", "power", "osd", "screenshot",
	"bluetooth", "wifi", "network", "wallpaper", "theme", "screen-lock", "idle",
}

func isSystemAppID(id string) bool {
	id = strings.ToLower(stripDesktopSuffix(id))
	if id == "" {
		return false
	}
	if systemApps[id] {
		return true
	}
	if strings.HasPrefix(id, "org.gnome.settingsdaemon") || strings.HasPrefix(id, "gsd-") {
		return true
	}
	return false
}

func isOSDSyncTag(tag string) bool {
	tag = strings.ToLower(jsonx.TrimJS(tag))
	if tag == "" {
		return false
	}
	for _, p := range osdTagPrefixes {
		if tag == p {
			return true
		}
		if strings.HasPrefix(tag, p) {
			next := tag[len(p)]
			if next == '-' || next == '_' || next == '.' || next == ':' {
				return true
			}
		}
	}
	return false
}

// IsSystemNotification reports whether raw is Alma's own banner or Linux
// system/OSD plumbing that should never enter triage or seenApps.
func IsSystemNotification(raw RawNotification) bool {
	if IsOwnApp(raw) {
		return true
	}
	if isSystemAppID(AppID(raw)) || isSystemAppID(raw.AppName) || isSystemAppID(raw.DesktopEntry) {
		return true
	}
	cat := strings.ToLower(jsonx.TrimJS(raw.Category))
	if cat == "device" || strings.HasPrefix(cat, "device.") || cat == "network" || strings.HasPrefix(cat, "network.") {
		return true
	}
	if isOSDSyncTag(raw.SyncTag) {
		return true
	}
	// Percentage bar OSDs (volume/brightness/mic sliders) combine value hint
	// with synchronous stack tags or transient flag.
	if raw.HasValue && (raw.SyncTag != "" || raw.Transient) {
		return true
	}
	return false
}

// IsSkippedApp reports whether bundleID is muted by the user (case-insensitive).
func IsSkippedApp(bundleID string, muted []string) bool {
	id := strings.ToLower(bundleID)
	for _, m := range muted {
		if strings.ToLower(jsonx.TrimJS(m)) == id {
			return true
		}
	}
	return false
}

// Normalize turns a RawNotification into the shared macnotify.Notification
// shape (for BatchByApp / BatchText). ok is false if both title and body are
// empty after stripping markup.
func Normalize(raw RawNotification, seq int64) (macnotify.Notification, bool) {
	title := StripMarkup(raw.Summary)
	body := StripMarkup(raw.Body)
	if title == "" && body == "" {
		return macnotify.Notification{}, false
	}
	if title == "" {
		title, body = body, ""
	} else if body == title {
		body = ""
	}
	id := AppID(raw)
	at := raw.ReceivedAt
	if at.IsZero() {
		at = time.Now()
	}
	return macnotify.Notification{
		RecID:       seq,
		BundleID:    id,
		App:         AppName(raw, id),
		Title:       title,
		Body:        body,
		DeliveredAt: at,
	}, true
}
