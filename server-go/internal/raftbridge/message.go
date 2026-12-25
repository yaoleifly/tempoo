package raftbridge

import (
	"math"
	"sort"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// message is the part of the SDK's RaftMessage (projectRaftMessage) the
// bridge reads.
type message struct {
	id          string
	seq         float64 // NaN: null
	target      string
	senderType  string
	senderName  string
	content     string
	attachments []string // filenames
	deleted     bool
}

func field(o *jsonx.Object, keys ...string) any {
	if o == nil {
		return nil
	}
	for _, k := range keys {
		if v := o.Val(k); v != nil {
			return v
		}
	}
	return nil
}

func str(v any) string {
	s, _ := v.(string)
	return s
}

// hasIdentity is hasAgentMessageIdentity.
func hasIdentity(o *jsonx.Object) bool {
	if jsonx.Truthy(o.Val("third_party_event")) {
		return true
	}
	ct, ok := o.Val("channel_type").(string)
	if !ok {
		return false
	}
	if name, ok := o.Val("channel_name").(string); !ok || name == "" {
		return false
	}
	if ct == "thread" && !jsonx.Truthy(o.Val("parent_channel_name")) {
		return false
	}
	return true
}

// formatTarget is formatAgentMessageTarget.
func formatTarget(o *jsonx.Object) string {
	if ev := o.Val("third_party_event"); jsonx.Truthy(ev) {
		eo, _ := jsonx.AsObject(ev)
		id := []rune(jsonx.ToString(field(eo, "id")))
		if len(id) > 8 {
			id = id[:8]
		}
		return "agent-event:" + strings.ToLower(string(id))
	}
	if dt := o.Val("display_target"); jsonx.Truthy(dt) {
		return jsonx.ToString(dt)
	}
	parent := jsonx.ToString(o.Val("parent_channel_name"))
	parentDM := o.Val("parent_channel_type") == "dm"
	lounge := ""
	if jsonx.Truthy(o.Val("lounge_agent_name")) {
		lounge = jsonx.ToString(o.Val("lounge_agent_name"))
	}
	isThread := o.Val("channel_type") == "thread" && jsonx.Truthy(o.Val("parent_channel_name"))
	if n, ok := o.Val("task_conversation_number").(float64); isThread && ok && n == math.Trunc(n) && n > 0 && !math.IsInf(n, 0) {
		num := jsonx.FormatNumber(n)
		switch {
		case lounge != "" && !parentDM:
			return "lounge:@" + lounge + ":#" + num
		case parentDM:
			return "dm:@" + parent + ":#" + num
		default:
			return "#" + parent + ":#" + num
		}
	}
	name := jsonx.ToString(o.Val("channel_name"))
	if isThread {
		short := strings.TrimPrefix(name, "thread-")
		switch {
		case parentDM:
			return "dm:@" + parent + ":" + short
		case lounge != "":
			return "lounge:@" + lounge + ":" + short
		default:
			return "#" + parent + ":" + short
		}
	}
	if o.Val("channel_type") == "dm" {
		return "dm:@" + name
	}
	if lounge != "" {
		return "lounge:@" + lounge
	}
	return "#" + name
}

var (
	reDMTarget     = lazyre.New(`^dm:@([^:\s]+)(?::([^:\s]+))?$`)
	reLoungeTarget = lazyre.New(`(?i)^lounge:@([^:\s]+)(?::([^:\s]+))?$`)
	reChanTarget   = lazyre.New(`^#([^:\s]+)(?::([^:\s]+))?$`)
)

// identityFromTarget is the SDK's identityFromTarget (a held message
// carries its target's identity when it has none).
func identityFromTarget(target string) map[string]string {
	if m := reDMTarget.FindStringSubmatch(target); m != nil {
		if m[2] != "" {
			return map[string]string{"channel_type": "thread", "channel_name": m[2], "parent_channel_name": m[1], "parent_channel_type": "dm"}
		}
		return map[string]string{"channel_type": "dm", "channel_name": m[1]}
	}
	if m := reLoungeTarget.FindStringSubmatch(target); m != nil {
		if m[2] != "" {
			return map[string]string{"channel_type": "thread", "channel_name": m[2], "parent_channel_name": m[1], "parent_channel_type": "channel", "lounge_agent_name": m[1]}
		}
		return map[string]string{"channel_type": "channel", "channel_name": m[1], "lounge_agent_name": m[1]}
	}
	if m := reChanTarget.FindStringSubmatch(target); m != nil {
		if m[2] != "" {
			return map[string]string{"channel_type": "thread", "channel_name": m[2], "parent_channel_name": m[1], "parent_channel_type": "channel"}
		}
		return map[string]string{"channel_type": "channel", "channel_name": m[1]}
	}
	return nil
}

// project is projectRaftMessage: nil without a conversation identity.
func project(v any) *message {
	o, ok := jsonx.AsObject(v)
	if !ok || o == nil || !hasIdentity(o) {
		return nil
	}
	m := &message{
		id:      str(field(o, "message_id", "id")),
		seq:     math.NaN(),
		target:  formatTarget(o),
		content: str(o.Val("content")),
	}
	if c := o.Val("content"); c != nil {
		m.content = jsonx.ToString(c)
	}
	if n, ok := o.Val("seq").(float64); ok && !math.IsInf(n, 0) {
		m.seq = n
	}
	switch t := field(o, "sender_type", "senderType"); t {
	case "human", "agent", "system", "third_party_app":
		m.senderType = t.(string)
	default:
		m.senderType = "unknown"
	}
	m.senderName = str(field(o, "sender_name", "senderName"))
	if as, ok := o.Val("attachments").([]any); ok {
		for _, a := range as {
			ao, _ := jsonx.AsObject(a)
			m.attachments = append(m.attachments, jsonx.ToString(field(ao, "filename")))
		}
	}
	if d, ok := field(o, "deleted_at", "deletedAt").(string); ok && jsParses(d) {
		m.deleted = true
	}
	return m
}

// projectIn is projectRaftMessagesInTarget.
func projectIn(vs []any, target string) []*message {
	id := identityFromTarget(target)
	var out []*message
	for _, v := range vs {
		if o, ok := jsonx.AsObject(v); ok && o != nil && id != nil && !hasIdentity(o) {
			c := o.Clone()
			for k, val := range id {
				c.Set(k, val)
			}
			v = c
		}
		if m := project(v); m != nil {
			out = append(out, m)
		}
	}
	return out
}

// sortBySeq is sortBySeq (null last, stable).
func sortBySeq(ms []*message) {
	key := func(m *message) float64 {
		if math.IsNaN(m.seq) {
			return 9007199254740991
		}
		return m.seq
	}
	sort.SliceStable(ms, func(i, j int) bool { return key(ms[i]) < key(ms[j]) })
}

// jsParses approximates !Number.isNaN(Date.parse(s)) for the ISO times the
// Raft Server sends.
func jsParses(s string) bool {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.000Z07:00", "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if _, err := time.Parse(layout, s); err == nil {
			return true
		}
	}
	return false
}

