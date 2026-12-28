package server

import (
	"context"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/nodebridge"
	"github.com/yetone/alma/server-go/internal/routetest"
	"github.com/yetone/alma/server-go/internal/turnprep"
)

const borrowedSchema = `
CREATE TABLE agent_missions (id TEXT PRIMARY KEY, thread_id TEXT NOT NULL, title TEXT NOT NULL, status TEXT NOT NULL,
 harness_mode TEXT, created_at TEXT NOT NULL);
CREATE TABLE mission_sprints (id TEXT PRIMARY KEY, mission_id TEXT NOT NULL, status TEXT NOT NULL);
INSERT INTO agent_missions VALUES ('m0', 't1', 'Old', 'running', 'sprint-harness', '2026-01-01');
INSERT INTO agent_missions VALUES ('m1', 't1', 'Build "it"', 'failed', 'sprint-harness', '2026-02-01');
INSERT INTO agent_missions VALUES ('m2', 't1', 'Done', 'completed', 'sprint-harness', '2026-03-01');
INSERT INTO agent_missions VALUES ('m3', 't1', 'Plain', 'running', NULL, '2026-04-01');
INSERT INTO agent_missions VALUES ('m4', 't2', 'Fresh', 'running', 'sprint-harness', '2026-01-01');
CREATE TABLE app_settings (id TEXT PRIMARY KEY, settings_data TEXT NOT NULL);
INSERT INTO mission_sprints VALUES ('s1', 'm1', 'passed'), ('s2', 'm1', 'failed'), ('s3', 'm1', 'passed');
`

func TestHarnessNotice(t *testing.T) {
	db := routetest.DB(t, borrowedSchema)
	ctx := context.Background()
	got, err := harnessNotice(ctx, db, "t1")
	if err != nil || !strings.HasPrefix(got, `<system-notice>This thread has an unfinished sprint-harness mission: "Build "it"" (status: failed, 2/3 sprints passed). If the user asks`) ||
		!strings.HasSuffix(got, `omit the resume flag so a fresh mission is planned.</system-notice>`) {
		t.Fatalf("t1 = %q, %v", got, err)
	}
	if got, _ := harnessNotice(ctx, db, "t2"); !strings.Contains(got, `"Fresh" (status: running, not yet planned)`) {
		t.Fatalf("t2 = %q", got)
	}
	if got, err := harnessNotice(ctx, db, "t3"); got != "" || err != nil {
		t.Fatalf("t3 = %q, %v", got, err)
	}
	// No text part: no notice; a database without the table: none, as Node's catch.
	s := &Server{}
	if e, why := s.goEphemeral(ctx, db, "t1", false, "", ""); e != "" || why != "" {
		t.Fatalf("no text: %q %q", e, why)
	}
	if e, _ := s.goEphemeral(ctx, routetest.DB(t, "CREATE TABLE x (a)"), "t1", true, "", ""); e != "" {
		t.Fatalf("no table: %q", e)
	}
	// The send's own context (G27 slice 5) comes first, the notice after it;
	// with no text part the send's own alone.
	if e, _ := s.goEphemeral(ctx, db, "t1", true, "thread-send", "from x"); e != "from x\n\n"+got {
		t.Fatalf("base + notice: %q", e)
	}
	if e, _ := s.goEphemeral(ctx, db, "t1", false, "thread-send", "from x"); e != "from x" {
		t.Fatalf("base alone: %q", e)
	}
}

func TestTurnBorrowed(t *testing.T) {
	db := routetest.DB(t, borrowedSchema)
	ctx := context.Background()
	s := &Server{}
	now := time.Now().UnixMilli()
	frame := func(nowMs any, act any, eph any) *jsonx.Object {
		p := jsonx.NewObject()
		p.Set("nowMs", nowMs)
		h := jsonx.NewObject()
		h.Set("activityRecorder", act)
		h.Set("ephemeralContext", eph)
		in := jsonx.NewObject()
		in.Set("prompt", p)
		in.Set("history", h)
		return in
	}
	e := turnprep.EnteredSend{HasText: true, AtMs: now}
	notice, _ := harnessNotice(ctx, db, "t1")
	// Node's values stay the turn's.
	var bi turnprep.BodyInputs
	s.turnBorrowed(ctx, db, "t1", e, frame(float64(now), true, "bg done"), &bi)
	if bi.NowMs != float64(now) || bi.Activity != true || bi.Ephemeral != "bg done" {
		t.Fatalf("node's: %+v", bi)
	}
	// Without Node's sections Go's own.
	bi = turnprep.BodyInputs{}
	s.turnBorrowed(ctx, db, "t1", e, jsonx.NewObject(), &bi)
	if n, _ := bi.NowMs.(int64); n < now || bi.Activity != false || bi.Ephemeral != notice {
		t.Fatalf("go's: %+v", bi)
	}
	// The recorder counts once the person switched it on, with no Node to ask,
	// and never in an isolated run.
	if _, err := db.Exec(`INSERT INTO app_settings VALUES ('default', '{"activityRecorder":{"enabled":true}}')`); err != nil {
		t.Fatal(err)
	}
	for _, isolated := range []bool{false, true} {
		bi = turnprep.BodyInputs{Isolated: isolated}
		s.turnBorrowed(ctx, db, "t1", e, jsonx.NewObject(), &bi)
		drive := turnprep.BodyInputs{Isolated: isolated}
		s.driveBorrowed(ctx, db, "t1", e, &drive)
		if bi.Activity != !isolated || drive.Activity != !isolated {
			t.Fatalf("recorder on, isolated %v: with a frame %v, without one %v", isolated, bi.Activity, drive.Activity)
		}
	}
	// The kill switch borrows Node's unchecked, and Go reads nothing.
	t.Setenv("ALMA_NODE_GEN_BORROWED", "1")
	bi = turnprep.BodyInputs{}
	s.turnBorrowed(ctx, db, "t1", e, jsonx.NewObject(), &bi)
	if bi.Ephemeral != "" || bi.Activity != nil {
		t.Fatalf("killed: %+v", bi)
	}
}

