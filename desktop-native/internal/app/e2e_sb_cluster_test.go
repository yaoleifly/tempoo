//go:build e2e

package app

import (
	"math"
	"os"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"
)

// TestE2ESbClusterRight: over an open sidebar the top cluster's new-chat
// button ends where the rows under it end (the Alma/Herdr switch), not short
// of them — the user: "新版的侧边栏的顶部按钮并没有靠右对齐啊，靠右边的
// 间距都跟下面的靠右的间距不一致", then "按钮仍然没有靠右边对齐".
func TestE2ESbClusterRight(t *testing.T) {
	base := os.Getenv("ALMA_E2E_URL")
	if base == "" {
		t.Skip("ALMA_E2E_URL not set")
	}
	llm := fakeLLM(t)
	x := &sbE2E{t: t, base: base, ids: map[string]string{}}
	x.req("POST", "/api/providers", map[string]any{"id": "fake", "name": "Fake", "type": "custom", "apiKey": "x", "baseURL": llm, "enabled": true, "models": []string{"fake-1"}, "apiFormat": "openai-chat"})
	x.req("PUT", "/api/settings", map[string]any{"chat": map[string]any{"defaultModel": "fake:fake-1", "autoGenerateTitle": false}, "onboarding": map[string]any{"dismissed": true, "permissionsDismissed": true}})
	_ = os.MkdirAll("/tmp/sbcluster/alma", 0o755)
	ws := x.req("POST", "/api/workspaces", map[string]any{"path": "/tmp/sbcluster/alma", "name": "alma"})["id"]
	for _, title := range []string{"Casual greeting", "Exchange rates", "Find the keychain"} {
		x.req("POST", "/api/threads", map[string]any{"title": title, "model": "fake:fake-1", "workspaceId": ws})
	}
	x.req("PUT", "/api/settings", map[string]any{"ui": map[string]any{"sidebarMode": "project"}})

	x.p = &pump{ch: make(chan func(), 4096)}
	x.a = New()
	x.a.post = x.p.post
	x.tt = ui.NewTester(x.a.View, 1280, 820)
	x.tt.SetScale(2)
	x.a.Connect(base)
	defer x.a.Close()
	x.p.until(t, "connect + threads", 20*time.Second, x.tt, func() bool {
		return x.a.connected && x.a.threadsReady && x.a.settingsTree != nil
	})
	x.a.navigate("")
	x.wait(1500 * time.Millisecond)
	x.tt.Move(640, 400)
	x.wait(300 * time.Millisecond)
	shot(t, x.tt, "sb-cluster-right")

	pen, ok := x.tt.Find("New Chat")
	if !ok {
		t.Fatalf("no new-chat button; texts: %v", x.tt.Texts())
	}
	// The rows' edge: the Alma/Herdr switch under the cluster.
	sw, ok := x.tt.Find("Sidebar")
	if !ok {
		t.Fatal("no Alma/Herdr switch")
	}
	if d := pen.X + pen.W - (sw.X + sw.W); math.Abs(float64(d)) > 0.5 {
		t.Fatalf("new chat ends at %.1f, the switch at %.1f", pen.X+pen.W, sw.X+sw.W)
	}
	// The list's left edge: Add Project's folder-plus, where the PROJECTS
	// header's text began (its 18 slot and 8 gap before the words).
	l, r := sbTextInsets(x.tt, x.a.sb.width, "Add project", "1m")
	l -= 18 + 8
	sbCheckInsets(t, "Alma", l, r)
}
