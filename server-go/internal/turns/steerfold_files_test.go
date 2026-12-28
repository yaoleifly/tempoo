package turns

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/ai/jsjson"
	"github.com/yetone/alma/server-go/ai/openaicompat"
	"github.com/yetone/alma/server-go/ai/provider"
	"github.com/yetone/alma/server-go/ai/providerutils"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// steerFileRig is a Node-less turn whose queue holds one steer with a file:
// upload-pic is in the gallery cache, any other name is not.
type steerFileRig struct {
	tr *turn

	mu        sync.Mutex
	queue     []string
	bodies    []json.RawMessage
	delivered []string
	recorded  []string
}

func newSteerFileRig(t *testing.T, mediaType, name string) *steerFileRig {
	t.Helper()
	tr, _, _, _, _ := localFoldTurn(t, `{"id":"a","role":"assistant","parts":[{"type":"text","text":"x","state":"done"}]}`)
	gallery := filepath.Join(tr.r.DataDir, "gallery_cache")
	if err := os.MkdirAll(gallery, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gallery, "upload-pic"), g247PNG(t), 0o644); err != nil {
		t.Fatal(err)
	}
	rig := &steerFileRig{tr: tr, queue: []string{"s1"}, bodies: []json.RawMessage{json.RawMessage(
		`{"id":"s1","role":"user","parts":[{"type":"text","text":"keep the first one"},{"type":"file","mediaType":"` + mediaType +
			`","filename":"pic.png","url":"http://localhost:23001/api/gallery/cache/` + name + `"}]}`)}}
	tr.r.SteerQueue = func(string) []string {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		return slices.Clone(rig.queue)
	}
	tr.r.SteerBodies = func(string) ([]string, []json.RawMessage) {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		return slices.Clone(rig.queue), slices.Clone(rig.bodies)
	}
	tr.r.SteerTake = func(string, []string) {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		rig.queue, rig.bodies = nil, nil
	}
	tr.r.MarkSteeringState = func(_ context.Context, _ string, ids []string, state string) []string {
		rig.mu.Lock()
		defer rig.mu.Unlock()
		for _, id := range ids {
			rig.delivered = append(rig.delivered, id+"="+state)
		}
		return ids
	}
	tr.r.TurnFiles = func() func(context.Context, string) bool {
		return func(_ context.Context, thread string) bool {
			rig.mu.Lock()
			defer rig.mu.Unlock()
			rig.recorded = append(rig.recorded, thread)
			return true
		}
	}
	return rig
}

func picDataURL(t *testing.T) string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(g247PNG(t))
}

// TestSteerFoldLocalImage: a steer with an image folds into a Node-less turn
// as a normal send's would go out: inlined, its path noted, its file
// recorded. A model known not to see gets the notice, not the image.
func TestSteerFoldLocalImage(t *testing.T) {
	yes, no := true, false
	for name, c := range map[string]struct {
		vision *bool
		image  bool
	}{"sees": {&yes, true}, "unknown": {nil, true}, "blind": {&no, false}} {
		t.Run(name, func(t *testing.T) {
			rig := newSteerFileRig(t, "image/png", "upload-pic")
			rig.tr.p.TurnVisionInput = c.vision
			f, why := rig.tr.foldSteersInGo()
			if f == nil {
				t.Fatalf("fold refused: %s", why)
			}
			b, err := jsjson.Marshal(f.steers)
			if err != nil {
				t.Fatal(err)
			}
			got := string(b)
			if !strings.Contains(got, "keep the first one") || !strings.Contains(got, attachmentNotePrefix) || strings.Contains(got, "localhost:23001") {
				t.Errorf("steers %s", got)
			}
			if strings.Contains(got, picDataURL(t)) != c.image {
				t.Errorf("image sent = %v, want %v: %s", !c.image, c.image, got)
			}
			if len(rig.queue) != 0 || !reflect.DeepEqual(rig.delivered, []string{"s1=delivered"}) || !reflect.DeepEqual(rig.recorded, []string{"th"}) {
				t.Errorf("queue %v, delivered %v, recorded %v", rig.queue, rig.delivered, rig.recorded)
			}
		})
	}
}

