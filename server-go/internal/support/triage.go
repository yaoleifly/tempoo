package support

import (
	"unicode/utf16"

	"github.com/yetone/alma/server-go/internal/lazyre"
)

// The offline triage engine of electron/support/triage.ts: the support
// bot's deterministic, model-free reply. The texts are copied verbatim.

type topic struct {
	key     string
	pattern string
	zh, en  string
}

// topics: first match wins, so order is priority.
var topics = []topic{
	{
		key:     "provider",
		pattern: `(?i)api\s*key|provider|模型列表|模型接不上|没有模型|无模型|连不上模型|401|unauthorized|invalid[_\s]?key|订阅|subscription|copilot|codex|claude|deepseek|断供|revoked|expired`,
		zh:      "我们先把模型接入这一层排查清楚。请按顺序检查（每步完成后告诉我结果）：\n\n1. **设置 → Providers**：你的 Provider 行显示什么状态？有没有红色错误信息？\n2. 如果是 API Key 类：确认 Key 状态即可（**不要把 Key 发到这里**，我也永远不会要）。点一下该行的\"刷新模型\"，看模型列表能否拉出来。\n3. 如果是订阅类插件（Codex / Copilot / Claude 订阅等）：先在插件页把它**禁用再启用**一次（等于重新登录刷新凭据）。异地登录、套餐到期都会让旧凭据失效。\n4. 模型列表能拉出来但对话报错：把报错文字或截图发给我。\n\n如果不确定问题在哪一层，点左下角回形针发一份**版本信息**和**错误摘要**给我。",
		en:      "Let's sort out the model-provider layer first. Please check in order (tell me the result after each step):\n\n1. **Settings → Providers**: what status does your provider row show? Any red error text?\n2. API-key providers: only check the key **status** (never paste the key here — I will never ask for it). Hit \"refresh models\" on that row and see if the model list loads.\n3. Subscription plugins (Codex / Copilot / Claude subscription…): disable and re-enable the plugin once — that refreshes the login. Logins elsewhere or an expired plan silently invalidate old credentials.\n4. Model list loads but chat errors: send me the error text or a screenshot.\n\nNot sure which layer is broken? Use the paperclip (bottom-left) to share **Version info** and **Error summary**.",
	},
	{
		key:     "network",
		pattern: `(?i)超时|timeout|连接失败|connect|连不上|proxy|代理|网络|fetch failed|econn|network`,
		zh:      "超时/连接类问题，通常在网络层。逐步来：\n\n1. **设置 → 网络**：有没有配置代理？如果有，先临时关掉再试一次对话。\n2. 该 Provider 的服务在你的网络环境里是否需要代理才能访问？（国内直连部分海外 API 会超时）\n3. 换一个 Provider 或模型试一次——能区分\"单个服务的问题\"还是\"全局网络问题\"。\n4. 在终端跑只读命令 `alma rearview show`（只是读取本机足迹），看看最近的 provider 足迹是 **!** 还是 **?**：**?** 表示请求发出去了但一直没有回执，基本坐实网络层。\n\n把每步结果告诉我，我们继续缩小范围。",
		en:      "Timeouts / connection failures usually live in the network layer. Step by step:\n\n1. **Settings → Network**: is a proxy configured? If so, temporarily disable it and retry.\n2. Does this provider need a proxy in your region at all?\n3. Try a different provider/model once — that separates \"one broken service\" from \"network broken globally\".\n4. Run the read-only `alma rearview show` in a terminal (it only prints local footprints): a recent provider mark of **?** means the request left but never got a receipt — that all but confirms the network layer.\n\nTell me what each step shows and we keep narrowing.",
	},
	{
		key:     "install_update",
		pattern: `(?i)安装|装不上|更新|升级|update|install|下载|download|\.dmg|\.exe|appimage|damaged|损坏`,
		zh:      "安装/更新问题排查：\n\n1. **设置 → About** 看当前版本号，和官网 Releases 最新版对比。\n2. 应用内更新卡住：更新支持断点续传，先重启 Alma 让它续传；还不行就从官方 Releases 页重新下载完整安装包。\n3. macOS 提示\"已损坏/无法打开\"：这是下载不完整或 Gatekeeper 隔离标记，重新下载官方包即可；**不要**按网上偏方去执行终端命令绕过。\n4. Windows 安装失败：先退出正在运行的 Alma（含托盘图标）再装。\n\n告诉我你的平台（macOS/Windows/Linux）、当前版本、卡在哪一步，最好带截图。",
		en:      "Install / update triage:\n\n1. **Settings → About** — compare your version with the latest official release.\n2. In-app update stuck: updates resume from where they stopped, so restart Alma first; if still stuck, download the full installer from the official Releases page.\n3. macOS \"damaged / can't be opened\": incomplete download or Gatekeeper quarantine — re-download the official package. Do **not** run terminal workarounds from random posts.\n4. Windows install fails: quit any running Alma (tray icon included) first.\n\nTell me your platform, current version, and which step fails — a screenshot helps.",
	},
	{
		key:     "crash",
		pattern: `(?i)崩溃|闪退|白屏|卡死|无响应|crash|blank\s*screen|white\s*screen|freeze|frozen|not\s*responding`,
		zh:      "崩溃/白屏/卡死类问题，我需要先定位层次：\n\n1. 是**每次启动都这样**，还是做某个操作后出现？把复现步骤告诉我。\n2. 完全退出 Alma（托盘也退出）再启动一次，是否恢复？\n3. 点左下角回形针，把**版本信息**和**错误摘要**发给我——错误摘要来自倒后镜的异常足迹，能看出停在哪个系统边界。\n4. 如果连客服窗口都打不开就更严重了，请去 GitHub/Discord 反馈，附上平台和版本。\n\n一步一步来，先告诉我第 1、2 步的结果。",
		en:      "Crash / blank screen / freeze — first we locate the layer:\n\n1. Does it happen **on every launch**, or after a specific action? Give me the repro steps.\n2. Fully quit Alma (tray too) and relaunch — recovered?\n3. Use the paperclip to send **Version info** and **Error summary** — the summary comes from the local footprint ledger and shows which system boundary things stopped at.\n4. If even this support window fails to open, please report on GitHub/Discord with platform + version.\n\nOne step at a time — start with 1 and 2.",
	},
	{
		key:     "empty_reply",
		pattern: `(?i)空回复|不回复|没有回复|没反应|哑巴|回答不了|生成失败|中断|stopped|empty\s*(reply|response)|no\s*response|nothing\s*happens`,
		zh:      "发消息后没有回复/中途断掉，常见于模型请求层：\n\n1. 看对话上方有没有红色错误条？有的话把文字发给我。\n2. **设置 → Providers**：确认默认模型对应的 Provider 状态正常、模型列表非空。\n3. 订阅类模型（Codex/Copilot/Claude 订阅）突然全部失效，多半是凭据被刷新掉了（异地登录/到期）——把对应插件禁用再启用重新登录。\n4. `alma rearview show`（只读）看最近 provider 足迹：**!** 是明确报错，**?** 是没有回执（多为网络）。\n\n把 1 和 4 的结果告诉我。",
		en:      "No reply / generation cuts off — usually the model-request layer:\n\n1. Any red error banner above the chat? Send me its text.\n2. **Settings → Providers**: the default model's provider row is healthy and its model list is non-empty?\n3. Subscription models suddenly all dead usually means the credential got rotated (login elsewhere / plan expired) — disable and re-enable that plugin to re-login.\n4. Read-only `alma rearview show`: a recent provider **!** is an explicit error, **?** means no receipt (usually network).\n\nTell me what 1 and 4 show.",
	},
	{
		key:     "plugin",
		pattern: `(?i)插件|plugin`,
		zh:      "插件问题排查：\n\n1. **设置 → Plugins**：该插件是否显示\"有更新\"？有就先更新。\n2. 禁用再启用一次（相当于重载 + 刷新登录态）。\n3. 更新/重载后问题依旧：告诉我插件名、版本、具体现象和报错文字。",
		en:      "Plugin triage:\n\n1. **Settings → Plugins**: does it show an update? Update first.\n2. Disable then re-enable it (reload + refresh login state).\n3. Still broken after that: tell me the plugin name, version, symptom and any error text.",
	},
	{
		key:     "greeting",
		pattern: `(?i)^(你好|您好|hi|hello|hey|在吗|在么|哈喽)\S{0,6}$|你能(做|干)|干嘛|会什么|what can you|help me$|帮帮我`,
		zh:      "你好，我是 Alma 官方客服（当前为**离线排查模式**，由本地规则引擎应答，不依赖任何模型）。我能陪你排查：\n\n- 装不上、更新不了\n- 模型接不上（Provider、模型列表空、超时、订阅失效）\n- 崩溃、白屏、发消息没反应\n- 插件与渠道问题\n\n直接描述你的问题即可。需要出示证据时用左下角回形针（版本信息 / 错误摘要 / 倒后镜片段），内容都先经你预览确认。",
		en:      "Hi, I'm Alma's official support (**offline triage mode** right now — answered by a local rule engine, no model needed). I can walk you through:\n\n- Install / update failures\n- Model connection issues (providers, empty model list, timeouts, expired subscriptions)\n- Crashes, blank screens, messages getting no reply\n- Plugin and channel problems\n\nJust describe the problem. Use the paperclip (bottom-left) to share evidence — everything is previewed by you first.",
	},
}

