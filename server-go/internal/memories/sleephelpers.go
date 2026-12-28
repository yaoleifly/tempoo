package memories

// B76: the sleep cycle's pure helpers, ported from
// electron/memory-sleep-helpers.ts and electron/memory-chronology.ts.

import (
	"errors"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/lazyre"
	"golang.org/x/text/unicode/norm"

	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/jsonx"
)

// memoryTimeRules is MEMORY_TIME_RULES.
const memoryTimeRules = `Preserve original message sent-at timestamps and known timezones. Resolve relative dates against the ORIGINAL message, never memory creation/access/update time or today's date. Store absolute event, planned deadline and actual completion dates separately in the memory content. For time-sensitive memories, also include the original source sent-at and timezone in the content so the anchor survives independent retrieval. A promise is not completion; importing an old record does not make its event recent. Preserve these distinctions through deduplication and synthesis. Unknown source dates/timezones must remain unknown; do not infer them from memory saved-at.`

// localDateKey is localDateKey(date): the local calendar day.
func localDateKey(t time.Time) string { return t.Local().Format("2006-01-02") }

var dailyTimeRE = lazyre.New(`^(\d{1,2}):(\d{2})$`)

// parseDailyTime is parseDailyTime(value) on a string; ok false for null.
func parseDailyTime(v any) (hour, minute int, ok bool) {
	s, isStr := v.(string)
	if !isStr {
		return 0, 0, false
	}
	m := dailyTimeRE.FindStringSubmatch(jsonx.TrimJS(s))
	if m == nil {
		return 0, 0, false
	}
	hour, _ = strconv.Atoi(m[1])
	minute, _ = strconv.Atoi(m[2])
	if hour > 23 || minute > 59 {
		return 0, 0, false
	}
	return hour, minute, true
}

// dateMs is Date.parse(s) (NaN when it does not parse).
func dateMs(v any) float64 {
	s, ok := v.(string)
	if !ok {
		return math.NaN()
	}
	ms, ok := cron.DateParseISO(s)
	if !ok {
		return math.NaN()
	}
	return ms
}

// dateKeyOf is localDateKey(new Date(startedAt)); "Invalid" for a date
// that does not parse (NaN-NaN-NaN in Node: it matches no day).
func dateKeyOf(v any) string {
	ms := dateMs(v)
	if math.IsNaN(ms) {
		return "NaN-NaN-NaN"
	}
	return localDateKey(time.UnixMilli(int64(ms)))
}

// shouldBackOff is shouldBackOff(recent, today, threshold).
func shouldBackOff(recent []*jsonx.Object, today string, threshold int) bool {
	n := 0
	for _, r := range recent {
		if r.Val("status") != "failed" {
			break
		}
		if dateKeyOf(r.Val("startedAt")) != today {
			break
		}
		n++
		if n >= threshold {
			return true
		}
	}
	return false
}

// synthItem is one entry of MergeResponse.synthesize.
type synthItem struct {
	content    string
	durability string
}

var firstObjectRE = lazyre.New(`\{[\s\S]*\}`)

// parseMergeResponse is parseMergeResponse(text, cluster).
func parseMergeResponse(text string, cluster []*sleepMemory) (deleteIDs []string, synth []synthItem) {
	valid := map[string]bool{}
	for _, m := range cluster {
		valid[m.id] = true
	}
	match := firstObjectRE.FindString(text)
	if match == "" {
		return nil, nil
	}
	parsed, err := jsonx.Parse([]byte(match))
	if err != nil {
		return nil, nil
	}
	var obj *jsonx.Object
	switch v := parsed.(type) {
	case *jsonx.Object:
		obj = v
	case []any:
		return nil, nil // obj.delete of an array is undefined
	default:
		return nil, nil
	}
	if a, ok := obj.Val("delete").([]any); ok {
		for _, x := range a {
			if s, ok := x.(string); ok && valid[s] {
				deleteIDs = append(deleteIDs, s)
			}
		}
	}
	if a, ok := obj.Val("synthesize").([]any); ok {
		for _, entry := range a {
			e, ok := entry.(*jsonx.Object)
			if !ok {
				continue // null, a primitive; an array has no .content
			}
			content := ""
			if s, ok := e.Val("content").(string); ok {
				content = jsonx.TrimJS(s)
			}
			if content == "" {
				continue
			}
			d := "permanent"
			if e.Val("durability") == "temporary" {
				d = "temporary"
			}
			synth = append(synth, synthItem{content, d})
		}
	}
	return deleteIDs, synth
}

