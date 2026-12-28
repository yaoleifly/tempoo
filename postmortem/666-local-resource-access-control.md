# Postmortem: 本地资源访问控制与链接安全

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-666 |
| **严重级别** | P0 - 严重（安全边界漏洞） |
| **影响范围** | Alma 桌面端（尤其 Windows 用户）、iOS 项目预览用户、所有可通过网页间接触达本地 API 和本地文件的用户 |
| **发生时间** | 2026-12-27（修复提交时间，漏洞在此前已存在） |
| **持续时间** | 约 0 分钟（同一批安全修复，三个 commit 几乎同时合入） |
| **修复 Commits** | 3 个 |

## 事故描述

本次事故是一组与“本地资源访问控制与链接安全”相关的安全边界缺陷集合，由一次私密报告后的代码阅读发现，未发现实际被利用的案例。问题涉及多个相互独立但性质相同的安全假设错误：

1. **跨站链接可打开本地 API**：来源守卫允许来自其它站点的页面导航到几乎所有地址，理由只是登录回调需要从外部页面跳回。这使恶意页面可以用一个普通链接或新标签页触发 `/api` 下某些 GET 端点，造成本地 API 被调用或敏感文件被打开。

2. **API 响应可能被当作 Alma 同源页面执行**：`/api` 下某些端点返回 HTML 或 SVG，如果浏览器将 API 地址作为文档打开，这些内容可能在 Alma 本地源中执行脚本，成为同源攻击入口。

3. **iOS 项目预览允许任意来源读取项目文件**：iOS 预览服务为项目文件响应设置了 `Access-Control-Allow-Origin: *`，导致任意跨源页面或 iframe 可以通过 `fetch` 读取项目文件。

4. **Windows 上 `alma://open` 链接可打开远程共享路径**：外部网页可以构造 `alma://open?path=//server/share` 之类的链接，使 Alma 在 Windows 上访问远程 SMB 主机共享，造成凭据或信息泄露风险。

该批次对应的内部事故编号为 **664**，本次 PM-666 汇总了其中三个主要修复提交。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-27 08:02 | fix(desktop-native): an `alma://open` link opens only what is on this computer | `5ed6d58f3` |
| 2026-12-27 08:02 | fix(ios): only the previewed page itself reads the project's files | `9c5fa9341` |
| 2026-12-27 08:02 | fix(server): a link on another site opens only pages, not the local API; its answers are data, never a page（postmortem 664） | `89480f236` |

## 根因分析

### 核心问题：安全边界过于宽泛，未按资源用途限制访问

多个模块在编写安全校验时使用了“链接是无害的”“路径来自我们自己的应用”“预览页面本身就是本地的”等过于宽泛的假设。实际数据来源包括外部网页、登录回调、预览页面内的第三方 iframe、以及可由网页控制的 `alma://` 自定义 scheme。每一个未经细分用途的放行或响应头，最终都形成了可被利用的本地资源访问通道。

---

### 问题 1：跨站文档导航可通行所有路径，包括本地 API

**文件**: `electron/origin-guard.ts`, `server-go/internal/originguard/originguard.go`

**问题**：来源守卫中的 `passive` 函数对“其它站点的页面发起的文档导航”（`Sec-Fetch-Dest: document` + `Sec-Fetch-Mode: navigate`）一律放行。这个规则本意是允许登录回调从外部页面跳转回来，但没有限制跳转目标路径。攻击者页面可以创建一个指向 `/api/threads`、`/api/file` 等地址的链接或新标签页，绕过本地 API 的来源限制。同时路径没有规范化，大小写、重复斜杠、编码形式可能造成 Go 与 Node 两套实现的行为不一致。

修复前代码：

```typescript
// electron/origin-guard.ts

function passive(method: string, headers: IncomingHttpHeaders): boolean {
    if (method !== 'GET' && method !== 'HEAD') return false;
    const dest = one(headers['sec-fetch-dest']);
    if (dest === 'document') {
        return one(headers['sec-fetch-mode']) === 'navigate';
    }
    return dest === 'image' || dest === 'audio' || dest === 'video';
}

// ...
return {
    ok:
        (site !== 'cross-site' && site !== 'same-site') ||
        passive(req.method, req.headers),
};
```

Go 侧修复前逻辑相同：