// UserText is raftUserText: a conversation's messages as one Alma user
// message; channel messages keep who said them.
func userText(ms []*message) string {
	var lines []string
	for _, m := range ms {
		dm := strings.HasPrefix(m.target, "dm:")
		var parts []string
		if c := jsonx.TrimJS(m.content); c != "" {
			parts = append(parts, c)
		}
		for _, f := range m.attachments {
			parts = append(parts, "[attachment: "+f+"]")
		}
		body := strings.Join(parts, "\n")
		if body == "" {
			continue
		}
		who := "someone"
		if m.senderName != "" {
			who = "@" + m.senderName
		}
		if dm {
			lines = append(lines, body)
		} else {
			lines = append(lines, who+": "+body)
		}
	}
	return strings.Join(lines, "\n\n")
}

var reSpaces = lazyre.New(`\s+`)

// answerText is raftAnswerText: the text parts, else (or besides) an
// AttemptCompletion result the text does not already hold.
func answerText(parts []any) string {
	var texts []string
	completion := ""
	found := false
	for _, p := range parts {
		o, _ := jsonx.AsObject(p)
		if o == nil || jsonx.Truthy(o.Val("parentToolCallId")) {
			continue
		}
		typ := o.Val("type")
		if t, ok := o.Val("text").(string); ok && (typ == "text" || typ == "output_text") {
			texts = append(texts, t)
		}
		if !found && typ == "tool-AttemptCompletion" {
			out, _ := jsonx.AsObject(o.Val("output"))
			if r, ok := field(out, "result").(string); ok {
				completion = jsonx.TrimJS(r)
				found = true
			}
		}
	}
	text := jsonx.TrimJS(strings.Join(texts, "\n"))
	if completion != "" && !strings.Contains(reSpaces.ReplaceAllString(text, " "), reSpaces.ReplaceAllString(completion, " ")) {
		if text == "" {
			return completion
		}
		return text + "\n" + completion
	}
	return text
}

// toolName is raftToolName: the tool a message part runs, "" for none.
func toolName(part any) string {
	o, ok := jsonx.AsObject(part)
	if !ok || o == nil {
		return ""
	}
	typ, ok := o.Val("type").(string)
	if !ok {
		return ""
	}
	switch {
	case typ == "tool-invocation":
		inv, _ := jsonx.AsObject(o.Val("toolInvocation"))
		name := field(inv, "toolName")
		if name == nil {
			name = o.Val("toolName")
		}
		if s, ok := name.(string); ok && s != "" {
			return s
		}
		return "tool"
	case typ == "dynamic-tool":
		if s, ok := o.Val("toolName").(string); ok && s != "" {
			return s
		}
		return "tool"
	case strings.HasPrefix(typ, "tool-"):
		return typ[len("tool-"):]
	}
	return ""
}
