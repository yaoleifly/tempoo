package app

// electron/remoteLaunch.ts: what Alma opens when it starts or its icon is
// clicked with no window open. Settings → Remote Access keeps
// `remoteLaunch` in the settings row:
//   - openOnLaunch: "lastRemote" (default) reopens the remembered host the
//     user was last working in; "local" always opens this computer's Alma;
//     "ask" asks.
//   - clientOnly: this computer never runs its own Alma backend and goes
//     straight to a remembered host (also --client-only, for one launch).
//   - lastHostId / lastWindow: server-owned runtime state.

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strings"
	"time"

	"github.com/yetone/alma/desktop-native/internal/i18n"
)

const (
	gd1OpenLastRemote = "lastRemote"
	gd1OpenLocal      = "local"
	gd1OpenAsk        = "ask"

	// gd1ClientOnlyFlag is CLIENT_ONLY_FLAG.
	gd1ClientOnlyFlag = "--client-only"
)

// gd1RemoteLaunch is RemoteLaunchSettings.
type gd1RemoteLaunch struct {
	OpenOnLaunch string
	ClientOnly   bool
	LastHostID   string // "" is null
	LastWindow   string // "local" | "remote"
}

// gd1DefaultRemoteLaunch is DEFAULT_REMOTE_LAUNCH.
var gd1DefaultRemoteLaunch = gd1RemoteLaunch{OpenOnLaunch: gd1OpenLastRemote, LastWindow: "local"}

// gd1ServerOwnedKeys is SERVER_OWNED_REMOTE_LAUNCH_KEYS.
var gd1ServerOwnedKeys = []string{"lastHostId", "lastWindow"}

// gd1NormalizeRemoteLaunch is normalizeRemoteLaunch.
func gd1NormalizeRemoteLaunch(raw any) gd1RemoteLaunch {
	src, _ := raw.(map[string]any)
	out := gd1DefaultRemoteLaunch
	if v, _ := src["openOnLaunch"].(string); v == gd1OpenLocal || v == gd1OpenAsk || v == gd1OpenLastRemote {
		out.OpenOnLaunch = v
	}
	out.ClientOnly = src["clientOnly"] == true
	if v, _ := src["lastHostId"].(string); v != "" {
		out.LastHostID = v
	}
	if src["lastWindow"] == "remote" {
		out.LastWindow = "remote"
	}
	return out
}

// gd1RemoteLaunchFromJSON is remoteLaunchFromSettingsJson.
func gd1RemoteLaunchFromJSON(js string) gd1RemoteLaunch {
	if js == "" {
		return gd1DefaultRemoteLaunch
	}
	var data any
	if err := json.Unmarshal([]byte(js), &data); err != nil {
		return gd1DefaultRemoteLaunch
	}
	m, _ := data.(map[string]any)
	return gd1NormalizeRemoteLaunch(m["remoteLaunch"])
}

// gd1PatchRemoteLaunchJSON is patchRemoteLaunchJson: patch merged into
// remoteLaunch, every other section kept as parsed. A nil value is null.
func gd1PatchRemoteLaunchJSON(js string, patch map[string]any) string {
	data := map[string]any{}
	if js != "" {
		var parsed any
		if err := json.Unmarshal([]byte(js), &parsed); err == nil {
			if m, ok := parsed.(map[string]any); ok {
				data = m
			}
		}
	}
	cur, _ := data["remoteLaunch"].(map[string]any)
	next := map[string]any{}
	for k, v := range cur {
		next[k] = v
	}
	for k, v := range patch {
		next[k] = v
	}
	data["remoteLaunch"] = next
	b, _ := json.Marshal(data)
	return string(b)
}

// gd1KeepServerOwned is keepServerOwnedRemoteLaunch (server.ts runs it on
// PUT /api/settings; mirrored for the tests and the e2e stub).
func gd1KeepServerOwned(incoming, stored map[string]any) {
	next, ok := incoming["remoteLaunch"].(map[string]any)
	if !ok {
		return
	}
	prev, _ := stored["remoteLaunch"].(map[string]any)
	for _, k := range gd1ServerOwnedKeys {
		if v, ok := prev[k]; ok {
			next[k] = v
		} else {
			delete(next, k)
		}
	}
}

// gd1ClientOnlyRequested is clientOnlyRequested.
func gd1ClientOnlyRequested(argv []string, s gd1RemoteLaunch) bool {
	return slices.Contains(argv, gd1ClientOnlyFlag) || s.ClientOnly
}

// gd1HostRef is SavedHostRef.
type gd1HostRef struct{ ID, Label string }

