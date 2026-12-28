package api

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"unicode/utf8"
)

// The deltas of a running reply change one or two members of a part whose
// output can be a megabyte. Merge decoded and wrote the whole part again
// for each, four passes over every byte on the UI thread (#581). The scans
// here only find where the top-level members begin and end; the bytes that
// stay are copied once, and nothing nested is looked into.
//
// They read JSON that json.Unmarshal has already taken (a wire frame, a
// part's own Raw), so they need not check it again.

// jsonMember is one member of an object: b[k:v1], its value b[v0:v1].
type jsonMember struct {
	name      string
	k, v0, v1 int
}

// jsonMembers appends the top-level members of the object b to ms. ok is
// false when b is no object, or has a name a plain comparison could take for
// another one (escaped, not UTF-8, or there twice).
func jsonMembers(b []byte, ms []jsonMember) (_ []jsonMember, ok bool) {
	i := partSkipWS(b, 0)
	if i >= len(b) || b[i] != '{' {
		return ms, false
	}
	i = partSkipWS(b, i+1)
	for i < len(b) && b[i] != '}' {
		if b[i] == ',' {
			i = partSkipWS(b, i+1)
		}
		k := i
		end := partSkipString(b, i)
		if end < 0 {
			return ms, false
		}
		nb := b[k+1 : end-1]
		if bytes.IndexByte(nb, '\\') >= 0 || !utf8.Valid(nb) {
			return ms, false
		}
		for _, m := range ms {
			if m.name == string(nb) {
				return ms, false
			}
		}
		i = partSkipWS(b, end)
		if i >= len(b) || b[i] != ':' {
			return ms, false
		}
		v0 := partSkipWS(b, i+1)
		v1 := partSkipValue(b, v0)
		if v1 < 0 {
			return ms, false
		}
		ms = append(ms, jsonMember{internName(nb), k, v0, v1})
		i = partSkipWS(b, v1)
	}
	return ms, i < len(b)
}

// wireNames are the names the scans meet all the time.
var wireNames = [...]string{
	"type", "text", "state", "toolCallId", "toolName", "input", "output", "errorText", "mediaType", "url",
	"filename", "streamingOutput", "messageId", "threadId", "streamEpoch", "seq", "partIndex", "partType",
	"part", "updates", "inputKey", "parentToolCallId", "asyncAgentLaunched", "stream", "metadata", "deltas",
}

func internName(b []byte) string {
	for _, n := range wireNames {
		if n == string(b) {
			return n
		}
	}
	return string(b)
}

// foldsInto reports a name encoding/json would take for one of names
// although it is spelled in another case.
func foldsInto(name string, names []string) bool {
	for _, n := range names {
		if n == name {
			return false
		}
	}
	for _, n := range names {
		if strings.EqualFold(n, name) {
			return true
		}
	}
	return false
}

// rawMember is the value of the top-level member key of the object raw.
func rawMember(raw json.RawMessage, key string) (json.RawMessage, bool) {
	var buf [16]jsonMember
	ms, ok := jsonMembers(raw, buf[:0])
	if !ok {
		var m map[string]json.RawMessage
		if json.Unmarshal(raw, &m) != nil {
			return nil, false
		}
		v, has := m[key]
		return v, has
	}
	for _, m := range ms {
		if m.name == key {
			return raw[m.v0:m.v1:m.v1], true
		}
	}
	return nil, false
}

var partFieldNames = wireNames[:12] // partFields' names

