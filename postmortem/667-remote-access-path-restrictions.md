# Postmortem: 远程访问与隧道路径限制

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-667 |
| **严重级别** | P1 - 高（SSH 参数注入、隧道路径混淆与反射型 XSS） |
| **影响范围** | 使用远程主机管理功能的用户、通过手机中继隧道访问本机服务的用户、移动 OAuth 授权回调页面的访问者 |
| **发生时间** | 2026-12-27 |
| **持续时间** | 约 0 小时（两笔修复提交位于同一发布批次、同一时间戳） |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故包含三类安全边界失效问题，均由用户可控输入未在边界处做白名单校验导致。

第一，远程主机的 `sshTarget` 没有拒绝以 `-` 开头的字符串。SSH 在解析命令行参数时，会把以 `-` 开头的参数当作自己的选项，而不是目标主机。因此，攻击者可提交如 `-oProxyCommand=...`、`-Fconf`、`-J me@box` 这样的 `sshTarget`，使本机在执行 `ssh` 时将其解析为选项，甚至通过 `ProxyCommand` 等选项触发任意本地命令执行。

第二，手机中继隧道的 `path` 没有强制要求以 `/` 开头。隧道的设计目标是只允许手机访问运行在本机的服务，即请求应仅到达类似 `http://127.0.0.1:${port}${path}` 的地址。如果 `path` 不以 `/` 开头，例如 `@attacker.example/x`，拼接后会得到 `http://127.0.0.1:${port}@attacker.example/x`。按照 URL 解析规则，`127.0.0.1:${port}` 会被当作 userinfo，真正请求目标是 `attacker.example`。这会导致本机服务请求被重定向到任意外部主机，形成 SSRF，并可能泄露中继 token、本地接口数据或 WebSocket 流量。

第三，移动 OAuth 登录回调页面将 provider 返回的 `message` 直接写入 HTML，未做 HTML 转义。攻击者可控制该 `message` 内容并注入任意脚本，造成反射型 XSS。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-27 08:02 | 修复远程地址可被当作 ssh 选项读取；登录页对 provider 文案进行转义 | `5905a6b87` |
| 2026-12-27 08:02 | 修复手机隧道只允许访问本机服务器的路径 | `d90c67678` |

## 根因分析

### 核心问题：用户可控输入在进入系统命令或 URL 构造前未做白名单校验

多个安全边界处直接信任了外部输入：

- `sshTarget` 直接进入 `ssh` 参数数组，未被拒绝非法格式。
- 隧道 `path` 直接与本地服务器地址做字符串拼接，未要求以 `/` 开头。
- 回调页面 `message` 直接插入 HTML 模板，默认其为安全文本。

### 问题 1: SSH 目标字符串可被 ssh 解析为选项

**文件**: `electron/remote/remoteHostService.ts`、`electron/remote/sshConfig.ts`、`electron/server.ts`、`server-go/internal/remotehosts/hosts.go`、`server-go/internal/remotehosts/ssh.go`

**问题**：`sshTarget` 允许以 `-` 开头。当构建 `ssh` 命令时，该字符串会被直接加入参数数组，ssh 会将其识别为自身选项而非目标计算机。攻击者可以通过构造恶意目标参数，覆盖 SSH 安全配置，或注入 `ProxyCommand`、`LocalCommand` 等能力，造成本地命令执行风险。

```typescript
// 问题代码
export function buildSshArgs(host: RemoteHost, opts?: { forTty?: boolean } & SshShare): string[] {
    const args: string[] = ['-o', 'ConnectTimeout=10', '-o', 'ServerAliveInterval=15', '-o', 'ServerAliveCountMax=4', '-o', 'StrictHostKeyChecking=accept-new'];
    // ...
}
```

**修复**：在拼接参数前调用 `isSshFlag` 拒绝以 `-` 开头的非法目标，并在 Node 与 Go 的创建、读取路径中同时校验。

```typescript
// 修复代码
export function buildSshArgs(host: RemoteHost, opts?: { forTty?: boolean } & SshShare): string[] {
    if (isSshFlag(host.sshTarget)) throw new Error(BAD_SSH_TARGET);
    const args: string[] = ['-o', 'ConnectTimeout=10', '-o', 'ServerAliveInterval=15', '-o', 'ServerAliveCountMax=4', '-o', 'StrictHostKeyChecking=accept-new'];
    // ...
}
```

