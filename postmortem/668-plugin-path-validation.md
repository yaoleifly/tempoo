# Postmortem: 插件路径穿越与校验修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-668 |
| **严重级别** | P0 - 严重 (安全漏洞) |
| **影响范围** | 所有安装或更新第三方插件的用户，尤其是 Windows 客户端；服务端插件清单校验同样受影响 |
| **发生时间** | 2026-12-27 08:18 ~ 2026-12-27 08:34 |
| **持续时间** | 约 16 分钟（以修复提交间隔计） |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故涉及插件系统中的两个安全缺陷，均与路径校验不足有关。

第一，插件安装时从 ZIP 压缩包中解压文件，条目名未经过安全校验，直接被 `path.join` 拼接到临时目录。攻击者可以在压缩包中构造包含 `..\..\` 或 `../` 的条目名。在 Windows 上，反斜杠会被解释为路径分隔符，使解压目标逃逸出插件目录；在 POSIX 系统上，`../` 同样可导致目录穿越。成功利用后可能将文件写入插件目录之外，造成任意文件写入甚至潜在的代码执行风险。

第二，插件清单 `id` 字段的字符白名单允许仅由点号组成的值，如 `.`、`..`、`...`。由于插件 ID 同时用于命名插件所在的文件夹，这些值可能指向当前目录或父目录，导致路径穿越或插件被安装到非预期位置。

两处问题本质相同：用户可控的路径或路径片段在进入文件系统操作前，缺少“必须落在插件目录内”的语义校验。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-27 08:18 | 修复插件压缩包解压路径穿越：新增 `pluginEntryPath`，拒绝反斜杠和 `..` 路径段 | `b81e0c506` |
| 2026-12-27 08:34 | 修复插件 ID 仅由点号组成的问题：TypeScript 与 Go 同时增加校验 | `7f6a97b9f` |

## 根因分析

### 核心问题：外部输入在文件系统路径边界上未做“目录内”校验

`path.join` 本身不是安全边界函数，它会解析 `.`、`..` 以及平台相关的路径分隔符。插件系统此前依赖字符级正则或直接路径拼接，无法阻止路径穿越。

---

### 问题 1: 压缩包条目名直接拼接到解压目录，导致路径穿越

**文件**: `electron/plugins/pluginManager.ts`、新增 `electron/plugins/entryPath.ts`

**问题**：

在插件安装解压循环中，`localRelativePath` 来自压缩包条目名，是攻击者可控的。原代码直接使用 `path.join` 将其与临时目录拼接：

```typescript
// electron/plugins/pluginManager.ts（修复前）
const localPath = path.join(tempDir, localRelativePath);
```

在 Windows 上，反斜杠是路径分隔符。测试用例明确验证了这一点：

```typescript
expect(path.win32.join('C:\\tmp\\p', '..\\..\\x.txt')).toBe('C:\\x.txt');
```

因此，一个包含 `repo-main/..\..\x.txt` 或 `../x` 等名称的压缩包条目，可以将文件写出插件目录。POSIX 下前向斜杠形式的 `a/../../x` 同样可以逃逸。

**修复**：

新增统一入口函数 `pluginEntryPath`，在拼接前显式拒绝危险名称：

```typescript
// electron/plugins/entryPath.ts
export function pluginEntryPath(
    dir: string,
    name: string,
    p: Pick<typeof path, 'join' | 'relative' | 'isAbsolute'> = path
): string {
    const to = p.join(dir, name);
    const rel = p.relative(dir, to);
    if (name.includes('\\') || name.split('/').includes('..') || p.isAbsolute(rel)) {
        throw new Error(`The plugin's archive has a file name that is not allowed: ${JSON.stringify(name)}`);
    }
    return to;
}
```

`pluginManager.ts` 中的拼接逻辑改为：

```typescript
// electron/plugins/pluginManager.ts（修复后）
const localPath = pluginEntryPath(tempDir, localRelativePath);
```

当压缩包中存在危险条目名时，插件安装会以明确错误终止，而不是继续写入文件。

---

### 问题 2: 插件 ID 允许仅由点号组成，存在目录语义风险

**文件**: `electron/plugins/types.ts`、`server-go/internal/plugins/manifest.go`

**问题**：

插件清单中的 `id` 字段用于命名插件所在文件夹。原校验只限制了字符集，未排除由点号组成、具有目录语义的值。

TypeScript 侧：

```typescript
// electron/plugins/types.ts（修复前）
id: z
    .string()
    .min(1)
    .regex(/^[@a-z0-9-_./]+$/i, 'Plugin ID must be alphanumeric with @, -, _, ., /'),
```

Go 侧：

```go
// server-go/internal/plugins/manifest.go（修复前）
if !ok || !idChars.MatchString(s) {
    return nil, invalid
}
```

正则 `^[@a-z0-9-_./]+$` 允许 `.`、`..`、`...` 等值。在文件系统中，`.` 是当前目录，`..` 是父目录。如果插件 ID 被直接用于 `path.join(pluginsDir, id)` 之类的路径构造，`..` 可能逃逸插件根目录。

**修复**：

TypeScript 侧增加“不能仅由点号组成”的校验：

```typescript
// electron/plugins/types.ts（修复后）
id: z
    .string()
    .min(1)
    .regex(/^[@a-z0-9-_./]+$/i, 'Plugin ID must be alphanumeric with @, -, _, ., /')
    // The id names the plugin's folder.
    .regex(/[^.]/, 'Plugin ID must not be only dots'),
