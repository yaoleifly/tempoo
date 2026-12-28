package app

import (
	"encoding/json"
	"image/png"
	"os"
	"path/filepath"
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

func speedModel() api.CmpModel {
	return api.CmpModel{ProviderID: "codex", ProviderName: "Codex", ProviderType: "acp", ID: "gpt-6.2-sol", Name: "GPT-6.2 Sol",
		Capabilities: api.CmpCaps{Reasoning: true, ReasoningLevels: []string{"low", "medium", "high"},
			AcpEffortLevels: []string{"low", "medium", "high"}, AcpFastMode: true, AcpUltrafast: true}}
}

// Codex offers Ultrafast above Fast for some models (Discord: jimmy). A chat
// keeps it as fastMode with metadata.ultrafast.
func TestCmpUltrafastOfAChat(t *testing.T) {
	a, ts := liveApp()
	a.cmpInit()
	ts.data.Model, a.threads[0].Model = "codex:gpt-6.2-sol", "codex:gpt-6.2-sol"
	a.cmp.models = []api.CmpModel{speedModel()}
	m := a.cmpModel(a.pickModelFor("t1"))
	yes, no := true, false

	for _, c := range []struct {
		name string
		fast *bool
		meta string
		want bool
	}{
		{"chosen", &yes, `{"ultrafast":true}`, true},
		{"plain Fast", &yes, `{"labelIds":["x"]}`, false},
		{"Fast off again", &no, `{"ultrafast":true}`, false},
		{"never chosen", nil, ``, false},
	} {
		ts.data.FastMode, ts.data.Metadata = c.fast, json.RawMessage(c.meta)
		if got := a.cmpUltra("t1", m); got != c.want {
			t.Errorf("%s: ultrafast %v, want %v", c.name, got, c.want)
		}
	}

	a.cmpSetSpeed("t1", true, true)
	if !a.cmpUltra("t1", m) || !a.cmpFast("t1", m) {
		t.Fatal("picking Ultrafast did not take")
	}
	if !a.cmpUltra("", m) {
		t.Fatal("the next new chat does not start at the last speed")
	}
	plain := *m
	plain.Capabilities.AcpUltrafast = false
	if a.cmpUltra("t1", &plain) || !a.cmpFast("t1", &plain) {
		t.Fatal("a model without Ultrafast should run at Fast")
	}
	a.cmpRunFastCommand("t1", &yes)
	if a.cmpUltra("t1", m) || !a.cmpFast("t1", m) {
		t.Fatal("/fast on should be plain Fast")
	}
	a.cmpSetSpeed("t1", true, true)
	a.cmpRunFastCommand("t1", nil)
	if a.cmpFast("t1", m) || a.cmpUltra("t1", m) {
		t.Fatal("/fast did not turn Ultrafast off")
	}
}

// One request carries both: the server takes fastMode alone as plain Fast. A
// new chat's own metadata (its worktree choice) stays beside the mark.
func TestCmpUltraPatchKeepsMetadata(t *testing.T) {
	patch := map[string]any{"fastMode": true, "metadata": map[string]any{"useWorktree": true}}
	cmpUltraPatch(patch)
	b, _ := json.Marshal(patch)
	if string(b) != `{"fastMode":true,"metadata":{"ultrafast":true,"useWorktree":true}}` {
		t.Fatalf("%s", b)
	}
}

// The Reasoning card shows the three speeds for a model with Ultrafast, on
// one line, and the plain switch for one without it.
func TestCmpSpeedRowInTheReasoningCard(t *testing.T) {
	for _, dark := range []bool{false, true} {
		a, tt, frames := ux34SplitSeed(t)
		tt.SetDark(dark)
		a.cmp.models = []api.CmpModel{speedModel()}
		a.state("t1").data.Model = "codex:gpt-6.2-sol"
		a.state("side").data.Model = "codex:gpt-6.2-sol"
		frames(20)
		hits := tt.FindAll("Reasoning")
		if len(hits) == 0 {
			t.Fatalf("no Reasoning button: %q", tt.Texts())
		}
		r := hits[0]
		for _, h := range hits {
			if h.X > r.X {
				r = h
			}
		}
		tt.Move(r.X+r.W/2, r.Y+r.H/2)
		frames(40)
		var at [3]float32
		for i, l := range []string{"Standard", "Fast", "Ultrafast"} {
			f := tt.FindAll(l)
			if len(f) == 0 {
				t.Fatalf("no %q: %q", l, tt.Texts())
			}
			at[i] = f[0].Y
		}
		if at[0] != at[1] || at[1] != at[2] {
			t.Fatalf("the speeds are not on one line: %v", at)
		}
		if err := tt.Click("Ultrafast"); err != nil {
			t.Fatal(err)
		}
		frames(30)
		if m := a.cmpModel("codex:gpt-6.2-sol"); !a.cmpUltra("side", m) || a.cmpUltra("t1", m) {
			t.Fatal("the pick should switch the side chat, and only it")
		}
		if dir := os.Getenv("SPEED_SHOTS"); dir != "" {
			name := "speed-light.png"
			if dark {
				name = "speed-dark.png"
			}
			if f, err := os.Create(filepath.Join(dir, name)); err == nil {
				_ = png.Encode(f, tt.Image())
				f.Close()
			}
		}
		a.cmp.models[0].Capabilities.AcpUltrafast = false
		frames(10)
		if n := len(tt.FindAll("Ultrafast")); n != 0 {
			t.Fatalf("%d Ultrafast without the capability", n)
		}
		if len(tt.FindAll("Fast")) == 0 {
			t.Fatal("no Fast switch without Ultrafast")
		}
	}
}
