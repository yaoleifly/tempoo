package acpsession

import (
	"context"
	"errors"
	"fmt"
	"testing"
)

func claudeOptions(current string) []ConfigOption {
	return []ConfigOption{
		{ID: "mode", Name: "Mode", Category: "mode", Type: "select", CurrentValue: "default", Options: []SelectValue{{Value: "default"}, {Value: "plan"}}},
		{ID: "model", Name: "Model", Category: "model", Type: "select", CurrentValue: current,
			Options: []SelectValue{{Value: "default"}, {Value: "opus[1m]"}, {Value: "sonnet"}, {Value: "haiku"}}},
	}
}

type setCall struct{ sid, cfg, value string }

type fakeModel struct {
	sid      string
	resp     *SessionResponse
	current  string
	counter  int
	sets     []setCall
	setModel []string
	legacyOK bool
}

func (f *fakeModel) SessionID() string                 { return f.sid }
func (f *fakeModel) SessionResponse() *SessionResponse { return f.resp }
func (f *fakeModel) CurrentModelID() string            { return f.current }
func (f *fakeModel) SetCurrentModelID(s string)        { f.current = s }
func (f *fakeModel) SetSessionConfigOption(_ context.Context, sid, cfg, v string) ([]ConfigOption, error) {
	f.sets = append(f.sets, setCall{sid, cfg, v})
	return claudeOptions(v), nil
}
func (f *fakeModel) SetModel(_ context.Context, id string) error {
	if !f.legacyOK {
		return errors.New("Method not found: session/set_model")
	}
	f.setModel = append(f.setModel, id)
	return nil
}
func (f *fakeModel) start(toolsAdded bool, pin *ModelPin) {
	if f.sid == "" || toolsAdded {
		f.counter++
		f.sid = fmt.Sprintf("s%d", f.counter)
		f.resp = &SessionResponse{SessionID: f.sid, ConfigOptions: claudeOptions("default")}
	}
	if pin != nil {
		pin.AfterStartSession(context.Background(), f)
	}
}

func (f *fakeModel) lastSet(t *testing.T, want setCall) {
	t.Helper()
	if len(f.sets) == 0 || f.sets[len(f.sets)-1] != want {
		t.Fatalf("sets %v, want last %v", f.sets, want)
	}
}

func TestFindModelConfigOption(t *testing.T) {
	if o := FindModelConfigOption(&SessionResponse{ConfigOptions: claudeOptions("default")}); o == nil || o.ID != "model" {
		t.Fatal("by category")
	}
	if FindModelConfigOption(&SessionResponse{Models: &LegacyModels{}}) != nil {
		t.Fatal("legacy")
	}
	if o := FindModelConfigOption(&SessionResponse{ConfigOptions: []ConfigOption{{ID: "model"}}}); o == nil {
		t.Fatal("by id")
	}
}

func TestApplyConfigOption(t *testing.T) {
	ctx := context.Background()
	f := &fakeModel{}
	f.start(false, nil)
	if m, err := ApplySessionModel(ctx, f, "opus[1m]"); m != AppliedConfigOption || err != nil {
		t.Fatal(m, err)
	}
	f.lastSet(t, setCall{"s1", "model", "opus[1m]"})
	if len(f.setModel) != 0 || CurrentModel(f) != "opus[1m]" {
		t.Fatal("current")
	}
	ApplySessionModel(ctx, f, "haiku")
	f.lastSet(t, setCall{"s1", "model", "haiku"})
	if CurrentModel(f) != "haiku" {
		t.Fatal("haiku")
	}
	ApplySessionModel(ctx, f, "sonnet")
	if m, _ := ApplySessionModel(ctx, f, "default"); m != AppliedConfigOption {
		t.Fatal(m)
	}
	f.lastSet(t, setCall{"s1", "model", "default"})
}

