# Postmortem: SQLite 数据库写锁与外键完整性修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-771 |
| **严重级别** | P1 - 高 (数据完整性与多进程并发问题) |
| **影响范围** | 所有同时使用 Node (Electron) 与 Go 服务端访问同一 SQLite 数据库的用户；删除聊天、写入事务、旧数据库升级等路径 |
| **发生时间** | 2026-12-29 |
| **持续时间** | 约 0 小时（两个修复提交在同一时间完成） |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故涉及 SQLite 数据库在**多进程共享同一数据库文件**场景下的三个严重问题，分别影响**写事务并发安全性**、**删除操作的数据完整性**以及**旧数据库迁移后的列完整性**。

1. **Node 端写事务未在开启时获取写锁**：`better-sqlite3` 的 `transaction()` 默认开启 `DEFERRED` 事务。事务执行初期先读后写时，写锁会推迟到第一次写入时才尝试升级。若此时 Go 服务端等其他进程在同一数据库上已经持有写锁或抢先写入，Node 端事务会抛出 `SQLITE_BUSY`，导致写入失败。影响范围包括重建全文索引、同步画廊缓存、固定聊天到侧边栏、删除/恢复线程、插入消息等众多写操作。

2. **Go 连接池的外键约束被临时关闭后污染连接池**：部分 Go 代码在连接上手动执行 `PRAGMA foreign_keys = ON`，完成删除后通过 `defer` 执行 `PRAGMA foreign_keys = OFF` 再归还连接。这导致连接池中一部分连接的外键约束处于关闭状态。当后续删除聊天（`chat_threads`）的操作落在这些连接上时，`chat_messages`、`gallery_images`、`messages_fts`、`usage_records`、`agent_missions` 等依赖外键级联删除的子表数据不会被清除，从而产生大量孤儿行。

3. **旧版 `providers` 表重建迁移顺序错误**：为移除 `providers.type` 的旧 `CHECK` 约束，系统会复制原表并重建。该迁移原先被放在多个 `ALTER TABLE providers ADD COLUMN ...` 之后执行，复制时只保留表的最初几列，导致旧数据库在升级后丢失后来新增的 `api_format`、`image_generation_mode`、`acp_command` 等列，破坏自定义 Provider 配置。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-29 03:28:07 | 修复 Node 端写事务改取即时写锁，并将旧 `providers` 表重建迁移调整到新增列之前 | `dedcebe60` |
| 2026-12-29 03:28:07 | 修复 Go 连接池外键约束关闭问题，删除聊天时级联清理子表数据 | `4782027f5` |

## 根因分析

### 问题 1: Node 端事务使用 DEFERRED 模式，多进程并发写入时升级写锁失败

**文件**: `electron/database-sqlite.ts`

**问题**：`better-sqlite3` 的 `transaction(fn)` 默认创建 `DEFERRED` 事务。`DEFERRED` 事务在开始时不获取任何锁，只有在第一次实际写入时才尝试获取写锁。如果事务中先有 `SELECT` 读取，之后再进行 `UPDATE`/`INSERT`，锁升级期间另一个进程可能已经写入，SQLite 会直接返回 `SQLITE_BUSY`，而不会等待 `busy_timeout`。在本系统中 Node 端和 Go 服务端共享同一个 SQLite 文件，写入竞争明显。

```typescript
// 问题代码
this.sqlite.transaction(() => {
    // ... 先读后写
})();
```

```typescript
// 修复代码
this.sqlite.transaction(() => {
    // ... 先读后写
}).immediate();
```

**修复**：将所有写事务改为 `.immediate()`，即使用 `BEGIN IMMEDIATE` 在事务一开始就获取写锁，避免先读后写时的锁升级竞争。同时在 `electron/database-sqlite.immediate.etest.ts` 中新增测试：

- 模拟第二个独立连接在 Node 事务首次读取后尝试写入，验证 Node 事务仍能成功写入。
- 静态检查所有 `.transaction(` 调用是否匹配 `.immediate(`，确保服务端没有遗漏的 `DEFERRED` 事务。

### 问题 2: 旧 `providers` 表重建迁移在新增列之后执行，导致列丢失

**文件**: `electron/database-sqlite.ts`

**问题**：`migrateProvidersTableRemoveTypeConstraint()` 通过复制表并重建来移除旧的 `CHECK` 约束。该迁移原先位于多个 `ALTER TABLE providers ADD COLUMN ...` 之后。重建时只复制原始列，已经添加的后续列会被丢弃。

```typescript
// 问题代码
this.createFtsTable();

// Migration: Remove CHECK constraint from providers.type to allow any provider type
// This replaces the old deepseek/copilot specific migrations
this.migrateProvidersTableRemoveTypeConstraint();

// Custom image services may submit a task first and require status polling.
// Run this after the legacy table recreation above so the column cannot be
// dropped during that one-time migration.
try {
    this.sqlite.exec("ALTER TABLE providers ADD COLUMN image_generation_mode TEXT DEFAULT 'sync'");
} catch {}
```

