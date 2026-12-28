package api

import (
	"context"
	"errors"
	"net/http"
)

// AgentVersion is one coding agent on the computer: the version it has, the
// latest one, and the update or install under way (server: AgentLine).
type AgentVersion struct {
	Kind        string `json:"kind"`
	Name        string `json:"name"`
	Installed   bool   `json:"installed"`
	Installable bool   `json:"installable"`
	Version     string `json:"version"`
	Latest      string `json:"latest"`
	// Update: Latest is newer than Version.
	Update bool `json:"update"`
	// Phase is queued, installing, updating, failed or "".
	Phase    string   `json:"phase"`
	Progress *float64 `json:"progress"`
	Error    string   `json:"error"`
	Code     string   `json:"code"`
	Log      string   `json:"log"`
}

// Busy is whether something is being done to it.
func (v AgentVersion) Busy() bool {
	return v.Phase == "queued" || v.Phase == "installing" || v.Phase == "updating"
}

// ErrNoAgentVersions: the computer's Alma is older than the agents' updates.
var ErrNoAgentVersions = errors.New("this Alma doesn't know its agents' versions")

type agentVersions struct {
	Agents []AgentVersion `json:"agents"`
}

func (c *Client) agentVersions(ctx context.Context, method, path string, body any) ([]AgentVersion, error) {
	var r agentVersions
	if err := c.do(ctx, method, path, body, &r); err != nil {
		var e *Error
		if errors.As(err, &e) && (e.Status == http.StatusNotFound || e.Status == http.StatusMethodNotAllowed) {
			return nil, ErrNoAgentVersions
		}
		return nil, err
	}
	if r.Agents == nil {
		return nil, ErrNoAgentVersions
	}
	return r.Agents, nil
}

// AgentVersions is the coding agents of the computer.
func (c *Client) AgentVersions(ctx context.Context) ([]AgentVersion, error) {
	return c.agentVersions(ctx, http.MethodGet, "/api/herdr/agents/versions", nil)
}

// UpdateAgents updates kinds one after another, and installs the ones that
// aren't there. It answers at once: AgentVersions says how it goes.
func (c *Client) UpdateAgents(ctx context.Context, kinds []string) ([]AgentVersion, error) {
	return c.agentVersions(ctx, http.MethodPost, "/api/herdr/agents/update", map[string]any{"kinds": kinds})
}