// TestSteerFoldLocalImageUnrecorded: the record of the files is only
// metadata; the steer is delivered without it.
func TestSteerFoldLocalImageUnrecorded(t *testing.T) {
	rig := newSteerFileRig(t, "image/png", "upload-pic")
	rig.tr.r.TurnFiles = nil
	if f, why := rig.tr.foldSteersInGo(); f == nil {
		t.Fatalf("fold refused: %s", why)
	}
	if len(rig.queue) != 0 {
		t.Fatalf("queue %v", rig.queue)
	}
}

// TestSteerFoldFileRefused: a file Go does not process, a remote workspace
// (its files are copied there by Node) and a turn Node holds leave the fold
// undone and the queue as it was.
func TestSteerFoldFileRefused(t *testing.T) {
	host := "h1"
	for name, c := range map[string]struct {
		mediaType, file string
		mut             func(*turn)
	}{
		"pdf":     {"application/pdf", "upload-pic", nil},
		"missing": {"image/png", "upload-gone", nil},
		"remote":  {"image/png", "upload-pic", func(tr *turn) { tr.p.WorkspaceHostID = &host }},
		"no dir":  {"image/png", "upload-pic", func(tr *turn) { tr.r.DataDir = "" }},
		"node's": {"image/png", "upload-pic", func(tr *turn) {
			tr.p.NodeLess = false
			tr.r.Threads = pushingThreads{&recThreads{}}
		}},
	} {
		t.Run(name, func(t *testing.T) {
			rig := newSteerFileRig(t, c.mediaType, c.file)
			if c.mut != nil {
				c.mut(rig.tr)
			}
			if f, why := rig.tr.foldSteersInGo(); f != nil || why == "" {
				t.Fatalf("fold %+v, %q", f, why)
			}
			if len(rig.queue) != 1 || len(rig.delivered) != 0 || len(rig.recorded) != 0 {
				t.Fatalf("queue %v, delivered %v, recorded %v", rig.queue, rig.delivered, rig.recorded)
			}
		})
	}
}

// pushingThreads takes steer_folded frames, as a turn Node holds needs.
type pushingThreads struct{ *recThreads }

func (pushingThreads) PushSteerFolded(context.Context, []byte) error { return nil }

// insertingRows is a row store that writes every first row.
type insertingRows struct{ fakeRowStore }

func (*insertingRows) InsertTurnAssistant(_ context.Context, _, id string, _, _ []byte, _ *float64) (*jsonx.Object, bool) {
	o := jsonx.NewObject()
	o.Set("id", id)
	return o, true
}

