package turns

// G7 (c) part 2 (retryshell.go): generation-error.ts toPublicGenerationError
// and what it reads (limitResetAt, parseDurationMs, retry-classify.ts
// usageLimitResetFromText), on the error Go sent as Node deserializes it
// (go-turn-bridge.ts deserializeError: the TurnError's JSON fields on an
// Error, its originalError, lastError and cause the same).

import (
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

const msMin = 60_000.0

func jsISOms(ms float64) string {
	return time.UnixMilli(int64(math.Trunc(ms))).UTC().Format("2006-01-02T15:04:05.000Z")
}

// optionalString is generation-error.ts's for a string.
func optionalString(s string) (string, bool) {
	t := jsonx.TrimJS(s)
	return t, t != ""
}

// optionalAny is optionalString for a parsed JSON value.
func optionalAny(v any) (string, bool) {
	switch x := v.(type) {
	case string:
		return optionalString(x)
	case float64:
		return jsonx.FormatNumber(x), true
	}
	return "", false
}

var (
	redactBearerRE = lazyre.New(`(?i)(authorization\s*[:=]\s*["']?bearer\s+)[^\s,"'}]+`)
	redactKeyRE    = lazyre.New(`(?i)(["']?(?:api[_-]?key|token|secret)["']?\s*[:=]\s*["'])[^"']+(["'])`)
)

// redactSecrets is generation-error.ts's before its .slice(0, 2000), which
// jsSliceValue does where the value is written.
func redactSecrets(s string) string {
	s = redactBearerRE.ReplaceAllString(s, "${1}[REDACTED]")
	return redactKeyRE.ReplaceAllString(s, "${1}[REDACTED]${2}")
}

// jsCut16 is s.slice(0, n) on s's UTF-16 units: the whole characters
// that fit and, when the cut lands inside a surrogate pair, the pair's high
// surrogate, which JS keeps alone (0 when there is none).
func jsCut16(s string, n int) (string, rune) {
	u := 0
	for i, r := range s {
		w := 1
		if r >= 0x10000 {
			w = 2
		}
		if u+w > n {
			if w == 2 && u+1 == n {
				hi, _ := utf16.EncodeRune(r)
				return s[:i], hi
			}
			return s[:i], 0
		}
		u += w
	}
	return s, 0
}

// jsSliceValue is s.slice(0, n) as a value jsonx writes as JSON.stringify
// does: a high surrogate the cut left alone is written "\udXXX" (a Go
// string cannot hold it, and jsonx would write U+FFFD as
// wellFormedJsonStringify does; Node's broadcastThreadSync is plain
// JSON.stringify).
func jsSliceValue(s string, n int) any {
	p, hi := jsCut16(s, n)
	if hi == 0 {
		return p
	}
	q := jsonx.MarshalString(p)
	return jsonx.Raw(q[:len(q)-1] + fmt.Sprintf(`\u%04x"`, hi))
}

type providerErr struct {
	message, typ, code       string
	hasMsg, hasType, hasCode bool
}

// parseProviderError is generation-error.ts's on a parsed JSON value.
func parseProviderError(v any, depth int) providerErr {
	root, _ := jsonx.AsObject(v)
	var errObj *jsonx.Object
	if root != nil {
		errObj, _ = jsonx.AsObject(root.Val("error"))
	}
	if errObj == nil {
		errObj = root
	}
	var nested providerErr
	if errObj != nil && depth < 2 {
		if md, ok := jsonx.AsObject(errObj.Val("metadata")); ok {
			if raw, ok := md.Val("raw").(string); ok {
				if pv, err := jsonx.Parse([]byte(raw)); err == nil {
					nested = parseProviderError(pv, depth+1)
				}
			}
		}
	}
	out := nested
	if errObj != nil {
		if !out.hasMsg {
			out.message, out.hasMsg = optionalAny(errObj.Val("message"))
		}
		if !out.hasType {
			out.typ, out.hasType = optionalAny(errObj.Val("type"))
		}
		if !out.hasCode {
			out.code, out.hasCode = optionalAny(errObj.Val("code"))
		}
	}
	return out
}

var durationRE = lazyre.New(`(\d+(?:\.\d+)?)(ms|d|h|m|s)`)
var plainSecsRE = lazyre.New(`^\d+(\.\d+)?$`)

// parseDurationMs is generation-error.ts's.
func parseDurationMs(value string) (float64, bool) {
	v := jsonx.TrimJS(value)
	if plainSecsRE.MatchString(v) {
		return jsonx.StringToNumber(v) * 1000, true
	}
	total := 0.0
	matched := ""
	for _, m := range durationRE.FindAllStringSubmatch(v, -1) {
		n := jsonx.StringToNumber(m[1])
		switch m[2] {
		case "d":
			total += n * 86_400_000
		case "h":
			total += n * 3_600_000
		case "m":
			total += n * 60_000
		case "s":
			total += n * 1000
		default:
			total += n
		}
		matched += m[0]
	}
	return total, matched != "" && matched == v
}

func finiteNum(s string) (float64, bool) {
	n := jsonx.StringToNumber(s)
	return n, !math.IsNaN(n) && !math.IsInf(n, 0)
}

// limitResetAt is generation-error.ts's for a plain-object header map.
func limitResetAt(headers map[string]string, body string, hasBody bool, now float64) (string, bool) {
	keys := make([]string, 0, len(headers))
	for k := range headers {
		keys = append(keys, k)
	}
	sort.Strings(keys) // JSON.parse keeps Go's (sorted) key order
	headerOf := func(name string) (string, bool) {
		for _, k := range keys {
			if strings.ToLower(k) == name {
				return optionalString(headers[k])
			}
		}
		return "", false
	}
	var at []float64
	if ms, ok := headerOf("retry-after-ms"); ok {
		if n, ok := finiteNum(ms); ok {
			at = append(at, now+n)
		}
	}
	if ra, ok := headerOf("retry-after"); ok {
		if n, ok := finiteNum(ra); ok {
			at = append(at, now+n*1000)
		} else if d, ok := jsDateParse(ra); ok {
			at = append(at, d)
		}
	}
	for _, name := range keys {
		k := strings.ToLower(name)
		v, ok := headerOf(k)
		if !ok {
			continue
		}
		if strings.HasPrefix(k, "anthropic-ratelimit-") && strings.HasSuffix(k, "-reset") && len(k) > len("anthropic-ratelimit-")+len("-reset")-1 {
			left, ok := headerOf(strings.TrimSuffix(k, "-reset") + "-remaining")
			if d, dok := jsDateParse(v); ok && left == "0" && dok {
				at = append(at, d)
			}
		} else if strings.HasPrefix(k, "x-ratelimit-reset") && (len(k) == len("x-ratelimit-reset") || k[len("x-ratelimit-reset")] == '-') {
			left, lok := headerOf(strings.Replace(k, "-reset", "-remaining", 1))
			if d, ok := parseDurationMs(v); ok && (!lok || left == "0") {
				at = append(at, now+d)
			}
		}
	}
	if hasBody && body != "" {
		if m := retryDelayRE.FindStringSubmatch(body); m != nil {
			if d, ok := parseDurationMs(m[1]); ok {
				at = append(at, now+d)
			}
		}
		if w, ok := usageLimitResetFromText(body, now); ok {
			if d, ok := jsDateParse(w); ok {
				at = append(at, d)
			}
		}
	}
	if len(at) == 0 {
		return "", false
	}
	mx := at[0]
	for _, x := range at[1:] {
		mx = math.Max(mx, x)
	}
	return jsISOms(mx), true
}

var (
	retryDelayRE      = lazyre.New(`"retryDelay"\s*:\s*"([^"]+)"`)
	usageRetryAfterRE = lazyre.New(`(?i)\bretry[-_\s]?after\s*[:=]\s*(\d+(?:\.\d+)?)\s*(ms|s|sec|secs|seconds?|m|min|mins|minutes?|h|hr|hrs|hours?|d|days?)?\b`)
	usageResetInRE    = lazyre.New(`(?i)\b(?:try again|resets?)\s+in\s+(?:(\d+)\s*(?:days?|d)\b(?:\s*(?:,\s*and\b|,|\band\b)\s*|\s+)?)?(?:(\d+)\s*(?:hours?|hrs?|h)\b(?:\s*(?:,\s*and\b|,|\band\b)\s*|\s+)?)?(?:(\d+)\s*(?:minutes?|mins?|m)\b(?:\s*(?:,\s*and\b|,|\band\b)\s*|\s+)?)?(?:(\d+)\s*(?:seconds?|secs?|s)\b)?`)
	usageISORE        = lazyre.New(`(?i)(?:not asked again\s+(?:before|until|after|at)|available again\s+(?:at|on|after|before)|before|after|until|at|resets?(?:\s+(?:at|on))?)\s+(\d{4}-\d{2}-\d{2}[T ]\d{1,2}:\d{2}(?::\d{2})?)\s*(?:\(?\s*(?:UTC|GMT)\s*([+-]\d{1,2})?(?::?(\d{2}))?\s*\)?|Z)?`)
	usageMonthDayRE   = lazyre.New(`(?i)(?:not asked again\s+(?:before|until|after|at)|available again\s+(?:at|on|after|before)|try again\s+(?:at|on|before|after)|before|after|until|at|resets?(?:\s+(?:at|on))?)\s+([A-Za-z]{3,9})\s+(\d{1,2})(?:st|nd|rd|th)?(?:,\s*(\d{4}))?(?:,?\s+at)?,?\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm)?(?:\s*(?:\(([A-Za-z_]+(?:/[A-Za-z0-9_+-]+)+)\)|\(?\s*(?:UTC|GMT)\s*([+-]\d{1,2})?(?::?(\d{2}))?\s*\)?|Z\b))?`)
	usageClockRE      = lazyre.New(`(?i)(?:before|after|until|at|resets?(?: at)?)\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm)?\s*\(?\s*(?:UTC|GMT)\s*([+-]\d{1,2})?(?::?(\d{2}))?`)
	usageClockIANARE  = lazyre.New(`(?i)(?:before|after|until|try again\s+at|resets?(?:\s+at)?)\s+(\d{1,2})(?::(\d{2}))?\s*(am|pm)?\s*\(([A-Za-z_]+(?:/[A-Za-z0-9_+-]+)+)\)`)
)

var usageMonthMap = map[string]time.Month{
	"jan": time.January, "january": time.January,
	"feb": time.February, "february": time.February,
	"mar": time.March, "march": time.March,
	"apr": time.April, "april": time.April,
	"may": time.May,
	"jun": time.June, "june": time.June,
	"jul": time.July, "july": time.July,
	"aug": time.August, "august": time.August,
	"sep": time.September, "sept": time.September, "september": time.September,
	"oct": time.October, "october": time.October,
	"nov": time.November, "november": time.November,
	"dec": time.December, "december": time.December,
}

func signOr1(n float64) float64 {
	switch {
	case n > 0:
		return 1
	case n < 0:
		return -1
	}
	return 1 // Math.sign(n || 1)
}

func numOr0(s string) float64 {
	if s == "" {
		return 0
	}
	return jsonx.StringToNumber(s)
}

// usageLimitResetFromText is retry-classify.ts's, extended with multi-day
// durations, month-day + time formats, and latest-timestamp selection.
func usageLimitResetFromText(text string, now float64) (string, bool) {
	best := 0.0
	hasBest := false
	consider := func(at float64) {
		if math.IsNaN(at) || math.IsInf(at, 0) || at <= 0 {
			return
		}
		if !hasBest || at > best {
			best = at
			hasBest = true
		}
	}

	for _, m := range usageRetryAfterRE.FindAllStringSubmatch(text, -1) {
		n := jsonx.StringToNumber(m[1])
		if !math.IsNaN(n) && !math.IsInf(n, 0) && n > 0 {
			u := strings.ToLower(m[2])
			ms := n * 1000
			switch {
			case u == "ms":
				ms = n
			case strings.HasPrefix(u, "d"):
				ms = n * 86_400_000
			case strings.HasPrefix(u, "h"):
				ms = n * 3_600_000
			case strings.HasPrefix(u, "m"):
				ms = n * 60_000
			}
			consider(now + ms)
		}
	}
	for _, m := range usageResetInRE.FindAllStringSubmatch(text, -1) {
		if m[1] == "" && m[2] == "" && m[3] == "" && m[4] == "" {
			continue
		}
		ms := numOr0(m[1])*86_400_000 + numOr0(m[2])*3_600_000 + numOr0(m[3])*60_000 + numOr0(m[4])*1000
		if ms > 0 {
			consider(now + ms)
		}
	}
	var dateSpans [][2]int
	insideDateSpan := func(pos int) bool {
		for _, sp := range dateSpans {
			if pos >= sp[0] && pos < sp[1] {
				return true
			}
		}
		return false
	}
	sub := func(idx []int, g int) string {
		if len(idx) <= 2*g+1 || idx[2*g] < 0 {
			return ""
		}
		return text[idx[2*g]:idx[2*g+1]]
	}

	for _, idx := range usageISORE.FindAllStringSubmatchIndex(text, -1) {
		off := 0.0
		if s2 := sub(idx, 2); s2 != "" {
			n := jsonx.StringToNumber(s2)
			off = n*60 + signOr1(n)*numOr0(sub(idx, 3))
		}
		if base, ok := jsDateParse(strings.Replace(sub(idx, 1), " ", "T", 1) + "Z"); ok {
			consider(base - off*msMin)
			dateSpans = append(dateSpans, [2]int{idx[0], idx[1]})
		}
	}
	nowT := time.UnixMilli(int64(math.Trunc(now)))
	for _, idx := range usageMonthDayRE.FindAllStringSubmatchIndex(text, -1) {
		mon, ok := usageMonthMap[strings.ToLower(sub(idx, 1))]
		s5, s6 := sub(idx, 5), sub(idx, 6)
		if !ok || (s5 == "" && s6 == "") {
			continue
		}
		day := int(jsonx.StringToNumber(sub(idx, 2)))
		h := int(jsonx.StringToNumber(sub(idx, 4)))
		mi := int(numOr0(s5))
		ap := strings.ToLower(s6)
		if ap == "pm" && h < 12 {
			h += 12
		}
		if ap == "am" && h == 12 {
			h = 0
		}
		if day < 1 || day > 31 || h < 0 || h > 23 || mi < 0 || mi > 59 {
			continue
		}
		var loc *time.Location
		switch {
		case sub(idx, 7) != "":
			if loaded, err := time.LoadLocation(strings.TrimSpace(sub(idx, 7))); err == nil {
				loc = loaded
			}
		case sub(idx, 8) != "":
			offH := numOr0(sub(idx, 8))
			offMin := int(offH*60 + signOr1(offH)*numOr0(sub(idx, 9)))
			loc = time.FixedZone("UTC", offMin*60)
		default:
			loc = time.UTC
		}
		if loc == nil {
			continue
		}
		ref := nowT.In(loc)
		year := ref.Year()
		s3 := sub(idx, 3)
		hasYear := s3 != ""
		if hasYear {
			year = int(jsonx.StringToNumber(s3))
		}
		cand := time.Date(year, mon, day, h, mi, 0, 0, loc)
		if !hasYear {
			if cand.Before(ref.Add(-45 * 24 * time.Hour)) {
				cand = cand.AddDate(1, 0, 0)
			} else if cand.After(ref.Add(180 * 24 * time.Hour)) {
				cand = cand.AddDate(-1, 0, 0)
			}
		}
		consider(float64(cand.UnixMilli()))
		dateSpans = append(dateSpans, [2]int{idx[0], idx[1]})
	}
	for _, idx := range usageClockIANARE.FindAllStringSubmatchIndex(text, -1) {
		if insideDateSpan(idx[0]) {
			continue
		}
		s2, s3 := sub(idx, 2), sub(idx, 3)
		h := jsonx.StringToNumber(sub(idx, 1))
		mi := numOr0(s2)
		ap := strings.ToLower(s3)
		if ap == "pm" && h < 12 {
			h += 12
		}
		if ap == "am" && h == 12 {
			h = 0
		}
		if h <= 23 && mi <= 59 && (s2 != "" || ap != "") {
			if loc, err := time.LoadLocation(strings.TrimSpace(sub(idx, 4))); err == nil {
				ref := nowT.In(loc)
				cand := time.Date(ref.Year(), ref.Month(), ref.Day(), int(h), int(mi), 0, 0, loc)
				if !cand.After(nowT) {
					cand = cand.AddDate(0, 0, 1)
				}
				consider(float64(cand.UnixMilli()))
			}
		}
	}
	for _, idx := range usageClockRE.FindAllStringSubmatchIndex(text, -1) {
		if insideDateSpan(idx[0]) {
			continue
		}
		s2, s3 := sub(idx, 2), sub(idx, 3)
		if s2 == "" && s3 == "" {
			continue
		}
		h := jsonx.StringToNumber(sub(idx, 1))
		mi := numOr0(s2)
		ap := strings.ToLower(s3)
		if ap == "pm" && h < 12 {
			h += 12
		}
		if ap == "am" && h == 12 {
			h = 0
		}
		if h > 23 || mi > 59 {
			continue
		}
		offH := numOr0(sub(idx, 4))
		offMin := offH*60 + signOr1(offH)*numOr0(sub(idx, 5))
		d := time.UnixMilli(int64(now)).UTC()
		at := float64(time.Date(d.Year(), d.Month(), d.Day(), int(h), int(mi), 0, 0, time.UTC).UnixMilli()) - offMin*msMin
		for at <= now {
			at += 24 * 60 * msMin
		}
		for at-now > 24*60*msMin {
			at -= 24 * 60 * msMin
		}
		consider(at)
	}
	if !hasBest {
		return "", false
	}
	return jsISOms(best), true
}

// publicGenerationError is toPublicGenerationError(error) (the fallback
// 'Generation failed').
func publicGenerationError(e *nodebridge.TurnError, nowT time.Time) *jsonx.Object {
	now := float64(nowT.UnixMilli())
	var message, providerMessage, typ, code, responseBody, resetAt string
	var hasMessage, hasProvider, hasType, hasCode, hasBody, hasReset bool
	var statusCode *float64
	var retryable *bool
	take := func(dst *string, has *bool, v string, ok bool) {
		if !*has && ok {
			*dst, *has = v, true
		}
	}
	queue := []*nodebridge.TurnError{e}
	seen := map[*nodebridge.TurnError]bool{}
	for len(queue) > 0 && len(seen) < 12 {
		r := queue[0]
		queue = queue[1:]
		if r == nil || seen[r] {
			continue
		}
		seen[r] = true
		v, ok := optionalString(r.Message)
		take(&message, &hasMessage, v, ok)
		if statusCode == nil && r.StatusCode != 0 {
			s := float64(r.StatusCode)
			statusCode = &s
		}
		if retryable == nil && r.IsRetryable != nil {
			b := *r.IsRetryable
			retryable = &b
		}
		if !hasReset && (len(r.ResponseHeaders) > 0 || r.ResponseBody != "") {
			resetAt, hasReset = limitResetAt(r.ResponseHeaders, r.ResponseBody, r.ResponseBody != "", now)
		}
		if _, ok := optionalString(r.ResponseBody); ok {
			take(&responseBody, &hasBody, redactSecrets(jsonx.TrimJS(r.ResponseBody)), true)
			if pv, err := jsonx.Parse([]byte(r.ResponseBody)); err == nil {
				pe := parseProviderError(pv, 0)
				take(&providerMessage, &hasProvider, pe.message, pe.hasMsg)
				take(&typ, &hasType, pe.typ, pe.hasType)
				take(&code, &hasCode, pe.code, pe.hasCode)
			}
		}
		// 'code' in record: the record itself is a provider payload.
		if r.Code != "" {
			m, mok := optionalString(r.Message)
			take(&providerMessage, &hasProvider, m, mok)
			c, cok := optionalString(r.Code)
			take(&code, &hasCode, c, cok)
		}
		queue = append(queue, r.LastError, r.OriginalError, r.Cause)
	}
	isRateLimit := (statusCode != nil && *statusCode == 429) || fatalProviderError(e) == "usage-limit"
	if !isRateLimit {
		k := strings.ToLower(code + " " + typ)
		for _, s := range []string{"rate_limit", "ratelimit", "usage_limit", "quota", "resource_exhausted", "too_many_requests"} {
			if strings.Contains(k, s) {
				isRateLimit = true
				break
			}
		}
	}
	if !hasReset && isRateLimit {
		resetAt, hasReset = usageLimitResetFromText(providerMessage+"\n"+message, now)
	}
	o := jsonx.NewObject()
	switch {
	case hasProvider:
		o.Set("message", providerMessage)
	case hasMessage:
		o.Set("message", message)
	default:
		o.Set("message", "Generation failed")
	}
	if statusCode != nil {
		o.Set("statusCode", *statusCode)
	}
	if hasType && typ != "" {
		o.Set("type", typ)
	}
	if hasCode && code != "" {
		o.Set("code", code)
	}
	if retryable != nil {
		o.Set("retryable", *retryable)
	}
	if hasBody && responseBody != "" {
		o.Set("responseBody", jsSliceValue(responseBody, 2000))
	}
	if hasReset && resetAt != "" {
		o.Set("resetAt", resetAt)
	}
	return o
}
