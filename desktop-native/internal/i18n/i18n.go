// Package i18n reads the Electron renderer's locale files (shared/locales,
// copied by scripts/sync-locales.sh) the way i18next does: nested keys,
// {{name}} interpolation and the English fallback.
package i18n

import (
	"embed"
	"encoding/json"
	"strconv"
	"strings"
	"sync"
)

//go:embed locales/*.json
var files embed.FS

var (
	mu     sync.RWMutex
	lang   = "en"
	tag    = "en"
	cat    = "en" // CatalogOf(tag); T asks for it with every string
	tables = map[string]map[string]string{}
)

func load(code string) map[string]string {
	if t, ok := tables[code]; ok {
		return t
	}
	t := map[string]string{}
	if b, err := files.ReadFile("locales/" + code + ".json"); err == nil {
		var tree map[string]any
		if json.Unmarshal(b, &tree) == nil {
			flatten("", tree, t)
		}
	}
	tables[code] = t
	return t
}

func flatten(prefix string, v any, out map[string]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, c := range x {
			if prefix != "" {
				k = prefix + "." + k
			}
			flatten(k, c, out)
		}
	case string:
		out[prefix] = x
	}
}

// Code maps a language setting ("zh-CN", "ja", "en-US") to a locale file.
func Code(language string) string {
	l := strings.ToLower(language)
	switch {
	case strings.HasPrefix(l, "zh"):
		return "zh"
	case strings.HasPrefix(l, "ja"):
		return "ja"
	case strings.HasPrefix(l, "ru"):
		return "ru"
	case strings.HasPrefix(l, "ko"):
		return "ko"
	case strings.HasPrefix(l, "vi"):
		return "vi"
	case strings.HasPrefix(l, "tr"):
		return "tr"
	}
	return "en"
}

// Traditional reports whether a language tag is Traditional Chinese: the
// Hant script, or a region that writes it (Taiwan, Hong Kong, Macau).
func Traditional(language string) bool {
	l := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(language)), "_", "-")
	for _, p := range []string{"zh-hant", "zh-tw", "zh-hk", "zh-mo"} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

// SetLanguage picks the locale T reads.
func SetLanguage(language string) {
	mu.Lock()
	lang = Code(language)
	tag = strings.TrimSpace(language)
	cat = CatalogOf(language)
	mu.Unlock()
	if OnSet != nil { // i18next's caches: ['localStorage']
		OnSet(tag)
	}
}

// OnSet, when set, is called with each language SetLanguage takes.
var OnSet func(language string)

// Tag is the language setting as given ("zh-TW", "zh", "en-US"), for the
// dates Intl formats by the full tag; T reads Language's file.
func Tag() string {
	mu.RLock()
	defer mu.RUnlock()
	return tag
}

// CatalogOf is the locale file for a language setting: Code, but "zh-TW"
// for Traditional Chinese, which Code calls "zh" like Simplified.
func CatalogOf(language string) string {
	if Traditional(language) {
		return "zh-TW"
	}
	return Code(language)
}

// Catalog is the locale file T reads. Use it for what is worded (text,
// caches of text), Language for what the two Chinese share (date order,
// plurals).
func Catalog() string {
	mu.RLock()
	defer mu.RUnlock()
	return cat
}

// Language is the current locale code.
func Language() string {
	mu.RLock()
	defer mu.RUnlock()
	return lang
}

// T translates key, falling back to English and then to fallback (or the
// key); Traditional Chinese falls back to Simplified before English. args
// are name, value pairs for {{name}}.
func T(key string, fallback string, args ...any) string {
	mu.Lock()
	cur := load(cat)
	base := load(lang)
	en := load("en")
	code := lang
	mu.Unlock()
	key = pluralKey(cur, code, key, args)
	s, ok := cur[key]
	if !ok {
		s, ok = base[key]
	}
	if !ok {
		s, ok = en[key]
	}
	if !ok {
		s = fallback
		if s == "" {
			s = key
		}
	}
	for i := 0; i+1 < len(args); i += 2 {
		name, _ := args[i].(string)
		var val string
		switch v := args[i+1].(type) {
		case string:
			val = v
		default:
			b, _ := json.Marshal(v)
			val = string(b)
		}
		s = strings.ReplaceAll(s, "{{"+name+"}}", val)
		s = strings.ReplaceAll(s, "{{ "+name+" }}", val)
	}
	return rebrandAlma(s)
}

// Counted joins a number and the word that counts it, "3 files". A Korean
// counter stands against its number: "3개 파일".
func Counted(n, word string) string {
	if Language() == "ko" {
		return n + word
	}
	return n + " " + word
}

// Has reports whether key exists in English.
func Has(key string) bool {
	mu.Lock()
	defer mu.Unlock()
	_, ok := load("en")[key]
	return ok
}

// pluralKey moves an i18next plural key (key_one, key_other) to the form
// the language's CLDR rule picks for the count argument, when its
// catalogue has that form. Callers choose _one for 1 and _other for the
// rest, which is all English and the CJK catalogues need; Russian splits
// the rest into one (21, 31), few (2-4, 22-24) and many (5-20, 25).
func pluralKey(cur map[string]string, code, key string, args []any) string {
	if code != "ru" {
		return key
	}
	i := strings.LastIndexByte(key, '_')
	if i < 0 {
		return key
	}
	switch key[i+1:] {
	case "zero", "one", "two", "few", "many", "other":
	default:
		return key
	}
	n, ok := countArg(args)
	if !ok {
		return key
	}
	k := key[:i+1] + ruPlural(n)
	if _, ok := cur[k]; ok {
		return k
	}
	return key
}

// countArg is the whole number given as "count", if any.
func countArg(args []any) (int, bool) {
	for i := 0; i+1 < len(args); i += 2 {
		if name, _ := args[i].(string); name != "count" {
			continue
		}
		switch v := args[i+1].(type) {
		case int:
			return v, true
		case int64:
			return int(v), true
		case int32:
			return int(v), true
		case uint:
			return int(v), true
		case float64:
			if v == float64(int(v)) {
				return int(v), true
			}
		case string:
			if n, err := strconv.Atoi(strings.TrimSpace(v)); err == nil {
				return n, true
			}
		}
		return 0, false
	}
	return 0, false
}

// ruPlural is CLDR's Russian rule for whole numbers.
func ruPlural(n int) string {
	if n < 0 {
		n = -n
	}
	m10, m100 := n%10, n%100
	switch {
	case m10 == 1 && m100 != 11:
		return "one"
	case m10 >= 2 && m10 <= 4 && (m100 < 12 || m100 > 14):
		return "few"
	}
	return "many"
}