```

Go 侧将 `strings.Trim(s, ".") == ""` 纳入拒绝条件：

```go
// server-go/internal/plugins/manifest.go（修复后）
// The id names the plugin's folder: "." and ".." are none.
if !ok || !idChars.MatchString(s) || strings.Trim(s, ".") == "" {
    return nil, invalid
}
```

该规则确保插件 ID 至少包含一个非点号字符，同时仍允许 `.hidden`、`a.b`、`@s/p` 等合法 ID。

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `b81e0c506` | fix(plugins): a plugin's archive writes only inside its own folder |
| `7f6a97b9f` | fix(plugins): a plugin id made only of dots is not a plugin id |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **任意文件写入/覆盖** | 严重 | 恶意插件压缩包可通过 `../` 或 `..\..\` 逃逸插件目录，写入或覆盖插件目录之外的文件 |
| **代码执行风险** | 严重 | 若覆盖应用关键文件、脚本或用户目录中的可执行文件，可能导致任意代码执行 |
| **插件安装路径混乱** | 高 | 插件 ID 为 `.` 或 `..` 时，可能将插件安装到当前目录或父目录 |
| **跨平台差异放大风险** | 高 | Windows 上将反斜杠解释为路径分隔符，使 ZIP 条目名中的反斜杠成为路径穿越向量 |
| **数据完整性风险** | 中 | 文件覆盖可能破坏用户数据或应用自身文件 |

## 经验教训

### 1. 外部输入落入文件系统路径前，必须做“边界内”校验

`path.join` 不是安全边界函数，它会解析 `..` 和平台路径分隔符。正确做法是在拼接后仍验证目标路径确实位于允许的根目录内，并拒绝危险字符。

**行动项**: 所有文件解压和写入逻辑统一使用类似 `pluginEntryPath` 的安全工具，禁止直接拼接外部输入路径。

### 2. 字符白名单不能替代语义校验

正则 `^[@a-z0-9-_./]+$` 虽然限制了字符集，但仍允许文件系统保留名称 `.` 和 `..`。用于文件系统路径片段的 ID，必须额外排除保留名称和“仅由特殊字符组成”的值。

**行动项**: 对所有插件 ID、文件名、目录名增加语义校验，并建立保留名称拒绝清单。

### 3. 跨平台路径差异需要显式测试

反斜杠在 macOS/Linux 上是普通文件名字符，在 Windows 上是路径分隔符。同一段代码在不同平台的安全行为可能完全不同。路径安全函数必须支持 `path.posix` 和 `path.win32` 的显式测试。

**行动项**: CI 中增加 Windows 平台安全测试矩阵，路径安全测试同时覆盖 POSIX 和 Windows 两种路径模型。

### 4. 客户端与服务端/多语言实现必须保持安全规则一致

插件 ID 校验在 TypeScript 和 Go 两端同时存在。任何一端缺失都可能导致不同入口被绕过。本次修复同步修改两端，但后续需要机制保证一致性。

**行动项**: 为跨语言安全规则建立共享测试向量，修改时必须同时更新 TypeScript 与 Go 实现。

## 预防措施

### 短期

- [ ] 审计 `electron/plugins` 下所有 `path.join` 和 `path.resolve` 调用，处理外部输入的必须改用 `pluginEntryPath`
- [ ] 增加恶意插件压缩包样例的集成测试，覆盖 `../x`、`..\x`、`..\..\x` 等条目名
- [ ] 为 `PluginManifestSchema.id` 增加单元测试，覆盖 `.`、`..`、`...`、`.hidden`、`a.b`、`@s/p` 等输入
- [ ] 检查服务端 Go 插件安装/解压流程是否存在类似的 `path.Join` 路径穿越风险

### 长期

- [ ] 实现统一的 `resolveWithin(base, candidate)` 安全路径工具，全项目统一使用
- [ ] 在 CI 中加入 Windows 运行矩阵，覆盖插件安装与路径安全测试
- [ ] 建立插件安全测试向量集，包含 ZIP 条目名、manifest ID、路径分隔符变体，并在 TypeScript 与 Go 两侧共享
- [ ] 定期审计插件系统中所有外部路径入口：清单字段、压缩包条目、插件资源路径等

## 相关文档

- `electron/plugins/pluginManager.ts` - 插件安装/解压流程，改用 `pluginEntryPath`
- `electron/plugins/entryPath.ts` - 新增安全路径拼接与校验函数
- `electron/plugins/entryPath.test.ts` - 路径穿越与反斜杠条目测试
- `electron/plugins/types.ts` - 插件清单 `id` 字段的 Zod 校验规则
- `server-go/internal/plugins/manifest.go` - 服务端插件清单 `id` 校验
- `server-go/internal/plugins/plugins_test.go` - 服务端插件清单测试