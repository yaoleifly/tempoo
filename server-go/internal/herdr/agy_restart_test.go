package herdr

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/routetest"
)

const agyHeld, agyGuessed = "aaaaaaaa-1111-4222-8333-444444444444", "bbbbbbbb-1111-4222-8333-444444444444"

// agyHub is a hub with agy running in w1:p1 ("agy --model m --effort high
// --conversation old", in /one) until it is told to quit; screens are what
// pane.read answers after the restart, the last one again and again.
func agyHub(screens ...string) (f *fakeHub, seen *[]string, args *[]string) {
	f = newHub()
	seen, args = &[]string{}, &[]string{}
	quit, started, reads := false, false, 0
	f.calls["pane.get"] = func(*jsonx.Object) (any, *jsonx.Object) {
		pane := map[string]any{"pane_id": "w1:p1", "agent": nil, "foreground_cwd": "/one"}
		if !quit || started {
			// herdr's own pane names no session for agy.
			pane["agent"] = "agy"
		}
		return map[string]any{"pane": pane}, nil
	}
	f.calls["pane.process_info"] = func(*jsonx.Object) (any, *jsonx.Object) {
		if quit {
			return map[string]any{"process_info": map[string]any{"shell_pid": 10.0, "foreground_process_group_id": 10.0, "foreground_processes": []any{}}}, nil
		}
		return map[string]any{"process_info": map[string]any{
			"shell_pid": 10.0, "foreground_process_group_id": 20.0,
			"foreground_processes": []any{map[string]any{"pid": 20.0, "cwd": "/one",
				"argv": []any{"agy", "--model", "m", "--effort", "high", "--conversation", "old"}}},
		}}, nil
	}
	f.calls["pane.send_keys"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		if strings.Contains(js(p), "ctrl+c") {
			quit = true
		}
		return nil, nil
	}
	f.calls["agent.start"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		started = true
		*seen, *args = append(*seen, "start"), strsOf(p.Val("args"))
		return map[string]any{}, nil
	}
	f.calls["pane.read"] = func(*jsonx.Object) (any, *jsonx.Object) {
		*seen = append(*seen, "read")
		text := screens[min(reads, len(screens)-1)]
		reads++
		return map[string]any{"read": map[string]any{"text": text}}, nil
	}
	f.calls["agent.prompt"] = func(p *jsonx.Object) (any, *jsonx.Object) {
		text, _ := p.Val("text").(string)
		*seen = append(*seen, "prompt "+text)
		return map[string]any{}, nil
	}
	return f, seen, args
}

// agyRuntime is a runtime whose agy in w1:p1 holds agyHeld; the one in
// w1:p2 is only guessed from its folder.
func agyRuntime() *Runtime {
	agy := herdrtranscript.NewAgySessions(func() {}, herdrtranscript.AgySessionsOpts{
		Look: func() herdrtranscript.AgyLook {
			return herdrtranscript.AgyLook{Conversations: []herdrtranscript.AgyPair{{Key: "w1:p1", Value: agyHeld}}, Panes: []string{"w1:p1"}}
		},
		Recent: func() []herdrtranscript.AgyRecent {
			return []herdrtranscript.AgyRecent{{ID: agyGuessed, Workspaces: []string{"/two"}, At: 1_800_000_000_000}}
		},
		Now:   func() float64 { return 1_800_000_000_000 },
		Spawn: func(f func()) { f() },
		After: func(time.Duration, func()) func() { return func() {} },
	})
	agy.Panes([]herdrtranscript.AgyPane{{ID: "w1:p1", Cwd: "/one"}, {ID: "w1:p2", Cwd: "/two"}})
	return &Runtime{Sources: &PaneSources{Agy: agy}}
}

// X (@KasakiNeo): agy restarts from the chat like the others: it quits, and
// opens the conversation it held with the flags it was started with.
func TestRestartAgyKeepsItsConversationAndFlags(t *testing.T) {
	f, seen, args := agyHub("")
	reg, s := hubReg(f)
	s.Runtime = agyRuntime()
	got := routetest.Obj(t, reg, "POST", "/api/herdr/restart-agent", `{"pane_id":"w1:p1"}`, 200)
	wantJSON(t, got, `{"result":{"session_id":"`+agyHeld+`"}}`)
	if want := []string{"--model", "m", "--effort", "high", "--resume", agyHeld}; !slices.Equal(*args, want) {
		t.Errorf("started with %v, want %v", *args, want)
	}
	if !slices.Equal(*seen, []string{"start"}) {
		t.Errorf("a plain restart did %v", *seen)
	}
}

// The message after a restart waits for agy's input box: agy drops what is
// typed before it.
func TestRestartAgySendsOnceTheBoxIsUp(t *testing.T) {
	shell, box := agyStartScreen(t, "startup-shell.txt"), agyStartScreen(t, "startup-ready.txt")
	f, seen, _ := agyHub(shell, shell, box)
	reg, s := hubReg(f)
	s.Runtime = agyRuntime()
	routetest.Obj(t, reg, "POST", "/api/herdr/restart-agent", `{"pane_id":"w1:p1","then_prompt":"go on"}`, 200)
	if want := []string{"start", "read", "read", "read", "prompt go on"}; !slices.Equal(*seen, want) {
		t.Errorf("did %v, want %v", *seen, want)
	}
}

// A question in the box's place keeps the message: typed in, it would
// answer the question.
func TestRestartAgyHoldsTheMessageAtAQuestion(t *testing.T) {
	f, seen, _ := agyHub(agyStartScreen(t, "trust-folder.txt"))
	reg, s := hubReg(f)
	s.Runtime = agyRuntime()
	res, _ := routetest.Do(t, reg, "POST", "/api/herdr/restart-agent", `{"pane_id":"w1:p1","then_prompt":"go on"}`)
	if !strings.Contains(res.Body.String(), "agent_asks_first") {
		t.Errorf("answered %s", res.Body.String())
	}
	if want := []string{"start", "read", "read"}; !slices.Equal(*seen, want) {
		t.Errorf("did %v, want %v", *seen, want)
	}
}

// A conversation only guessed from the folder is never opened over the
// running agy, nor is agy told to quit.
func TestRestartAgyRefusesAGuess(t *testing.T) {
	f, seen, _ := agyHub("")
	reg, s := hubReg(f)
	s.Runtime = agyRuntime()
	res, _ := routetest.Do(t, reg, "POST", "/api/herdr/restart-agent", `{"pane_id":"w1:p2"}`)
	if !strings.Contains(res.Body.String(), "no_agent_session") || len(*seen) != 0 {
		t.Errorf("answered %s, did %v", res.Body.String(), *seen)
	}
	if _, asked := f.calls["pane.send_keys"]; asked && strings.Contains(strings.Join(f.log, "\n"), "pane.send_keys") {
		t.Error("agy was told to quit")
	}
}

// agy leaves its resume command on the shell when it quits (1.6.4).
func TestParseScreenDisconnectedAgy(t *testing.T) {
	got := ParseScreenDisconnected("● Done.\n\nResume with -c (or command below):\nagy --conversation=" + agyHeld + "\n\nme@mac ~/proj % ")
	if got == nil || got.Agent != "agy" || got.SessionID != agyHeld || got.Command != "agy --conversation="+agyHeld {
		t.Fatalf("got %+v", got)
	}
	if got := ParseScreenDisconnected("Resume with -c (or command below):\nagy --conversation=" + agyHeld); got != nil {
		t.Fatalf("no shell under it: %+v", got)
	}
}
