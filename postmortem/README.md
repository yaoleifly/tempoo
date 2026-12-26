# Postmortem 事后分析报告索引

本目录包含从 fix commits 中总结出的事故分析报告。这些报告旨在：

- 记录事故的根因和影响
- 总结修复方案和学到的教训
- 提供预防措施避免类似问题再次发生

## 报告列表

### 最新 100 个 fix commits (2026-01-05 ~ 2026-01-12)

| ID | 标题 | 严重级别 | 时间范围 | 修复数 |
|----|------|---------|---------|--------|
| [PM-001](./001-gemini-attemptcompletion.md) | Gemini AttemptCompletion 工具激活失败 | P1 高 | 01-11 ~ 01-12 | 8 |
| [PM-002](./002-plugin-esbuild-build.md) | Plugin esbuild 生产构建失败 | P1 高 | 01-05 ~ 01-07 | 4 |
| [PM-003](./003-thread-switching-data-leakage.md) | 线程切换数据泄漏 | P0 严重 | 01-09 ~ 01-11 | 4 |
| [PM-004](./004-chat-streaming-retry.md) | Chat 消息流和重试问题 | P1 高 | 01-07 ~ 01-09 | 6 |
| [PM-005](./005-electron-object-destroyed.md) | Electron "Object has been destroyed" 崩溃 | P2 中 | 01-08 ~ 01-11 | 3 |
| [PM-006](./006-plugin-provider-models-race.md) | Plugin Provider Models 竞态条件 | P1 高 | 01-08 ~ 01-09 | 6 |
| [PM-007](./007-gemini-proxy-json-schema.md) | Gemini Proxy JSON Schema 兼容性 | P1 高 | 01-09 | 5 |
| [PM-008](./008-oauth-mcp-connection.md) | OAuth 和 MCP 连接问题 | P1 高 | 01-07 ~ 01-08 | 5 |

### 更早的 fix commits (2025-12-25 ~ 2026-01-04)

| ID | 标题 | 严重级别 | 时间范围 | 修复数 |
|----|------|---------|---------|--------|
| [PM-009](./009-infographic-rendering.md) | Infographic 渲染问题 | P2 中 | 12-31 ~ 01-01 | 25 |
| [PM-010](./010-oauth-mcp-token-management.md) | OAuth/MCP Token 管理问题 | P1 高 | 12-26 ~ 12-27 | 12 |
| [PM-011](./011-theme-system.md) | Theme 主题系统问题 | P2 中 | 12-25 ~ 12-29 | 18 |
| [PM-012](./012-webfetch-websearch-antibot.md) | WebFetch/WebSearch 反爬虫检测 | P1 高 | 12-25 ~ 12-30 | 13 |
| [PM-013](./013-subagent-streaming-persistence.md) | Subagent 流式传输和持久化 | P1 高 | 01-04 | 9 |
| [PM-014](./014-export-functionality.md) | 数据导出功能问题 | P1 高 | 01-03 | 6 |
| [PM-015](./015-skills-auto-selection.md) | Skills 自动选择问题 | P1 高 | 12-31 ~ 01-03 | 7 |

### 更早期的 fix commits (2025-12-09 ~ 2025-12-24)

| ID | 标题 | 严重级别 | 时间范围 | 修复数 |
|----|------|---------|---------|--------|
| [PM-016](./016-artifact-sidebar-preview.md) | Artifact Sidebar/Preview 问题 | P2 中 | 12-15 ~ 12-25 | 20 |
| [PM-017](./017-claude-subscription-oauth.md) | Claude Subscription OAuth 实现 | P1 高 | 12-24 | 9 |
| [PM-018](./018-acp-codex-integration.md) | ACP/Codex 集成问题 | P1 高 | 12-19 ~ 12-20 | 18 |
| [PM-019](./019-streaming-delta-performance.md) | Streaming Delta 性能问题 | P1 高 | 12-17 ~ 12-25 | 12 |
| [PM-020](./020-gallery-masonry-layout.md) | Gallery Masonry 布局问题 | P2 中 | 12-09 ~ 12-10 | 15 |
| [PM-021](./021-thread-sidebar-dom.md) | Thread/Sidebar DOM 管理问题 | P2 中 | 12-10 ~ 12-18 | 14 |
| [PM-022](./022-diff-view-ui.md) | Diff View UI 问题 | P2 中 | 12-21 | 13 |

### 最早期的 fix commits (2025-12-01 ~ 2025-12-08)

| ID | 标题 | 严重级别 | 时间范围 | 修复数 |
|----|------|---------|---------|--------|
| [PM-023](./023-prompt-apps.md) | Prompt Apps 问题 | P1 高 | 12-08 ~ 12-09 | 9 |
| [PM-024](./024-memory-sqlite-vec.md) | Memory/sqlite-vec 问题 | P1 高 | 12-03 ~ 12-05 | 11 |
| [PM-025](./025-chat-scroll-state.md) | Chat 自动滚动和状态问题 | P2 中 | 12-01 ~ 12-08 | 12 |
| [PM-026](./026-build-ci-crossplatform.md) | Build/CI 跨平台问题 | P1 高 | 12-01 ~ 12-07 | 13 |