```go
// server-go/internal/originguard/originguard.go

func passive(r *http.Request) bool {
    if r.Method != http.MethodGet && r.Method != http.MethodHead {
        return false
    }
    switch strings.ToLower(r.Header.Get("Sec-Fetch-Dest")) {
    case "document":
        return strings.EqualFold(r.Header.Get("Sec-Fetch-Mode"), "navigate")
    case "image", "audio", "video":
        return true
    }
    return false
}
```

**修复**：文档导航只对两类路径放行：

1. 登录回调路径 `/api/mobile-relay/oauth-callback`；
2. 不属于服务端 API 路径下的普通页面（如 Web 客户端资源）。

所有服务端路径（`api`、`ws`、`v1`、`proxy`、`anthropic-proxy`、`iab-rtc-bridge`、`__alma_go`）在跨站文档导航中不再放行。同时增加路径清洗函数，统一大小写、路径分隔符、`.` 和 `..`、重复斜杠。

修复后代码：

```typescript
// electron/origin-guard.ts

const CALLBACK_PATH = '/api/mobile-relay/oauth-callback';

const SERVER_PATHS = new Set([
    'api',
    'ws',
    'v1',
    'proxy',
    'anthropic-proxy',
    'iab-rtc-bridge',
    '__alma_go',
]);

function passive(method: string, path: string, headers: IncomingHttpHeaders): boolean {
    if (method !== 'GET' && method !== 'HEAD') return false;
    const dest = one(headers['sec-fetch-dest']);
    if (dest === 'document') {
        return (
            one(headers['sec-fetch-mode']) === 'navigate' &&
            (cleanPath(path) === CALLBACK_PATH ||
                !SERVER_PATHS.has(firstSegment(path)))
        );
    }
    return dest === 'image' || dest === 'audio' || dest === 'video';
}
```

Go 侧修复后：

```go
// server-go/internal/originguard/originguard.go

func passive(r *http.Request) bool {
    if r.Method != http.MethodGet && r.Method != http.MethodHead {
        return false
    }
    switch strings.ToLower(r.Header.Get("Sec-Fetch-Dest")) {
    case "document":
        return strings.EqualFold(r.Header.Get("Sec-Fetch-Mode"), "navigate") &&
            (cleanPath(r.URL.Path) == callbackPath ||
                !serverPaths[firstSegment(r.URL.Path)])
    case "image", "audio", "video":
        return true
    }
    return false
}
```

---

### 问题 2：API 响应未标记为“数据”，可被浏览器当作同源页面执行

**文件**: `electron/origin-guard.ts`, `server-go/internal/originguard/originguard.go`

**问题**：Alma 本地 API 虽然主要用于程序调用，但浏览器仍然可以导航到这些地址。如果某个 `/api` 端点返回 HTML 或 SVG，浏览器会按照对应 MIME 渲染，并在 Alma 的本地源中执行，从而成为同源攻击入口。此前 API 响应没有统一设置 `X-Content-Type-Options: nosniff` 和限制性 CSP。

**修复**：对 `/api` 路径下除登录回调外的所有响应统一添加安全头：

- `X-Content-Type-Options: nosniff`
- `Content-Security-Policy: default-src 'none'; style-src 'unsafe-inline'; sandbox`

这使 API 响应即使被浏览器打开，也不能执行脚本、发起请求或继承 Alma 本地源的权限。

修复前：

```typescript
// electron/origin-guard.ts

if (cors) {
    res.setHeader('Access-Control-Allow-Origin', cors);
    res.vary('Origin');
}

if (req.method !== 'OPTIONS') return next();
```

修复后：

```typescript
// electron/origin-guard.ts

if (cors) {
    res.setHeader('Access-Control-Allow-Origin', cors);
    res.vary('Origin');
}

if (isSealed(req.path)) {
    res.setHeader('X-Content-Type-Options', 'nosniff');
    res.setHeader('Content-Security-Policy', SEALED_CSP);
}

if (req.method !== 'OPTIONS') return next();
```

Go 侧新增 `Seal` 与 `Sealed`：

```go
// server-go/internal/originguard/originguard.go

func Seal(h http.Header, r *http.Request) {
    if Sealed(r.URL.Path) {
        h.Set("X-Content-Type-Options", NoSniff)
        h.Set("Content-Security-Policy", SealedCSP)
    }
}

func Sealed(p string) bool {
    return cleanPath(p) != callbackPath && firstSegment(p) == "api"
}
```

---

### 问题 3：iOS 项目预览允许任意来源读取项目文件

**文件**: `ios-native/Alma/Artifacts/WorkspacePageView.swift`