// mergeMembers is Merge for a tool part, without decoding what stays. done is
// false, and the part untouched, when a part or an update is out of the
// ordinary: mergeWhole takes those.
func (p *Part) mergeMembers(updates map[string]json.RawMessage) (done bool, err error) {
	if !p.IsTool() || p.Text != "" {
		return false, nil
	}
	for k := range updates {
		if k == "type" || k == "text" || k == "streamingOutput" || foldsInto(k, partFieldNames) {
			return false, nil
		}
	}
	var buf [16]jsonMember
	ms := buf[:0]
	if len(p.Raw) > 0 {
		var ok bool
		if ms, ok = jsonMembers(p.Raw, ms); !ok {
			return false, nil
		}
	}
	for _, m := range ms {
		if m.name == "text" || foldsInto(m.name, partFieldNames) {
			return false, nil
		}
	}

	next := *p
	// A member's bytes as they will be: vals[i] for ms[i], then what is added.
	type member struct {
		name string
		v    json.RawMessage
	}
	var out [20]member
	vals := out[:0]
	for _, m := range ms {
		vals = append(vals, member{m.name, p.Raw[m.v0:m.v1]})
	}
	at := func(name string) int {
		return slices.IndexFunc(vals, func(m member) bool { return m.name == name })
	}
	set := func(name string, v json.RawMessage) {
		if i := at(name); i >= 0 {
			vals[i].v = v
		} else {
			vals = append(vals, member{name, v})
		}
	}
	// The fields may be ahead of Raw (a streamed input): they win, as in
	// MarshalJSON; an empty one is what Raw says.
	if i := at("type"); i < 0 || !cutFrom(p.Type, vals[i].v) {
		set("type", jsonString(p.Type, nil))
	}
	for _, f := range [...]struct {
		name string
		v    *string
	}{{"state", &next.State}, {"toolCallId", &next.ToolCallID}, {"toolName", &next.ToolName}, {"errorText", &next.ErrorText},
		{"mediaType", &next.MediaType}, {"url", &next.URL}, {"filename", &next.Filename}} {
		i := at(f.name)
		up, has := updates[f.name]
		switch {
		case has && len(up) == 0:
			*f.v = ""
		case has:
			*f.v = ""
			if err := json.Unmarshal(up, f.v); err != nil {
				return true, err
			}
		case *f.v != "":
			var old json.RawMessage
			if i >= 0 {
				old = vals[i].v
			}
			if cutFrom(*f.v, old) {
				break // the whole name stays
			}
			set(f.name, jsonString(*f.v, old))
		case i >= 0:
			if json.Unmarshal(vals[i].v, f.v) != nil {
				return false, nil
			}
		}
	}
	next.ToolName = cutToolName(next.ToolName)
	if len(p.Input) > 0 {
		set("input", p.Input)
	}
	if len(p.Output) > 0 {
		set("output", p.Output)
	}
	if p.Stream != nil {
		b, err := json.Marshal(p.Stream)
		if err != nil {
			return false, nil
		}
		set("streamingOutput", b)
	} else if at("streamingOutput") >= 0 {
		return false, nil
	}
	var names [8]string
	added := names[:0]
	for k, v := range updates {
		switch i := at(k); {
		case len(v) == 0 && i >= 0:
			vals = slices.Delete(vals, i, i+1)
		case len(v) == 0:
		case i >= 0:
			vals[i].v = v
		default:
			added = append(added, k)
		}
	}
	slices.Sort(added)
	for _, k := range added {
		vals = append(vals, member{k, updates[k]})
	}

	n := 2
	for _, m := range vals {
		n += len(m.name) + len(m.v) + 4
	}
	raw := make(json.RawMessage, 0, n)
	raw = append(raw, '{')
	next.Input, next.Output = nil, nil
	for i, m := range vals {
		if i > 0 {
			raw = append(raw, ',')
		}
		raw = appendName(raw, m.name)
		start := len(raw)
		raw = append(raw, m.v...)
		switch m.name {
		case "input":
			next.Input = raw[start:len(raw):len(raw)]
		case "output":
			next.Output = raw[start:len(raw):len(raw)]
		}
	}
	next.Raw = append(raw, '}')
	*p = next
	return true, nil
}

func appendName(b []byte, name string) []byte {
	if plainJSON(name) {
		b = append(append(append(b, '"'), name...), '"')
	} else {
		q, _ := json.Marshal(name)
		b = append(b, q...)
	}
	return append(b, ':')
}

// jsonString is s as JSON: old, when it says just that.
func jsonString(s string, old json.RawMessage) json.RawMessage {
	if len(old) == len(s)+2 && old[0] == '"' && string(old[1:len(old)-1]) == s && plainJSON(s) {
		return old
	}
	b, _ := json.Marshal(s)
	return b
}

// plainJSON reports a string that is itself between quotes.
func plainJSON(s string) bool {
	for i := 0; i < len(s); i++ {
		if c := s[i]; c < 0x20 || c == '"' || c == '\\' || c >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// appendToInput is input with text added to the end of its string member
// key, without decoding the rest: a file being written streams its whole
// content this way, a few words at a time. ok is false for an input it does
// not know how to splice.
func appendToInput(input json.RawMessage, key, text string) (_ json.RawMessage, ok bool) {
	if !plainJSON(key) {
		return nil, false
	}
	add, err := json.Marshal(text)
	if err != nil {
		return nil, false
	}
	var buf [16]jsonMember
	ms, ok := jsonMembers(input, buf[:0])
	if !ok {
		return nil, false
	}
	for _, m := range ms {
		if m.name != key {
			continue
		}
		if input[m.v0] != '"' {
			return nil, false
		}
		out := make(json.RawMessage, 0, len(input)+len(add)-2)
		out = append(out, input[:m.v1-1]...)
		out = append(out, add[1:]...)
		return append(out, input[m.v1:]...), true
	}
	end := bytes.LastIndexByte(input, '}')
	out := make(json.RawMessage, 0, len(input)+len(key)+len(add)+4)
	out = append(out, input[:end]...)
	if len(ms) > 0 {
		out = append(out, ',')
	}
	out = append(appendName(out, key), add...)
	return append(out, input[end:]...), true
}