```typescript
// 修复代码 - sshConfig.ts
export const BAD_SSH_TARGET = 'sshTarget must be an ~/.ssh/config alias or user@host';

/** A target ssh would read as one of its own options, not as a computer. */
export function isSshFlag(target: string): boolean {
    return splitSshTarget(target).target.trim().startsWith('-');
}
```

Go 侧同样在创建和读取远端主机时加入了校验：

```go
// 修复代码 - hosts.go / ssh.go
if isSSHFlag(target) {
    httpx.Error(w, r, http.StatusBadRequest, badSSHTarget)
    return nil
}

if isSSHFlag(h.target) {
    return nil, errors.New(badSSHTarget)
}
```

### 问题 2: 手机隧道 path 可将请求重定向到任意外部主机

**文件**: `electron/mobile-relay-client.ts`、`electron/relay-e2e-responder.ts`、`server-go/internal/mobilerelay/client.go`、`server-go/internal/mobilerelay/responder.go`、`server-go/internal/mobilerelay/tunnel.go`

**问题**：手机中继隧道处理 HTTP 请求和 WebSocket 打开时，直接使用手机传入的 `path` 与本地地址拼接。该路径没有强制要求以 `/` 开头，导致类似 `@attacker.example/x` 的输入会改变 URL 的 host 解析结果，绕过“只允许访问本机服务器”的边界。

```go
// 问题代码 - client.go
hreq, err := http.NewRequestWithContext(ctx, method, "http://"+c.cfg.LocalAddr+path, body)
```

**修复**：在 Node 和 Go 的隧道请求/WebSocket 打开逻辑中，加入统一的本地路径校验。`path` 必须是字符串且以 `/` 开头。