## 严重级别定义

| 级别 | 定义 | 示例 |
|------|------|------|
| **P0 严重** | 数据安全问题或核心功能完全不可用 | 数据泄漏、全面崩溃、OOM |
| **P1 高** | 主要功能受影响，影响大量用户 | 功能失效、数据丢失 |
| **P2 中** | 功能受损但有 workaround | 非致命错误、UI 问题 |
| **P3 低** | 轻微问题，影响有限 | 视觉问题、边缘情况 |

## 统计概览

### 按问题类型分布

```
竞态条件/并发问题:     ████████████████████████ 11 (PM-003, PM-004, PM-006, PM-008, PM-010, PM-013, PM-019, PM-020, PM-021, PM-023, PM-025)
UI/视觉渲染问题:       ████████████████████     10 (PM-009, PM-011, PM-014, PM-015, PM-016, PM-020, PM-021, PM-022, PM-023, PM-025)
API/SDK 兼容性:        ██████████               5 (PM-002, PM-007, PM-012, PM-017, PM-018)
原生模块/构建问题:     ████████                 4 (PM-002, PM-024, PM-026)
架构理解错误:          ██████                   3 (PM-001, PM-008, PM-018)
资源生命周期管理:      ████                     2 (PM-005, PM-016)
流式传输问题:          ████                     2 (PM-013, PM-019)
```

### 按严重级别分布

```
P0 严重:  █             1 (PM-003)
P1 高:    ██████████████████████████████████████ 18 (PM-001, PM-002, PM-004, PM-006, PM-007, PM-008, PM-010, PM-012, PM-013, PM-014, PM-015, PM-017, PM-018, PM-019, PM-023, PM-024, PM-026)
P2 中:    ██████████████ 7 (PM-005, PM-009, PM-011, PM-016, PM-020, PM-021, PM-022, PM-025)
```

### 涉及的主要文件

| 文件 | 涉及的 Postmortem |
|------|-------------------|
| `electron/server.ts` | PM-001, PM-004, PM-006, PM-007, PM-013, PM-014, PM-015, PM-017, PM-019 |
| `src/pages/Chat.tsx` | PM-003, PM-004, PM-019 |
| `src/components/ChatLayout.tsx` | PM-003, PM-004, PM-013, PM-021 |
| `electron/plugins/` | PM-002, PM-005, PM-006, PM-008, PM-010 |
| `electron/tools/webSearch.ts` | PM-005, PM-012 |
| `electron/tools/webFetch.ts` | PM-012 |
| `electron/mcp-client.ts` | PM-008, PM-010 |
| `src/themes/` | PM-011 |
| `src/components/ai-elements/infographic-block.tsx` | PM-009 |
| `electron/skills/skillsManager.ts` | PM-015 |
| `electron/database-sqlite.ts` | PM-014, PM-015, PM-020 |
| `src/components/artifacts/` | PM-016 |
| `electron/acp/` | PM-018 |
| `src/components/gallery/` | PM-020 |
| `src/components/sidebar/` | PM-021 |
| `src/components/diff/` | PM-022 |
| `src/pages/PromptApps/` | PM-023 |
| `electron/memory/` | PM-024 |
| `electron/build/` | PM-026 |
| `.github/workflows/` | PM-026 |

## 关键教训总结

### 1. 并发和状态管理

- **避免全局状态**：使用 `AsyncLocalStorage` 或请求级别的上下文传递
- **乐观 UI 需要保护**：防止后台同步覆盖进行中的更新
- **读-改-写需要原子性**：使用互斥锁或事务
- **总是更新累加器，只过滤 UI 更新**：后台数据应继续更新

### 2. API 和 SDK 集成

- **测试边缘配置**：验证 SDK 与自定义端点、代理的兼容性
- **了解 API 限制**：不同提供商的支持能力差异（如 JSON Schema）
- **防御性处理输入**：预处理可能不兼容的数据
- **AI 输出需要宽松验证**：使用模糊匹配和标准化

### 3. 资源生命周期

- **Electron 窗口检查**：访问 `BrowserWindow` 前检查 `isDestroyed()`
- **HTTP 服务器清理**：销毁 socket 连接后再关闭服务器
- **异步操作超时**：为所有网络操作设置合理的超时
- **离屏窗口优于隐藏窗口**：避免触发反爬虫检测

### 4. React 最佳实践

- **稳定的 useEffect 依赖**：避免使用对象/数组引用
- **避免自引用依赖**：效果内设置的状态不应在依赖数组中
- **谨慎使用 key**：不要用 key 强制重新挂载
- **事件处理器中避免异步数据库调用**：直接使用事件数据

