package acpsession

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"unicode"

	"github.com/yetone/alma/server-go/ai/acp"
	"github.com/yetone/alma/server-go/ai/jsjson"
)

// ModelTargetOf is the ModelTarget view of a live acp.Model (the
// ACPLanguageModel fields syncAcpSessionModel reads and writes). Its
// session response is decoded once per session and then updated in place,
// as Node mutates the provider's sessionResponse.
func ModelTargetOf(m *acp.Model) ModelTarget { return &modelTarget{m: m} }

type modelTarget struct {
	m *acp.Model

	mu   sync.Mutex
	sid  string
	resp *SessionResponse
}

func (t *modelTarget) SessionID() string { return t.m.SessionID() }

func (t *modelTarget) SessionResponse() *SessionResponse {
	sid := t.m.SessionID()
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.resp != nil && t.sid == sid {
		return t.resp
	}
	o := t.m.SessionResponse()
	if o == nil {
		t.sid, t.resp = sid, nil
		return nil
	}
	var r SessionResponse
	if b, err := jsjson.Marshal(o); err == nil {
		_ = json.Unmarshal(b, &r)
	}
	t.sid, t.resp = sid, &r
	return &r
}

func (t *modelTarget) CurrentModelID() string      { return t.m.CurrentModelID() }
func (t *modelTarget) SetCurrentModelID(id string) { t.m.SetCurrentModelID(id) }

func (t *modelTarget) SetSessionConfigOption(ctx context.Context, sessionID, configID, value string) ([]ConfigOption, error) {
	conn := t.m.Connection()
	if conn == nil {
		return nil, ErrNoConnection
	}
	resp, err := conn.SetSessionConfigOption(ctx, jsjson.Obj("sessionId", sessionID, "configId", configID, "value", value))
	if err != nil {
		return nil, err
	}
	raw, ok := resp.Get("configOptions")
	if !ok {
		return nil, nil
	}
	arr, isArr := raw.([]any)
	if !isArr {
		return nil, nil
	}
	b, err := jsjson.Marshal(arr)
	if err != nil {
		return nil, nil
	}
	var opts []ConfigOption
	if json.Unmarshal(b, &opts) != nil {
		return nil, nil
	}
	if opts == nil {
		opts = []ConfigOption{}
	}
	return opts, nil
}

func (t *modelTarget) SetModel(ctx context.Context, modelID string) error {
	return t.m.SetModel(ctx, modelID)
}

// SetConfigOption is setAcpSessionConfigOption: session/set_config_option
// on the live session, the answer's options kept on the session response.
func SetConfigOption(ctx context.Context, m ModelTarget, configID, value string) error {
	sid := m.SessionID()
	if sid == "" {
		return ErrNoConnection
	}
	opts, err := m.SetSessionConfigOption(ctx, sid, configID, value)
	if err != nil {
		return err
	}
	if r := m.SessionResponse(); r != nil && opts != nil {
		r.ConfigOptions = opts
	}
	return nil
}

// NormalizeModelID is getAIModel's display-name normalization: an id with a
// "(" or a leading capital becomes its first word, lowercased ("Default
// (recommended)" → "default"). Antigravity is exempt, the CLI's own `agy
// acp` and the agy-acp adapter alike: its ids are what it listed, and the
// first word of one is another model or none (Discord: 思维怪怪).
// So is pi-acp: its provider ids are case-sensitive.
func NormalizeModelID(command, modelID string) string {
	if IsAgyCommand(command) || IsDshCommand(command) || IsPiCommand(command) || strings.HasPrefix(modelID, "[") {
		return modelID
	}
	upper := modelID != "" && modelID[0] >= 'A' && modelID[0] <= 'Z'
	if !upper && !strings.Contains(modelID, "(") {
		return modelID
	}
	if i := strings.IndexFunc(modelID, func(r rune) bool { return r == '(' || unicode.IsSpace(r) || r == '\uFEFF' }); i >= 0 {
		modelID = modelID[:i]
	}
	return strings.ToLower(modelID)
}
