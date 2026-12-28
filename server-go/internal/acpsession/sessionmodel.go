package acpsession

import (
	"context"
	"errors"
	"log"
	"sync"
)

// acp-session-model.ts: apply the model picked in Alma to a live ACP
// session — the advertised "model" config option (session/set_config_option)
// first, the legacy session/set_model only for agents that still advertise a
// models block — and re-apply the pinned model whenever a new session opens.

// SelectValue is one option (or option group) of a select config option.
type SelectValue struct {
	Value   any           `json:"value,omitempty"`
	Options []SelectValue `json:"options,omitempty"`
}

// ConfigOption is a session config option as session/new reports it.
type ConfigOption struct {
	ID           any           `json:"id,omitempty"`
	Name         any           `json:"name,omitempty"`
	Category     any           `json:"category,omitempty"`
	Type         any           `json:"type,omitempty"`
	CurrentValue any           `json:"currentValue,omitempty"`
	Options      []SelectValue `json:"options,omitempty"`
}

// LegacyModels is session/new's unstable models block.
type LegacyModels struct {
	CurrentModelID  string `json:"currentModelId,omitempty"`
	AvailableModels []struct {
		ModelID string `json:"modelId,omitempty"`
	} `json:"availableModels,omitempty"`
}

// SessionResponse is the parts of session/new's answer used here.
type SessionResponse struct {
	SessionID     string         `json:"sessionId,omitempty"`
	Models        *LegacyModels  `json:"models,omitempty"`
	ConfigOptions []ConfigOption `json:"configOptions,omitempty"`
}

// ModelTarget is the live session a model is applied to (ACPLanguageModel).
type ModelTarget interface {
	SessionID() string
	SessionResponse() *SessionResponse
	CurrentModelID() string
	SetCurrentModelID(string)
	// SetSessionConfigOption sends session/set_config_option; the answer's
	// configOptions, nil when it carried none. ErrNoConnection when there is
	// no live connection.
	SetSessionConfigOption(ctx context.Context, sessionID, configID, value string) ([]ConfigOption, error)
	// SetModel sends session/set_model.
	SetModel(ctx context.Context, modelID string) error
}

// ErrNoConnection is applyAcpSessionModel's "no live session connection".
var ErrNoConnection = errors.New("ACP session/set_config_option unavailable: no live session connection")

// ApplyMethod is AcpModelApplyMethod.
type ApplyMethod string

const (
	AppliedConfigOption ApplyMethod = "config_option"
	AppliedSetModel     ApplyMethod = "set_model"
	ApplySkipped        ApplyMethod = "skipped"
)

func isSelect(o *ConfigOption) bool {
	_, isStr := o.ID.(string)
	return isStr && (o.Type == nil || o.Type == "select")
}

// FindModelConfigOption is findModelConfigOption: category "model" first,
// then id "model".
func FindModelConfigOption(r *SessionResponse) *ConfigOption {
	if r == nil {
		return nil
	}
	for i := range r.ConfigOptions {
		if o := &r.ConfigOptions[i]; isSelect(o) && o.Category == "model" {
			return o
		}
	}
	for i := range r.ConfigOptions {
		if o := &r.ConfigOptions[i]; isSelect(o) && o.ID == "model" {
			return o
		}
	}
	return nil
}

// OptionValues returns the flat list of string option values from a select
// config option (flattening option groups).
func OptionValues(o *ConfigOption) []string {
	if o == nil {
		return nil
	}
	return optionValues(o)
}

