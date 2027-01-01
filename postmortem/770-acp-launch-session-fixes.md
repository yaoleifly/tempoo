# Postmortem: ACP 启动与会话管理修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-770 |
| **严重级别** | P1 - 高 (凭据暴露、用户登录态被破坏、进程残留) |
| **影响范围** | 使用关联模型 provider 运行 Codex ACP 的用户；通过 SSH 项目运行远程 ACP agent 的用户；Windows 上使用 ACP agent 的用户 |
| **发生时间** | 2026-12-29 03:28 ~ 2026-12-29 04:04 (+08:00) |
| **持续时间** | 约 36 分钟（修复窗口） |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故包含 ACP（Agent Client Protocol）启动与 session 管理路径中的三类问题，通过两个修复 commit 在同一批次关闭：

1. **关联 provider 的 key 导致用户自己的 Codex 被登出**：当用户通过 Alma 的关联模型 provider（linked provider）运行 Codex ACP 时，adapter 会走 API-key 登录流程，把关联 provider 的 key 写入用户自己的 `~/.codex/auth.json`，覆盖其 ChatGPT 登录态。用户反馈每发送一条消息，自己的 Codex 就会退出 ChatGPT 登录（X: @fuer9981）。provider 测试与模型发现流程也可能错误地使用 `~/.codex/auth.json` 中发现的 key 进行登录。

2. **SSH 远程 agent 的凭据出现在进程列表中**：远程 SSH 项目启动 agent 时，环境变量被拼入 ssh 命令行。`ANTHROPIC_AUTH_TOKEN`、`OPENAI_API_KEY` 等凭据在本地和远程主机的进程列表中直接可见（X: @AHkyQJpDsSME0iw）。同时启动日志可能输出环境变量值，而不是只输出变量名。

3. **Windows 上 agent 进程树无法被完整清理**：ACP provider 销毁时，先结束 wrapper 进程，再对已经消失的 pid 执行 `taskkill /T`，导致 `taskkill` 无法清理整棵进程树；此外异步 `spawn` 未等待 kill 完成，最终留下孤儿 agent 子进程。

该批问题涉及凭据安全、用户账户状态和资源清理，因此定级为 P1。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-29 03:28 | 修复 SSH 远程 agent 环境变量通过 stdin 传递，不再出现在 ssh 命令行；启动日志只记录变量名；Windows 上 agent 进程树随 provider 一起结束 (X: @AHkyQJpDsSME0iw) | `6b3479f21` |
| 2026-12-29 04:04 | 修复关联 provider 的 key 不再登出用户自己的 Codex (X: @fuer9981) | `6927f5b57` |

## 根因分析

### 问题 1: 关联 provider key 通过 adapter API-key 登录流程写入全局 `~/.codex/auth.json`

**文件**: `electron/acp-session-manager.ts`, `electron/acp-launch.ts`, `electron/server.ts`

**问题**：session 管理器在创建 ACP provider 时，对所有 Codex ACP 启动请求统一调用了 `codexAcpAuthMethodId()`，将 `openai-api-key` / `codex-api-key` 翻译为 adapter 自己的 `api-key`，并写入 `providerOptions.authMethodId`。对于关联 provider，这把一次“仅本次启动使用”的 key 交给了 adapter 的真实登录流程，adapter 会把它写入全局的 `~/.codex/auth.json`。由于 `~/.codex` 是用户本地 Codex 的全局登录状态，关联 key 覆盖了用户原有的 ChatGPT 登录态。

```typescript
// 问题代码 — electron/acp-session-manager.ts
async getOrCreateSession(threadId: string, providerId: string, config: ACPSessionConfig): Promise<ACPProviderInstance> {
    const sessionKey = this.getSessionKey(threadId, providerId);
    // ...
}

// 以及
const authMethodId = codexAcpAuthMethodId(config.authMethodId, config.command, config.args);
if (authMethodId) {
    (providerOptions as unknown as Record<string, unknown>).authMethodId = authMethodId;
}
```