// gd1Target is LaunchTarget: kind "local", "remote" (hostID) or "ask"
// (hosts).
type gd1Target struct {
	Kind   string
	HostID string
	Hosts  []gd1HostRef
}

// gd1DecideLaunchTarget is decideLaunchTarget; hosts are the remembered
// ones, most recently opened first.
func gd1DecideLaunchTarget(s gd1RemoteLaunch, hosts []gd1HostRef, clientOnly bool) gd1Target {
	preferred := gd1ClientOnlyHost(s, hosts)
	if clientOnly {
		if preferred != "" {
			return gd1Target{Kind: "remote", HostID: preferred}
		}
		return gd1Target{Kind: "ask", Hosts: []gd1HostRef{}}
	}
	if len(hosts) == 0 {
		return gd1Target{Kind: "local"}
	}
	if s.OpenOnLaunch == gd1OpenAsk {
		return gd1Target{Kind: "ask", Hosts: slices.Clone(hosts)}
	}
	if s.OpenOnLaunch == gd1OpenLocal {
		return gd1Target{Kind: "local"}
	}
	if s.LastWindow == "remote" && s.LastHostID != "" && gd1HasHost(hosts, s.LastHostID) {
		return gd1Target{Kind: "remote", HostID: s.LastHostID}
	}
	return gd1Target{Kind: "local"}
}

// gd1ClientOnlyHost is clientOnlyHost: the last host used, else the most
// recent remembered one.
func gd1ClientOnlyHost(s gd1RemoteLaunch, hosts []gd1HostRef) string {
	if s.LastHostID != "" && gd1HasHost(hosts, s.LastHostID) {
		return s.LastHostID
	}
	if len(hosts) > 0 {
		return hosts[0].ID
	}
	return ""
}

func gd1HasHost(hosts []gd1HostRef, id string) bool {
	return slices.ContainsFunc(hosts, func(h gd1HostRef) bool { return h.ID == id })
}

// gd1WithTimeout is withTimeout: probe, failing with "Timed out after Ns"
// when it has not settled in d.
func gd1WithTimeout(ctx context.Context, d time.Duration, probe func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, d)
	defer cancel()
	ch := make(chan error, 1)
	go func() { ch <- probe(ctx) }()
	select {
	case err := <-ch:
		return err
	case <-ctx.Done():
		return fmt.Errorf("Timed out after %ds", int(math.Round(d.Seconds())))
	}
}

// gd1LanguageFromJSON is languageFromSettingsJson.
func gd1LanguageFromJSON(js string) string {
	if js == "" {
		return ""
	}
	var data struct {
		General struct {
			Language any `json:"language"`
		} `json:"general"`
	}
	if err := json.Unmarshal([]byte(js), &data); err != nil {
		return ""
	}
	s, _ := data.General.Language.(string)
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "auto", "system":
		return "" // follow the system locale, as the UI does
	}
	return s
}

// gd1Copy is RemoteLaunchCopy: the native dialog and menu text of the
// launch path, which runs before the UI's i18n.
type gd1Copy struct {
	askTitle, askMessage, thisComputer, cannotReachFmt, retry, otherHost,
	chooseHost, useClipboardLink, runLocally, quit, cancel, noHostMessage,
	noHostDetail, clientOnlyDetail, hostsMenu, chatUnavailable string
}

func (c gd1Copy) cannotReach(host string) string { return fmt.Sprintf(c.cannotReachFmt, host) }