var jsWhitespace = lazyre.New(`[\t\n\v\f\r \x{a0}\x{1680}\x{2000}-\x{200a}\x{2028}\x{2029}\x{202f}\x{205f}\x{3000}\x{feff}]+`)

// normalizeMemoryContent is s.normalize('NFC').replace(/\s+/g, ' ').trim().
func normalizeMemoryContent(s string) string {
	return jsonx.TrimJS(jsWhitespace.ReplaceAllString(norm.NFC.String(s), " "))
}

// errNullMetadata is the TypeError reading a property of a null metadata.
var errNullMetadata = errors.New("Cannot read properties of null (reading 'durability')")

// metaObject is a memory's metadata as a property read sees it; a null
// metadata throws (Node's TypeError), any other non-object reads nothing.
func metaObject(v any) (*jsonx.Object, error) {
	if v == nil {
		return nil, errNullMetadata
	}
	if o, ok := v.(*jsonx.Object); ok {
		return o, nil
	}
	return jsonx.NewObject(), nil
}

// looseMeta is `metadata && typeof metadata === 'object' ? metadata : {}`.
func looseMeta(v any) *jsonx.Object {
	if o, ok := v.(*jsonx.Object); ok {
		return o
	}
	return jsonx.NewObject()
}

// orZero is `x ?? 0` as a number.
func orZero(v any) float64 {
	if v == nil {
		return 0
	}
	return jsonx.ToNumber(v)
}

// rankScore is survivorRank.
func rankScore(m *sleepMemory) (float64, error) {
	meta, err := metaObject(m.metadata)
	if err != nil {
		return 0, err
	}
	score := 0.0
	if meta.Val("durability") == "permanent" {
		score = 1_000_000
	}
	importance := orZero(meta.Val("importance")) * 1000
	access := math.Min(orZero(meta.Val("accessCount")), 10_000)
	recency := math.Floor(dateMs(m.updatedAt) / 1000)
	return score + importance + access + recency/1e9, nil
}

// sortByRank sorts a copy of ms by rank, highest first, as Array#sort
// with (a, b) => rank(b) - rank(a) does (stable; NaN compares equal).
func sortByRank(ms []*sleepMemory) ([]*sleepMemory, error) {
	ranks := make(map[*sleepMemory]float64, len(ms))
	for _, m := range ms {
		r, err := rankScore(m)
		if err != nil {
			return nil, err
		}
		ranks[m] = r
	}
	out := append([]*sleepMemory(nil), ms...)
	sort.SliceStable(out, func(i, j int) bool { return ranks[out[j]]-ranks[out[i]] < 0 })
	return out, nil
}

// anchor is a MemoryOriginAnchor.
type anchor struct{ messageID, sentAt, timeZone string }

func (a anchor) object() *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("messageId", a.messageID)
	o.Set("sentAt", a.sentAt)
	o.Set("timeZone", a.timeZone)
	return o
}

// utcAliases are the zone names Intl resolves to "UTC".
var utcAliases = map[string]bool{
	"UTC": true, "Etc/UTC": true, "Etc/UCT": true, "UCT": true, "Etc/Universal": true, "Universal": true,
	"Etc/Zulu": true, "Zulu": true, "GMT": true, "Etc/GMT": true, "Etc/GMT0": true, "GMT0": true,
	"Etc/GMT+0": true, "Etc/GMT-0": true, "GMT+0": true, "GMT-0": true, "Etc/Greenwich": true, "Greenwich": true,
}

var zoneNameRE = lazyre.New(`^[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+){0,2}$`)