func TestApplyGroupedConfigOptionDSH(t *testing.T) {
	ctx := context.Background()
	tuple := `["magpie","claude-opus-4-6"]`
	f := &fakeModel{
		sid: "dsh-1",
		resp: &SessionResponse{
			SessionID: "dsh-1",
			ConfigOptions: []ConfigOption{{
				ID:           "model",
				Category:     "model",
				Type:         "select",
				CurrentValue: `["magpie","gpt-5.4"]`,
				Options: []SelectValue{{
					Options: []SelectValue{
						{Value: `["magpie","gpt-5.4"]`},
						{Value: tuple},
					},
				}},
			}},
		},
	}
	// DSH has no "default" option: requesting "default" skips cleanly.
	if m, err := ApplySessionModel(ctx, f, "default"); m != ApplySkipped || err != nil {
		t.Fatalf("default: m=%v err=%v", m, err)
	}
	if m, err := ApplySessionModel(ctx, f, tuple); m != AppliedConfigOption || err != nil {
		t.Fatalf("ApplySessionModel=%v err=%v", m, err)
	}
	f.lastSet(t, setCall{"dsh-1", "model", tuple})
	if len(f.setModel) != 0 || CurrentModel(f) != tuple {
		t.Fatalf("setModel=%v current=%q", f.setModel, CurrentModel(f))
	}
}

func TestApplyLegacy(t *testing.T) {
	ctx := context.Background()
	f := &fakeModel{sid: "c1", legacyOK: true, resp: &SessionResponse{SessionID: "c1", Models: &LegacyModels{CurrentModelID: "gpt-5"}}}
	f.resp.Models.AvailableModels = append(f.resp.Models.AvailableModels, struct {
		ModelID string `json:"modelId,omitempty"`
	}{"gpt-5"})
	if m, err := ApplySessionModel(ctx, f, "gpt-5-codex"); m != AppliedSetModel || err != nil || f.setModel[0] != "gpt-5-codex" {
		t.Fatal(m, err)
	}
	if m, _ := ApplySessionModel(ctx, f, "default"); m != ApplySkipped || len(f.setModel) != 1 {
		t.Fatal(m)
	}
}

func TestPinReapplies(t *testing.T) {
	ctx := context.Background()
	pin := &ModelPin{}
	f := &fakeModel{}
	f.start(false, pin)
	pin.Sync(ctx, f, "opus[1m]")
	if len(f.sets) != 1 {
		t.Fatal(f.sets)
	}
	f.start(false, pin)
	if len(f.sets) != 1 {
		t.Fatal("re-sent on the same session")
	}
	f.start(true, pin)
	if f.sid != "s2" {
		t.Fatal(f.sid)
	}
	f.lastSet(t, setCall{"s2", "model", "opus[1m]"})
	if CurrentModel(f) != "opus[1m]" {
		t.Fatal("current")
	}
	pin.Sync(ctx, f, "sonnet")
	f.start(true, pin)
	f.lastSet(t, setCall{"s3", "model", "sonnet"})
}

func TestPinBeforeConnect(t *testing.T) {
	pin := &ModelPin{}
	f := &fakeModel{resp: &SessionResponse{ConfigOptions: claudeOptions("default")}}
	if _, err := pin.Sync(context.Background(), f, "haiku"); err == nil {
		t.Fatal("no error before connecting")
	}
	f.resp = nil
	f.start(false, pin)
	f.lastSet(t, setCall{"s1", "model", "haiku"})
}

// effortModel is a Claude Code session whose "effort" option follows the
// model: haiku has none, as on the real adapter.
type effortModel struct {
	fakeModel
	model, effort string
}

func (f *effortModel) options() []ConfigOption {
	opts := claudeOptions(f.model)
	if f.model != "haiku" {
		opts = append(opts, ConfigOption{ID: "effort", Name: "Effort", Category: "thought_level", Type: "select", CurrentValue: f.effort,
			Options: []SelectValue{{Value: "default"}, {Value: "low"}, {Value: "medium"}, {Value: "high"}, {Value: "xhigh"}, {Value: "max"}}})
	}
	return opts
}

