# Postmortem: 卡片预览安全与分享配置修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-763 |
| **严重级别** | P2 - 高（安全问题与 API 语义缺陷） |
| **影响范围** | 所有访问本地卡片预览页的用户；所有调用 `/api/cards/config` 的客户端 |
| **发生时间** | 2026-12-28 21:05 ~ 2026-12-28 21:30 |
| **持续时间** | 约 25 分钟 |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故包含两个独立缺陷：

1. **卡片预览页缺少安全沙箱 CSP**：`/api/cards/{id}/page`、`/api/cards/preview/{token}`、`/api/cards/herdr/page` 等端点会渲染用户或插件提供的 HTML。原实现只设置了基础 HTTP 响应头，没有设置 `Content-Security-Policy`。这些页面在本地服务的同源环境下运行，恶意卡片 HTML 中的脚本可以访问本地 API、读取本地存储或发起同源请求，存在数据泄露和未授权操作风险。

2. **分享配置 API 语义错误**：当默认分享服务器生效时，`/api/cards/config` 接口返回的 `ShareServerURL` 字段被填充为 `DefaultShareServerURL`，而不是空字符串。客户端无法区分“默认服务器”和“用户自定义服务器”，破坏了 API 返回值语义，可能导致前端展示或判断逻辑错误。

两个问题均在 2026-12-28 通过两个提交修复，测试覆盖同步补齐。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-28 21:05 | fix(cards): return empty shareServerUrl when default share server is active | `8b75fb716` |
| 2026-12-28 21:30 | fix(cards): set opaque-origin sandbox CSP on local card preview pages | `d1aea525e` |

## 根因分析

### 问题 1：本地卡片预览页缺失沙箱 CSP

**文件**: `server-go/internal/cards/routes.go`

**问题**：原 `serveHTML` 只设置了 `Content-Type`、`Cache-Control`、`X-Content-Type-Options` 等基础响应头，没有设置 `Content-Security-Policy`。卡片预览页渲染的内容可能来自插件或不可信用户，HTML 中的脚本会在本地服务同源环境下执行，导致：

- 脚本可以访问本地服务的同源 API；
- 脚本可以读取本地存储和 Cookie；
- 恶意卡片可能窃取用户数据或执行未授权操作。

另外，修复前路由处理器没有把 `http.Request` 传入 `serveHTML`，无法根据请求的 Host 头安全地构建本地 origin。

**问题代码**：

```go
// 原实现：没有 CSP，也没有请求上下文
func serveHTML(w http.ResponseWriter, doc string) {
	h := w.Header()
	httpx.Common(h)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(doc))
}

// 路由调用
serveHTML(w, e.html)
serveHTML(w, doc)
serveHTML(w, doc)
```

**修复**：将 `serveHTML` 改为 Service 方法，接收 `http.Request`，并通过 `sanitizeCardOrigin` 安全地解析请求 Host 得到本地 origin，再通过 `buildCardPageCSP` 生成严格的 CSP。核心策略是：

- 使用 `sandbox allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads`，**不包含 `allow-same-origin`**，使页面运行在 opaque origin 中；
- `default-src 'none'`，默认拒绝所有资源加载；
- `script-src` 仅允许内联脚本和指定 CDN；
- `connect-src` 仅允许 `https://cdn.jsdelivr.net` 和 `https://esm.sh`，明确排除本地 origin，防止脚本通过 `fetch`/`XHR` 访问本地 API；
- `img-src` 和 `media-src` 允许本地 origin，用于加载预览资源；
- `sanitizeCardOrigin` 严格校验 Host 头，拒绝包含 `;`、引号、反斜杠、`@`、`/` 等可能注入 CSP 指令的非法字符。

**修复代码**：