// validMessageTimeZone is validMessageTimeZone(value): an IANA name Go's
// zone database knows ("" otherwise). Deviation: Intl also canonicalizes
// the letter case and accepts offset names; those are "" here.
func validMessageTimeZone(v any) string {
	s, ok := v.(string)
	if !ok || len(s) > 100 {
		return ""
	}
	if utcAliases[s] {
		return "UTC"
	}
	if !zoneNameRE.MatchString(s) || s == "Local" {
		return ""
	}
	if _, err := time.LoadLocation(s); err != nil {
		return ""
	}
	return s
}

// validatedMemoryAnchors is validatedMemoryAnchors(value).
func validatedMemoryAnchors(v any) []anchor {
	a, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []anchor
	seen := map[anchor]int{}
	for _, entry := range a {
		row, ok := entry.(*jsonx.Object)
		if !ok {
			continue
		}
		id, ok1 := row.Val("messageId").(string)
		sent, ok2 := row.Val("sentAt").(string)
		if !ok1 || !ok2 {
			continue
		}
		ms := dateMs(sent)
		if math.IsNaN(ms) {
			continue
		}
		iso, err := cron.ISOString(ms)
		if err != nil {
			continue
		}
		tz := validMessageTimeZone(row.Val("timeZone"))
		if tz == "" {
			tz = "unknown"
		}
		an := anchor{id, iso, tz}
		// Map#set on an existing key keeps its first position.
		if _, dup := seen[an]; dup {
			continue
		}
		seen[an] = len(out)
		out = append(out, an)
	}
	return out
}

// maxAnchors is MAX_MEMORY_ANCHORS: a merged memory keeps this many
// sources at most.
const maxAnchors = 24

// cappedAnchors is cappedMemoryAnchors(anchors): all of a few, else the
// earliest and the latest ones, which carry the span the memory covers.
// Every nightly tidy joined the lists and nothing cut them, so some
// memories held hundreds (Discord: LagunAPaTa).
func cappedAnchors(as []anchor) []anchor {
	if len(as) <= maxAnchors {
		return as
	}
	byTime := slices.Clone(as)
	// ISO strings: their order is the time's.
	slices.SortStableFunc(byTime, func(a, b anchor) int { return strings.Compare(a.sentAt, b.sentAt) })
	return append(byTime[:maxAnchors/2:maxAnchors/2], byTime[len(byTime)-maxAnchors/2:]...)
}

// sourceSpan is sourceSpan(anchors), what the model reads of a memory's
// sources: when they were sent and in which time zones. Not their ids,
// which say nothing to it.
func sourceSpan(as []anchor) string {
	first, last := as[0].sentAt, as[0].sentAt
	var zones []string
	for _, a := range as {
		first, last = min(first, a.sentAt), max(last, a.sentAt)
		if !slices.Contains(zones, a.timeZone) {
			zones = append(zones, a.timeZone)
		}
	}
	zone := strings.Join(zones, ", ")
	if len(zones) > 3 {
		zone = strings.Join(zones[:3], ", ") + " and " + strconv.Itoa(len(zones)-3) + " more"
	}
	if len(as) == 1 {
		return "source message sent-at: " + first + ", timezone: " + zone
	}
	span := first
	if first != last {
		span += " to " + last
	}
	return strconv.Itoa(len(as)) + " source messages sent-at: " + span + ", timezone: " + zone
}

// memoryTemporalContext is memoryTemporalContext(memory).
func memoryTemporalContext(m *sleepMemory) string {
	anchors := validatedMemoryAnchors(looseMeta(m.metadata).Val("originAnchors"))
	savedAt := "unknown"
	if ms := dateMs(m.createdAt); !math.IsNaN(ms) {
		if iso, err := cron.ISOString(ms); err == nil {
			savedAt = iso
		}
	}
	src := "original message time/timezone unknown"
	if len(anchors) > 0 {
		src = sourceSpan(anchors)
	}
	return "[Memory saved-at: " + savedAt + "; " + src + "; saved-at is NOT event/due/completion time.]"
}

