package api

import (
	"context"
	"errors"
	"fmt"
)

// MobileRelayDevice is one phone that registered itself by name.
type MobileRelayDevice struct {
	ID         string  `json:"id"`        // n1: one row per phone (a1b65834)
	Revocable  bool    `json:"revocable"` // n1
	Name       *string `json:"name"`
	AppVersion *string `json:"appVersion"`
	Platform   string  `json:"platform"`
	LastSeenAt *int64  `json:"lastSeenAt"`
}

// MobileRelayPhones is the status's paired phones.
type MobileRelayPhones struct {
	ConnectedNow bool                `json:"connectedNow"`
	LastSeenAt   *int64              `json:"lastSeenAt"`
	Devices      []MobileRelayDevice `json:"devices"`
}

// MobileRelayStatus is GET /api/mobile-relay/status.
type MobileRelayStatus struct {
	Enabled       bool               `json:"enabled"`
	ServerURL     string             `json:"serverUrl"`
	E2EEncryption *bool              `json:"e2eEncryption"`
	ConnectURL    *string            `json:"connectUrl"`
	PairingLink   *string            `json:"pairingLink"`
	HasToken      bool               `json:"hasToken"`
	AccountEmail  *string            `json:"accountEmail"`
	State         string             `json:"state"`
	LastError     *string            `json:"lastError"`
	ConnectedAt   *int64             `json:"connectedAt"`
	Phones        *MobileRelayPhones `json:"phones"`

	LanFirewall    *N1MobileRelayLanFirewall `json:"lanFirewall"`    // n1: e5602717
	AutoDeviceName string                    `json:"autoDeviceName"` // n1: 62685f9c

	SignIn *MobileRelaySignIn `json:"signIn"` // nil from an older server
}

// MobileRelayStatus fetches the relay's public status.
func (c *Client) MobileRelayStatus(ctx context.Context) (*MobileRelayStatus, error) {
	var out MobileRelayStatus
	if err := c.do(ctx, "GET", "/api/mobile-relay/status", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MobileRelayPost POSTs body (nil for none) to one of the mobile-relay
// actions (enable, disable, token, e2e, reconnect, regenerate). A failed
// request's error is the body's error, else "Request failed (status)".
func (c *Client) MobileRelayPost(ctx context.Context, action string, body any) error {
	err := c.do(ctx, "POST", "/api/mobile-relay/"+action, body, nil)
	var e *Error
	if errors.As(err, &e) {
		// do() already took the body's error field (or the raw body).
		msg := e.Message
		if msg == "" || msg[0] == '{' || msg[0] == '<' {
			msg = fmt.Sprintf("Request failed (%d)", e.Status)
		}
		return errors.New(msg)
	}
	return err
}

// MobileRelayConnectAccount is POST /api/mobile-relay/connect-account:
// the community sign-in URL to open in the system browser.
func (c *Client) MobileRelayConnectAccount(ctx context.Context) (string, error) {
	var out struct {
		URL string `json:"url"`
	}
	if err := c.do(ctx, "POST", "/api/mobile-relay/connect-account", nil, &out); err != nil || out.URL == "" {
		return "", errors.New("Failed to start sign-in")
	}
	return out.URL, nil
}

// MobileRelayProbe is POST /api/mobile-relay/probe: each hop of the remote
// access link timed on its own (server-go/internal/mobilerelay/probe.go).
type MobileRelayProbe struct {
	Relay *struct {
		Host        string   `json:"host"`
		OK          bool     `json:"ok"`
		Error       string   `json:"error"`
		DNSMs       *float64 `json:"dnsMs"`
		ConnectMs   *float64 `json:"connectMs"`
		TLSMs       *float64 `json:"tlsMs"`
		FirstByteMs *float64 `json:"firstByteMs"`
		TotalMs     *float64 `json:"totalMs"`
		Version     string   `json:"version"`
		Edition     string   `json:"edition"`
	} `json:"relay"`
	Tunnel *struct {
		State string   `json:"state"`
		RTTMs *float64 `json:"rttMs"`
		Error string   `json:"error"`
	} `json:"tunnel"`
	// Push and Turn: what the relay can do. OK false without an Error means
	// its owner hasn't set it up.
	Push  *MobileRelayAbility `json:"push"`
	Turn  *MobileRelayAbility `json:"turn"`
	Phone *struct {
		ActiveTunnels  *float64 `json:"activeTunnels"`
		ConnectedNow   *bool    `json:"connectedNow"`
		LastActivityAt *float64 `json:"lastActivityAt"`
	} `json:"phone"`
	CheckedAt float64 `json:"checkedAt"`
}

// MobileRelayAbility is one thing the relay can or can't do.
type MobileRelayAbility struct {
	OK    bool   `json:"ok"`
	Error string `json:"error"`
}

// MobileRelayProbe runs the probe (it takes up to ~10s).
func (c *Client) MobileRelayProbe(ctx context.Context) (*MobileRelayProbe, error) {
	var out MobileRelayProbe
	if err := c.do(ctx, "POST", "/api/mobile-relay/probe", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}

// MobileRelaySignIn is GET /api/mobile-relay/sign-in, and the data of the
// "relay_sign_in" event: whether the relay still takes this computer's
// sign-in (server-go/internal/mobilerelay/renew.go).
type MobileRelaySignIn struct {
	// State is none, ok, renewing, expiring, expired or refused.
	State       string `json:"state"`
	ExpiresAt   int64  `json:"expiresAt"` // ms; 0 for a key that names no end
	Reason      string `json:"reason"`
	NeedsSignIn bool   `json:"needsSignIn"`
}

// MobileRelaySignIn asks how the relay sign-in stands. A server from
// before the route answers 404.
func (c *Client) MobileRelaySignIn(ctx context.Context) (*MobileRelaySignIn, error) {
	var out MobileRelaySignIn
	if err := c.do(ctx, "GET", "/api/mobile-relay/sign-in", nil, &out); err != nil {
		return nil, err
	}
	return &out, nil
}
