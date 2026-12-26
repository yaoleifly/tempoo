package weixinbot

import (
	"os"
	"path/filepath"
	"sync"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// idFields are the field names an id of a message (or of the message a
// ref points at) may use (weixin-ref.ts ID_FIELDS).
var idFields = []string{"svrid", "svr_id", "server_id", "msg_id", "msgid", "message_id", "new_msg_id", "client_id"}

// idsOf is weixin-ref.ts idsOf: every id a message-like object carries, as
// strings ("0" and empty ignored).
func idsOf(v any) []string {
	o, ok := jsonx.AsObject(v)
	if !ok {
		return nil
	}
	var out []string
	for _, f := range idFields {
		switch x := o.Val(f).(type) {
		case string:
			if jsonx.TrimJS(x) != "" && x != "0" {
				out = append(out, jsonx.TrimJS(x))
			}
		case float64:
			if x != 0 {
				out = append(out, jsonx.TrimJS(jsonx.ToString(x)))
			}
		}
	}
	return out
}

// losslessRe is LOSSLESS_RE without its lookahead: the id fields whose
// uint64 values JSON.parse would round (client_id excluded).
var losslessRe = lazyre.New(`"(svrid|svr_id|server_id|msg_id|msgid|message_id|new_msg_id)"(\s*:\s*)(-?\d+)(\s*[,}\]])`)

// parseWeixinJSON is parseWeixinJson: JSON.parse that keeps message ids
// exact, as strings.
func parseWeixinJSON(text string) (any, error) {
	return jsonx.Parse([]byte(losslessRe.ReplaceAllString(text, `"$1"$2"$3"$4`)))
}

// recentTexts is RecentTextStore: a bounded id → text memory of recent
// messages, inbound and outbound, saved to recent-texts.json (2s debounce,
// a .tmp file renamed over it, mode 0600). This process is the file's only
// writer while the bot is Go's.
type recentTexts struct {
	mu    sync.Mutex
	limit int
	file  string
	keys  []string // insertion order, oldest first
	m     map[string]string
	timer *time.Timer
}

func newRecentTexts(limit int, file string) *recentTexts {
	r := &recentTexts{limit: limit, file: file, m: map[string]string{}}
	if file == "" {
		return r
	}
	data, err := os.ReadFile(file)
	if err != nil {
		return r
	}
	v, err := jsonx.Parse(data)
	if err != nil {
		return r
	}
	arr, _ := v.([]any)
	for _, e := range arr {
		pair, ok := e.([]any)
		if !ok || len(pair) < 2 {
			continue
		}
		k, ok1 := pair[0].(string)
		t, ok2 := pair[1].(string)
		if ok1 && ok2 {
			r.set(k, t)
		}
	}
	r.trim()
	return r
}

func (r *recentTexts) set(k, t string) {
	if _, ok := r.m[k]; ok {
		for i, x := range r.keys {
			if x == k {
				r.keys = append(r.keys[:i], r.keys[i+1:]...)
				break
			}
		}
	}
	r.keys = append(r.keys, k)
	r.m[k] = t
}

func (r *recentTexts) trim() {
	for len(r.keys) > r.limit {
		delete(r.m, r.keys[0])
		r.keys = r.keys[1:]
	}
}

func (r *recentTexts) remember(ids []string, text string) {
	t := jsonx.TrimJS(text)
	if t == "" || len(ids) == 0 {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		r.set(id, t)
	}
	r.trim()
	if r.file != "" && r.timer == nil {
		r.timer = time.AfterFunc(2*time.Second, r.flush)
	}
}

func (r *recentTexts) lookup(ids []string) string {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, id := range ids {
		if t := r.m[id]; t != "" {
			return t
		}
	}
	return ""
}

// flush writes pending changes now (stop, tests).
func (r *recentTexts) flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.timer != nil {
		r.timer.Stop()
		r.timer = nil
	}
	if r.file == "" {
		return
	}
	arr := make([]any, len(r.keys))
	for i, k := range r.keys {
		arr[i] = []any{k, r.m[k]}
	}
	_ = os.MkdirAll(filepath.Dir(r.file), 0o755)
	tmp := r.file + ".tmp"
	if err := os.WriteFile(tmp, jsonx.Marshal(arr), 0o600); err != nil {
		return
	}
	_ = os.Rename(tmp, r.file)
}

const quoteMax = 1000

// quoteContext is weixin-ref.ts quoteContext: the context line to prepend
// for a quote ("" when the item quotes nothing); an unrestorable quote is
// reported as such.
func quoteContext(ref any, store *recentTexts) string {
	o, ok := jsonx.AsObject(ref)
	if !ok {
		return ""
	}
	var parts []string
	title := ""
	if s, ok := o.Val("title").(string); ok {
		title = jsonx.TrimJS(s)
	}
	inline := ""
	mi := o.Val("message_item")
	if mo, ok := jsonx.AsObject(mi); ok {
		if ti, ok := jsonx.AsObject(mo.Val("text_item")); ok {
			if s, ok := ti.Val("text").(string); ok {
				inline = jsonx.TrimJS(s)
			}
		}
	}
	ids := append(idsOf(o), idsOf(mi)...)
	body := inline
	if body == "" {
		body = store.lookup(ids)
	}
	if title != "" {
		parts = append(parts, title)
	}
	if body != "" && body != title {
		if u := utf16.Encode([]rune(body)); len(u) > quoteMax {
			body = string(utf16.Decode(u[:quoteMax])) + "…"
		}
		parts = append(parts, body)
	}
	if len(parts) > 0 {
		s := "[引用: " + parts[0]
		for _, p := range parts[1:] {
			s += " | " + p
		}
		return s + "]"
	}
	if len(ids) > 0 {
		return "[引用了一条消息（编号 " + ids[0] + "），但无法还原其内容 / quoted a message whose content could not be restored]"
	}
	return "[引用了一条消息，但无法还原其内容 / quoted a message whose content could not be restored]"
}

// seenSet is inbound-dedupe.ts BoundedSeenSet: the last limit ids, trimmed
// to the newest half when exceeded.
type seenSet struct {
	limit int
	order []string
	m     map[string]bool
}

func newSeenSet(limit int) *seenSet { return &seenSet{limit: limit, m: map[string]bool{}} }

// checkAndMark reports whether id was seen already; it marks it otherwise.
func (s *seenSet) checkAndMark(id string) bool {
	if s.m[id] {
		return true
	}
	s.m[id] = true
	s.order = append(s.order, id)
	if len(s.order) > s.limit {
		keep := s.order[len(s.order)-s.limit/2:]
		s.order = append([]string(nil), keep...)
		s.m = make(map[string]bool, len(s.order))
		for _, k := range s.order {
			s.m[k] = true
		}
	}
	return false
}
