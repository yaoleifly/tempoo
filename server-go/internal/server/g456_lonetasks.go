package server

// G456: a tasks.json holding a lone surrogate (a task's output cut through
// an emoji, JSON.stringify writes it as \udXXX) left every task read to
// Node at each launch: Go's copy was never seeded, so GET /api/agents and
// a Node-less turn's Task woke Node ("tasks file lone surrogate", PostHog
// server_node_woke). A Go string cannot hold the surrogate, but the
// records' texts are JSON: each record is the file's own element,
// compacted, so its escapes stay as JSON.stringify writes them. Go keeps
// that text only when it is JSON.stringify of the record for certain: with
// each lone escape read as U+FFFD it must equal what Go writes for the
// record it parsed (loose), and every escape must be lowercase, as
// JSON.stringify writes them. The list text drops the messages member from
// it, checked the same way. A record whose id, resumeFrom or
// parentThreadId holds one stays Node's (G445). Kill switch
// ALMA_NODE_LONE_TASKS=1.

import (
	"bytes"
	"encoding/json"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// loneEscFull is one surrogate escape, whole.
var loneEscFull = lazyre.New(`\\u[dD][89a-fA-F][0-9a-fA-F]{2}`)

// readLoneTaskFile is readIdleTaskFileWhy for a file with a lone surrogate:
// the records read loose, and for each the file's element text.
func readLoneTaskFile() (ids []string, recs []*jsonx.Object, raws []string, why string) {
	const lone = "tasks file lone surrogate"
	if os.Getenv("ALMA_NODE_LONE_TASKS") == "1" {
		return nil, nil, nil, lone
	}
	p, err := idleTaskFile()
	if err != nil {
		return nil, nil, nil, "no home folder"
	}
	data, err := os.ReadFile(p)
	if err != nil {
		return nil, nil, nil, "tasks file unreadable"
	}
	ids, recs, src, why := parseTaskFile(data, true)
	if why != "" {
		return nil, nil, nil, why
	}
	if len(recs) == 0 {
		return ids, recs, nil, ""
	}
	elems, ok := jsonElements(data)
	if !ok {
		return nil, nil, nil, lone
	}
	raws = make([]string, len(recs))
	for i, n := range src {
		if n >= len(elems) {
			return nil, nil, nil, lone
		}
		raws[i] = elems[n]
	}
	return ids, recs, raws, ""
}

// jsonElements is each element of a JSON array, compacted (escapes kept).
func jsonElements(data []byte) ([]string, bool) {
	dec := json.NewDecoder(bytes.NewReader(data))
	if t, err := dec.Token(); err != nil || t != json.Delim('[') {
		return nil, false
	}
	var out []string
	for dec.More() {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			return nil, false
		}
		var b bytes.Buffer
		if err := json.Compact(&b, raw); err != nil {
			return nil, false
		}
		out = append(out, b.String())
	}
	if t, err := dec.Token(); err != nil || t != json.Delim(']') {
		return nil, false
	}
	return out, true
}

// loneTaskTexts is the record's text and list text from its element raw,
// when they are what JSON.stringify writes: text and list are Go's for the
// record read loose.
func loneTaskTexts(raw, text, list string) (string, string, bool) {
	if !asStringified(raw, text) {
		return "", "", false
	}
	members, ok := objectMembers(raw)
	if !ok {
		return "", "", false
	}
	kept := members[:0:0]
	for _, m := range members {
		if !strings.HasPrefix(m, `"messages":`) {
			kept = append(kept, m)
		}
	}
	rawList := "{" + strings.Join(kept, ",") + "}"
	if !asStringified(rawList, list) {
		return "", "", false
	}
	return raw, rawList, true
}

// asStringified: raw, its surrogate escapes (all lowercase) read as
// U+FFFD, is want.
func asStringified(raw, want string) bool {
	ok := true
	got := loneEscFull.ReplaceAllStringFunc(raw, func(m string) string {
		if m != strings.ToLower(m) {
			ok = false
		}
		return "�"
	})
	return ok && got == want
}

// objectMembers splits a compact JSON object's text into its members.
func objectMembers(s string) ([]string, bool) {
	if len(s) < 2 || s[0] != '{' || s[len(s)-1] != '}' {
		return nil, false
	}
	body := s[1 : len(s)-1]
	if body == "" {
		return nil, true
	}
	var out []string
	depth, start, inStr, esc := 0, 0, false, false
	for i := 0; i < len(body); i++ {
		c := body[i]
		if inStr {
			switch {
			case esc:
				esc = false
			case c == '\\':
				esc = true
			case c == '"':
				inStr = false
			}
			continue
		}
		switch c {
		case '"':
			inStr = true
		case '{', '[':
			depth++
		case '}', ']':
			depth--
		case ',':
			if depth == 0 {
				out = append(out, body[start:i])
				start = i + 1
			}
		}
	}
	return append(out, body[start:]), depth == 0 && !inStr
}