### 5. 数据处理

- **只查询需要的数据**：避免加载完整消息导致 OOM
- **备份应该完整**：不要为"安全"而脱敏导出数据
- **大数据需要特殊处理**：base64 图片需要剥离或流式处理
- **标准化平台差异**：CRLF 行尾应该在文件读取时处理

### 6. 开发流程

- **理解再修复**：避免盲目尝试，先理解根因
- **测试生产构建**：开发环境正常不代表生产环境正常
- **添加调试日志**：关键流程需要可观测性
- **快速回滚是正确的策略**：问题变更应优先回滚

### 7. 第三方集成

- **逆向工程需谨慎**：API 集成需要深入了解隐式验证机制
- **研究现有实现**：集成前研究已有的开源实现（如 opencode-anthropic-auth）
- **简单优于复杂**：优先采用简单、经过验证的方法

### 8. 虚拟化和布局

- **虚拟列表特殊处理**：sticky 定位、宽度计算需要额外处理
- **CSS 布局算法**：理解 columns vs grid 的排列差异
- **数学公式验证**：宽高比等简单公式也需要验证

### 9. 原生模块和跨平台构建

- **架构隔离**：pnpm 缓存 key 必须包含架构信息
- **打包后路径**：原生模块在打包后需要自定义路径解析
- **平台命名差异**：darwin/arm64 vs macos/aarch64 等命名不一致
- **环境变量注入**：打包应用无法访问运行时环境变量，需构建时注入

### 10. React 异步状态

- **使用 ref 追踪最新状态**：事件处理器中的异步回调可能读到过期状态
- **StrictMode 双重调用**：setState 回调中的副作用会被执行两次
- **稳定的 key**：避免使用可能变化的值作为 React key

## 推荐行动项

### 短期（1-2 周）

- [ ] 审查所有全局状态的并发安全性
- [ ] 为关键功能添加集成测试
- [ ] 创建 Electron 最佳实践文档
- [ ] 添加生产构建的自动化测试
- [ ] 实现数据库查询的列选择最佳实践

### 中期（1 个月）

- [ ] 实现通用的数据库操作锁机制
- [ ] 建立 AI 提供商兼容性测试套件
- [ ] 重构为统一的设置管理服务
- [ ] 添加资源泄漏检测
- [ ] 建立反爬虫检测知识库

### 长期（季度）

- [ ] 建立完整的 E2E 测试覆盖
- [ ] 实现可观测性平台（日志、指标、追踪）
- [ ] 创建架构文档和设计模式库
- [ ] 建立组件视觉测试基础设施

## 如何使用这些报告

1. **新功能开发**：参考相关报告中的"经验教训"避免类似问题
2. **Code Review**：使用报告中的检查清单审查代码
3. **Onboarding**：作为新成员了解常见陷阱的资料
4. **事故处理**：作为模板编写新的事后分析报告

## 自动化工作流

### Pre-release 检查 (postmortem-check.yml)

在发布新版本前，自动分析即将发布的 commits，检查是否可能触发已知的 postmortem 问题。**如果检测到问题，会自动调用 Claude Code CLI 进行修复。**

**触发方式**：
- 手动触发：指定 base_ref、head_ref 和 auto_fix 选项
- PR 触发：自动检查 PR 中的 commits

**工作原理**：
1. 加载所有现有 postmortem 报告
2. 分析 commits 涉及的文件和模式
3. 使用 Claude AI 检测是否可能重现已知问题
4. **如有问题，自动调用 Claude Code CLI 进行修复**
5. 修复后自动创建 PR

```
检测到问题 → Claude Code CLI 读取 postmortem → 自动修复 → 创建 PR
```

```bash
# 手动运行检查
ANTHROPIC_API_KEY=xxx npx tsx scripts/postmortem-check.ts v0.0.200 HEAD

# 使用 dry-run 模式测试
npx tsx scripts/postmortem-check.ts v0.0.200 HEAD --dry-run
```

### Post-release 生成 (postmortem-generate.yml)

在发布新版本后，自动分析该版本的 fix commits 并生成新的 postmortem 报告。

**触发方式**：
- Release 发布后自动触发
- 手动触发：指定版本范围

**工作原理**：
1. 获取版本范围内的所有 fix commits
2. 使用 Claude AI 将 commits 分组为事故类别
3. 为每个类别生成详细的 postmortem 报告
4. 创建 PR 将报告合并到主分支

```bash
# 手动生成报告
ANTHROPIC_API_KEY=xxx npx tsx scripts/postmortem-generate.ts v0.0.200 v0.0.205
```

## 贡献指南

当遇到需要多个 commits 修复的 bug 时，考虑编写 postmortem：

1. 复制模板（任意现有报告）
2. 填写事故信息、时间线、根因分析
3. 总结修复方案和经验教训
4. 添加到本索引

---

*最后更新: 2026-12-25*
*报告总数: 340*
*覆盖 commits: ~400+*
