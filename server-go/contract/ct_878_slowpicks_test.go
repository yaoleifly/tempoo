//go:build contract

package contract

import (
	"bytes"
	"os"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/mockllm"
)

// #878: with a tool model that never picks tools and skills in time, every
// message waited out the whole head start and sent two requests nobody used.
// After three in a row the picks rest: the model is asked at once, and what
// the request carries is the same as after a timeout.
func TestCtSlowPicksRest(t *testing.T) {
	c := newClient(t)
	ctSkillsCleanup(t, c)
	llm := ctLLM(t)
	model := b5Provider(t, c, llm, "openai", nil, nil)
	mcToolModel(t, c, model)
	ctPatchSettingsUndo(t, c, map[string]any{"memory": map[string]any{"enabled": false}})
	tag := uniq("ct-878")
	pick := func(r *mockllm.Request) bool {
		return bytes.Contains(r.Body, []byte("tool selection assistant")) || bytes.Contains(r.Body, []byte("skill selection assistant"))
	}
	llm.On(pick, mockllm.Reply{Text: `{}`, Wait: 10 * time.Second})
	isTurn := func(r *mockllm.Request) bool {
		return r.Stream && !pick(r) && strings.Contains(r.LastUserText(), tag)
	}
	llm.On(isTurn, mockllm.Reply{Text: "done"})
	seen := func() (picks int, turns []mockllm.Request) {
		for _, k := range []mockllm.Kind{mockllm.KindResponses, mockllm.KindChat} {
			for _, r := range llm.RequestsOf(k) {
				if pick(&r) {
					picks++
				} else if isTurn(&r) {
					turns = append(turns, r)
				}
			}
		}
		sort.Slice(turns, func(i, j int) bool { return turns[i].Time.Before(turns[j].Time) })
		return
	}

	const messages = 12
	tid := str(ctThread(t, c, map[string]any{"model": model})["id"])
	ws := wsDial(t, "/ws/threads")
	var waits []time.Duration
	var asked []int
	for i := range messages {
		mark := ws.mark()
		before, _ := seen()
		sent := time.Now()
		ws.send(map[string]any{"type": "generate_response", "data": map[string]any{
			"threadId": tid, "model": model, "enabledMCPServerIds": []string{}, "tools": []string{"__auto__"},
			"userMessage": map[string]any{"role": "user", "parts": []any{map[string]any{"type": "text", "text": "hello " + tag + " " + itoa(i)}}},
		}})
		evs := turnEvents(t, ws, mark, tid)
		if indexOf(evs, 0, isType("generation_completed")) < 0 {
			t.Fatalf("message %d did not complete; types %v", i, evTypes(evs))
		}
		picks, turns := seen()
		if len(turns) != i+1 {
			t.Fatalf("message %d: %d requests", i, len(turns))
		}
		waits = append(waits, turns[i].Time.Sub(sent))
		asked = append(asked, picks-before)
	}
	t.Logf("send to request: %v", waits)
	t.Logf("pick requests: %v", asked)
	if os.Getenv("CT878_MEASURE") != "" {
		return
	}
	for i := range messages {
		switch late := i < 3; {
		case late && (asked[i] == 0 || waits[i] < 1900*time.Millisecond):
			t.Errorf("message %d: %d pick requests, waited %s; the picks should still be tried", i, asked[i], waits[i])
		case !late && (asked[i] != 0 || waits[i] > 1500*time.Millisecond):
			t.Errorf("message %d: %d pick requests, waited %s; the picks should rest", i, asked[i], waits[i])
		}
	}
	_, turns := seen()
	if a, b := r878Tools(turns[2]), r878Tools(turns[3]); a != b {
		t.Errorf("the request after a timeout and while resting differ in tools:\n%s\n%s", a, b)
	}
}

func r878Tools(r mockllm.Request) string { return string(mustJSON(r.JSON["tools"])) }
