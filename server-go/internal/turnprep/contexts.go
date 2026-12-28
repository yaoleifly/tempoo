package turnprep

// G7 step 4.2g: the turn contexts (prepareTurnRequest's freshTurnContext
// with normalizedUserIds, sent as turnContexts when Go places them) and the
// AttemptCompletion request (attemptCompletionInGo), built from Go's own
// answers, compared with Node's and adopted when they agree.

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// MemoryContextAnswer is memoryResult.context from Go's turn_analyses
// memory answer ("" after a timeout); ok is false when Node read its own.
func MemoryContextAnswer(v any) (string, bool) {
	sec, ok := jsonx.AsObject(v)
	if !ok {
		return "", false
	}
	if sec.Val("timeout") == true {
		return "", true
	}
	res, ok := jsonx.AsObject(sec.Val("result"))
	if !ok {
		return "", false
	}
	switch c := res.Val("context").(type) {
	case string:
		return c, true
	case nil:
		return "", true // memoryContext || ''
	}
	return "", false
}

// FileMemoryAnswer is basePrompt.fileMemoryContext from Go's turn_prompt
// answer.
func FileMemoryAnswer(prompt *jsonx.Object) (string, bool) {
	base, ok := sectionResult(prompt, "prompt")
	bo, isObj := jsonx.AsObject(base)
	if !ok || !isObj {
		return "", false
	}
	s, ok := bo.Val("fileMemoryContext").(string)
	return s, ok
}

// UserIDs is normalizedUserIds over Go's UIMessages: the user messages with
// parts.
func UserIDs(messages []any) ([]string, bool) {
	ids := []string{}
	for _, m := range messages {
		o, ok := jsonx.AsObject(m)
		if !ok {
			return nil, false
		}
		if o.Val("role") != "user" || o.Val("parts") == nil {
			continue
		}
		id, ok := o.Val("id").(string)
		if !ok {
			return nil, false
		}
		ids = append(ids, id)
	}
	return ids, true
}

// contextsObject is the turnContexts block in Node's key order.
func contextsObject(w *nodebridge.TurnContextsWire) *jsonx.Object {
	o := jsonx.NewObject()
	ids := make([]any, len(w.UserIDs))
	for i, id := range w.UserIDs {
		ids[i] = id
	}
	o.Set("userIds", ids)
	o.Set("memory", w.Memory)
	o.Set("dynamic", w.Dynamic)
	o.Set("fileMemory", w.FileMemory)
	o.Set("once", jsonStrings(w.Once))
	return o
}

// buildContexts is Go's turnContexts, or why it has none.
func buildContexts(q *Request, p *nodebridge.TurnPrepareResponse) (*nodebridge.TurnContextsWire, string) {
	switch {
	case q.HeadWhy != "":
		return nil, "head: " + q.HeadWhy
	case q.Head == nil:
		return nil, "no head"
	case !q.FileMemoryOK:
		return nil, "no file memory in the prompt answer"
	case !q.MemoryContextOK:
		return nil, "memory context is Node's"
	case q.Tail == nil:
		return nil, orWhy(q.TailWhy, "the activity recorder not read")
	case q.Tail.Activity && !q.ActivityRead:
		return nil, "the activity context is Node's"
	case q.Tail.Activity && q.ActivityWhy != "":
		return nil, "the activity context: " + q.ActivityWhy
	case q.MessagesWhy != "":
		return nil, "messages: " + q.MessagesWhy
	case p.GoPrepare.Edited != "":
		return nil, "Node changed the messages after the build: " + p.GoPrepare.Edited
	}
	ids, ok := UserIDs(q.Messages)
	if !ok {
		return nil, "a message that is not an object"
	}
	dynamic := q.Head.DynamicContext
	if q.Tail.Activity {
		dynamic += q.ActivityExtra // G212: dynamicContext += the activity part
	}
	once := q.Head.Once
	if b := LaterToolsBlock(q.LaterTools); b != "" {
		once = append(slices.Clone(once), b)
	}
	return &nodebridge.TurnContextsWire{UserIDs: ids, Memory: q.MemoryContext, Dynamic: dynamic, FileMemory: q.FileMemory, Once: once}, ""
}

// laterToolsNamed is how many held-back picks the message names.
const laterToolsNamed = 12

// LaterToolsBlock is laterToolsBlock: the turn context's `once` block that
// names the held-back picks ("" without any).
func LaterToolsBlock(tools []string) string {
	if len(tools) == 0 {
		return ""
	}
	if len(tools) > laterToolsNamed {
		tools = tools[:laterToolsNamed]
	}
	return "<tools_to_load>\nThese tools may fit this message and are not loaded yet: " + strings.Join(tools, ", ") +
		".\nIf you need one, load it with ToolSearch.\n</tools_to_load>"
}

func checkContexts(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "turn contexts"}
	w, why := buildContexts(q, p)
	if w == nil {
		o.Why = why
		return o
	}
	a, b := jsonx.Marshal(contextsObject(w)), jsonx.Marshal(contextsObject(p.TurnContexts))
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	p.TurnContexts = w // adopted
	return o
}

// AttemptRequest is turn-attempt-completion.ts's body for a database
// provider in Node's key order.
func AttemptRequest(modelID, providerType string, imageOutput bool) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set("modelId", modelID)
	o.Set("providerType", providerType)
	o.Set("imageOutput", imageOutput)
	return o
}

func checkAttempt(q *Request, p *nodebridge.TurnPrepareResponse) Outcome {
	o := Outcome{Part: "attempt completion"}
	switch {
	case q.AttemptWhy != "":
		o.Why = q.AttemptWhy
		return o
	case q.Attempt == nil:
		o.Why = "no history section"
		return o
	}
	a, b := jsonx.Marshal(q.Attempt), []byte(p.AttemptCompletionInGo)
	if !bytes.Equal(a, b) {
		o.Diff = firstDiff(a, b)
		return o
	}
	o.Agrees = true
	p.AttemptCompletionInGo = json.RawMessage(a) // adopted
	return o
}