**修复**：将该迁移移到所有新增列语句之前，使表重建完成后再由后续幂等的 `ALTER TABLE ADD COLUMN` 重新补充所有列。

```typescript
// 修复代码
this.sqlite.exec('ALTER TABLE workspaces ADD COLUMN is_session INTEGER NOT NULL DEFAULT 0');

// Migration: Remove CHECK constraint from providers.type to allow any provider type
// This replaces the old deepseek/copilot specific migrations. It copies
// the table with its first columns only, so it goes before every column
// added below.
this.migrateProvidersTableRemoveTypeConstraint();

// Migration: Add api_version column to providers for Azure OpenAI
try {
    this.sqlite.exec('ALTER TABLE providers ADD COLUMN api_version TEXT');
} catch {}
```

### 问题 3: Go 连接池外键约束被按需关闭，删除操作产生孤儿行

**文件**: `server-go/internal/store/store.go`、`server-go/internal/activity/control.go`、`server-go/internal/dataimport/dataimport.go`、`server-go/internal/memories/writes.go`、`server-go/internal/promptapps/promptapps.go` 等

**问题**：Go 侧 SQLite 连接池中的连接默认没有开启外键约束。原先部分代码在删除前临时执行 `PRAGMA foreign_keys = ON`，并通过 `defer` 在函数返回后执行 `PRAGMA foreign_keys = OFF`。一旦连接被归还连接池，后续从池中取出该连接的删除操作就在外键关闭状态下执行，导致 `ON DELETE CASCADE` / `ON DELETE SET NULL` 失效。

```go
// 问题代码（多个文件中反复出现）
conn, _ := db.Conn(ctx)
defer conn.Close()

if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
    return err
}
defer conn.ExecContext(context.Background(), `PRAGMA foreign_keys = OFF`) //nolint:errcheck

if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
    return err
}
```

```go
// 修复代码
conn, _ := db.Conn(ctx)
defer conn.Close()

// PRAGMA foreign_keys = ON/OFF 块已完全移除
if _, err := conn.ExecContext(ctx, `BEGIN IMMEDIATE`); err != nil {
    return err
}
```

**修复**：在 DSN 连接字符串中统一加入 `_pragma=foreign_keys(1)`，使连接池中的每一条连接从建立之初就开启外键约束。同时移除所有手动 `ON`/`OFF` 逻辑，确保任何连接归还后仍保持外键开启。

```go
// 修复前 DSN
"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=cache_size(-" + strconv.Itoa(CacheKiB) + ")&_txlock=immediate&_timefmt=sqlite"

// 修复后 DSN
"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)&_pragma=cache_size(-" + strconv.Itoa(CacheKiB) + ")&_txlock=immediate&_timefmt=sqlite"
```

同时，Go 侧 bot 删除线程的路径从原来的手动删除 `chat_messages` 和 `chat_threads`，改为调用统一的 `threadshttp.DeleteThreadForGood(ctx, db, threadID)`，依赖完整的外键级联来清理 `gallery_images`、`messages_fts`、`agent_missions`、`usage_records` 等关联表。

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `dedcebe60` | 将 Node 侧写事务改为 `BEGIN IMMEDIATE` 即刻获取写锁；调整旧 `providers` 表重建迁移到新增列之前，避免迁移后丢失列 |
| `4782027f5` | 在 Go 连接字符串中统一开启 `foreign_keys(1)`，移除连接池中临时的 `PRAGMA foreign_keys = ON/OFF`，删除聊天时通过外键级联清理所有子表数据 |

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **写事务失败** | 严重 | 多进程并发写入时，Node 端可能抛出 `SQLITE_BUSY`，并导致消息插入、线程固定、FTS 重建等操作失败 |
| **已删除聊天残留数据** | 严重 | 聊天被删除后，其 `gallery_images`、`messages_fts`、`usage_records`、`agent_missions` 等行仍留在数据库中，造成存储泄漏与数据污染 |
| **旧库升级丢失列** | 高 | 旧版 `providers` 表升级后可能缺少 `api_format`、`image_generation_mode`、`acp_command` 等列，导致 Azure OpenAI、自定义图像服务等配置失效 |
| **删除行为不一致** | 中 | Bot 删除线程路径未走统一级联删除入口，不同删除路径产生不同结果，导致数据残留难以追踪 |
| **测试覆盖率缺口** | 中 | 此前缺少针对多进程写锁竞争、连接池外键状态、旧库迁移完整性等的回归测试 |

## 经验教训

### 1. SQLite 多进程共享数据库时，写事务必须使用 `BEGIN IMMEDIATE`

在单文件多进程场景下，`DEFERRED` 事务的先读后写模式会导致锁升级竞争和不可恢复的 `SQLITE_BUSY`。所有会发生写入的事务都应在事务开始时就获取写锁。