**问题**：iOS 的 `WorkspaceSchemeHandler` 在返回项目文件响应时包含了 `Access-Control-Allow-Origin: *`。这使得任何嵌入项目预览页面的跨源 iframe、脚本或恶意站点都可以读取项目文件内容。项目预览页面自身的模块读取同源文件并不依赖 CORS，因此该响应头属于过度开放。

修复前：

```swift
let headers = [
    "Content-Type": WorkspacePage.isTextual(mime) ? mime + "; charset=utf-8" : mime,
    "Content-Length": String(data.count),
    "Cache-Control": "no-store",
    "Access-Control-Allow-Origin": "*",
]
```

修复后：

```swift
// No Access-Control-Allow-Origin: a frame from another site
// must not read these files.
let headers = [
    "Content-Type": WorkspacePage.isTextual(mime) ? mime + "; charset=utf-8" : mime,
    "Content-Length": String(data.count),
    "Cache-Control": "no-store",
]
```

新增测试验证：

- 项目页面自身的 module、`fetch`、数据文件仍可正常读取；
- 一个 `sandbox` 的 iframe 尝试 `fetch` 项目文件时收到 `refused`。

---

### 问题 4：Windows 上 `alma://open` 链接可打开远程共享路径

**文件**: `desktop-native/internal/app/menus_global.go`, `desktop-native/internal/app/open_path.go`

**问题**：外部网页可以通过 `alma://open?path=...` 链接向 Alma 传递任意路径。此前 `menusDeliverLink` 直接调用 `openPathRequest`，没有验证路径是否属于本机。在 Windows 上，`\\server\share` 或 `//server/share` 这类 UNC 路径会被系统解释为远程 SMB 主机共享，导致 Alma 打开远程资源，可能触发网络访问、认证凭据发送或信息泄露。`\\wsl.localhost\...` 和 `\\wsl$\...` 看似 UNC，但实际属于本机 WSL，因此需要特殊白名单处理。

修复前：

```go
// desktop-native/internal/app/menus_global.go

case "open":
    a.openPathRequest(u.Query().Get("path"))
```

修复后：

```go
// desktop-native/internal/app/menus_global.go

case "open":
    a.openPathLink(u.Query().Get("path"))
```

新增本地性校验：

```go
// desktop-native/internal/app/open_path.go

func (a *App) openPathLink(raw string) {
    wd, _ := openPathWorkDir()
    if openPathIsAway(raw, wd, runtime.GOOS) {
        a.menusShowWindow()
        a.showError(i18n.T(
            "workspace.openPath.unreadable",
            "Cannot read path: {{path}}", "path", raw,
        ))
        return
    }
    a.openPathRequest(raw)
}
```

`openPathIsAway` 负责识别远程路径：

```go
// desktop-native/internal/app/open_path.go

func openPathIsAway(raw, wd, goos string) bool {
    if goos != "windows" {
        return false
    }
    p, ok := openPathNormalizeForOS(raw, wd, goos)
    if !ok {
        return false
    }
    p = strings.ToLower(strings.ReplaceAll(p, "/", `\`))
    if !strings.HasPrefix(p, `\\`) {
        return false
    }
    for _, here := range []string{`\\wsl.localhost\`, `\\wsl$\`} {
        if strings.HasPrefix(p, here) {
            return false
        }
    }
    return !(strings.HasPrefix(p, `\\?\`) &&
        len(p) > 6 &&
        openPathASCIIAlpha(p[4]) &&
        p[5] == ':' &&
        p[6] == '\\')
}
```

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `5ed6d58f3` | fix(desktop-native): an `alma://open` link opens only what is on this computer |
| `9c5fa9341` | fix(ios): only the previewed page itself reads the project's files |
| `89480f236` | fix(server): a link on another site opens only pages, not the local API; its answers are data, never a page（postmortem 664） |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **本地 API 被外部页面调用** | 严重 | 外部站点可通过普通链接或新标签页触发 `/api` 下某些 GET 端点 |
| **同源攻击风险** | 严重 | `/api` 返回的 HTML/SVG 可被浏览器作为 Alma 同源页面打开并执行 |
| **项目文件数据泄漏** | 严重 | iOS 预览服务 `Access-Control-Allow-Origin: *` 允许任意来源读取项目文件 |
| **远程主机访问** | 严重 | Windows 上构造的 `alma://open` 链接可访问远程 SMB 共享，可能造成凭据泄露或信息读取 |
| **合法功能受影响** | 低 | 登录回调、项目页面自身模块读取、本机路径打开均保留；恶意行为被拒绝 |

