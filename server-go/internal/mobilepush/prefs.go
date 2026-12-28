package mobilepush

// How much a phone wants to be told (X: @Orz_C), as
// electron/mobile-push-prefs.ts: sent as `notify` with the phone's push
// registration, stored as JSON in mobile_push_devices.notify_prefs, and
// applied before anything is sent.

import (
	"crypto/sha256"
	"encoding/hex"
	"strconv"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Prefs is MobilePushPrefs.
type Prefs struct {
	Level   string // all | needs | off
	Sound   bool
	Batch   int // minutes: 0, 5, 15, 60
	Mirrors []string
	Lang    string // en | zh | ja
}

// DefaultPrefs is DEFAULT_PUSH_PREFS: everything, at once, with sound.
var DefaultPrefs = Prefs{Level: "all", Sound: true, Batch: 0, Mirrors: []string{}, Lang: "en"}

const mirrorsMax = 32

// ParsePrefs is parsePushPrefs: the `notify` a phone sent, every field
// defaulted; nil when it sent none (keep what is stored).
func ParsePrefs(raw any) *Prefs {
	r, ok := jsonx.AsObject(raw)
	if !ok {
		return nil
	}
	p := Prefs{Level: "all", Sound: true, Lang: "en", Mirrors: []string{}}
	if l, _ := r.Val("level").(string); l == "needs" || l == "off" {
		p.Level = l
	}
	if b, ok := r.Val("sound").(bool); ok && !b {
		p.Sound = false
	}
	if n, ok := r.Val("batch").(float64); ok && (n == 5 || n == 15 || n == 60) {
		p.Batch = int(n)
	}
	if list, ok := r.Val("mirrors").([]any); ok {
		seen := map[string]bool{}
		for _, v := range list {
			m, ok := v.(string)
			if !ok || m == "" || len(utf16.Encode([]rune(m))) > 128 || seen[m] {
				continue
			}
			seen[m] = true
			p.Mirrors = append(p.Mirrors, m)
			if len(p.Mirrors) == mirrorsMax {
				break
			}
		}
	}
	if l, _ := r.Val("lang").(string); l == "zh" || l == "ja" || l == "ko" {
		p.Lang = l
	}
	return &p
}

// readPrefs is readPushPrefs: the stored column, nil for none.
func readPrefs(stored *string) *Prefs {
	if stored == nil || *stored == "" {
		return nil
	}
	v, err := jsonx.Parse([]byte(*stored))
	if err != nil {
		return &DefaultPrefs
	}
	if p := ParsePrefs(v); p != nil {
		return p
	}
	return &DefaultPrefs
}

// writePrefs is writePushPrefs: the column's text, in Node's key order.
func writePrefs(p *Prefs) any {
	if p == nil {
		return nil
	}
	mirrors := make([]any, len(p.Mirrors))
	for i, m := range p.Mirrors {
		mirrors[i] = m
	}
	o := jsonx.NewRecord(5)
	o.Set("level", p.Level)
	o.Set("sound", p.Sound)
	o.Set("batch", float64(p.Batch))
	o.Set("mirrors", mirrors)
	o.Set("lang", p.Lang)
	return string(jsonx.Marshal(o))
}

// digestTitle is digestTitle: how many things a summary stands for.
func digestTitle(n int, lang string) string {
	switch lang {
	case "zh":
		return strconv.Itoa(n) + " 条更新"
	case "ja":
		return strconv.Itoa(n) + " 件の更新"
	case "ko":
		return "업데이트 " + strconv.Itoa(n) + "개"
	}
	return strconv.Itoa(n) + " updates"
}

// Mesh is a herdr-core terminal as one key across the computers of an hc
// mesh (core-ids.ts meshOf).
type Mesh struct {
	Core, Key string
	Own       bool
}

func (c Content) data(k string) string {
	for _, kv := range c.Data {
		if kv[0] == k {
			return kv[1]
		}
	}
	return ""
}

// Urgent is isUrgentPush: whether the push waits on the user.
func Urgent(c Content) bool {
	switch c.Kind {
	case "question":
		return true
	case "agent":
		return c.Category != "herdr.done"
	case "legion":
		return c.data("legionAsk") != "" || c.data("legionBrief") != ""
	}
	return false
}

// route is pushRoute: "drop", "send" or "quiet" for one phone.
func route(p *Prefs, c Content) string {
	if p.Level == "off" || (p.Level == "needs" && !Urgent(c)) {
		return "drop"
	}
	if c.Mesh != nil && !c.Mesh.Own {
		for _, m := range p.Mirrors {
			if m == c.Mesh.Core {
				return "drop"
			}
		}
	}
	if !p.Sound {
		return "quiet"
	}
	return "send"
}

// MeshCollapseID is meshCollapseId: the same on every computer of the mesh.
func MeshCollapseID(key string) string {
	sum := sha256.Sum256([]byte(key))
	return "agent:m:" + hex.EncodeToString(sum[:])[:16]
}

// digestContent is digestContent: the summary of what a window held,
// newest last.
func digestContent(held []Content, lang string) Content {
	latest := held[len(held)-1]
	var titles []string
	seen := map[string]bool{}
	for i := len(held) - 1; i >= 0; i-- {
		t := cut(held[i].Title, titleMax)
		if t == "" {
			t = "Alma"
		}
		if !seen[t] {
			seen[t] = true
			titles = append(titles, t)
		}
	}
	body := ""
	for i, t := range titles {
		if i > 0 {
			body += " · "
		}
		body += t
	}
	data := make([][2]string, 0, len(latest.Data)+1)
	for _, kv := range latest.Data {
		if kv[0] != "digest" {
			data = append(data, kv)
		}
	}
	data = append(data, [2]string{"digest", strconv.Itoa(len(held))})
	return Content{ThreadID: latest.ThreadID, Title: digestTitle(len(held), lang), Body: body, Kind: latest.Kind, Data: data}
}
