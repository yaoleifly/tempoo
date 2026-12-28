package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
)

// AgentAccount is a further login of Claude Code or Codex on the computer:
// a folder of its own, given to the agent when it starts.
type AgentAccount struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	Agent    string `json:"agent"`
	Dir      string `json:"dir"`
	SignedIn bool   `json:"signed_in"`
	Email    string `json:"email"`
}

// AgentAccounts is what the computer has: its accounts, and the folders
// there that hold a login it doesn't list yet.
type AgentAccounts struct {
	Accounts []AgentAccount `json:"accounts"`
	Found    []AgentAccount `json:"found"`
	// Off: the computer can't start an agent on one (no Herdr Core).
	Off bool `json:"off"`
}

// AccountError is why the computer refused one: Code is "account_folder" (a
// folder that can't be one), "account_taken" (another account's) or another.
type AccountError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *AccountError) Error() string { return e.Message }

// accountErr is err, with the reason a refusal gives.
func accountErr(err error) error {
	var e *Error
	if !errors.As(err, &e) || e.Status != http.StatusBadRequest {
		return err
	}
	var r struct {
		Error AccountError `json:"error"`
	}
	if json.Unmarshal([]byte(e.Message), &r) != nil || r.Error.Message == "" {
		return err
	}
	return &r.Error
}

const accountsPath = "/api/herdr/accounts"

// AgentAccounts reads them. An older Alma answers with a 404 *Error.
func (c *Client) AgentAccounts(ctx context.Context) (AgentAccounts, error) {
	var r AgentAccounts
	err := c.do(ctx, http.MethodGet, accountsPath, nil, &r)
	return r, err
}

// AddAgentAccount adds one of agent; dir "" lets the computer choose.
func (c *Client) AddAgentAccount(ctx context.Context, agent, name, dir string) (AgentAccount, error) {
	body := map[string]any{"agent": agent, "name": name}
	if dir != "" {
		body["dir"] = dir
	}
	return c.agentAccount(ctx, http.MethodPost, accountsPath, body)
}

// RenameAgentAccount gives one another name.
func (c *Client) RenameAgentAccount(ctx context.Context, id, name string) (AgentAccount, error) {
	return c.agentAccount(ctx, http.MethodPut, accountsPath+"/"+url.PathEscape(id), map[string]any{"name": name})
}

// RemoveAgentAccount takes one off the list; its folder stays.
func (c *Client) RemoveAgentAccount(ctx context.Context, id string) error {
	return accountErr(c.do(ctx, http.MethodDelete, accountsPath+"/"+url.PathEscape(id), nil, nil))
}

func (c *Client) agentAccount(ctx context.Context, method, path string, body any) (AgentAccount, error) {
	var r struct {
		Account AgentAccount `json:"account"`
	}
	err := c.do(ctx, method, path, body, &r)
	return r.Account, accountErr(err)
}