**修复**：新增 `codexKeyLaunch()`，在 session 创建最前端把 key 作为“仅本次启动的 model provider”传递，而不是要求 adapter 登录。关联 provider 以及会破坏 ChatGPT 登录的用户自有 key 都不再走 `authMethodId` 登录路径；只会在没有 ChatGPT 登录可丢失时才沿用原有登录。key 通过 `MODEL_PROVIDER`、`CODEX_CONFIG` 注入；旧版 Zed adapter 则通过 `-c` 命令行参数注入。用户自己的 `CODEX_CONFIG` 会被保留并合并，而 `~/.codex` 不会被写入。

```typescript
// 修复代码 — electron/acp-session-manager.ts
async getOrCreateSession(threadId: string, providerId: string, wanted: ACPSessionConfig): Promise<ACPProviderInstance> {
    const sessionKey = this.getSessionKey(threadId, providerId);
    // Codex on a key: with the launch, never over the user's own Codex login.
    const keyed = codexKeyLaunch(!!wanted.linkedProviderId, wanted.authMethodId, wanted.command, wanted.args, wanted.apiProviderEnv);
    const config: ACPSessionConfig = { ...wanted, authMethodId: keyed.authMethodId, args: keyed.args, apiProviderEnv: keyed.env };
    // ...
}

// 以及
if (config.authMethodId) {
    (providerOptions as unknown as Record<string, unknown>).authMethodId = config.authMethodId;
}
```

```typescript
// 新增 — electron/acp-launch.ts
export function codexKeyLaunch<T extends Record<string, string | undefined>>(
    linked: boolean,
    authMethodId: string | undefined,
    command: string,
    args: string[],
    env: T | undefined,
    inspect?: (file: string) => string
): CodexKeyLaunch<T> {
    const envOr = (name: string) => env?.[name] ?? process.env[name] ?? '';
    if (
        (authMethodId !== 'openai-api-key' && authMethodId !== 'codex-api-key') ||
        ![command, ...args].join(' ').toLowerCase().includes('codex-acp') ||
        (!linked && !codexChatGptLogin(envOr('CODEX_HOME')))
    ) {
        return { authMethodId: codexAcpAuthMethodId(authMethodId, command, args, inspect), args, env };
    }
    // ...
    return {
        args: nextArgs,
        env: { ...env, [keyName]: key, MODEL_PROVIDER: CODEX_KEY_PROVIDER, CODEX_CONFIG: JSON.stringify(config) } as unknown as T,
    };
}

function codexChatGptLogin(codexHome: string): boolean {
    try {
        const auth = JSON.parse(readFileSync(path.join(codexHome || path.join(os.homedir(), '.codex'), 'auth.json'), 'utf-8'));
        return !!auth?.tokens;
    } catch {
        return false;
    }
}
```

### 问题 2: 远程 SSH agent 的环境变量被拼入 ssh 命令行

**文件**: `electron/acp-remote-launch.ts`, `electron/acp-session-manager.ts`, `server-go/internal/acphost/g279c2e_remote.go`

**问题**：`remoteAcpAgentScript()` 原来会把所有环境变量以 `export KEY='value'` 的形式直接拼在返回的 script 字符串中。该 script 会作为 `ssh ... sh -c <script>` 的一部分出现在命令行里，本地和远程的 `ps` 输出都能看到完整凭据。登录态 token、API key 等因此暴露。

```typescript
// 问题代码 — electron/acp-remote-launch.ts
export function remoteAcpAgentScript(cwd: string, command: string, args: string[], env: Record<string, string | undefined> = {}): string {
    const exports = Object.entries(env)
        .filter((e): e is [string, string] => ENV_NAME.test(e[0]) && typeof e[1] === 'string')
        .map(([key, value]) => `${key}=${shq(value)}`);
    // ...
    return `${exports.length ? `export ${exports.join(' ')}; ` : ''}${remoteCdExpr(cwd)} || ${missing}; exec sh -lc ${shq(run)} 3>&1 1>&2`;
}
```