```typescript
// 修复代码 - relay-e2e-responder.ts
export function mustBeLocalPath(path: unknown): void {
    if (typeof path !== 'string' || !path.startsWith('/')) throw new Error('Bad path');
}

// 处理 HTTP 请求
try {
    mustBeLocalPath(req.path);
    const headers: Record<string, string> = {};
    // ...
}

// 处理 WebSocket 打开
try {
    mustBeLocalPath(path);
    socket = new WebSocket(`ws://127.0.0.1:${this.config.localPort}${path}`);
} catch (error) {
    // ...
}
```

Go 侧同样在构造请求前拒绝非法路径：

```go
// 修复代码 - client.go / responder.go
if !localPath(path) {
    herr(badPath)
    return
}
hreq, err := http.NewRequestWithContext(ctx, method, "http://"+c.cfg.LocalAddr+path, body)
```

### 问题 3: OAuth 回调页面未对 message 做 HTML 转义

**文件**: `electron/server.ts`、`electron/mobile-relay-oauth.ts`、`server-go/internal/mcpoauth/page.go`

**问题**：登录回调页面将 provider 返回的 `message` 直接插入 `<p>` 标签。该 `message` 可能来自 `error` 查询参数，属于调用方可控文本，未转义即输出会形成反射型 XSS。

```typescript
// 问题代码
<p>${message}</p>
```

**修复**：导出并使用 `escapeHtml` 对 message 进行 HTML 转义后再插入页面。

```typescript
// 修复代码
<p>${escapeHtml(message)}</p>
```

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `5905a6b87` | fix(remote): a computer's address can't be read as an ssh option; the sign-in page escapes the provider's words |
| `d90c67678` | fix(relay): the phone's tunnel takes only paths of this computer's own server |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **命令注入 / 本地代码执行** | 严重 | 恶意 `sshTarget` 可注入 ssh 选项，如 `ProxyCommand`，可能在本地执行任意命令 |
| **服务端请求伪造（SSRF）** | 严重 | 隧道 `path` 不以 `/` 开头时，本机请求可被重定向到外部主机 |
| **数据泄漏** | 高 | 本地服务的响应、头部、token 可能被发往攻击者控制的服务器 |
| **反射型 XSS** | 高 | OAuth 回调页面可被注入脚本，窃取授权信息或执行任意浏览器操作 |
| **功能受限** | 低 | 合法的电子计算机地址不会以 `-` 开头，因此合法用户基本不受影响 |

## 经验教训

### 1. 系统命令参数必须先校验，不能信任任何用户输入

在所有将用户输入传入系统命令的场景，必须做严格的白名单格式校验。主机名不应以 `-` 开头，路径不应没有 `/`。不要依赖命令本身或 URL 解析器去“纠正”非法输入，因为它可能会把非法输入的解释导向危险方向。

**行动项**：审查所有系统命令拼接点，统一增加格式校验，并为 `sshTarget`、`path` 等输入建立共享校验函数。

### 2. 不要只做黑名单校验，URL 组装应使用结构化方式

字符串拼接 URL 是 SSRF/请求伪造的高发模式。应使用 `URL` 构造函数或显式解析路径，禁止让用户输入直接参与 host 部分。任何路径型输入都应强制以 `/` 开头，并在拼接前校验。

**行动项**：将移动中继隧道中的 URL 拼接改为 `new URL(path, 'http://127.0.0.1:port')` 模式，并继续保留 `mustBeLocalPath/localPath` 作为双重防线。

### 3. 输出到 HTML 必须默认不信任内容

动态内容写入 HTML 时，必须做上下文相关的转义。尤其是来自 URL、错误描述、provider 回调等外部来源的文本，即使它看起来是合法消息，也可能包含可执行脚本。

**行动项**：在 Node 和 Go 的所有 HTML 模板中搜索动态插入点，统一使用转义函数或模板引擎的自动转义能力。

### 4. Node 与 Go 双端必须同步修复并共享安全回归用例

同一安全漏洞同时存在于 Node/Electron 和 Go 服务中。两端的实现容易产生偏差，必须使用相同的测试样例和边界条件防止回归。

**行动项**：新增跨语言安全测试集，覆盖 `-oProxyCommand=x`、`@other.test/x`、空路径、根路径等边界输入。

## 预防措施

### 短期

- [ ] 审计所有 `sshTarget` 使用点，确保创建和读取路径均调用 `isSshFlag`
- [ ] 审计所有移动中继 `path` 使用点，确保均调用 `mustBeLocalPath` 或 `localPath`
- [ ] 审查 HTML 模板中所有动态输出，统一增加 `escapeHtml`
- [ ] 为本次修复补充 Node 与 Go 双侧回归测试，覆盖恶意路径和恶意 ssh 目标

### 长期

- [ ] 建立安全输入校验库，让 Node 与 Go 共享同一组校验规则和测试向量
- [ ] 禁止使用字符串拼接构造 URL 和系统命令参数；统一使用结构化 API
- [ ] 增加持续模糊测试，对 `sshTarget`、`path`、OAuth 回调参数等外部输入进行自动攻击样例测试
- [ ] 将“用户输入不得直接进入系统命令参数或 URL host 部分”写入安全编码规范，并在 code review 中强制检查

## 相关文档

- `electron/remote/remoteHostService.ts` - `buildSshArgs` 中增加 `isSshFlag` 校验
- `electron/remote/sshConfig.ts` - 新增 `BAD_SSH_TARGET` 与 `isSshFlag`
- `electron/remote/splitSshTarget.test.ts` - `isSshFlag` 单元测试
- `electron/server.ts` - 远端主机创建 API 校验、OAuth 回调页面转义
- `server-go/internal/remotehosts/hosts.go` - Go 侧远端主机创建校验
- `server-go/internal/remotehosts/hosts_test.go` - Go 侧 `TestTargetIsNoFlag` 测试
- `server-go/internal/remotehosts/ssh.go` - Go 侧 `isSSHFlag` 与 `badSSHTarget`
- `electron/mobile-relay-client.ts` - 手机中继客户端路径校验
- `electron/mobile-relay-client.test.ts` - 手机中继客户端路径回归测试
- `electron/relay-e2e-responder.ts` - `mustBeLocalPath` 定义及使用
- `electron/relay-e2e-responder.test.ts` - `RelayE2EResponder paths` 回归测试
- `electron/mobile-relay-oauth.ts` - 导出 `escapeHtml`
- `server-go/internal/mcpoauth/page.go` - Go 侧 HTML 页面转义说明
- `server-go/internal/mobilerelay/client.go` - Go 中继客户端路径校验
- `server-go/internal/mobilerelay/client_test.go` - Go 侧 `TestTunnelStaysOnTheLocalServer`
- `server-go/internal/mobilerelay/responder.go` - Go 中继响应器路径校验
- `server-go/internal/mobilerelay/tunnel.go` - Go 侧本地隧道路径辅助逻辑