func optionValues(o *ConfigOption) []string {
	var out []string
	for _, v := range o.Options {
		items := []SelectValue{v}
		if v.Options != nil {
			items = v.Options
		}
		for _, it := range items {
			if s, ok := it.Value.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

// UsesModelConfigOption is usesModelConfigOption.
func UsesModelConfigOption(m ModelTarget) bool {
	return FindModelConfigOption(m.SessionResponse()) != nil
}

// CurrentModel is getAcpCurrentModel.
func CurrentModel(m ModelTarget) string {
	r := m.SessionResponse()
	if o := FindModelConfigOption(r); o != nil {
		if s, ok := o.CurrentValue.(string); ok {
			return s
		}
	}
	if r != nil && r.Models != nil && r.Models.CurrentModelID != "" {
		return r.Models.CurrentModelID
	}
	return m.CurrentModelID()
}

func contains(xs []string, s string) bool {
	for _, x := range xs {
		if x == s {
			return true
		}
	}
	return false
}

// ApplySessionModel is applyAcpSessionModel. "default" is only sent when the
// agent lists a "default" option of its own.
func ApplySessionModel(ctx context.Context, m ModelTarget, modelID string) (ApplyMethod, error) {
	r := m.SessionResponse()
	if o := FindModelConfigOption(r); o != nil {
		if modelID == "default" && !contains(optionValues(o), "default") {
			return ApplySkipped, nil
		}
		sid := m.SessionID()
		if sid == "" {
			return "", ErrNoConnection
		}
		opts, err := m.SetSessionConfigOption(ctx, sid, o.ID.(string), modelID)
		if err != nil {
			return "", err
		}
		if opts != nil {
			r.ConfigOptions = opts
		} else {
			o.CurrentValue = modelID
		}
		if cur := CurrentModel(m); cur != "" {
			m.SetCurrentModelID(cur)
		} else {
			m.SetCurrentModelID(modelID)
		}
		return AppliedConfigOption, nil
	}
	if modelID == "default" {
		listed := false
		if r != nil && r.Models != nil {
			for _, am := range r.Models.AvailableModels {
				listed = listed || am.ModelID == "default"
			}
		}
		if !listed {
			return ApplySkipped, nil
		}
	}
	if err := m.SetModel(ctx, modelID); err != nil {
		return "", err
	}
	return AppliedSetModel, nil
}

// ---- thinking depth (acp-session-model.ts: syncAcpSessionEffort) ----
//
// Agents that take a thinking depth advertise a select whose category is
// "thought_level": Claude Code's "effort" (default + the model's levels) and
// codex-acp's "reasoning_effort" (none/minimal/low/medium/high/xhigh). The
// option belongs to the current model, so it is applied after the model.

// AlmaEffortOrder is ACP_ALMA_EFFORT_ORDER: Alma's levels besides Off.
var AlmaEffortOrder = []string{"low", "medium", "high", "xhigh", "max", "ultra", "persistent"}

var thoughtLevelIDs = []string{"reasoning_effort", "effort", "thought_level"}

// FindThoughtLevelConfigOption is findThoughtLevelConfigOption: category
// "thought_level" first, then a known id.
func FindThoughtLevelConfigOption(r *SessionResponse) *ConfigOption {
	if r == nil {
		return nil
	}
	for i := range r.ConfigOptions {
		if o := &r.ConfigOptions[i]; isSelect(o) && o.Category == "thought_level" {
			return o
		}
	}
	for i := range r.ConfigOptions {
		if o := &r.ConfigOptions[i]; isSelect(o) && contains(thoughtLevelIDs, o.ID.(string)) {
			return o
		}
	}
	return nil
}

// EffortValues is getAcpEffortValues: the thinking-depth option's values,
// nil when the agent advertises none.
func EffortValues(r *SessionResponse) []string {
	if o := FindThoughtLevelConfigOption(r); o != nil {
		return optionValues(o)
	}
	return nil
}

// AlmaEffortLevels is acpAlmaEffortLevels: the values that are Alma levels,
// in Alma's order.
func AlmaEffortLevels(values []string) []string {
	var out []string
	for _, l := range AlmaEffortOrder {
		if contains(values, l) {
			out = append(out, l)
		}
	}
	return out
}

func effortRank(e string) int {
	for i, l := range AlmaEffortOrder {
		if l == e {
			return i
		}
	}
	return -1
}

// ResolveEffortValue is resolveAcpEffortValue: the agent value for Alma's
// effort, "" when nothing should be sent. Off is "none", else "default".
func ResolveEffortValue(effort string, values []string) string {
	if effort == "off" {
		switch {
		case contains(values, "none"):
			return "none"
		case contains(values, "default"):
			return "default"
		}
		return ""
	}
	if contains(values, effort) {
		return effort
	}
	levels := AlmaEffortLevels(values)
	r := effortRank(effort)
	if len(levels) == 0 || r < 0 {
		return ""
	}
	for _, l := range levels {
		if effortRank(l) > r {
			return l
		}
	}
	return levels[len(levels)-1]
}

// EffortResult is AcpEffortApplyResult.
type EffortResult string

const (
	EffortApplied     EffortResult = "config_option"
	EffortUnchanged   EffortResult = "unchanged"
	EffortUnsupported EffortResult = "unsupported"
)

// ApplySessionEffort is applyAcpSessionEffort: send Alma's effort through the
// agent's thought-level option, unless it has none, the level has no
// counterpart, or the session already runs that value.
func ApplySessionEffort(ctx context.Context, m ModelTarget, effort string) (EffortResult, error) {
	r := m.SessionResponse()
	o := FindThoughtLevelConfigOption(r)
	if o == nil {
		return EffortUnsupported, nil
	}
	value := ResolveEffortValue(effort, optionValues(o))
	if value == "" {
		return EffortUnsupported, nil
	}
	if o.CurrentValue == value {
		return EffortUnchanged, nil
	}
	sid := m.SessionID()
	if sid == "" {
		return "", ErrNoConnection
	}
	opts, err := m.SetSessionConfigOption(ctx, sid, o.ID.(string), value)
	if err != nil {
		return "", err
	}
	if opts != nil {
		r.ConfigOptions = opts
	} else {
		o.CurrentValue = value
	}
	return EffortApplied, nil
}

// ---- Fast (acp-session-model.ts: syncAcpSessionFast) ----
//
// codex-acp (@agentclientprotocol/codex-acp, FastModeConfig.ts) advertises
// Codex's fast service tier as a select with id "fast-mode" and category
// "speed", only while the current model has a fast speed tier; each prompt
// then runs with serviceTier "fast". Its values are "off"/"on" up to 2.15,
// and "off"/"fast", with "ultrafast" for some models, since 2.16. Like the
// effort, it belongs to the model and is applied after it.

const (
	fastOff       = "off"
	fastUltrafast = "ultrafast"
)

// fastOnValue is what turns o on: "fast" (codex-acp 2.16 and newer) or "on",
// "" for an option that is no Fast switch.
func fastOnValue(o *ConfigOption) string {
	vs := optionValues(o)
	if !contains(vs, fastOff) {
		return ""
	}
	for _, v := range []string{"fast", "on"} {
		if contains(vs, v) {
			return v
		}
	}
	return ""
}

// FindFastConfigOption is findFastConfigOption: a select with category
// "speed" or id "fast-mode" that offers off and fast (or on).
func FindFastConfigOption(r *SessionResponse) *ConfigOption {
	if r == nil {
		return nil
	}
	for i := range r.ConfigOptions {
		o := &r.ConfigOptions[i]
		if !isSelect(o) || (o.Category != "speed" && o.ID != "fast-mode") {
			continue
		}
		if fastOnValue(o) != "" {
			return o
		}
	}
	return nil
}

// SupportsFast is acpSupportsFast: the agent offers Fast for the session's
// current model.
func SupportsFast(r *SessionResponse) bool { return FindFastConfigOption(r) != nil }

// SupportsUltrafast is acpSupportsUltrafast: the agent's Fast option has the
// faster step above it for the session's current model.
func SupportsUltrafast(r *SessionResponse) bool {
	o := FindFastConfigOption(r)
	return o != nil && contains(optionValues(o), fastUltrafast)
}

// ApplySessionFast is applyAcpSessionFast: turn the agent's fast option on
// or off, unless it has none or the session already runs that value. ultra
// asks for Ultrafast; a model without it runs Fast.
func ApplySessionFast(ctx context.Context, m ModelTarget, fast, ultra bool) (EffortResult, error) {
	r := m.SessionResponse()
	o := FindFastConfigOption(r)
	if o == nil {
		return EffortUnsupported, nil
	}
	value := fastOff
	if fast {
		value = fastOnValue(o)
		if ultra && contains(optionValues(o), fastUltrafast) {
			value = fastUltrafast
		}
	}
	if o.CurrentValue == value {
		return EffortUnchanged, nil
	}
	sid := m.SessionID()
	if sid == "" {
		return "", ErrNoConnection
	}
	opts, err := m.SetSessionConfigOption(ctx, sid, o.ID.(string), value)
	if err != nil {
		return "", err
	}
	if opts != nil {
		r.ConfigOptions = opts
	} else {
		o.CurrentValue = value
	}
	return EffortApplied, nil
}

// ModelPin is syncAcpSessionModel's pin: the model (and thinking depth and
// Fast) a language model keeps across the sessions its provider opens.
type ModelPin struct {
	mu        sync.Mutex
	modelID   string
	effort    string
	fast      *bool
	ultra     bool
	appliedID string
}

// Sync is syncAcpSessionModel: pin modelID and apply it now. The session is
// marked applied even when the agent rejects it — retrying on every prompt
// cannot succeed.
func (p *ModelPin) Sync(ctx context.Context, m ModelTarget, modelID string) (ApplyMethod, error) {
	p.mu.Lock()
	p.modelID = modelID
	p.mu.Unlock()
	method, err := ApplySessionModel(ctx, m, modelID)
	p.mu.Lock()
	p.appliedID = m.SessionID()
	p.mu.Unlock()
	return method, err
}

// SyncEffort is syncAcpSessionEffort: pin Alma's effort ("" leaves the
// agent's own) and apply it now. Call after Sync: the option depends on the
// model.
func (p *ModelPin) SyncEffort(ctx context.Context, m ModelTarget, effort string) (EffortResult, error) {
	p.mu.Lock()
	p.effort = effort
	p.mu.Unlock()
	if effort == "" || m.SessionID() == "" {
		return EffortUnsupported, nil
	}
	return ApplySessionEffort(ctx, m, effort)
}

// SyncFast is syncAcpSessionFast: pin the chat's Fast choice (nil leaves
// the agent's own; ultra: Ultrafast where the model has it) and apply it
// now. Call after SyncEffort.
func (p *ModelPin) SyncFast(ctx context.Context, m ModelTarget, fast *bool, ultra bool) (EffortResult, error) {
	p.mu.Lock()
	p.fast, p.ultra = fast, ultra
	p.mu.Unlock()
	if fast == nil || m.SessionID() == "" {
		return EffortUnsupported, nil
	}
	return ApplySessionFast(ctx, m, *fast, ultra)
}

// AfterStartSession is the startSession hook: a session opened since the
// last apply gets the pinned model, then the pinned effort and Fast, before
// its first prompt.
func (p *ModelPin) AfterStartSession(ctx context.Context, m ModelTarget) {
	p.mu.Lock()
	pinned, effort, fast, ultra, applied := p.modelID, p.effort, p.fast, p.ultra, p.appliedID
	p.mu.Unlock()
	sid := m.SessionID()
	if (pinned == "" && effort == "" && fast == nil) || sid == "" || sid == applied {
		return
	}
	if pinned != "" && (UsesModelConfigOption(m) || m.CurrentModelID() != pinned) {
		if _, err := ApplySessionModel(ctx, m, pinned); err != nil {
			log.Printf("[ACP] Could not re-apply model %q to new session %s: %v", pinned, sid, err)
			return
		}
	}
	if effort != "" {
		if _, err := ApplySessionEffort(ctx, m, effort); err != nil {
			log.Printf("[ACP] Could not re-apply effort %q to new session %s: %v", effort, sid, err)
		}
	}
	if fast != nil {
		if _, err := ApplySessionFast(ctx, m, *fast, ultra); err != nil {
			log.Printf("[ACP] Could not re-apply Fast %v to new session %s: %v", *fast, sid, err)
		}
	}
	p.mu.Lock()
	p.appliedID = sid
	p.mu.Unlock()
}
