package refs

// G394: POST /api/refs/translate answered in Go. Node's route asked
// translateSegments (references/translate.ts) to run the tool model
// through referenceSmallText; Go validated and deferred, so selecting text
// to translate woke Node. Small (the same tool-model call, 30 s, trimmed,
// null on failure) now makes it; a call Go does not make (inGo false) or a
// nil Small still goes to Node. Kill switch ALMA_NODE_REFS_TRANSLATE=1.

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

var (
	translateFenceOpen  = lazyre.New("(?i)^```(?:json)?" + jsSpaceClass + "*")
	translateFenceClose = lazyre.New("```" + jsSpaceClass + "*$")
)

// translateTarget is the route's target: a non-blank string trimmed and cut
// to 40 UTF-16 units, else English; ok false where the cut would split a
// surrogate pair (a lone half Go cannot hold).
func translateTarget(v any) (string, bool) {
	t, isStr := v.(string)
	if !isStr || jsonx.TrimJS(t) == "" {
		return "English", true
	}
	t = jsonx.TrimJS(t)
	n := 0
	for i, r := range t {
		w := 1
		if r > 0xFFFF {
			w = 2
		}
		if n+w > 40 {
			return t[:i], n == 40
		}
		n += w
	}
	return t, true
}

// translateSegments is translate.ts's: one numbered batch, parsed back
// strictly (same count) or nil; a segment left empty keeps the original.
func translateSegments(ctx context.Context, small SmallTextFunc, segments []string, target string) (out []string, inGo bool) {
	system := strings.Join([]string{
		"You translate user-selected passages into " + target + " for in-place display.",
		"Input: a JSON array of strings, one per paragraph, in order.",
		"Output: ONLY a JSON array of strings of the SAME length and order — each the translation of the input at that index.",
		"Translate faithfully and idiomatically; keep the register of the source. Keep code identifiers, file paths, URLs, numbers, product names and inline markup exactly as written.",
		"If a segment is already in " + target + ", return it unchanged. Never add notes, never merge or split segments, no markdown fences.",
	}, " ")
	raw, ok, inGo := small(ctx, system, string(jsonx.Marshal(segments)))
	if !inGo {
		return nil, false
	}
	if !ok || raw == "" {
		return nil, true
	}
	cleaned := translateFenceOpen.ReplaceAllString(raw, "")
	cleaned = jsonx.TrimJS(translateFenceClose.ReplaceAllString(cleaned, ""))
	var parsed any
	if json.Unmarshal([]byte(cleaned), &parsed) != nil {
		start, end := strings.Index(cleaned, "["), strings.LastIndex(cleaned, "]")
		if start == -1 || end <= start {
			if len(segments) == 1 {
				return []string{cleaned}, true
			}
			return nil, true
		}
		if json.Unmarshal([]byte(cleaned[start:end+1]), &parsed) != nil {
			return nil, true
		}
	}
	arr, isArr := parsed.([]any)
	if !isArr || len(arr) != len(segments) {
		return nil, true
	}
	out = make([]string, len(arr))
	for i, t := range arr {
		if s, isStr := t.(string); isStr && jsonx.TrimJS(s) != "" {
			out[i] = s
		} else {
			out[i] = segments[i]
		}
	}
	return out, true
}

// translateInGo answers the route once its checks passed; errDefer leaves
// it to Node.
func (s *Service) translateInGo(w http.ResponseWriter, r *http.Request, b *jsonx.Object, segments []string) error {
	if s.Small == nil || os.Getenv("ALMA_NODE_REFS_TRANSLATE") == "1" {
		return errDefer
	}
	target, ok := translateTarget(b.Val("target"))
	if !ok {
		return errDefer
	}
	out, inGo := translateSegments(r.Context(), s.Small, segments, target)
	if !inGo {
		return httpx.DeferBecause("translate model")
	}
	if out == nil {
		httpx.Error(w, r, 502, "Translation came back unusable — try again.")
		return nil
	}
	httpx.JSON(w, r, 200, obj("translations", out))
	return nil
}