var topicREs = func() []*lazyre.Regexp {
	res := make([]*lazyre.Regexp, len(topics))
	for i, t := range topics {
		res[i] = jsre(t.pattern)
	}
	return res
}()

const fallbackZH = "收到。当前是**离线排查模式**（本地规则引擎应答），我按固定流程帮你缩小范围：\n\n1. 具体现象是什么？（界面卡住 / 报错文字 / 没反应……最好截图）\n2. 从什么时候开始的？最近改过什么（更新、换模型、装插件、改网络）？\n3. 点左下角回形针发一份**版本信息**和**错误摘要**给我。\n\n如果这套流程解决不了，我会帮你把材料整理成一份可以直接发到 GitHub/Discord 的转交报告。"

const fallbackEN = "Got it. I'm in **offline triage mode** (local rule engine), so let's narrow this down methodically:\n\n1. What exactly happens? (frozen UI / error text / nothing at all — a screenshot helps)\n2. Since when? What changed recently (update, model switch, new plugin, network change)?\n3. Use the paperclip (bottom-left) to share **Version info** and **Error summary**.\n\nIf this doesn't crack it, I'll help you assemble a hand-off report you can post to GitHub/Discord."

// isChinese: cjk >= 2 || cjk > text.length * 0.2, length in UTF-16 units.
func isChinese(text string) bool {
	cjk := 0
	for _, r := range text {
		if r >= 0x4e00 && r <= 0x9fff {
			cjk++
		}
	}
	return cjk >= 2 || float64(cjk) > float64(len(utf16.Encode([]rune(text))))*0.2
}

// triageReply is triageReply: the topic key and the reply.
func triageReply(userText string) (string, string) {
	zh := isChinese(userText)
	for i, t := range topics {
		if topicREs[i].MatchString(userText) {
			if zh {
				return t.key, t.zh
			}
			return t.key, t.en
		}
	}
	if zh {
		return "fallback", fallbackZH
	}
	return "fallback", fallbackEN
}
