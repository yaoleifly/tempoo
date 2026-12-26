package hermes

// Unprefixed names for the JS-semantics helpers of jsregex.go, used by the
// parser files (progress, repair, resolve, stream, scan, policy, recovery).

import "github.com/yetone/alma/server-go/internal/lazyre"

func jsRegexp(src string, ignoreCase bool) *lazyre.Regexp { return polJsRegexp(src, ignoreCase) }
func jsEscapeRegExpCI(value string) string                { return polJsEscapeRegExpCI(value) }
func isJSSpaceAt(s string, i int) bool                    { return polIsJSSpaceAt(s, i) }
func isJSSpaceBefore(s string, i int) (bool, int)         { return polIsJSSpaceBefore(s, i) }
func jsTrimEnd(s string) string                           { return polJsTrimEnd(s) }
func charAt(s string, i int) string                       { return polCharAt(s, i) }

// jsStringify is JSON.stringify for a value that is never undefined at the
// call site ("" otherwise).
func jsStringify(v any) string {
	s, _ := polJsStringify(v)
	return s
}