// temporalDuplicateIdentity is temporalDuplicateIdentity(memory).
func temporalDuplicateIdentity(m *sleepMemory) string {
	meta := looseMeta(m.metadata)
	anchors := validatedMemoryAnchors(meta.Val("originAnchors"))
	if len(anchors) > 0 {
		keys := make([]string, len(anchors))
		for i, a := range anchors {
			keys[i] = jsonx.MarshalString(a.object())
		}
		sort.Slice(keys, func(i, j int) bool { return utf16Less(keys[i], keys[j]) })
		arr := make([]any, len(keys))
		for i, k := range keys {
			arr[i] = k
		}
		return jsonx.MarshalString(arr)
	}
	if meta.Val("durability") == "temporary" {
		return "unknown-source:" + m.id
	}
	return ""
}

// utf16Less is Array#sort's default (UTF-16 code unit) order.
func utf16Less(a, b string) bool {
	ua, ub := utf16Units(a), utf16Units(b)
	for i := 0; i < len(ua) && i < len(ub); i++ {
		if ua[i] != ub[i] {
			return ua[i] < ub[i]
		}
	}
	return len(ua) < len(ub)
}

func utf16Units(s string) []uint16 {
	out := make([]uint16, 0, len(s))
	for _, r := range s {
		if r >= 0x10000 {
			r -= 0x10000
			out = append(out, uint16(0xd800+(r>>10)), uint16(0xdc00+(r&0x3ff)))
			continue
		}
		out = append(out, uint16(r))
	}
	return out
}

// requiresTemporalMediation is requiresTemporalMediation(memories).
func requiresTemporalMediation(ms []*sleepMemory) bool {
	for _, m := range ms {
		meta := looseMeta(m.metadata)
		if meta.Val("durability") == "temporary" || len(validatedMemoryAnchors(meta.Val("originAnchors"))) > 0 {
			return true
		}
	}
	return false
}

// errBadTags is the TypeError of iterating a tags value that is not
// iterable.
var errBadTags = errors.New("meta.tags is not iterable")

// buildSynthesisMetadata is buildSynthesisMetadata(cluster, representative,
// durability), as the metadata addMemory is handed. hasImportance false
// means the representative had none (the spread then leaves it out).
func buildSynthesisMetadata(cluster []*sleepMemory, rep *sleepMemory, durability string) (meta *jsonx.Object, hasImportance bool, err error) {
	repMeta, err := metaObject(rep.metadata)
	if err != nil {
		return nil, false, err
	}
	tags := []any{"sleep-merged"}
	seen := map[string]bool{`"sleep-merged"`: true}
	add := func(t any) {
		if _, obj := t.(*jsonx.Object); !obj {
			if _, arr := t.([]any); !arr {
				k := jsonx.MarshalString(t)
				if seen[k] {
					return
				}
				seen[k] = true
			}
		}
		tags = append(tags, t)
	}
	var maxAccess any = float64(0)
	var anchors []any
	for _, m := range cluster {
		mm, err := metaObject(m.metadata)
		if err != nil {
			return nil, false, err
		}
		switch t := mm.Val("tags").(type) {
		case nil:
		case []any:
			for _, x := range t {
				add(x)
			}
		case string:
			for _, r := range t {
				add(string(r))
			}
		default:
			return nil, false, errBadTags
		}
		if ac := orZeroRaw(mm.Val("accessCount")); jsonx.ToNumber(ac) > jsonx.ToNumber(maxAccess) {
			maxAccess = ac
		}
		for _, a := range validatedMemoryAnchors(mm.Val("originAnchors")) {
			anchors = append(anchors, a.object())
		}
	}
	out := jsonx.NewObject()
	out.Set("source", "auto")
	out.Set("durability", durability)
	out.Set("tags", tags)
	imp, hasImportance := repMeta.Get("importance")
	if hasImportance {
		out.Set("importance", imp)
	}
	out.Set("accessCount", maxAccess)
	final := cappedAnchors(validatedMemoryAnchors(anchors))
	fa := make([]any, len(final))
	for i, a := range final {
		fa[i] = a.object()
	}
	out.Set("originAnchors", fa)
	// Whose it is and where it came from outlive the merge: a cluster
	// never mixes agents, or screen activity with conversations.
	if id := repMeta.Val("botId"); jsonx.Truthy(id) {
		out.Set("botId", id)
	}
	if fromActivity(repMeta) {
		out.Set("activitySource", activitySource)
	}
	return out, hasImportance, nil
}