**修复**：将环境变量从命令行中移除，改成独立的一行 shell，由远程脚本从 stdin 读取并 `eval`。`pinAgentSpawnCwd()` 增加 `stdinFirst` 参数，在 SDK 接管 stdin 之前把该行写入 agent 进程。这样环境变量只存在于进程 stdin 中，不再出现在命令行或进程列表。新函数同时正确处理值中包含换行符的情况，避免 shell 行注入。

```typescript
// 修复代码 — electron/acp-remote-launch.ts
export function remoteAcpEnvLine(env: Record<string, string | undefined> = {}): string {
    const exports = Object.entries(env)
        .filter((e): e is [string, string] => ENV_NAME.test(e[0]) && typeof e[1] === 'string')
        .map(([key, value]) => `${key}=${shq(value).replace(/\n/g, `'"$alma_nl"'`)}`);
    if (!exports.length) return '';
    const breaks = exports.some(e => e.includes('$alma_nl')) ? `alma_nl=$(printf '\\nx'); alma_nl=\${alma_nl%x}; ` : '';
    return `${breaks}export ${exports.join(' ')}\n`;
}

export function remoteAcpAgentScript(cwd: string, command: string, args: string[], env: Record<string, string | undefined> = {}): string {
    const readEnv = remoteAcpEnvLine(env) ? 'IFS= read -r alma_env && eval "$alma_env"; unset alma_env; ' : '';
    // ...
    return `${readEnv}${remoteCdExpr(cwd)} || ${missing}; exec sh -lc ${shq(run)} 3>&1 1>&2`;
}
```

```typescript
// 修复代码 — electron/acp-remote-launch.ts
export function pinAgentSpawnCwd(provider: unknown, spawnCwd: string, stdinFirst?: string): void {
    // ...
    if (stdinFirst) {
        let agent = m.agentProcess;
        Object.defineProperty(m, 'agentProcess', {
            configurable: true,
            enumerable: true,
            get: () => agent,
            set: (next: SpawningModel['agentProcess']) => {
                agent = next;
                next?.stdin?.on('error', () => {});
                next?.stdin?.write(stdinFirst);
            },
        });
    }
    // ...
}
```

同时，启动日志改为使用 `changedEnvNames()`，只记录发生变化的变量名，不再记录值，避免二次泄漏。

### 问题 3: Windows 上 `taskkill /T` 执行顺序错误导致进程树残留

**文件**: `electron/acp-dispose.ts`

**问题**：原 disposal 流程先调用 `forceCleanup()`。在 Windows 上，`forceCleanup` 会立即结束 wrapper 进程，随后再对已经失效的 pid 执行 `taskkill /T`；此时目标 pid 已不存在，`taskkill` 不会清理由该 wrapper 派生的子进程。同时旧 `defaultRun()` 使用异步 `spawn(...).unref()`，即使 taskkill 被触发，也不会等待其完成，teardown 路径直接返回。

```typescript
// 问题代码 — electron/acp-dispose.ts
import { execFileSync, spawn } from 'node:child_process';

function defaultRun(plan: AcpKillPlan): void {
    try {
        spawn(plan.command, plan.args, { windowsHide: true, stdio: 'ignore' }).unref();
    } catch {
        // A kill we could not issue is not worth crashing teardown over.
    }
}

// ...
try {
    // forceCleanup ...
} catch (err) {
    log(`[ACP] forceCleanup threw: ...`);
}

if (plan) {
    log(`[ACP] killing agent tree pid=${pid}`);
    run(plan);
    return;
}
if (pid === undefined) return;
```