func (f *effortModel) SetSessionConfigOption(_ context.Context, sid, cfg, v string) ([]ConfigOption, error) {
	f.sets = append(f.sets, setCall{sid, cfg, v})
	if cfg == "model" {
		f.model = v
	} else {
		f.effort = v
	}
	return f.options(), nil
}

func (f *effortModel) start(toolsAdded bool, pin *ModelPin) {
	if f.sid == "" || toolsAdded {
		f.counter++
		f.sid = fmt.Sprintf("s%d", f.counter)
		f.model, f.effort = "default", "default"
		f.resp = &SessionResponse{SessionID: f.sid, ConfigOptions: f.options()}
	}
	if pin != nil {
		pin.AfterStartSession(context.Background(), f)
	}
}

func TestFindThoughtLevelConfigOption(t *testing.T) {
	codex := &SessionResponse{ConfigOptions: []ConfigOption{{ID: "reasoning_effort", Category: "thought_level", Type: "select",
		Options: []SelectValue{{Value: "none"}, {Value: "minimal"}, {Value: "low"}, {Value: "medium"}, {Value: "high"}, {Value: "xhigh"}}}}}
	if o := FindThoughtLevelConfigOption(codex); o == nil || o.ID != "reasoning_effort" {
		t.Fatal("codex by category")
	}
	if got := fmt.Sprint(AlmaEffortLevels(EffortValues(codex))); got != "[low medium high xhigh]" {
		t.Fatal(got)
	}
	if FindThoughtLevelConfigOption(&SessionResponse{ConfigOptions: []ConfigOption{{ID: "effort"}}}) == nil {
		t.Fatal("by id")
	}
	if FindThoughtLevelConfigOption(&SessionResponse{ConfigOptions: claudeOptions("default")}) != nil || EffortValues(nil) != nil {
		t.Fatal("none advertised")
	}
}

func TestResolveEffortValue(t *testing.T) {
	claude := []string{"default", "low", "medium", "high", "xhigh", "max"}
	codex := []string{"none", "minimal", "low", "medium", "high", "xhigh"}
	for _, c := range []struct {
		effort string
		values []string
		want   string
	}{
		{"high", claude, "high"},
		{"off", claude, "default"},
		{"off", codex, "none"},
		{"max", codex, "xhigh"},
		{"ultra", claude, "max"},
		{"low", []string{"medium", "high"}, "medium"},
		{"off", []string{"low", "high"}, ""},
		{"high", []string{"fast", "slow"}, ""},
	} {
		if got := ResolveEffortValue(c.effort, c.values); got != c.want {
			t.Errorf("%s over %v = %q, want %q", c.effort, c.values, got, c.want)
		}
	}
}

func TestEffortPinFollowsTheModelAndNewSessions(t *testing.T) {
	ctx := context.Background()
	f := &effortModel{}
	pin := &ModelPin{}
	f.start(false, pin)
	if _, err := pin.Sync(ctx, f, "opus[1m]"); err != nil {
		t.Fatal(err)
	}
	if r, err := pin.SyncEffort(ctx, f, "high"); r != EffortApplied || err != nil {
		t.Fatal(r, err)
	}
	f.lastSet(t, setCall{"s1", "effort", "high"})
	// The reused session already runs it.
	if r, _ := pin.SyncEffort(ctx, f, "high"); r != EffortUnchanged || len(f.sets) != 2 {
		t.Fatal(r, f.sets)
	}
	// A new session gets the model, then the effort.
	f.start(true, pin)
	if len(f.sets) != 4 || f.sets[2] != (setCall{"s2", "model", "opus[1m]"}) || f.sets[3] != (setCall{"s2", "effort", "high"}) {
		t.Fatalf("new session sets %v", f.sets)
	}
	// A model without an effort option: nothing sent.
	_, _ = pin.Sync(ctx, f, "haiku")
	if r, err := pin.SyncEffort(ctx, f, "high"); r != EffortUnsupported || err != nil {
		t.Fatal(r, err)
	}
	// No level from Alma: the agent's own stays.
	_, _ = pin.Sync(ctx, f, "sonnet")
	n := len(f.sets)
	if r, _ := pin.SyncEffort(ctx, f, ""); r != EffortUnsupported || len(f.sets) != n {
		t.Fatal(r, f.sets)
	}
}