// runSteered streams the rig's turn: the model calls Bash while the steer is
// queued, then answers.
func (rig *steerFileRig) runSteered(t *testing.T) (*nodebridge.TurnOutcome, *nodebridge.TurnError, []string) {
	t.Helper()
	l := &llm{script: []func(http.ResponseWriter, http.Flusher){
		sse(
			chunk(`{"role":"assistant","content":"on it","tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"Bash","arguments":"{\"command\":\"ls\",\"description\":\"list\"}"}}]}`, ""),
			chunk(`{}`, "tool_calls"),
		),
		sse(chunk(`{"role":"assistant","content":"done"}`, ""), chunk(`{}`, "stop")),
	}}
	srv := httptest.NewServer(http.HandlerFunc(l.handler))
	t.Cleanup(srv.Close)
	tr := rig.tr
	tr.r.TurnRows = &insertingRows{}
	tr.r.Fetch = srv.Client().Do
	tr.r.Model = func(_ *nodebridge.TurnPrepareResponse, fetch providerutils.FetchFunc) (provider.LanguageModel, error) {
		return openaicompat.New(openaicompat.Settings{Name: "test", BaseURL: srv.URL, APIKey: "k", Fetch: fetch, IncludeUsage: true}).ChatModel("m"), nil
	}
	tr.uiMessageID = "a"
	tr.insertOpts = []byte(`{"parentId":"u1","slotId":null,"depth":1,"appendToActivePath":true}`)
	tr.modelOutputs, tr.approvals = map[string]*provider.ToolResultOutput{}, map[string]*jsjson.Object{}
	tr.toolStartTS, tr.toolStart, tr.toolDur = map[string]float64{}, map[string]time.Time{}, map[string]float64{}
	tr.reasonStart, tr.reasonDur = map[int]float64{}, map[int]float64{}
	yes := true
	tr.p.TurnVisionInput = &yes
	raw, _ := json.Marshal(map[string]any{
		"modelMessages": []any{map[string]any{"role": "user", "content": "hi"}},
		"tools": []any{map[string]any{"name": "Bash", "description": "run bash", "native": map[string]any{"kind": "Bash", "safetyMode": "exact"},
			"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"command": map[string]any{"type": "string"}}}}},
		"streamTimeoutMs": 5000, "toolTimeoutMs": 5000,
	})
	if err := json.Unmarshal(raw, tr.p); err != nil {
		t.Fatal(err)
	}
	out, terr := tr.stream()
	l.mu.Lock()
	defer l.mu.Unlock()
	return out, terr, slices.Clone(l.bodies)
}

// TestRunSteerImageNodeLess: an image sent while a Node-less turn works
// reaches the model in the next request. The fold was left to a Node that
// holds no such turn: the steer stayed queued, so every tool call was skipped
// for a message the model never got, until the user stopped the turn.
func TestRunSteerImageNodeLess(t *testing.T) {
	rig := newSteerFileRig(t, "image/png", "upload-pic")
	out, terr, bodies := rig.runSteered(t)
	if terr != nil || out == nil {
		t.Fatalf("outcome %+v, error %+v", out, terr)
	}
	if len(bodies) != 2 {
		t.Fatalf("%d requests, want 2", len(bodies))
	}
	if !strings.Contains(bodies[1], "keep the first one") || !strings.Contains(bodies[1], picDataURL(t)) {
		t.Fatalf("the steer is not in the next request: %s", bodies[1])
	}
	if !strings.Contains(bodies[1], steerSkippedToolOutput) {
		t.Fatalf("the queued steer did not skip the tool call: %s", bodies[1])
	}
	if len(rig.queue) != 0 || !reflect.DeepEqual(rig.delivered, []string{"s1=delivered"}) {
		t.Fatalf("queue %v, delivered %v", rig.queue, rig.delivered)
	}
}

// TestRunSteerRefusedNodeLessEnds: a steer Go cannot fold ends a Node-less
// turn, so its follow-up turn takes the steer. Auto-continue ("finish
// tool-calls") kept the turn going with every tool call skipped.
func TestRunSteerRefusedNodeLessEnds(t *testing.T) {
	rig := newSteerFileRig(t, "application/pdf", "upload-pic")
	buf := captureLog(t)
	out, terr, bodies := rig.runSteered(t)
	if terr != nil || out == nil {
		t.Fatalf("outcome %+v, error %+v", out, terr)
	}
	if len(bodies) != 1 || strings.Contains(buf.String(), "auto-continue") {
		t.Fatalf("%d requests, want 1: %s", len(bodies), buf.String())
	}
	if len(rig.queue) != 1 {
		t.Fatalf("queue %v: the follow-up turn needs the steer", rig.queue)
	}

	// The turn's end starts that follow-up.
	starter := &fakeStarter{}
	rig.tr.r.Starter = starter
	rig.tr.r.GenEntry = func(string) (string, string, bool) { return "", "", false }
	s := rig.tr.settle(context.Background())
	if s == nil || !s.FollowUp {
		t.Fatalf("settle %+v", s)
	}
	rig.tr.settled(s, rig.tr.localEndState(nodebridge.TurnEndStateRequest{Written: true, Settle: s}))
	if len(starter.sent) != 1 || !strings.Contains(string(starter.sent[0]), "steering-followup") {
		t.Fatalf("follow-ups sent: %q", starter.sent)
	}
}