**修复**：调整顺序，在 `forceCleanup()` 之前执行并等待 `taskkill`。`defaultRun()` 改为同步 `execFileSync` 并设置 3 秒超时，确保 Windows 上整棵进程树先被结束，再清理 wrapper。这样 teardown 路径符合 Windows 进程树语义，不会因父 pid 先消失而漏杀子进程。

```typescript
// 修复代码 — electron/acp-dispose.ts
import { execFileSync } from 'node:child_process';

function defaultRun(plan: AcpKillPlan): void {
    try {
        execFileSync(plan.command, plan.args, { windowsHide: true, stdio: 'ignore', timeout: 3000 });
    } catch {
        // Already gone (exit 128), or a kill we could not issue: not worth crashing teardown over.
    }
}

// ...
if (plan) {
    log(`[ACP] killing agent tree pid=${pid}`);
    run(plan);
}

try {
    // forceCleanup ...
} catch (err) {
    log(`[ACP] forceCleanup threw: ...`);
}

if (plan || pid === undefined) return;
```

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `6927f5b57` | fix(acp): a linked provider's key no longer signs the user's own Codex out (X: @fuer9981)。关联 provider 的 key 通过 `MODEL_PROVIDER` / `CODEX_CONFIG` 随本次启动传递，Zed 旧 adapter 使用 `-c`；不再写入 `~/.codex`；provider 测试与模型发现也不再使用 `auth.json` 中的 key 登录。 |
| `6b3479f21` | fix(acp): an SSH project's agent gets its environment over stdin, not on ssh's command line; the launch log names only the variables; on Windows the agent's whole process tree ends with it (X: @AHkyQJpDsSME0iw)。SSH 远程 agent 环境通过 stdin 传入；日志只记录变量名；Windows 上先同步 `taskkill /T` 再清理 wrapper。 |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **账户登录态被破坏** | 严重 | 使用关联 provider 运行 Codex ACP 时，用户自己的 Codex ChatGPT 登录被覆盖，反复登出 |
| **凭据泄露** | 严重 | SSH 远程项目的 `ANTHROPIC_AUTH_TOKEN`、API key 等暴露在本地和远程进程列表中 |
| **资源残留** | 高 | Windows 用户销毁 ACP provider 后 agent 子进程继续运行，可能占用资源、干扰后续会话 |
| **日志泄露** | 中 | 启动日志可能输出环境变量值，增加凭据外泄风险 |
| **用户困惑与信任下降** | 中 | 登录状态异常、进程残留等问题影响用户对 ACP 功能可靠性的信任 |

## 经验教训

### 1. 请求级凭据不能写入用户全局配置文件

关联 provider 的 key 生命周期只应等于当前 ACP 启动，不应写入 `~/.codex/auth.json`。任何 adapter 的“登录”动作如果会修改全局状态，必须在使用临时凭据时绕过。

**行动项**: 审查所有 ACP adapter 的认证路径，增加对“本次启动临时 provider”与“用户持久登录”的显式区分；对写入 `~/.codex` 等全局配置的代码添加安全护栏。

### 2. 命令行不是传递机密的安全通道

`ssh` 的 command line 会出现在本地和远程的进程列表中。所有敏感环境变量都应通过 stdin、环境变量注入或安全文件通道传递，而不是拼接进命令行。

**行动项**: 在代码审查中增加检查项：任何 `spawn`/`exec`/`ssh` 命令的 `args` 中不得包含环境变量值；建立 ACP 启动路径的 secret 扫描测试。

### 3. 进程树清理必须理解平台语义

Windows 上 `taskkill /T` 只有在目标 pid 仍存在时才能枚举并结束其进程树。先清理 wrapper 会使 pid 消失，后续 taskkill 无效。必须按平台语义排序清理动作，并等待 kill 完成。

**行动项**: 为 Windows 进程树清理添加集成测试；将 `defaultRun` 的同步等待策略推广到其他 best-effort kill 路径。

