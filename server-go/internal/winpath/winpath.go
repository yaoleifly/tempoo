// Package winpath finds what was added to Windows' PATH while Alma runs.
//
// An installer (Codex's, npm's, Node's) writes its folder to the user's PATH
// in the registry. A program already running keeps the PATH it was started
// with: Alma put Codex in place and then said a terminal couldn't find it
// (alma-releases #1086: Hubery0228).
package winpath

import "strings"

func norm(dir string) string {
	return strings.ToLower(strings.TrimRight(strings.TrimSpace(dir), `\/`))
}

// Late are now's folders that cur, a PATH too, lacks.
func Late(cur, now string) []string {
	if now == "" {
		return nil
	}
	have := map[string]bool{"": true}
	for _, d := range strings.Split(cur, ";") {
		have[norm(d)] = true
	}
	var out []string
	for _, d := range strings.Split(now, ";") {
		if n := norm(d); !have[n] {
			have[n] = true
			out = append(out, d)
		}
	}
	return out
}

// Widen is cur with now's further folders behind its own.
func Widen(cur, now string) string {
	late := Late(cur, now)
	if len(late) == 0 {
		return cur
	}
	if cur != "" {
		late = append([]string{cur}, late...)
	}
	return strings.Join(late, ";")
}

// WidenEnv is env ("k=v") with its PATH widened the same way.
func WidenEnv(env []string, now string) []string {
	for i, kv := range env {
		k, v, _ := strings.Cut(kv, "=")
		if !strings.EqualFold(k, "path") {
			continue
		}
		wide := Widen(v, now)
		if wide == v {
			return env
		}
		out := append([]string(nil), env...)
		out[i] = k + "=" + wide
		return out
	}
	return env
}