func orZeroRaw(v any) any {
	if v == nil {
		return float64(0)
	}
	return v
}

// cosineSimilarity is cosineSimilarity(a, b) on Float32Arrays: the sums
// are JS doubles of float32 elements.
func cosineSimilarity(a, b []float32) float64 {
	if len(a) != len(b) {
		return 0
	}
	var dot, na, nb float64
	for i := range a {
		x, y := float64(a[i]), float64(b[i])
		// float64(…) keeps arm64 from fusing the multiply-add (FMA), so the
		// sums are a JS engine's.
		dot += float64(x * y)
		na += float64(x * x)
		nb += float64(y * y)
	}
	if na == 0 || nb == 0 {
		return 0
	}
	return dot / math.Sqrt(na*nb)
}

// nearDuplicate is one near-duplicate merge: losers are archived into keep.
type nearDuplicate struct {
	keep   *sleepMemory
	losers []*sleepMemory
}

// nearDuplicates picks what a cluster may merge without the model. The
// cluster is joined at the LLM's low bound, so two of its members can be
// near-identical while the rest only share a subject: a memory is dropped
// only for one it is itself a near-duplicate of (dup), never because
// others in the cluster are. ranked is best first; rest is what stays,
// in the cluster's own order.
func nearDuplicates(cluster, ranked []*sleepMemory, dup func(a, b string) bool) (merges []nearDuplicate, rest []*sleepMemory) {
	gone := map[string]bool{}
	for i, keep := range ranked {
		if gone[keep.id] {
			continue
		}
		d := nearDuplicate{keep: keep}
		for _, m := range ranked[i+1:] {
			if !gone[m.id] && dup(keep.id, m.id) {
				d.losers = append(d.losers, m)
			}
		}
		if len(d.losers) == 0 {
			continue
		}
		for _, m := range d.losers {
			gone[m.id] = true
		}
		merges = append(merges, d)
	}
	for _, m := range cluster {
		if !gone[m.id] {
			rest = append(rest, m)
		}
	}
	return merges, rest
}

// splitCluster breaks up a cluster of more than limit memories. How close
// two unrelated memories score depends on the embedding model: with
// multilingual-e5-small every pair of a Chinese memory store is above
// 0.7, so the default bound joins the whole store into one cluster
// (Discord: SongRenShuo). The closest pairs are joined first, down to the
// pair that would make a group larger than limit; what is joined by then
// are the groups, and bound is the lowest similarity that joined any.
func splitCluster(pairs []simPair, limit int) (groups [][]string, bound float64) {
	sorted := append([]simPair(nil), pairs...)
	sort.SliceStable(sorted, func(a, b int) bool { return sorted[a].sim > sorted[b].sim })
	parent, size := map[string]string{}, map[string]int{}
	find := func(x string) string {
		if _, ok := parent[x]; !ok {
			parent[x], size[x] = x, 1
		}
		for parent[x] != x {
			parent[x] = parent[parent[x]]
			x = parent[x]
		}
		return x
	}
	var order []string
	seen := map[string]bool{}
	for _, p := range sorted {
		ra, rb := find(p.a), find(p.b)
		if ra != rb {
			if size[ra]+size[rb] > limit {
				break
			}
			parent[ra] = rb
			size[rb] += size[ra]
		}
		bound = p.sim
		for _, id := range []string{p.a, p.b} {
			if !seen[id] {
				seen[id] = true
				order = append(order, id)
			}
		}
	}
	at := map[string]int{}
	for _, id := range order {
		root := find(id)
		g, ok := at[root]
		if !ok {
			g = len(groups)
			at[root] = g
			groups = append(groups, nil)
		}
		groups[g] = append(groups[g], id)
	}
	return groups, bound
}