### 4. 日志脱敏应默认只记录变量名

环境变量变更日志一旦输出值，就会成为第二个泄露通道。调试信息应只记录 key 名或变更前后是否有差异，不记录实际值。

**行动项**: 建立统一的 env diff 日志工具（如 `changedEnvNames`），并在所有 ACP 启动/切换路径中复用。

## 预防措施

### 短期

- [ ] 在 `electron/acp-launch.ts`、`electron/acp-session-manager.ts` 增加关联 provider、用户自有 `CODEX_CONFIG`、ChatGPT 登录态组合的单元测试
- [ ] 在 `electron/acp-remote-launch.ts` 增加断言：`remoteAcpAgentScript()` 返回内容中不得包含环境变量值
- [ ] 在 `electron/acp-dispose.ts` 增加 Windows 上 taskkill 先于 `forceCleanup`、且同步等待的 etest
- [ ] 审查所有 ACP 启动日志，确认只使用 `changedEnvNames()` 等脱敏日志

### 长期

- [ ] 将 ACP 远程 agent 的环境传递统一为 stdin/side-channel 机制，禁止在 `ssh` 命令行中携带机密
- [ ] 为 Windows、Linux、macOS 分别建立 ACP provider 销毁的端到端测试，验证进程树完整退出
- [ ] 对 ACP 启动路径进行安全专项评审，确保凭据不会落入配置文件、进程列表或日志
- [ ] 探索在远程 agent 场景中使用临时隔离环境，避免共享用户全局 `~/.codex` 状态

## 相关文档

- `electron/acp-launch.ts` - 新增 `codexKeyLaunch()`、`codexChatGptLogin()`，移除旧的 `authMethodId` 统一转换路径
- `electron/acp-session-manager.ts` - session 创建改用 `codexKeyLaunch()`；环境变量日志脱敏
- `electron/server.ts` - 更新 import 与调用，接入 `codexKeyLaunch()`
- `electron/acp-remote-launch.ts` - 新增 `remoteAcpEnvLine()`，环境通过 stdin 传递；`pinAgentSpawnCwd()` 支持 `stdinFirst`
- `electron/acp-dispose.ts` - Windows 进程树清理顺序调整，`defaultRun()` 改为同步等待
- `electron/acp-launch-codex.test.ts` - `codexKeyLaunch()` 单元测试
- `electron/acp-remote-launch.test.ts` - 远程 env line、stdin 写入及协议完整性测试
- `electron/acp-secrets-env.test.ts` - `changedEnvNames()` 日志脱敏测试
- `electron/acp-dispose.etest.ts` - Windows 下 taskkill 先于 `forceCleanup` 的测试
- `electron/acp-startup-error.ts` - 启动错误处理相关改动
- `server-go/internal/acphost/g279_config.go`, `g279_config_test.go` - Go 侧配置相关改动
- `server-go/internal/acpsession/codexkey.go`, `codexkey_test.go` - Go 侧与 `codexKeyLaunch` 对等的实现及测试
- `server-go/internal/llmproxy/prepare.go` - Go 侧模型 provider 准备逻辑
- `server-go/internal/server/g397_acpcommands.go`, `g398_acptest.go`, `g398_acptest_test.go` - Go 服务 ACP 命令与测试
- `server-go/internal/acphost/acphost.go`, `g279c2e_remote.go`, `g279c2e_remote_test.go` - Go 侧远程 agent 环境传递改动
- `server-go/internal/acpsession/manager.go`, `processes.go`, `processes_test.go`, `spawn.go` - Go 侧 session 与进程管理改动
- `server-go/internal/nodebridge/acp.go`, `server-go/ai/acp/model.go`, `server-go/ai/acp/spawncwd_test.go` - Go 侧 ACP 桥接与模型启动改动
- `postmortem/769-the-key-that-signed-codex-out.md` - 相关历史 postmortem 文档