## 经验教训

### 1. 安全白名单必须精确到具体用途

“链接是无害的”不是一个安全的访问控制规则。登录回调需要的只是“回跳到 `/api/mobile-relay/oauth-callback`”，而不是“允许所有文档导航”。任何宽泛放行都应被替换为具体、可审计的用途路径。

**行动项**：审查所有来源守卫和 CORS 策略，每个白名单条目必须注明具体用途，并限制到最小路径集合。

### 2. API 响应应默认视为“数据”，而不是“页面”

程序 API 的响应类型并不等于浏览器的可执行类型。任何可被浏览器打开的本地 HTTP 路径，都必须具备默认的安全响应头，防止出现“API 返回 HTML 后被当作页面执行”的情况。

**行动项**：为 `/api` 响应默认设置 `nosniff` 与限制性 CSP，并定期扫描返回 HTML/SVG 的 API 端点。

### 3. 本机与远程资源必须从语义上显式区分

Windows UNC 路径中既有真实的远程主机 `\\server\share`，也有本机 WSL 路径 `\\wsl.localhost\...`。仅靠“看起来像 UNC”无法正确区分，必须先建立明确的“本机路径”判定函数，再将其应用于自定义 scheme、命令行参数和文件打开请求。

**行动项**：为桌面端建立统一的本地路径验证工具，覆盖 Windows UNC、WSL、盘符路径和网络路径。

### 4. 跨实现安全逻辑必须共享测试用例

Go 和 Node 两套 origin guard 之前各自维护，可能导致某一侧修复不完整、路径清洗规则不一致。本次修复引入了共享的 `cases.json`，使两套实现读取同一组 59 个测试用例。

**行动项**：将共享安全测试用例纳入 CI，确保任何一方的来源守卫行为变更都同时验证 Go 与 Node。

## 预防措施

### 短期

- [ ] 审查所有 `/api` GET 端点的副作用与返回 MIME，确保除回调外均具备 `X-Content-Type-Options: nosniff` 和限制性 CSP
- [ ] 为 iOS/Android 预览 WebView 增加无 `Access-Control-Allow-Origin` 的回归测试
- [ ] 在 Windows 上验证 `alma://open` 仅能打开本机路径，并将 WSL 路径纳入白名单测试
- [ ] 将 `cases.json` 接入 CI，阻断 Go 与 Node origin guard 行为分叉

### 长期

- [ ] 建立统一的“本地资源地址验证层”，跨自定义 scheme、本地 HTTP 服务、WebView 预览统一使用
- [ ] 将跨源访问能力建模为“文档导航 / 媒体展示 / API 请求”等明确类型，禁止默认放行
- [ ] 对 iOS/Android 项目预览实现统一的资源隔离策略，避免平台间安全行为不一致
- [ ] 定期以攻击者视角审查：“外部页面能打开什么”“外部 iframe 能读到什么”“什么是本机、什么是远程”

## 相关文档

- `desktop-native/internal/app/menus_global.go` - `alma://open` 链接路由改为 `openPathLink`
- `desktop-native/internal/app/open_path.go` - 新增 `openPathLink` 与 `openPathIsAway` 本地路径校验
- `desktop-native/internal/app/open_path_test.go` - Windows 远程/本地路径归属测试
- `ios-native/Alma/Artifacts/WorkspacePageView.swift` - 移除 iOS 预览响应中的 `Access-Control-Allow-Origin`
- `ios-native/AlmaTests/WorkspacePageTests.swift` - 验证仅预览页面自身可读取项目文件
- `electron/origin-guard.ts` - Node 侧来源守卫与 API 数据密封
- `electron/origin-guard.test.ts` - Node 侧来源守卫与安全头测试
- `server-go/internal/originguard/originguard.go` - Go 侧来源守卫与 API 数据密封
- `server-go/internal/originguard/originguard_test.go` - Go 侧 `Seal` 测试
- `server-go/internal/originguard/testdata/cases.json` - Go/Node 共享 59 个来源守卫用例
- `server-go/internal/proxy/proxy.go` - 代理层集成来源守卫与 API 密封
- `server-go/internal/proxy/cors_test.go` - 代理层 CORS 行为测试
- `server-go/internal/server/server.go` - 服务端集成来源守卫与 API 密封
- `postmortem/664-a-link-could-open-the-api.md` - 内部事故 664 原始记录