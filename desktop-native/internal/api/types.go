// Package api is the native client's view of the Alma backend: its JSON
// types and an HTTP/WebSocket client for 127.0.0.1:23001.
//
// Types mirror shared/types/chat.ts and electron/database-schema.ts. Fields the
// native client does not interpret are kept verbatim (Extra / Raw) so a
// message written back to the server loses nothing.
package api

import (
	"bytes"
	"encoding/json"
	"strings"
	"unicode/utf8"
)

// Thread is ChatThread (shared/types/chat.ts).
type Thread struct {
	ID                  string          `json:"id"`
	Title               string          `json:"title"`
	Model               string          `json:"model,omitempty"`
	Tools               json.RawMessage `json:"tools,omitempty"`
	ToolsCompactView    bool            `json:"toolsCompactView,omitempty"`
	PromptAppID         *string         `json:"promptAppId,omitempty"`
	WorkspaceID         *string         `json:"workspaceId,omitempty"`
	ArtifactWorkspaceID *string         `json:"artifactWorkspaceId,omitempty"`
	IsGenerating        bool            `json:"isGenerating"`
	IsFavorited         bool            `json:"isFavorited,omitempty"`
	IsFavoritePinned    bool            `json:"isFavoritePinned,omitempty"`
	FavoritePinnedOrder *float64        `json:"favoritePinnedOrder,omitempty"`
	SidebarPinSlot      *int            `json:"sidebarPinSlot,omitempty"`
	IsIncognito         bool            `json:"isIncognito,omitempty"`
	EnableArtifacts     bool            `json:"enableArtifacts,omitempty"`
	ParentThreadID      *string         `json:"parentThreadId,omitempty"` // a branch's source, or the chat a channel's /new continued
	ReasoningEffort     string          `json:"reasoningEffort,omitempty"`
	FastMode            *bool           `json:"fastMode,omitempty"`
	SkillIDs            json.RawMessage `json:"skillIds,omitempty"`
	Metadata            json.RawMessage `json:"metadata,omitempty"`
	CreatedAt           string          `json:"createdAt"`
	UpdatedAt           string          `json:"updatedAt"`
}

// ThreadWithMessages is ChatThreadWithMessages.
type ThreadWithMessages struct {
	Thread
	Messages []Message `json:"messages"`
	// A windowed read (ThreadWindow) carries where its messages sit on
	// the active path: MessagesOffset is the path index of the first,
	// MessagesTotal the path's length. Nil from a whole read or an older
	// server, which sends every message.
	MessagesOffset *int `json:"messagesOffset,omitempty"`
	MessagesTotal  *int `json:"messagesTotal,omitempty"`
}

// Message is ChatMessage: one persisted row wrapping a UIMessage.
type Message struct {
	ID               string    `json:"id"`
	ThreadID         string    `json:"threadId"`
	Message          UIMessage `json:"message"`
	Timestamp        string    `json:"timestamp"`
	Metadata         Meta      `json:"metadata"`
	CreatedAt        string    `json:"createdAt"`
	UpdatedAt        string    `json:"updatedAt"`
	ParentToolCallID *string   `json:"parentToolCallId,omitempty"`
	SlotID           *string   `json:"slotId,omitempty"`
}

// Role of the wrapped UIMessage.
func (m *Message) Role() string { return m.Message.Role }

// UIMessage is the Vercel AI SDK v5 UIMessage.
type UIMessage struct {
	ID       string          `json:"id"`
	Role     string          `json:"role"`
	Parts    []Part          `json:"parts"`
	Metadata json.RawMessage `json:"metadata,omitempty"`
}

// Part is one UIMessage part. Common fields are decoded; Raw keeps the rest
// of the part so renderers can read type-specific fields (see partCompact:
// a text part's text may be left out of Raw, and Input and Output may
// share Raw's bytes).
type Part struct {
	Type string `json:"-"`
	// text / reasoning
	Text  string `json:"-"`
	State string `json:"-"`
	// tool-* / dynamic-tool
	ToolCallID string          `json:"-"`
	ToolName   string          `json:"-"`
	Input      json.RawMessage `json:"-"`
	Output     json.RawMessage `json:"-"`
	ErrorText  string          `json:"-"`
	// file
	MediaType string `json:"-"`
	URL       string `json:"-"`
	Filename  string `json:"-"`
	// streamingOutput: live stdout/stderr tails of a running tool (bash).
	Stream *StreamOutput `json:"-"`

	Raw json.RawMessage `json:"-"`
}

// StreamOutput is a tool part's streamingOutput.
type StreamOutput struct {
	Stdout string `json:"stdout"`
	Stderr string `json:"stderr"`
}