func codexFastOptions(fast string) []ConfigOption {
	return []ConfigOption{
		{ID: "model", Category: "model", Type: "select", CurrentValue: "gpt-5.5", Options: []SelectValue{{Value: "gpt-5.5"}}},
		{ID: "reasoning_effort", Category: "thought_level", Type: "select", CurrentValue: "medium",
			Options: []SelectValue{{Value: "low"}, {Value: "medium"}, {Value: "high"}}},
		{ID: "fast-mode", Name: "Fast mode", Category: "speed", Type: "select", CurrentValue: fast,
			Options: []SelectValue{{Value: "off"}, {Value: "on"}}},
	}
}

func TestFindFastConfigOption(t *testing.T) {
	if !SupportsFast(&SessionResponse{ConfigOptions: codexFastOptions("off")}) {
		t.Fatal("codex-acp fast-mode not found")
	}
	if SupportsFast(&SessionResponse{ConfigOptions: claudeOptions("default")}) || SupportsFast(nil) {
		t.Fatal("fast found where none is advertised")
	}
	// A "speed" select without on/off is not a Fast switch.
	odd := &SessionResponse{ConfigOptions: []ConfigOption{{ID: "speed", Category: "speed", Type: "select", Options: []SelectValue{{Value: "slow"}, {Value: "quick"}}}}}
	if SupportsFast(odd) {
		t.Fatal("non on/off speed option taken for Fast")
	}
	// A boolean option (a client that advertised boolean config options) is not sent a string.
	boolOpt := &SessionResponse{ConfigOptions: []ConfigOption{{ID: "fast-mode", Category: "speed", Type: "boolean", CurrentValue: false}}}
	if SupportsFast(boolOpt) {
		t.Fatal("boolean option taken for the select")
	}
}

type fastModel struct {
	fakeModel
}

func (f *fastModel) SetSessionConfigOption(_ context.Context, sid, cfg, v string) ([]ConfigOption, error) {
	f.sets = append(f.sets, setCall{sid, cfg, v})
	return codexFastOptions(v), nil
}

func TestPinSyncFast(t *testing.T) {
	m := &fastModel{fakeModel{sid: "s1", resp: &SessionResponse{SessionID: "s1", ConfigOptions: codexFastOptions("off")}}}
	pin := &ModelPin{}
	on, off := true, false
	if res, err := pin.SyncFast(context.Background(), m, &on, false); err != nil || res != EffortApplied {
		t.Fatalf("on: %v %v", res, err)
	}
	m.lastSet(t, setCall{"s1", "fast-mode", "on"})
	if res, _ := pin.SyncFast(context.Background(), m, &on, false); res != EffortUnchanged || len(m.sets) != 1 {
		t.Fatalf("repeat on: %v %v", res, m.sets)
	}
	if res, _ := pin.SyncFast(context.Background(), m, nil, false); res != EffortUnsupported || len(m.sets) != 1 {
		t.Fatalf("nil: %v %v", res, m.sets)
	}
	if _, err := pin.SyncFast(context.Background(), m, &off, false); err != nil {
		t.Fatal(err)
	}
	m.lastSet(t, setCall{"s1", "fast-mode", "off"})
	// A new session gets the pinned choice before its first prompt.
	if _, err := pin.SyncFast(context.Background(), m, &on, false); err != nil {
		t.Fatal(err)
	}
	m.sid = "s2"
	m.resp = &SessionResponse{SessionID: "s2", ConfigOptions: codexFastOptions("off")}
	pin.AfterStartSession(context.Background(), m)
	m.lastSet(t, setCall{"s2", "fast-mode", "on"})
	// A model without a fast tier has no option: nothing is sent.
	none := &fakeModel{sid: "s3", resp: &SessionResponse{SessionID: "s3", ConfigOptions: claudeOptions("default")}}
	if res, err := ApplySessionFast(context.Background(), none, true, false); err != nil || res != EffortUnsupported || len(none.sets) != 0 {
		t.Fatalf("no option: %v %v %v", res, err, none.sets)
	}
}