```go
func sanitizeCardOrigin(r *http.Request, fallbackPort int) string {
	var rawHost string
	scheme := "http"
	if r != nil {
		rawHost = strings.TrimSpace(r.Host)
		if r.TLS != nil || strings.EqualFold(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")), "https") {
			scheme = "https"
		}
	}
	if rawHost == "" && fallbackPort > 0 {
		rawHost = fmt.Sprintf("127.0.0.1:%d", fallbackPort)
	}
	if rawHost == "" || strings.ContainsAny(rawHost, " \t\r\n;,'\"\\/@") {
		return ""
	}
	u, err := url.Parse(scheme + "://" + rawHost)
	if err != nil || u.Host == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	return scheme + "://" + u.Host
}

func buildCardPageCSP(origin string) string {
	imgSrc := "img-src https: data: blob:"
	mediaSrc := "media-src https: data: blob:"
	if origin != "" {
		imgSrc = "img-src " + origin + " https: data: blob:"
		mediaSrc = "media-src " + origin + " https: data: blob:"
	}
	return strings.Join([]string{
		"sandbox allow-scripts allow-forms allow-popups allow-popups-to-escape-sandbox allow-downloads",
		"default-src 'none'",
		"script-src 'unsafe-inline' https://cdn.jsdelivr.net https://cdnjs.cloudflare.com https://unpkg.com https://esm.sh",
		"style-src 'unsafe-inline' https://cdn.jsdelivr.net https://cdnjs.cloudflare.com https://unpkg.com https://fonts.googleapis.com",
		imgSrc,
		"font-src https: data:",
		mediaSrc,
		"connect-src https://cdn.jsdelivr.net https://esm.sh",
	}, "; ")
}

func (s *Service) serveHTML(w http.ResponseWriter, r *http.Request, doc string) {
	h := w.Header()
	httpx.Common(h)
	h.Set("Content-Type", "text/html; charset=utf-8")
	h.Set("Cache-Control", "private, no-cache")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Security-Policy", buildCardPageCSP(sanitizeCardOrigin(r, s.PublicPort)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(doc))
}
```

新测试 `TestCardPreviewPagesSetOpaqueOriginSandboxCSP` 覆盖了三种预览页面，验证 CSP 不包含 `allow-same-origin`、`connect-src` 不包含本地 origin，并验证构造的恶意 Host 头会被拒绝。

---

### 问题 2：默认分享服务器 URL 被错误返回为非空自定义值

**文件**: `server-go/internal/cards/share.go`

**问题**：`GetConfig` 和 `UpdateConfig` 返回 `ShareConfigStatus` 时，把生效的分享服务器 URL 赋值给 `ShareServerURL`。当环境变量和配置均为空时，代码会把 `DefaultShareServerURL` 作为兜底值返回。这导致 API 响应中 `ShareServerURL` 永远非空，客户端无法区分“默认服务器生效”与“用户自定义服务器生效”，破坏了 API 语义。

**问题代码**：

```go
effectiveURL := strings.TrimRight(strings.TrimSpace(os.Getenv("ALMA_SHARE_SERVER_URL")), "/")
if effectiveURL == "" {
    effectiveURL = strings.TrimRight(strings.TrimSpace(cfgURL), "/")
}
if effectiveURL == "" {
    effectiveURL = DefaultShareServerURL
}
return &ShareConfigStatus{
    ShareServerURL:        effectiveURL,
    DefaultShareServerURL: DefaultShareServerURL,
    HasToken:              hasToken,
}, nil
```

**修复**：新增 `customConfigURL` 帮助函数，统一处理环境变量与数据库配置。函数会：

1. 优先读取 `ALMA_SHARE_SERVER_URL`；
2. 如果环境变量为空，则读取传入的持久化配置；
3. 对 URL 进行 `TrimRight` 归一化，去除尾部斜杠；
4. 如果结果等于 `DefaultShareServerURL`，返回空字符串；
5. 否则返回自定义 URL。

这样 `ShareServerURL` 只在存在非默认自定义服务器时才非空，默认服务器状态通过 `DefaultShareServerURL` 字段和 `ShareServerURL == ""` 表达。

**修复代码**：

```go
func customConfigURL(cfgURL string) string {
	u := strings.TrimRight(strings.TrimSpace(os.Getenv("ALMA_SHARE_SERVER_URL")), "/")
	if u == "" {
		u = strings.TrimRight(strings.TrimSpace(cfgURL), "/")
	}
	if u == DefaultShareServerURL {
		return ""
	}
	return u
}

// GetConfig 与 UpdateConfig 中均改为：
return &ShareConfigStatus{
    ShareServerURL:        customConfigURL(cfgURL),
    DefaultShareServerURL: DefaultShareServerURL,
    HasToken:              hasToken,
}, nil
```

