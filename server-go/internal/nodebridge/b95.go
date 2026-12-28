package nodebridge

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
)

// Feishu posts one op to Node's /__alma_go/feishu (B95,
// electron/go-b95-bridge.ts): where findLarkCli looks, the bots' lark-cli
// profiles, their bookkeeping for the sends Go made, a bot restart or stop.
func (c *Client) Feishu(ctx context.Context, body []byte) ([]byte, error) {
	return c.b95(ctx, "feishu", body)
}

// Weixin posts one op to Node's /__alma_go/weixin (B95): the WeChat bot's
// login flags, adopting the credentials Go saved, and logout.
func (c *Client) Weixin(ctx context.Context, body []byte) ([]byte, error) {
	return c.b95(ctx, "weixin", body)
}

// PluginChannel posts one text to Node's /__alma_go/pluginchannel-rt: the
// plugin that carries the chat sends it (#382).
func (c *Client) PluginChannel(ctx context.Context, body []byte) ([]byte, error) {
	return c.b95(ctx, "pluginchannel-rt", body)
}

func (c *Client) b95(ctx context.Context, path string, body []byte) ([]byte, error) {
	addr := c.addrFor(ctx)
	if addr == "" {
		return nil, fmt.Errorf("nodebridge: Node server is not running")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+addr+"/__alma_go/"+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(SecretHeader, c.Secret)
	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("nodebridge: %s: HTTP %d %.200s", path, resp.StatusCode, data)
	}
	return data, nil
}