// gd1LaunchCopy is remoteLaunchCopy.
func gd1LaunchCopy(locale string) gd1Copy {
	lang := strings.ToLower(locale)
	switch {
	case i18n.Traditional(lang):
		return gd1Copy{
			askTitle:         "開啟 Alma",
			askMessage:       "要開啟哪台電腦上的 Alma？",
			thisComputer:     "這台電腦",
			cannotReachFmt:   "無法連線到 %s",
			retry:            "重試",
			otherHost:        "換一台主機…",
			chooseHost:       "要連線到哪台主機？",
			useClipboardLink: "使用剪貼簿裡的配對連結",
			runLocally:       "以本機模式執行 Alma",
			quit:             "結束",
			cancel:           "取消",
			noHostMessage:    "還沒有記住任何主機",
			noHostDetail:     "這台電腦設定為只作為用戶端執行。複製主機的配對連結（設定 → 遠端存取）後選「使用剪貼簿裡的配對連結」，或以本機模式執行 Alma 再到設定裡新增。",
			clientOnlyDetail: "這台電腦只作為用戶端執行，沒有啟動本機的 Alma。",
			hostsMenu:        "主機",
			chatUnavailable:  "無法開啟這台主機的對話，請稍後重試。",
		}
	case strings.HasPrefix(lang, "zh"):
		return gd1Copy{
			askTitle:         "打开 Alma",
			askMessage:       "打开哪台电脑上的 Alma？",
			thisComputer:     "这台电脑",
			cannotReachFmt:   "连不上 %s",
			retry:            "重试",
			otherHost:        "换一台主机…",
			chooseHost:       "连接哪台主机？",
			useClipboardLink: "使用剪贴板里的配对链接",
			runLocally:       "以本地模式运行 Alma",
			quit:             "退出",
			cancel:           "取消",
			noHostMessage:    "还没有记住任何主机",
			noHostDetail:     "这台电脑设置为只作为客户端运行。复制主机的配对链接（设置 → 远程访问）后选「使用剪贴板里的配对链接」，或以本地模式运行 Alma 再去设置里添加。",
			clientOnlyDetail: "这台电脑只作为客户端运行，没有启动本地的 Alma。",
			hostsMenu:        "主机",
			chatUnavailable:  "这台主机的对话没能打开，请稍后重试。",
		}
	case strings.HasPrefix(lang, "ja"):
		return gd1Copy{
			askTitle:         "Alma を開く",
			askMessage:       "どのコンピューターの Alma を開きますか？",
			thisComputer:     "このコンピューター",
			cannotReachFmt:   "%s に接続できません",
			retry:            "再試行",
			otherHost:        "別のホスト…",
			chooseHost:       "接続するホストは？",
			useClipboardLink: "クリップボードのペアリングリンクを使う",
			runLocally:       "ローカルモードで Alma を実行",
			quit:             "終了",
			cancel:           "キャンセル",
			noHostMessage:    "記憶されたホストがありません",
			noHostDetail:     "このコンピューターはクライアント専用に設定されています。ホストのペアリングリンク（設定 → リモートアクセス）をコピーして「クリップボードのペアリングリンクを使う」を選ぶか、ローカルモードで起動して設定から追加してください。",
			clientOnlyDetail: "このコンピューターはクライアント専用で、ローカルの Alma は起動していません。",
			hostsMenu:        "ホスト",
			chatUnavailable:  "このホストの会話を開けませんでした。しばらくしてからもう一度お試しください。",
		}
	case strings.HasPrefix(lang, "ko"):
		return gd1Copy{
			askTitle:         "Alma 열기",
			askMessage:       "어느 컴퓨터의 Alma를 열까요?",
			thisComputer:     "이 컴퓨터",
			cannotReachFmt:   "%s에 연결할 수 없어요",
			retry:            "다시 시도",
			otherHost:        "다른 호스트…",
			chooseHost:       "어느 호스트에 연결할까요?",
			useClipboardLink: "클립보드의 페어링 링크 사용",
			runLocally:       "로컬에서 Alma 실행",
			quit:             "종료",
			cancel:           "취소",
			noHostMessage:    "아직 기억한 호스트가 없어요",
			noHostDetail:     "이 컴퓨터는 클라이언트로만 실행하도록 설정되어 있어요. 호스트의 페어링 링크(설정 → 원격 접속)를 복사한 다음 \"클립보드의 페어링 링크 사용\"을 선택하거나, 로컬에서 Alma를 실행해 설정에서 호스트를 추가하세요.",
			clientOnlyDetail: "이 컴퓨터는 클라이언트로만 실행돼요. 이 컴퓨터의 Alma는 실행 중이 아니에요.",
			hostsMenu:        "호스트",
			chatUnavailable:  "이 호스트의 채팅을 열지 못했어요. 잠시 후 다시 시도해 주세요.",
		}
	}
	return gd1Copy{
		askTitle:         "Open Alma",
		askMessage:       "Which computer’s Alma do you want to open?",
		thisComputer:     "This computer",
		cannotReachFmt:   "Can’t reach %s",
		retry:            "Retry",
		otherHost:        "Another host…",
		chooseHost:       "Connect to which host?",
		useClipboardLink: "Use the pairing link on the clipboard",
		runLocally:       "Run Alma locally",
		quit:             "Quit",
		cancel:           "Cancel",
		noHostMessage:    "No remembered host yet",
		noHostDetail:     "This computer is set to run only as a client. Copy your host’s pairing link (Settings → Remote Access) and choose “Use the pairing link on the clipboard”, or run Alma locally and add the host in Settings.",
		clientOnlyDetail: "This computer runs only as a client; its own Alma is not running.",
		hostsMenu:        "Hosts",
		chatUnavailable:  "The host's chat couldn't open. Try again in a moment.",
	}
}