func TestEnteredSendHasText(t *testing.T) {
	var m enteredSends
	for frame, want := range map[string]bool{
		`{"data":{"model":"p:m","userMessage":{"parts":[{"type":"file"},{"type":"text","text":"hi"}]}}}`: true,
		`{"data":{"model":"p:m","userMessage":{"parts":[{"type":"file"}]}}}`:                             false,
		`{"data":{"model":"p:m","userMessage":{"parts":[null,"x",{"type":"text"}]}}}`:                    true,
		`{"data":{"model":"p:m","userMessage":{"parts":"text"}}}`:                                        false,
	} {
		m.note("t", []byte(frame), true)
		e, ok := m.take("t")
		if !ok || e.HasText != want || e.Model != "p:m" || e.AtMs == 0 {
			t.Fatalf("%s: %+v %v", frame, e, ok)
		}
	}
}

// TestEnteredSendRetake: a retry attempt Go's shell starts is the taken
// send's again, with the counts it goes on from; a later send ends that.
func TestEnteredSendRetake(t *testing.T) {
	var m enteredSends
	m.retake("t", nodebridge.TurnRetryState{Attempt: 1}) // nothing taken
	if _, ok := m.take("t"); ok {
		t.Fatal("retake without a taken send")
	}
	m.note("t", []byte(`{"data":{"model":"p:m"}}`), true)
	if e, ok := m.take("t"); !ok || e.Retry != nil {
		t.Fatalf("first: %+v %v", e, ok)
	}
	if _, ok := m.take("t"); ok {
		t.Fatal("taken twice")
	}
	m.retake("t", nodebridge.TurnRetryState{Empty: 1, Attempt: 2, Failures: 3, Progressed: true})
	e, ok := m.take("t")
	if !ok || e.Model != "p:m" || e.Retry == nil || !reflect.DeepEqual(*e.Retry, nodebridge.TurnRetryState{Empty: 1, Attempt: 2, Failures: 3, Progressed: true}) {
		t.Fatalf("retry: %+v %v", e, ok)
	}
	// recordKnown captures attempt 1's baseline message IDs once and preserves them across retakes.
	u1 := jsonx.NewObject()
	u1.Set("id", "u1")
	a1 := jsonx.NewObject()
	a1.Set("id", "a1")
	m.recordKnown("t", []*jsonx.Object{u1})
	m.recordKnown("t", []*jsonx.Object{u1, a1}) // second call must not overwrite baseline
	m.retake("t", nodebridge.TurnRetryState{Attempt: 3, Failures: 4})
	e, ok = m.take("t")
	if !ok || !e.KnownMessageIDs["u1"] || e.KnownMessageIDs["a1"] {
		t.Fatalf("known baseline across retake: %+v", e.KnownMessageIDs)
	}
	m.note("t", []byte(`{"data":{"model":"p:m"}}`), false) // a later send stays in Node
	m.retake("t", nodebridge.TurnRetryState{Attempt: 1})
	if _, ok := m.take("t"); ok {
		t.Fatal("a retry of a send a later one superseded")
	}
}

// The recorder is opt-in: a turn says it is on only when the person switched
// it on. activityRecorderPolicy.test.ts has the same rows for Node.
func TestActivityRecorderOn(t *testing.T) {
	db := routetest.DB(t, borrowedSchema)
	ctx := context.Background()
	if activityRecorderOn(ctx, nil) || activityRecorderOn(ctx, db) {
		t.Fatal("on with no settings")
	}
	for raw, want := range map[string]bool{
		`{}`:                                      false,
		`{"activityRecorder":null}`:               false,
		`{"activityRecorder":"on"}`:               false,
		`{"activityRecorder":{}}`:                 false,
		`{"activityRecorder":{"enableOcr":true}}`: false,
		`{"activityRecorder":{"enabled":false}}`:  false,
		`{"activityRecorder":{"enabled":"yes"}}`:  false,
		`{"activityRecorder":{"enabled":true}}`:   true,
		`[]`:                                      false,
		`null`:                                    false,
		`{"activity`:                              false,
	} {
		if _, err := db.Exec(`INSERT OR REPLACE INTO app_settings VALUES ('default', ?)`, raw); err != nil {
			t.Fatal(err)
		}
		if got := activityRecorderOn(ctx, db); got != want {
			t.Errorf("%s: %v, want %v", raw, got, want)
		}
	}
}