**行动项**: 对 Node 侧所有 `this.sqlite.transaction(...)` 调用进行审查，建立 lint 或测试规则，要求写事务必须使用 `.immediate()`。

### 2. 数据库连接的连接级 PRAGMA 必须集中管理，不能在使用处临时开关

`PRAGMA foreign_keys` 是连接级设置。在使用处 `ON` 后再 `OFF` 归还连接，会污染连接池，使后续操作在错误配置下运行。连接级配置应统一在 DSN 中设置，并保持稳定。

**行动项**: 审查所有 Go 代码中对 `PRAGMA foreign_keys` 的临时修改，禁止任何代码在运行期关闭外键；新增测试确保连接池中每条连接的外键状态始终为开启。

### 3. 表重建迁移的顺序至关重要

通过复制表来修改约束的迁移会清空后续新增列。此类迁移必须放在所有对应表的 `ADD COLUMN` 之前，并确保后续列添加是幂等的。

**行动项**: 建立迁移顺序规范：表重建类迁移必须位于该表所有增量列迁移之前；对迁移结果增加集成测试，覆盖从极旧版本数据库升级的路径。

### 4. 删除路径应统一，依赖外键约束或统一 API

手动拼写删除语句容易遗漏子表，且依赖调用方对数据库状态的理解。统一删除入口可降低漏删和孤儿行风险。

**行动项**: 所有聊天删除路径统一调用 `threadshttp.DeleteThreadForGood`，并补充测试验证关联子表数据全部被清理。

## 预防措施

### 短期

- [ ] 在 Go 连接池中新增健康检查，验证每条连接的 `PRAGMA foreign_keys` 始终为 `1`
- [ ] 新增 Node 端 `.immediate()` 使用情况的静态检查测试，防止新增 `DEFERRED` 写事务
- [ ] 对所有 SQLite 表重建迁移排序进行审查，确保不晚于后续列新增
- [ ] 回归测试旧版本数据库升级后 `providers` 表结构完整性

### 长期

- [ ] 将 SQLite 连接级 PRAGMA（`foreign_keys`、`busy_timeout`、`journal_mode` 等）统一收敛到 DSN 配置，禁止业务代码手动修改
- [ ] 统一所有聊天、线程删除 API，所有调用方必须经过同一个删除服务
- [ ] 建立 SQLite 多进程写入争用监控，及时发现 `SQLITE_BUSY` 等异常
- [ ] 增加 E2E 测试覆盖“Node 写入 + Go 删除”“Go 删除 + Node 读取”等多进程交叉场景

## 相关文档

- `electron/database-sqlite.ts` - Node 端 SQLite 核心数据库服务，写事务和迁移顺序修改
- `electron/database-sqlite.immediate.etest.ts` - 新增多进程写锁及迁移顺序测试
- `electron/dedupeReplies.ts` / `electron/dedupeReplies.test.ts` - 去重回复相关事务及测试适配
- `electron/live-translate.ts` - 实时翻译相关事务 `.immediate()` 调整
- `electron/memory-service.ts` - 记忆服务相关事务 `.immediate()` 调整
- `electron/references/teamTimeClues.ts` / `temporalIndex.ts` / `timeClues.ts` - 引用与时间索引相关事务 `.immediate()` 调整
- `electron/services/activityStore.ts` - 活动存储相关事务 `.immediate()` 调整
- `electron/team/invite-revoke.test.ts` / `team/service.ts` - 团队邀请撤销相关事务调整
- `server-go/internal/schema/schema_test.go` / `schema/tables.go` - Go 侧 schema 及测试，外键约束配置背景
- `server-go/internal/store/store.go` - Go 侧 SQLite 连接字符串统一加入 `foreign_keys(1)`
- `server-go/internal/store/foreignkeys_test.go` - 新增连接池外键状态测试
- `server-go/internal/activity/control.go` - 移除活动表中临时外键 ON/OFF 逻辑
- `server-go/internal/bots/registry.go` - 更新 bot 删除逻辑注释，依赖外键级联
- `server-go/internal/bots/room_errors_test.go` - 新增 bot 房间删除后全部子表行清理测试
- `server-go/internal/dataimport/dataimport.go` - 移除数据导入写事务中外键临时开关
- `server-go/internal/memories/writes.go` - 移除记忆写事务中外键临时开关
- `server-go/internal/promptapps/promptapps.go` - 移除 prompt apps 删除中外键临时开关
- `server-go/internal/server/bots.go` - bot 线程删除改为统一入口
- `server-go/internal/server/bots_delete_test.go` - 新增 bot 线程删除子表清理测试
- `server-go/internal/threadshttp/b31.go` / `threadshttp.go` / `g22_test.go` - 统一线程删除 API 及测试
- `server-go/internal/workspaces/workspaces.go` - 工作区删除路径改造，依赖外键级联