相关测试在 `server-go/internal/cards/cards_test.go` 和 `server-go/internal/server/cards_config_test.go` 中更新，覆盖默认配置、环境变量等于默认 URL、尾斜杠归一化、清空 URL 重置为默认等场景。

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `8b75fb716` | fix(cards): return empty shareServerUrl when default share server is active |
| `d1aea525e` | fix(cards): set opaque-origin sandbox CSP on local card preview pages |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **安全风险** | 高 | 卡片预览页在本地服务同源环境下执行脚本，恶意 HTML 可能访问本地 API 或用户数据 |
| **数据泄露** | 高 | 同源脚本可读取本地预览接口返回的敏感信息 |
| **配置语义错误** | 中 | 客户端无法区分默认分享服务器与自定义分享服务器，可能导致展示或判断错误 |
| **Host 头注入风险** | 中 | 修复前若直接将 Host 用于 CSP 构建，恶意 Host 可能注入 CSP 指令；本次同步修复 |
| **API 兼容性** | 中 | 前端或调用方需适配 `ShareServerURL` 为空字符串的新语义 |
| **测试覆盖缺口** | 低 | 原测试未覆盖 CSP 安全响应头和默认 URL 归一化逻辑 |

## 经验教训

### 1. 渲染不可信 HTML 必须默认使用最小权限安全策略

本地卡片预览页渲染的内容可能来自插件或不可信用户，不能因为“本地服务”就忽略安全边界。必须在响应头中默认设置严格的 CSP，使用 `sandbox` 且不包含 `allow-same-origin`，使脚本运行在 opaque origin 中，并通过 `connect-src` 明确禁止脚本访问本地 API。

**行动项**: 对所有渲染不可信 HTML 的端点默认应用安全 CSP，并加入代码评审检查清单。

### 2. API 返回值必须区分“未设置”和“默认值”

将默认值填充到自定义字段中会破坏 API 语义，客户端无法判断默认配置是否生效。应使用独立字段表达默认值，主字段仅返回用户实际配置的值；当未配置时返回空值。

**行动项**: 为 `/api/cards/config` 建立 API 契约测试，确保默认值、环境变量、持久化配置三种来源的语义清晰一致。

### 3. 请求中的 Host 头是不可信输入

在构建安全头时，如果直接使用 `r.Host`，恶意客户端可以构造包含分号、引号等字符的 Host 头进行 CSP 注入。必须先经过严格校验，拒绝任何不符合 `host:port` 格式的输入。

**行动项**: 提取统一的 origin 安全解析函数，对所有基于 Host 的响应头生成逻辑增加注入测试，并在 CI 中运行。

## 预防措施

### 短期

- [ ] 将卡片预览 CSP 测试和 Host 头注入测试纳入 CI 必检项
- [ ] 检查所有调用 `/api/cards/config` 的前端逻辑，确认空 `ShareServerURL` 表示默认服务器
- [ ] 为 `share.go` 中 URL 归一化逻辑补充模糊测试

### 长期

- [ ] 提取统一的安全响应头构造模块，供所有本地预览、导出、渲染端点复用
- [ ] 对不可信 HTML 预览功能进行整体安全评审，必要时引入独立隔离 iframe 或专用渲染进程
- [ ] 建立本地服务端点的安全基线测试，覆盖 CSP、Host 注入、同源策略等关键安全属性

## 相关文档

- `server-go/internal/cards/routes.go` - 卡片预览路由、CSP 生成、`serveHTML` 与 origin 校验
- `server-go/internal/cards/cards_test.go` - 新增 CSP 安全测试与分享配置默认值测试
- `server-go/internal/cards/share.go` - 分享配置 URL 归一化逻辑与 `customConfigURL`
- `server-go/internal/server/cards_config_test.go` - 分享配置 API 集成测试更新