type partFields struct {
	Type       string          `json:"type"`
	Text       string          `json:"text"`
	State      string          `json:"state"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	Input      json.RawMessage `json:"input"`
	Output     json.RawMessage `json:"output"`
	ErrorText  string          `json:"errorText"`
	MediaType  string          `json:"mediaType"`
	URL        string          `json:"url"`
	Filename   string          `json:"filename"`
	Stream     *StreamOutput   `json:"streamingOutput"`
}

func (p *Part) UnmarshalJSON(b []byte) error {
	var f partFields
	if err := json.Unmarshal(b, &f); err != nil {
		return err
	}
	*p = Part{
		Type: cutToolName(f.Type), Text: f.Text, State: f.State,
		ToolCallID: f.ToolCallID, ToolName: cutToolName(f.ToolName), Input: f.Input, Output: f.Output, ErrorText: f.ErrorText,
		MediaType: f.MediaType, URL: f.URL, Filename: f.Filename, Stream: f.Stream,
	}
	dropText := f.Type == "text" || f.Type == "reasoning"
	dup := len(f.Input) + len(f.Output)
	if dropText {
		dup += len(f.Text)
	}
	if dup >= partDupMin {
		if raw, in, out, ok := partCompact(b, dropText, f.Input, f.Output); ok {
			p.Raw, p.Input, p.Output = raw, in, out
			return nil
		}
	}
	p.Raw = append(json.RawMessage(nil), b...)
	return nil
}

// An ACP agent's title for a call is its tool name here, and for a shell
// command the title is the whole script: a reply of 241 calls carried
// 1.85 MB of names, read again for every frame (#814). No place shows more
// than one line of a name, so a part keeps its first toolNameMax bytes. The
// script itself stands in the call's input, and Raw keeps the name whole.
const toolNameMax = 1000

// cutToolName is s, cut at a character when it is longer than toolNameMax.
// The copy lets go of the long string.
func cutToolName(s string) string {
	if len(s) <= toolNameMax {
		return s
	}
	n := toolNameMax
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

// cutFrom reports that v is what cutToolName leaves of the JSON string raw.
func cutFrom(v string, raw json.RawMessage) bool {
	if len(v) < toolNameMax || len(raw) < len(v) {
		return false
	}
	var s string
	return json.Unmarshal(raw, &s) == nil && len(s) > toolNameMax && cutToolName(s) == v
}

// WholeToolName is the call's name as the server has it, for a place that
// writes it out in full (an export).
func (p *Part) WholeToolName() string {
	name := p.ToolName
	if name == "" {
		name = strings.TrimPrefix(p.Type, "tool-")
	}
	if len(name) < toolNameMax-16 {
		return name // too short to have been cut
	}
	var f struct {
		Type     string `json:"type"`
		ToolName string `json:"toolName"`
	}
	if json.Unmarshal(p.Raw, &f) != nil {
		return name
	}
	if p.ToolName != "" && f.ToolName != "" {
		return f.ToolName
	}
	if f.Type != "" {
		return strings.TrimPrefix(f.Type, "tool-")
	}
	return name
}

// A part's JSON was held twice: decoded into the fields and again whole in
// Raw, so every chat kept in memory carried its text and tool input and
// output twice. Raw now leaves out what the fields already hold: a text or
// reasoning part's "text" (MarshalJSON always writes it from Text), and
// input and output, which point into Raw rather than copying it. A part
// whose dropped bytes come to less than partDupMin is kept whole, as are
// parts the scan cannot match key for key with the decode (a key repeated
// or spelled in another case, invalid UTF-8).
const partDupMin = 256

// partCompact copies b, a part object, without its "text" member when
// dropText, and returns the copy with input and output sliced from it.
// b is JSON json.Unmarshal took, so a plain scan of its top level finds
// the members; a name written with an escape is left to the whole copy.
func partCompact(b []byte, dropText bool, in, out json.RawMessage) (raw, rin, rout json.RawMessage, ok bool) {
	type member struct{ k, v0, v1 int } // member b[k:v1], its value b[v0:v1]
	var ms [16]member
	members, text, iIn, iOut := ms[:0], -1, -1, -1
	i := partSkipWS(b, 0)
	if i >= len(b) || b[i] != '{' {
		return nil, nil, nil, false
	}
	i = partSkipWS(b, i+1)
	for i < len(b) && b[i] != '}' {
		if b[i] == ',' {
			i = partSkipWS(b, i+1)
		}
		k := i
		end := partSkipString(b, i)
		if end < 0 || bytes.IndexByte(b[k:end], '\\') >= 0 {
			return nil, nil, nil, false
		}
		name := string(b[k+1 : end-1])
		i = partSkipWS(b, end)
		if i >= len(b) || b[i] != ':' {
			return nil, nil, nil, false
		}
		v0 := partSkipWS(b, i+1)
		v1 := partSkipValue(b, v0)
		if v1 < 0 {
			return nil, nil, nil, false
		}
		at := func(i *int) bool {
			if *i >= 0 {
				return false // repeated: the decode took the last
			}
			*i = len(members)
			return true
		}
		switch {
		case name == "text":
			ok = at(&text)
		case name == "input":
			ok = at(&iIn)
		case name == "output":
			ok = at(&iOut)
		default:
			ok = !strings.EqualFold(name, "text") && !strings.EqualFold(name, "input") && !strings.EqualFold(name, "output")
		}
		if !ok {
			return nil, nil, nil, false
		}
		members = append(members, member{k, v0, v1})
		i = partSkipWS(b, v1)
	}
	if i >= len(b) {
		return nil, nil, nil, false
	}
	// The decode's own values must be what the scan found.
	same := func(i int, v json.RawMessage) bool {
		if i < 0 {
			return v == nil
		}
		return bytes.Equal(b[members[i].v0:members[i].v1], v)
	}
	if !same(iIn, in) || !same(iOut, out) {
		return nil, nil, nil, false
	}
	if !dropText {
		text = -1
	}
	n := 2
	for i, m := range members {
		if i != text {
			n += m.v1 - m.k + 1
		}
	}
	raw = make(json.RawMessage, 0, n)
	raw = append(raw, '{')
	for i, m := range members {
		if i == text {
			continue
		}
		if len(raw) > 1 {
			raw = append(raw, ',')
		}
		start := len(raw) + m.v0 - m.k
		raw = append(raw, b[m.k:m.v1]...)
		switch i {
		case iIn:
			rin = raw[start:len(raw):len(raw)]
		case iOut:
			rout = raw[start:len(raw):len(raw)]
		}
	}
	raw = append(raw, '}')
	return raw, rin, rout, true
}

func partSkipWS(b []byte, i int) int {
	for i < len(b) && (b[i] == ' ' || b[i] == '\t' || b[i] == '\r' || b[i] == '\n') {
		i++
	}
	return i
}

// partSkipString is the end of the string starting at b[i], -1 if there is
// none.
func partSkipString(b []byte, i int) int {
	if i >= len(b) || b[i] != '"' {
		return -1
	}
	for j := i + 1; ; j++ {
		q := bytes.IndexByte(b[j:], '"')
		if q < 0 {
			return -1
		}
		j += q
		n := 0 // backslashes before it: an odd count escapes it
		for k := j - 1; k > i && b[k] == '\\'; k-- {
			n++
		}
		if n%2 == 0 {
			return j + 1
		}
	}
}

// partSkipValue is the end of the value starting at b[i], -1 if there is
// none.
func partSkipValue(b []byte, i int) int {
	if i >= len(b) {
		return -1
	}
	switch b[i] {
	case '"':
		return partSkipString(b, i)
	case '{', '[':
		depth := 0
		for i < len(b) {
			switch b[i] {
			case '"':
				end := partSkipString(b, i)
				if end < 0 {
					return -1
				}
				i = end
				continue
			case '{', '[':
				depth++
			case '}', ']':
				depth--
				if depth == 0 {
					return i + 1
				}
			}
			i++
		}
		return -1
	}
	for i < len(b) {
		switch b[i] {
		case ',', '}', ']', ' ', '\t', '\r', '\n':
			return i
		}
		i++
	}
	return -1
}

func (p Part) MarshalJSON() ([]byte, error) {
	m := map[string]any{}
	if len(p.Raw) > 0 {
		if err := json.Unmarshal(p.Raw, &m); err != nil {
			return nil, err
		}
	}
	// A name that was cut goes out as it came in.
	whole := func(k, v string) bool {
		raw, _ := m[k].(string)
		return len(raw) > len(v) && cutToolName(raw) == v
	}
	if !whole("type", p.Type) {
		m["type"] = p.Type
	}
	set := func(k, v string) {
		if v != "" && !whole(k, v) {
			m[k] = v
		}
	}
	setRaw := func(k string, v json.RawMessage) {
		if len(v) > 0 {
			m[k] = v
		}
	}
	if p.Type == "text" || p.Type == "reasoning" {
		m["text"] = p.Text
	}
	set("state", p.State)
	set("toolCallId", p.ToolCallID)
	set("toolName", p.ToolName)
	setRaw("input", p.Input)
	setRaw("output", p.Output)
	set("errorText", p.ErrorText)
	set("mediaType", p.MediaType)
	set("url", p.URL)
	set("filename", p.Filename)
	if p.Stream != nil {
		m["streamingOutput"] = p.Stream
	}
	return json.Marshal(m)
}

// Merge shallow-merges JSON fields into the part (Object.assign).
func (p *Part) Merge(updates map[string]json.RawMessage) error {
	if done, err := p.mergeMembers(updates); done { // part_merge.go
		return err
	}
	return p.mergeWhole(updates)
}

// mergeWhole is Merge through the part's whole JSON.
func (p *Part) mergeWhole(updates map[string]json.RawMessage) error {
	b, err := p.MarshalJSON()
	if err != nil {
		return err
	}
	m := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	for k, v := range updates {
		if len(v) == 0 {
			delete(m, k)
		} else {
			m[k] = v
		}
	}
	b, err = json.Marshal(m)
	if err != nil {
		return err
	}
	return p.UnmarshalJSON(b)
}

// IsToolPrefixed reports a tool-<name> part (dynamic-tool excluded), the
// parts the delta protocol's tool_* deltas apply to.
func (p *Part) IsToolPrefixed() bool { return len(p.Type) > 5 && p.Type[:5] == "tool-" }

// IsTool reports whether the part is a tool call (tool-<name> or dynamic-tool).
func (p *Part) IsTool() bool {
	return p.Type == "dynamic-tool" || (len(p.Type) > 5 && p.Type[:5] == "tool-")
}

// Tool returns the tool's name.
func (p *Part) Tool() string {
	if p.Type == "dynamic-tool" {
		return p.ToolName
	}
	if p.IsTool() {
		return p.Type[5:]
	}
	return ""
}

// Meta is ChatMessageMetadata. The fields the client reasons about are
// typed; everything else round-trips through Extra.
type Meta struct {
	SlotID             string
	Depth              *int
	VersionIndex       *int
	VersionCount       *int
	OptimisticID       string
	FromNewChatPreview bool
	Extra              map[string]json.RawMessage
}

var metaKeys = []string{"slotId", "depth", "versionIndex", "versionCount", "optimisticId", "fromNewChatPreview"}

func (m *Meta) UnmarshalJSON(b []byte) error {
	*m = Meta{}
	if string(b) == "null" {
		return nil
	}
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(b, &raw); err != nil {
		return err
	}
	str := func(k string) string {
		var s string
		if v, ok := raw[k]; ok {
			_ = json.Unmarshal(v, &s)
		}
		return s
	}
	num := func(k string) *int {
		v, ok := raw[k]
		if !ok || string(v) == "null" {
			return nil
		}
		var f float64
		if json.Unmarshal(v, &f) != nil {
			return nil
		}
		n := int(f)
		return &n
	}
	m.SlotID = str("slotId")
	m.OptimisticID = str("optimisticId")
	m.Depth = num("depth")
	m.VersionIndex = num("versionIndex")
	m.VersionCount = num("versionCount")
	if v, ok := raw["fromNewChatPreview"]; ok {
		_ = json.Unmarshal(v, &m.FromNewChatPreview)
	}
	for _, k := range metaKeys {
		delete(raw, k)
	}
	if len(raw) > 0 {
		m.Extra = raw
	}
	return nil
}

func (m Meta) MarshalJSON() ([]byte, error) {
	out := map[string]any{}
	for k, v := range m.Extra {
		out[k] = v
	}
	if m.SlotID != "" {
		out["slotId"] = m.SlotID
	}
	if m.Depth != nil {
		out["depth"] = *m.Depth
	}
	if m.VersionIndex != nil {
		out["versionIndex"] = *m.VersionIndex
	}
	if m.VersionCount != nil {
		out["versionCount"] = *m.VersionCount
	}
	if m.OptimisticID != "" {
		out["optimisticId"] = m.OptimisticID
	}
	if m.FromNewChatPreview {
		out["fromNewChatPreview"] = true
	}
	return json.Marshal(out)
}

// Get decodes an extra metadata field into v, reporting whether it was set.
func (m *Meta) Get(key string, v any) bool {
	raw, ok := m.Extra[key]
	if !ok {
		return false
	}
	return json.Unmarshal(raw, v) == nil
}

// Merge spreads fields over the metadata ({...meta, ...updates}).
func (m *Meta) Merge(updates map[string]json.RawMessage) error {
	b, err := m.MarshalJSON()
	if err != nil {
		return err
	}
	all := map[string]json.RawMessage{}
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	for k, v := range updates {
		all[k] = v
	}
	b, err = json.Marshal(all)
	if err != nil {
		return err
	}
	return m.UnmarshalJSON(b)
}

// Clone deep-copies a message so accumulators never alias rendered state.
func (m Message) Clone() Message {
	out := m
	out.Message.Parts = append([]Part(nil), m.Message.Parts...)
	for i := range out.Message.Parts {
		if s := out.Message.Parts[i].Stream; s != nil {
			c := *s
			out.Message.Parts[i].Stream = &c
		}
	}
	if m.Metadata.Extra != nil {
		out.Metadata.Extra = make(map[string]json.RawMessage, len(m.Metadata.Extra))
		for k, v := range m.Metadata.Extra {
			out.Metadata.Extra[k] = v
		}
	}
	return out
}