// codex-acp 2.16 renamed the option's values: off, fast and, for some models,
// ultrafast. An option Alma didn't know lost the chat its Fast switch.
func TestSyncFastWithSpeedValues(t *testing.T) {
	speeds := func(cur string) []ConfigOption {
		return []ConfigOption{{ID: "fast-mode", Name: "Speed", Category: "speed", Type: "select", CurrentValue: cur,
			Options: []SelectValue{{Value: "off"}, {Value: "fast"}, {Value: "ultrafast"}}}}
	}
	m := &fakeModel{sid: "s1", resp: &SessionResponse{SessionID: "s1", ConfigOptions: speeds("off")}}
	if !SupportsFast(m.resp) {
		t.Fatal("the off/fast/ultrafast select is not taken for Fast")
	}
	if !SupportsUltrafast(m.resp) {
		t.Fatal("ultrafast is not seen among the speeds")
	}
	for _, step := range []struct {
		fast, ultra bool
		want        string
	}{{true, false, "fast"}, {true, true, "ultrafast"}, {true, false, "fast"}, {true, true, "ultrafast"}, {false, true, "off"}} {
		if res, err := ApplySessionFast(context.Background(), m, step.fast, step.ultra); err != nil || res != EffortApplied {
			t.Fatalf("fast %v ultra %v: %v %v", step.fast, step.ultra, res, err)
		}
		m.lastSet(t, setCall{"s1", "fast-mode", step.want})
		m.resp.ConfigOptions = speeds(step.want)
	}
}

// Without the ultrafast speed (another model, an older codex-acp, a plan
// that lacks it) the chat's Ultrafast is Fast.
func TestUltrafastFallsBackToFast(t *testing.T) {
	m := &fakeModel{sid: "s1", resp: &SessionResponse{SessionID: "s1", ConfigOptions: []ConfigOption{{ID: "fast-mode",
		Name: "Speed", Category: "speed", Type: "select", CurrentValue: "off", Options: []SelectValue{{Value: "off"}, {Value: "fast"}}}}}}
	if SupportsUltrafast(m.resp) {
		t.Fatal("Ultrafast without the value")
	}
	if res, err := ApplySessionFast(context.Background(), m, true, true); err != nil || res != EffortApplied {
		t.Fatalf("%v %v", res, err)
	}
	m.lastSet(t, setCall{"s1", "fast-mode", "fast"})
	if SupportsUltrafast(nil) {
		t.Fatal("no session offers nothing")
	}
}

func TestPersistentEffortLevel(t *testing.T) {
	astra := []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}
	got := AlmaEffortLevels(astra)
	if len(got) != len(astra) || got[len(got)-1] != "persistent" {
		t.Fatalf("AlmaEffortLevels(astra) = %v", got)
	}
	if v := ResolveEffortValue("persistent", astra); v != "persistent" {
		t.Fatalf("ResolveEffortValue(persistent, astra) = %q, want persistent", v)
	}
	if v := ResolveEffortValue("persistent", []string{"default", "low", "medium", "high", "xhigh", "max"}); v != "max" {
		t.Fatalf("ResolveEffortValue(persistent, claude) = %q, want max", v)
	}
}
