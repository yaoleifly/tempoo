package herdrtranscript

import "bytes"

var (
	userWord         = []byte(`"user"`)
	agentWord        = []byte(`"assistant"`)
	textBlockWord    = []byte(`"type":"text"`)
	textContentWord  = []byte(`"content":"`)
	queuedWord       = []byte("queued_command")
	localCommandWord = []byte("local_command")
)

// MayHoldUser reports whether a line of the transcript could hold a message
// of the user's, told from its bytes: false is certain, Parse would give no
// "user" item. Few lines of a long session are the user's, and most bytes
// of the others are results and pictures, passed over here without being
// parsed. (The agents write JSON as JSON.stringify does: no key twice, no
// letter escaped.)
func (t *Transcript) MayHoldUser(line []byte) bool {
	switch t.format() {
	case Claude:
		return claudeMayHoldUser(line)
	case Codex, Pi:
		return bytes.Contains(line, userWord) // the message's role
	}
	return true
}

// MayHoldMessage is MayHoldUser for a message of the user's or the agent's:
// false is certain, Parse would give no "user" and no "assistant" item.
func (t *Transcript) MayHoldMessage(line []byte) bool {
	switch t.format() {
	case Claude, OpenCode, Grok, CodeBuddy:
		if bytes.Contains(line, agentWord) && (bytes.Contains(line, textBlockWord) || bytes.Contains(line, textContentWord)) {
			return true
		}
		return claudeMayHoldUser(line)
	case Codex, Pi:
		return bytes.Contains(line, userWord) || bytes.Contains(line, agentWord)
	}
	return true
}

// claudeMayHoldUser: a "user" line with something besides tool results, a
// message queued mid-turn (queued_command), or a command run in the
// composer (local_command).
func claudeMayHoldUser(line []byte) bool {
	typ, message := "", -1
	ok := eachMember(line, 0, func(key []byte, at int) bool {
		switch string(key) {
		case "type":
			typ = plainString(line, at)
			return typ == "user" && message < 0
		case "message":
			message = at
			return typ == ""
		}
		return true
	})
	switch {
	case !ok || typ == "":
		return true
	case typ == "user":
		return message < 0 || !onlyResults(line, message)
	case typ == "attachment":
		return bytes.Contains(line, queuedWord)
	case typ == "system":
		return bytes.Contains(line, localCommandWord)
	}
	return false
}

// onlyResults reports whether the content of the message at i is tool
// results and nothing else.
func onlyResults(b []byte, i int) bool {
	only := false
	eachMember(b, i, func(key []byte, at int) bool {
		if string(key) != "content" {
			return true
		}
		if b[at] != '[' {
			return false
		}
		n := 0
		for i := at + 1; ; {
			i = skipSpace(b, i)
			if i >= len(b) {
				return false
			}
			switch b[i] {
			case ']':
				only = n > 0
				return false
			case ',':
				i++
				continue
			}
			typ := ""
			eachMember(b, i, func(key []byte, at int) bool {
				if string(key) == "type" {
					typ = plainString(b, at)
				}
				return typ == ""
			})
			if typ != "tool_result" {
				return false
			}
			n++
			if i = skipValue(b, i); i < 0 {
				return false
			}
		}
	})
	return only
}

// eachMember calls fn with the key of each member of the object at i, and
// where its value begins, until it answers false. It answers whether there
// was an object that could be read that far.
func eachMember(b []byte, i int, fn func(key []byte, at int) bool) bool {
	i = skipSpace(b, i)
	if i >= len(b) || b[i] != '{' {
		return false
	}
	for i++; ; {
		i = skipSpace(b, i)
		if i >= len(b) {
			return false
		}
		switch b[i] {
		case '}':
			return true
		case ',':
			i++
			continue
		case '"':
		default:
			return false
		}
		end := skipString(b, i+1)
		if end < 0 {
			return false
		}
		key := b[i+1 : end-1]
		i = skipSpace(b, end)
		if i >= len(b) || b[i] != ':' {
			return false
		}
		if i = skipSpace(b, i+1); i >= len(b) {
			return false
		}
		if !fn(key, i) {
			return true
		}
		if i = skipValue(b, i); i < 0 {
			return false
		}
	}
}

// eachItem calls fn with where each item of the array at i begins, until it
// answers false.
func eachItem(b []byte, i int, fn func(at int) bool) {
	if i >= len(b) || b[i] != '[' {
		return
	}
	for i++; ; {
		i = skipSpace(b, i)
		if i >= len(b) || b[i] == ']' {
			return
		}
		if b[i] == ',' {
			i++
			continue
		}
		if !fn(i) {
			return
		}
		if i = skipValue(b, i); i < 0 {
			return
		}
	}
}

func skipSpace(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\r' || b[i] == '\n') {
		i++
	}
	return i
}

// plainString is the string at i, "" when there is none.
func plainString(b []byte, i int) string {
	if b[i] != '"' {
		return ""
	}
	end := skipString(b, i+1)
	if end < 0 {
		return ""
	}
	return string(b[i+1 : end-1])
}

// skipString is where the string whose first character is at i ends, past
// its quote; -1 when it doesn't.
func skipString(b []byte, i int) int {
	for from := i; ; {
		q := bytes.IndexByte(b[i:], '"')
		if q < 0 {
			return -1
		}
		q += i
		k := q
		for k > from && b[k-1] == '\\' {
			k--
		}
		i = q + 1
		if (q-k)%2 == 0 {
			return i
		}
	}
}

// skipValue is where the value at i ends; -1 when it doesn't.
func skipValue(b []byte, i int) int {
	depth := 0
	for i < len(b) {
		switch b[i] {
		case '"':
			if i = skipString(b, i+1); i < 0 || depth == 0 {
				return i
			}
			continue
		case '{', '[':
			depth++
		case '}', ']':
			if depth == 0 {
				return i // a number's or a word's end
			}
			if depth--; depth == 0 {
				return i + 1
			}
		case ',':
			if depth == 0 {
				return i
			}
		}
		i++
	}
	return -1
}
