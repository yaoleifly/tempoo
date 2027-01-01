# RFC: Board Autopilot & Verify-Keep Runs（确定性验证与无人值守迭代引擎）

> **状态**：Draft（待定稿，定稿前不改业务代码）
> **基线版本**：`origin/main` (`v0.4.3188`, Go-first `server-go/` + 桌面 `desktop-native/` Go/Mygo + `ios-native/` + `android-native/`)
> **关联文档**：`docs/board.md`、`docs/legion.md`、`docs/lead.md`、`docs/swarm.md`
> **参考来源**：`karpathy/autoresearch@2a70301`（`spawn.sh` / `program.md` / `constants.py` / `prepare.py` / `train.py` / `.gitignore`）、Software Factory 实时战报交互形态，以及 Alma Discord 与 GitHub（`yetone/alma` & `yetone/alma-releases`）社区真实反馈。

---

## 1. 背景与核心判断

### 1.1 为什么不做「Lab」，而要做进「Boards + Goal」？
Karpathy 在 `karpathy/autoresearch@2a70301` 里展示的并不是一个「ML 训模型工具」，而是一套极度克制、通用性极强的**无人值守代码进化架构**：
1. **不可篡改裁判 vs. 可编辑沙盒**（`constants.py` + `prepare.py` vs. `train.py`）
2. **快速失败 + 结构化尾标 + 日志隔离防上下文爆炸**（`> run.log 2>&1` + `grep`）
3. **Git 即搜索树 + 简洁度准则**（`改代码 → commit → 限时验证 → 变好/过检则 Keep，变差/崩溃则自动 Undo`）
4. **零摩擦多 Worker 并行运行时**（Worktree 隔离 + 共享环境软链 `.venv` + 独立资源环境变量 + 看门狗防停机 + 保留分支供晨间 Review）
5. **一屏看懂昨夜成果的战报叙事**（KPI 摘要 + 尝试方格热力阵 + 演进曲线 + `Next / Trying / Kept` 三列流 + Replay）

但调研 Alma 的 Discord 服务器和 GitHub Issues 后，两个事实非常明确：
- **Alma 的核心用户是软件构建者（Builders）**，几乎没人用 Alma 训大模型（Discord 搜索 `karpathy` 为 0 条）。他们每天用 Alma 驱动 Claude Code / Codex / pi / omp / Agy / OpenCode 在 Mac、Windows/WSL2、远端 Linux 上写代码、修 Bug、推性能、清 Backlog，并习惯用手机远程盯盘和收菜。
- **社区对“再多造新概念”已有明显抵触**（如 `yetone/alma#13` 吐槽军团名词太中二难学、`#1141` 吐槽进度分散、`Single boy` 呼吁把看板与军团打通），同时对**确定性验收流转、自动打回/回退、通宵防卡死、单轮超时止损、原生 Worktree 联动、多账号/多机分摊、一眼看清演变脉络**的呼声极高：

| 社区真实痛点（一手来源） | 本 RFC 的原生解法 |
|---|---|
| `#765` 看板缺少确定性状态机流转（执行完自动验收、不通过自动打回、超轮次熔断） | **Verify Harness（宿主侧确定性验收状态机）** |
| `#991` Agent 同上下文自检存在确认偏误，需要独立零上下文 Review Gate | **可选 Zero-Context Review Gate**（过编译/测试后才触发） |
| `#438` / `PM-520` / `PM-609` 凌晨弹窗卡死 6 小时 / 电脑休眠 / 静默停机无人叫醒 | **Autopilot 看门狗**（Herdr 精确状态机 + 防休眠 + 会话权限策略 + 崩溃自动拉起） |
| `#780` 单个 worker 死循环烧 24 分钟 token，缺 per-member busy 超时止损 | **单轮耗时预算 `attemptTimeout`**（超时自动 `hc interrupt` 止损） |
| `#1025` `herdr follow` 45 分钟叫醒主对话 20 次全说“不用管”，白烧预算且扰民 | **安静聚合通知 + 仅大事推送**（晨报 / 突破 / 真卡死才推手机） |
| Discord `"yy"` 看板与统筹派活选不了新建/复用 Worktree 与基线分支 | **卡片/看板级原生 Worktree + `.alma/worktree.json` 软链与隔离环境变量** |
| `#220` / `#867` / Discord `taliove` 希望多路 worker 落到 WSL2 / 多台电脑 / 多 CLI 账号 | **Parallel Tracks 调度器**（结合 `herdr-remote` + `accounts` + `quotas` + `sysinfo` GPU 探测） |
| `#1100` / Discord `hanley` / `koohoko` 看板写死 4 个 Agent，不能用其他 CLI 或 Alma 自身/ACP | **解绑 Agent 白名单**（支持全部已装 Herdr CLI + ACP Provider + Alma Harness） |
| `#252` / `#1063` / Discord `毛丁` 看不到运行中工具进度、看不出分支来源与项目演变脉络 | **三端原生「Runs 战报与脉络」视图**（尝试热力阵 + 演进曲线 + `Next/Trying/Kept` + Diff 溯源） |
| `#13` / Discord `Single boy` 军团太中二、与看板割裂 | **Legion 增加标准工程术语模式 + 看板卡片可直接交给 Squad / Race 复用本引擎** |

### 1.2 设计原则
1. **零新一级孤岛**：不新增 `Lab` / `Factory` 一级导航。所有能力原生融入 **Boards（看板）** 与 **Chat Goal（会话目标）**，并被 **Legion（`Race` 阵型）** 复用。
2. **宿主裁决，零信任自报（Separation of Authority）**：Agent 只负责提假设和改代码；**范围守卫（Frozen Guard）、验证命令执行、指标解析、Keep/Undo Git 操作、超时强杀、预算熔断** 全部由 Alma Go 服务端确定性执行。
3. **Go-First、零闲置唤醒 Node**：核心引擎落户 `server-go/internal/autopilot/`，与 `server-go/internal/board/`（G162）紧耦合运行，遵循 Alma 既有的「Node 闲置不唤醒」「桌面/移动端零空转重绘」性能纪律。
4. **Skill-First，零新增内置 AI Tool**：遵守 `CLAUDE.md`，不新增内置工具；Agent 通过现有文件/终端能力改代码，宿主在回合 settle 时自动触发验收，同时提供极简 CLI（`alma board check` / `alma board next`）供高级 Agent 主动交卷或登记后续思路。
5. **界面轻巧平静**：遵循设置页偏好——默认只展示最常用的 2~3 项（验证命令、自动迭代开关、并发数），其余（冻结路径、指标正则、审稿模型、预算上限、同步策略）全部折叠进 `Advanced`。

### 1.3 明确的非目标（Non-Goals）
- **不做分布式训练框架**：不管理多机 PyTorch DDP / NCCL 通信，仅做「每 Worker 独立 Worktree + 独立资源环境变量（端口 / `CUDA_VISIBLE_DEVICES`）+ 共享文本账本」。
- **不自动静默推送 `main`**：Autopilot 的所有保留改动都停留在独立分支（`alma/run/<cardId>/<track>`），天亮后由用户一键点 **Land / Merge** 或 **Open PR** 验收合入（除非用户显式勾选且属于自己本地分支策略）。
- **不引入假遥测**：所有指标、进度、曲线 100% 源自真实命令输出、Git Commit 与 Herdr 实时状态，未连接或无数据时诚实呈现空态。

---

## 2. 四大构建者核心场景（User Journeys）

### 场景 A：日常清 Backlog（Pass/Fail 确定性交付——90% 用户第一天就会用）
- 用户在项目看板放 6 张任务卡（或同步 GitHub/Gitea Issues），在看板设置里勾选自动探测到的验证命令 `go test ./...`（可选再勾「独立审查」），打开 `Worktree` 和 `Autopilot`。
- 睡前把看板并行数设为 3。Alma 为每张卡建独立 Worktree，拉起 Agent 开干；回合结束时 Alma 自动跑 `go test ./...`：
  - **通过** → 保留 Commit，若开了独立审查则触发只读盲审，通过后卡片自动进入 `Review` 并附带验证绿标与 Diff 摘要；
  - **失败** → 自动截出精简失败摘要打回同一卡片继续修（最多 `maxAttempts` 轮，超限或连续卡死则停在 `Needs you` 推手机通知）。
- 早上醒来，6 张卡全绿停在 `Review`，点开直接 Merge。

### 场景 B：持续打磨 / 量化目标冲刺（通用版 `autoresearch`）
- 用户想把一个具体指标压下去或拉上去：
  - 例 1：`failing tests 47 → 0`（大重构后清零所有失败单测）
  - 例 2：`BenchmarkChatRender ns/op` 越低越好（通宵做 Alma 渲染性能优化）
  - 例 3：`bundle size KB` 越低越好 / `eval pass_rate` 越高越好
- 在卡片或会话 **Goal** 里填入验证命令 + 指标提取规则 + 预算（如 `6h` 或 `30 次尝试` 或 `$10`），开启 **Keep good, undo bad**。
- Agent 每改一轮，Alma 校验未篡改冻结的测试/基准文件 → 限时跑基准 → 变好则 **Keep** 推进分支，变差/崩溃/超时则把现场存成轻量 Git ref 后自动 `git reset --hard` 回退（**Undone**），并自动驱动下一轮探索。

### 场景 C：多路并发探索 / 赛马（Parallel Tracks）
- 面对棘手难题（架构重构、顽固并发 Bug、性能瓶颈），用户在一张卡片上选 **3 Tracks**：
  - Track 1：Claude Opus（本机 Mac · 账号 A）
  - Track 2：Codex（本机 Mac · 账号 B，避免撞单账号 5h 额度墙）
  - Track 3：Agy / OpenCode（WSL2 或远端 Linux 机器）
- 3 条线各自在独立 Worktree 跑，共享一份只读的 **Shared Attempt Ledger**（彼此知道谁试通了什么、哪些死胡同别再踩）；可选开启 **Evolve（优胜同步）** 让落后线在发现大突破时自动基于当前 SOTA 继续叠代。天亮在 `Kept` 里挑最好的一条一键 Merge，其余一键清理 Worktree。

### 场景 D：极客 ML 调参（100% 兼容 Karpathy `autoresearch`）
- 用户在 `autoresearch` 仓库运行 `alma board import-program program.md`（或通过内置 Skill 一键解析），自动生成对应配置：
  - `mutable: ["train.py"]`、`frozen: ["constants.py", "prepare.py"]`
  - `verify.cmd: "uv run train.py"`、`metric: { pattern: "^val_bpb:\\s*([0-9.]+)", direction: "lower" }`
  - `tracks: 4`、`env: { CUDA_VISIBLE_DEVICES: "${TRACK_INDEX}" }`、`.alma/worktree.json` 中 `symlinks: [".venv"]`
- **零 ML 概念污染主界面，同时对 ML 玩家开箱超越原版 `spawn.sh`。**

---

## 3. 总体架构（Go-First 零 Node 唤醒）

```mermaid
flowchart TB
    subgraph Clients["三端原生客户端 (Zero Idle Rebuild)"]
        Desk["Desktop (Go + Mygo)<br/>bd_page.go / bd_runs.go / hdc_bars.go"]
        IOS["iOS (SwiftUI)<br/>BoardsView / BoardRunsView / AgentGoal"]
        And["Android (Compose)<br/>BoardsView / BoardRunsView / AgentGoal"]
    end

    subgraph GoServer["server-go (Node-less 核心)"]
        BoardSvc["internal/board<br/>Board / Card / ProjectSync"]
        AutoEng["internal/autopilot (新增)<br/>State Machine / Watchdog / Shared Ledger"]
        Harness["Verify Harness (宿主侧)<br/>Scope Guard / Exec / Metric Parser / Git Keep-Undo"]
        RevGate["Zero-Context Review Gate<br/>(独立模型/只读Agent盲审)"]
        ResMgr["调度底座 (复用+扩展)<br/>herdr/worktree + accounts + quotas + sysinfo(GPU)"]
        Push["internal/mobilepush<br/>晨报 & 异常聚合推送"]
    end

    subgraph Runners["执行运行时 (本机 / WSL2 / 远端机器)"]
        HC["Herdr Core (Claude / Codex / pi / omp / agy / opencode ...)"]
        ACP["ACP Providers (dsh-acp / custom)"]
        AlmaH["Alma Native Harness"]
    end

    subgraph Store["本地持久化与 Git 仓库"]
        BJSON["boards.json & .alma/boards.json"]
        RunLog["boards/<bid>/runs/<cid>/attempts.jsonl + logs/"]
        GitWT["Git Worktrees + refs/alma/attempts/<cid>/<n>"]
    end

    Clients <-->|"REST /api/boards/* + WS board_changed / board_run_changed"| BoardSvc
    BoardSvc <--> AutoEng
    AutoEng --> Harness
    AutoEng --> RevGate
    AutoEng --> ResMgr
    AutoEng --> Push
    ResMgr --> Runners
    Harness --> GitWT
    AutoEng --> RunLog
    BoardSvc --> BJSON
```

### 3.1 为什么放在 `server-go/internal/autopilot/` 并由 `board` 编排？
- `origin/main` 的 Board（`server-go/internal/board/`）、Swarm（`server-go/internal/swarm/`）、Lead（`server-go/internal/lead/`）、Legion（`server-go/internal/legion/`）均已迁移到 Go，Node 仅按需冷启动。
- 将 Autopilot 引擎设计为独立无循环依赖的纯 Go 包 `server-go/internal/autopilot/`：
  - `core.go`：零 I/O 纯函数状态机（评分比较、简洁度评估、熔断判定、Shared Ledger 渲染、预算计算、指标解析）——100% 单元测试覆盖；
  - `gitops.go`：Worktree 创建/共享软链、Scope Guard（`git diff` 白名单/冻结校验）、原子 Commit / Ref 归档 / `git reset --hard`；
  - `harness.go`：跨平台进程组限时执行（本机 / WSL / 远端 `hc` 机上执行）、日志落盘截断、内置解析器；
  - `review.go`：零上下文 Review Gate 调度（复用 `server-go` LLM / ACP 轻量调用）；
  - `service.go`：多路 Track 生命周期、看门狗（单轮忙超时 `interrupt` + 空闲 `nudge` + 崩溃 `revive`）、账号/额度感知分配、晨报聚合推送。
- **Chat Goal 复用**：单个 Herdr 会话或 Alma 会话开启带 `VerifySpec` 的 Goal 时，底层复用同一个 `autopilot.Run`（表现为一条 1-Track 的单卡隐式 Run），桌面/手机 Goal 芯片展开即享同等 Attempt Strip 与 Diff 溯源能力！

---

## 4. 数据模型与持久化规范（向后兼容）

### 4.1 扩展现有 `Board` 与 `Card`（`server-go/internal/board/board.go`）

> **团队共享边界原则**：`.alma/boards.json`（通过 Git 共享给团队的看板定义）**只存声明式配置**（如 `Verify`、`Autopilot` 默认策略）；所有本机运行态（`PaneID`、Worktree 路径、`AccountID`、本机费用与尝试日志）只保存在 `<userData>/boards/`，绝不污染项目 Git 仓库。

```go
// Board 新增字段（全部可选，旧版 boards.json 零迁移成本）
type Board struct {
    // ... 现有字段保持不变 ...
    WorktreeBase string           `json:"worktreeBase,omitempty"` // 新建 worktree 默认基线分支，如 "origin/main"；空=自动探测默认分支
    Agents       []string         `json:"agents,omitempty"`       // 解除硬编码 4 种限制，支持全部已装 CLI + "alma" + "acp:<providerId>"
    FollowTarget string           `json:"followTarget,omitempty"` // 支持指定回调目标 bot:<id> / thread:<id>（兑现 Discord lix 需求）
    SquadID      string           `json:"squadId,omitempty"`      // 可选绑定 Legion Squad（兑现 Discord Single boy 看板×军团打通）
    Verify       *VerifySpec      `json:"verify,omitempty"`       // 看板级默认验收标准
    Autopilot    *AutopilotPolicy `json:"autopilot,omitempty"`    // 看板级默认自动迭代护栏
}

// Card 新增字段
type Card struct {
    // ... 现有字段保持不变 ...
    WorktreeMode string           `json:"worktreeMode,omitempty"` // ""(继承看板) | "new" | "reuse" | "none"
    WorktreePath string           `json:"worktreePath,omitempty"` // WorktreeMode=="reuse" 时指定，或创建后回填
    WorktreeBase string           `json:"worktreeBase,omitempty"` // 覆盖看板基线分支
    AccountID    string           `json:"accountId,omitempty"`    // 指定 Claude/Codex 账号，空=自动按剩余额度挑选
    ComputerID   string           `json:"computerId,omitempty"`   // 指定运行机器（""=本机, "wsl:<distro>", "<16hexHostId>"）
    Verify       *VerifySpec      `json:"verify,omitempty"`       // 覆盖看板默认验收标准
    Autopilot    *AutopilotPolicy `json:"autopilot,omitempty"`    // 覆盖看板默认迭代策略
    RunSummary   *RunSummaryView  `json:"runSummary,omitempty"`   // 只读内存聚合视图（不落入 .alma/boards.json）
}
```

### 4.2 核心结构：`VerifySpec`、`AutopilotPolicy`、`Track`、`AttemptRecord`

```go
// VerifySpec 定义不可篡改的确定性裁判
type VerifySpec struct {
    Command        string        `json:"command"`                  // e.g. "go test ./..." 或 "uv run train.py"
    Cwd            string        `json:"cwd,omitempty"`            // 相对仓库根目录，禁止 ".."
    TimeoutSec     int           `json:"timeoutSec,omitempty"`     // 单次验证超时，默认 300s，上限 3600s
    Metric         *MetricSpec   `json:"metric,omitempty"`         // nil = 纯 Pass/Fail 模式；非 nil = 连续指标优化模式
    MutablePaths   []string      `json:"mutablePaths,omitempty"`   // 允许修改的 glob 白名单；空 = 除 FrozenPaths 外皆可改
    FrozenPaths    []string      `json:"frozenPaths,omitempty"`    // 严禁修改的 glob 黑名单（如 "*_test.go", "prepare.py"）
    ReviewGate     *ReviewSpec   `json:"reviewGate,omitempty"`     // 可选零上下文独立审查门禁
    SimplicityBias bool          `json:"simplicityBias,omitempty"` // 指标持平但净删代码时视为 Kept（Karpathy 简洁度准则）
}

type MetricSpec struct {
    Name       string   `json:"name"`                 // 展示名，如 "Failing Tests" / "Render ms" / "val_bpb"
    Unit       string   `json:"unit,omitempty"`       // e.g. "ms", "KB", "%", ""
    Parser     string   `json:"parser"`               // "regex" | "json" | "go-bench" | "pytest-fail" | "vitest-fail" | "tsc-errors"
    Pattern    string   `json:"pattern,omitempty"`    // regex 第一个捕获组，或 json key path
    Direction  string   `json:"direction"`            // "lower" | "higher"
    Target     *float64 `json:"target,omitempty"`     // 达到即提前胜利收工（如 0 个失败用例）
    MinImprove float64  `json:"minImprove,omitempty"` // 防噪声抖动的最小有效提升阈值
    RequireExit0 bool   `json:"requireExit0"`         // 默认 true：指标变好但测试失败（退出码非 0）仍判失败
    SoftLimits []SoftLimit `json:"softLimits,omitempty"` // 软约束，如 peak_vram_mb <= 48000 / diff_lines <= 400
}

type ReviewSpec struct {
    Enabled    bool   `json:"enabled"`
    Agent      string `json:"agent,omitempty"`      // 独立审查模型/Agent，建议与执行者异构
    Model      string `json:"model,omitempty"`
    MaxRework  int    `json:"maxRework,omitempty"`  // 默认 2，超限熔断 Needs you
    Criteria   string `json:"criteria,omitempty"`   // 附加验收口径
}

type AutopilotPolicy struct {
    Enabled             bool          `json:"enabled"`
    KeepOrRevert        bool          `json:"keepOrRevert"`                 // true: 失败/退化自动 reset 回上一 Kept
    Tracks              []TrackSpec   `json:"tracks,omitempty"`             // 空 = 1 路（沿用卡片 agent/model）；多元素 = 并行多路赛马
    SyncMode            string        `json:"syncMode,omitempty"`           // "independent"（默认）| "evolve"（显著突破时同步 SOTA）
    MaxWallMinutes      int           `json:"maxWallMinutes,omitempty"`     // 总时长上限，如 480（8h）；0 = 不按时间停（按目标/轮次）
    MaxAttempts         int           `json:"maxAttempts,omitempty"`        // 总尝试上限（所有 track 合计），默认 30，硬上限 500
    AttemptTimeoutMin   int           `json:"attemptTimeoutMin,omitempty"`  // 单轮工作忙超时，默认 15m（超时 hc interrupt 止损）
    MaxCostUSD          float64       `json:"maxCostUsd,omitempty"`         // 费用熔断上限，默认 20.0
    MaxConsecutiveFails int           `json:"maxConsecutiveFails,omitempty"`// 连续 crash/fail 熔断阈值，默认 5
    RotateAccounts      bool          `json:"rotateAccounts,omitempty"`     // 多路或限额时自动挑选剩余额度最高的账号
    NotifyMode          string        `json:"notifyMode,omitempty"`         // "digest"（默认：仅晨报+急事）| "breakthrough" | "quiet"
}

type TrackSpec struct {
    ID         string            `json:"id,omitempty"`         // "t1", "t2"...
    Label      string            `json:"label,omitempty"`      // e.g. "Claude Opus · Mac" / "Codex · GPU 1"
    Agent      string            `json:"agent,omitempty"`
    Model      string            `json:"model,omitempty"`
    Effort     string            `json:"effort,omitempty"`
    AccountID  string            `json:"accountId,omitempty"`
    ComputerID string            `json:"computerId,omitempty"`
    Env        map[string]string `json:"env,omitempty"`        // 支持模板变量 ${TRACK_INDEX}, ${GPU_INDEX}, ${PORT_BASE}
}
```

### 4.3 尝试台账与轻量化 Git 溯源（`attempts.jsonl` + `refs/alma/attempts/*`）

每个活跃 Run 在 `<userData>/boards/<boardId>/runs/<cardId>/` 下维护：
- `run.json`：当前 Run 状态、基线指标、全局 SOTA（`BestAttemptID` / `BestTrackID` / `BestMetric`）、各 Track 运行状态、累计时长与费用、`NextQueue`（用户或 Agent 添加的待测思路列表）。
- `attempts.jsonl`（追加写，每行一次尝试，进程崩溃不丢历史）：
  ```json
  {
    "id": "att_0017",
    "seq": 17,
    "trackId": "t1",
    "agent": "claude",
    "model": "opus",
    "status": "kept",
    "tag": "Renderer",
    "hypothesis": "Cache glyph path geometry across idle frames",
    "commit": "8f3c2a1",
    "parentCommit": "4b19d0e",
    "archiveRef": "refs/alma/attempts/c_7hd2ma/17",
    "metric": 11.4,
    "metricDelta": -5.8,
    "exitCode": 0,
    "diffStat": { "files": 2, "insertions": 28, "deletions": 41 },
    "review": { "pass": true, "note": "No regressions; clean simplification." },
    "durationMs": 48200,
    "costUsd": 0.14,
    "logTail": "BenchmarkChatFrame 11.4 ms/op PASS",
    "startedAt": "2026-12-30T01:12:04Z",
    "finishedAt": "2026-12-30T01:12:52Z"
  }
  ```
- **为什么用 `refs/alma/attempts/<cardId>/<seq>` 而不是普通分支？**
  - 每次 `undone` 或 `crash` 回退前，Alma 先把该次临时提交挂到隐藏 Git ref `refs/alma/attempts/...` 下，再 `git reset --hard <lastKept>`。
  - **收益**：`git branch` 和 `git log` 永远像雕塑一样干净（只保留有效 Kept 提交），但用户在「尝试热力阵」点击任何一个灰色/红色方块时，依然能秒开 `git show` 看到那次失败尝试改了什么、为什么被撤回！卡片归档或删除时自动 `git update-ref -d` 批量回收。

### 4.4 项目级 Worktree 引导文件（`.alma/worktree.json`，可选）
吸收 `spawn.sh` 里 `ln -sf "${REPO_ROOT}/.venv" "${worktree}/.venv"` 的实战精髓，并推广给所有语言栈：

```json
{
  "symlinks": [".venv", ".cache/models"],
  "copies": [".env.local"],
  "setupCmd": "pnpm install --offline --prefer-offline",
  "envTemplate": {
    "PORT": "${3100 + TRACK_INDEX}",
    "TEST_DB_SUFFIX": "wt_${TRACK_INDEX}"
  },
  "defaultVerify": {
    "command": "pnpm test",
    "frozenPaths": ["**/*.test.ts", "vitest.config.*"]
  }
}
```
- **安全约束**：首次从陌生 Git 仓库读到 `setupCmd` 或 `defaultVerify.command` 时，**严禁自动静默执行**，必须在 UI 明确展示命令内容并由用户点击信任一次（按 `repoPath + commandHash` 记住）。仅 `symlinks`（限制在仓库根内相对路径，禁止 `..`）与内置自动探测的常规测试命令可预填展示。

---

## 5. 确定性状态机与安全防作弊 Harness

### 5.1 单路 Track 完整状态流转

```mermaid
stateDiagram-v2
    [*] --> Queued
    Queued --> Provisioning: 分配机器/账号/建Worktree/测基线
    Provisioning --> Editing: 注入任务+验证规则+Shared Ledger
    Provisioning --> Escalated: 环境/Git失败

    Editing --> ScopeCheck: Agent 回合 settle(4s) 或显式 alma board check
    Editing --> TimeoutInterrupt: 连续 working 超 attemptTimeoutMin
    TimeoutInterrupt --> ScopeCheck: hc interrupt 后有代码改动
    TimeoutInterrupt --> Undone: 无改动，记录超时并续驱

    ScopeCheck --> Editing: 触碰 FrozenPaths / 越出 MutablePaths (硬拒并打回)
    ScopeCheck --> Verifying: 范围合法 & 有真实改动
    ScopeCheck --> IdleNudge: 无任何代码改动且未达目标

    Verifying --> ReviewGate: 退出码0 & 指标达标/提升 (且开启 ReviewGate)
    Verifying --> Kept: 退出码0 & 指标达标/提升 (无 ReviewGate)
    Verifying --> Undone: 指标持平/退化 或 测试失败 (KeepOrRevert=on)
    Verifying --> Rework: 测试失败 (KeepOrRevert=off，保留现场继续修)
    Verifying --> Crashed: 进程崩溃 / Verify 超时强杀

    ReviewGate --> Kept: Reviewer PASS
    ReviewGate --> Rework: Reviewer REJECT (<= maxRework)
    ReviewGate --> Escalated: 超过 maxRework

    Kept --> Completed: Pass/Fail 已过 或 达 Target 或 耗尽预算
    Kept --> Editing: 持续优化模式且仍有预算 (同步 SOTA 到 Shared Ledger)

    Undone --> Editing: 自动 reset 回 lastKept，还有预算
    Crashed --> Editing: 自动 reset 回 lastKept，未达连续崩溃上限
    Rework --> Editing: 带精简失败清单打回同一会话
    IdleNudge --> Editing: 注入续驱提示 (<= maxConsecutiveNoOps)

    Undone --> Completed: 耗尽总时长/轮次/费用预算 (产出晨报)
    Crashed --> Escalated: 连续失败 >= maxConsecutiveFails
    IdleNudge --> Escalated: 连续空转 >= 3 次
    Editing --> Escalated: Agent blocked(等人工授权/提问) 且无法自动放行

    Escalated --> Editing: 用户回复 / 解锁继续
    Completed --> [*]
```

### 5.2 关键防作弊与工程细节

1. **Baseline 先行（遵守「先基线、再优化」铁律）**
   - 连续指标模式（`Metric != nil`）启动后，**先在干净基线 Worktree 里由 Alma 宿主亲自跑 1 次 `VerifySpec.Command`**，拿到真实 `baselineMetric` 与耗时作为 `Attempt #0`（若基线本身崩溃，直接报错给用户，绝不空烧一夜 Token！）。
2. **Scope Guard（防 Reward Hacking）**
   - 每次验证前，宿主执行 `git status --porcelain` + `git diff --name-only <lastKept>`：
     - 任一路径命中 `FrozenPaths` 或不在 `MutablePaths`（当白名单非空）→ **拒绝执行验证**，把违禁文件列表发回给 Agent 要求还原并重改；
     - 连续 2 次触碰冻结文件 → 自动 `git checkout -- <frozen>` 并记录警告。
   - **默认保护策略**：在「持续指标优化」模式下，若用户未手动填写 `FrozenPaths`，UI 默认提示勾选「保护测试与基准文件」（自动匹配 `*_test.go`、`*.test.*`、`*.spec.*`、`test/**`、`bench/**`、`prepare.py`、`constants.py`），用户可随时按需放开（例如「修测试」场景）。
3. **上下文卫生（Context Hygiene）**
   - 验证命令完整 stdout/stderr 流式写入 `logs/<attemptId>.log`（单文件上限 4MB，超限保留头 512KB + 尾 3.5MB）。
   - 注入回 Agent 的反馈严格封顶在 **2,000 字符** 内：
     - 本次结果（`KEPT / UNDONE / CRASH / REJECTED`）、指标变化（`17.2ms → 11.4ms (-33.7%)`）、Diff 规模（`+28 -41`）、失败尾部关键行（最多 35 行）以及日志文件绝对路径（需要时 Agent 自己 `Read`）。
4. **Simplicity Criterion（简洁度裁决规则）**
   - 当 `Metric != nil` 且 `SimplicityBias == true`：
     - 指标显著变好（改进 `>= MinImprove`）→ `Kept`；
     - 指标持平（退化在噪声容差内，如 `<= 0.1%`）但净删除代码行数 `deletions > insertions` 且测试全绿 → **`Kept (Simplification Win)`**！
     - 指标微弱提升但引入过多复杂度（`insertions - deletions > softLimit` 且开启 ReviewGate）→ 由独立 Reviewer 裁决是否值得保留。
5. **Keep vs. Rework 语义区分（兼顾日常修 Bug 与通宵调优）**
   - **Pass/Fail 交付模式（`KeepOrRevert = false` 默认）**：单测失败时**不粗暴回滚代码**，而是保留现场把错误打回让 Agent 增量修（否则修大功能永远修不完）；仅在出现 `git` 彻底改乱或用户开启 `KeepOrRevert = true` 时才回滚。
   - **持续指标优化模式（`KeepOrRevert = true` 默认）**：未刷新最优分或破坏测试即**归档 ref + 干净回退**，确保分支始终处于「单调递增的最优洁净态」。
6. **单轮超时、看门狗与进程崩溃恢复（直接吸收 `PM-520`、`PM-609`、`#780`）**
   - **忙超时（`#780`）**：Track 处于 `working` 且无 `alma board check` 超过 `attemptTimeoutMin` → 宿主下发 `hc interrupt`（发 Esc 中断当前回合，不杀进程），等待 10s 若有代码改动则正常进 `ScopeCheck` 尝试挽救，否则记超时并注入「换更小步方案」继续。
   - **防休眠（`PM-520`）**：只要有任一 `autopilot.Run` 处于活跃态（即使在两次回合切换间隙），桌面端 `ux22AwakeSync` 持续持有 `PreventUserIdleSystemSleep` 锁，避免电脑半夜睡死。
   - **防遗忘（`PM-609`）**：每轮 Nudge / Rework 消息里由宿主以紧凑格式重申「目标 + 验证命令 + 冻结边界 + 剩余预算」，即便 Agent 触发上下文压缩也不会忘记核心约束。
   - **重启恢复**：所有 Run 状态和未处理事件落盘到 `run.json`；Alma 重启后自动扫描未完成 Run，检测对应 pane 存活状态，进程已退出的按上次 `lastKept` 分支自动拉起继续（用户手动点 `Stop` 的保持停止，绝不擅自重启，遵守 commit `06b771fb31` 原则）。

---

## 6. 多路并发协同、跨机调度与账号轮换

### 6.1 Shared Attempt Ledger（克服 `spawn.sh` 孤岛盲跑）
每次任一 Track 准备开启新一轮尝试时，宿主实时拼装一段 ≤ 1,500 字符的全局上下文注入提示：

```text
<autopilot-status>
Run: Reduce chat frame latency (c_7hd2ma) | Elapsed: 2h14m / 6h00m | Attempts: 19/60 | Cost: $2.40/$15.00
Baseline: 42.0ms | Global Best: 11.4ms (Track 1 · Claude Opus, -72.9%) | Your Track Best: 14.8ms
Top Kept across tracks:
  #17 [t1] 11.4ms (-5.8ms) Cache glyph path geometry across idle frames (+28/-41)
  #11 [t2] 14.8ms (-9.1ms) Batch text run vertex uploads (+64/-22)
Recent dead ends (do NOT repeat):
  #18 [t2] UNDONE 16.9ms: Switch atlas to LRU eviction (cache thrash on scroll)
  #16 [t1] CRASH: Pool Metal command buffers across threads (data race)
Next ideas queued by user:
  - Skip layout pass when viewport height unchanged
</autopilot-status>
```

### 6.2 两种多路演进策略（`SyncMode`）
- **`independent`（默认，稳健探索）**：每条 Track 保持各自独立分支，只通过 Shared Ledger 共享知识（防止重复踩坑），互不改写彼此 Git 历史，适合“让 Claude 和 Codex 各自探索不同架构路线”。
- **`evolve`（种群进化）**：当某 Track 刷新全局 SOTA 超过阈值（如提升 ≥ 5%）且其他 Track 已连续 3 轮无突破时，宿主在落后 Track 下一轮开始前自动 `git reset --hard <globalBestCommit>`（先将其原分支归档到 ref），让所有算力聚焦在最新突破点上继续叠加优化！

### 6.3 跨机、WSL2、GPU 与多账号底座升级（惠及全 Alma）
1. **解除 Board Agent 白名单（`server-go/internal/board/board.go`）**：
   - 将写死的 `[]string{"claude", "codex", "pi", "agy"}` 替换为动态查询已安装 Herdr CLI（全部 10 种）+ 已启用的 ACP Provider（`acp:<id>`，解决 `#1100`）+ Alma 自身 Harness（`"alma"`，解决 Discord `koohoko`）。
2. **`env` 环境变量透传（`server-go/internal/herdr/launch.go` & `task.ts`）**：
   - `herdr-core` OpenRPC Schema 已原生支持 `env`，只需在上层 `Start/Launch` 协议增加 `env?: Record<string, string>`（禁止覆盖敏感系统变量如 `LD_PRELOAD` / `DYLD_*`）。
   - 多路启动时自动注入安全模板变量：`ALMA_TRACK_INDEX`（0,1,2...）、`ALMA_BOARD_CARD`、`.alma/worktree.json` 的 `envTemplate`（端口隔离 / 数据库隔离 / `CUDA_VISIBLE_DEVICES`）。
3. **GPU 探测扩展（`server-go/internal/sysinfo/sysinfo.go`）**：
   - 在现有 `Info{Cores, Load, MemUsed, MemTotal, Tools}` 上增加可选字段：
     ```go
     type GPUInfo struct {
         Index   int    `json:"index"`
         Name    string `json:"name"`
         MemMB   int    `json:"memMb,omitempty"`
         FreeMB  int    `json:"freeMb,omitempty"`
         Backend string `json:"backend"` // "cuda" | "rocm" | "metal"
     }
     ```
   - Linux/Windows 通过 3s 超时的 `nvidia-smi --query-gpu=index,name,memory.total,memory.free --format=csv,noheader,nounits` 探测（无显卡静默为空）；macOS 轻量读取 Apple Silicon GPU 概要。探测结果缓存 60s。
4. **多账号额度感知分摊（复用 `herdr/accounts.go` + `quotas/`）**：
   - 当用户配置了多个 Claude Code / Codex 账号且开启 `RotateAccounts`：
     - 启动多路 Track 时，自动按 `quotas` 中 5h/周剩余额度从高到低错开分配不同账号；
     - 运行中若某 Track 命中 `usage_limited`，宿主自动保存当前分支，用另一个仍有额度的账号无缝接棒续跑！
5. **Legion 融合与「正经模式」（解决 `#13` & `Single boy`）**：
   - Board 卡片允许选择「由 Legion 小队执行」（`squadId`），卡片进入 `doing` 时自动触发该 Squad 的 Operation，Debrief 通过后卡片回流 `Review`。
   - Legion 的 `Race` 阵型底层直接调用 `autopilot` 多路引擎，作战页复用本 RFC 的 `Attempt Strip + Kept 对比` 视图。
   - 在 `Settings → User Interface`（或 Legion 页面菜单）增加轻量开关「术语风格：标准（Team / 任务 / 成员 / 审查） vs. 军团（Legion / 出征 / 斥候 / 战报）」，默认跟随用户偏好，零改动数据结构即可彻底回应 `#13`。

---

## 7. API、WebSocket 与 CLI 协议设计

### 7.1 REST API（全部落户 `server-go/internal/board/routes.go`，向下兼容）

| Method & Path | 作用 | 说明 |
|---|---|---|
| `GET /api/boards/:boardId/runs` | 获取看板下所有 Run 摘要与聚合晨报 | 含全看板 `attempts / kept / undone / activeTracks / cost` |
| `GET /api/boards/cards/:cardId/run` | 获取单卡 Run 完整详情（支持 `?etag=`） | 返回 `run`, `tracks[]`, `attempts[]`（默认最近 200 条 + 分页）, `nextQueue[]`, `baseline`, `best` |
| `POST /api/boards/cards/:cardId/run/start` | 启动或恢复 Autopilot Run | 可覆写 `verify`、`autopilot`、`tracks`、`worktreeMode` |
| `POST /api/boards/cards/:cardId/run/pause` | 暂停 Run（当前正在跑的验证完成后停下） | 可随时 `resume` |
| `POST /api/boards/cards/:cardId/run/stop` | 停止 Run（停止所有 Track，保留 Kept 分支） | 可选 `{cleanWorktrees: true}` |
| `POST /api/boards/cards/:cardId/run/check` | 触发一次显式验收（供 `alma board check` 或用户手动点） | 可带 `{trackId, hypothesis, tag}` |
| `POST /api/boards/cards/:cardId/run/queue` | 向 `Next` 队列追加/重排/删除待测思路 | 手机睡前或半夜随时加新点子！ |
| `GET /api/boards/cards/:cardId/run/attempts/:attemptId` | 读取某次尝试的完整 Git Diff 与验证日志 | 即便是 `undone`/`crash` 也从 `refs/alma/attempts/...` 读取 |
| `POST /api/boards/cards/:cardId/run/land` | 收口：采纳指定 Track/Attempt 分支 | `{trackId, strategy: "merge"|"cherry-pick"|"pr", cleanOthers: true}` |
| `GET /api/boards/detect-verify?cwd=...` | 自动探测项目可用的验证命令与预设指标 | 打开设置时一键推荐，减少手动配置 |
| `GET /api/boards/overview` | 跨项目全局活跃任务总览（顺手回应 `#1141`） | 聚合全项目活跃 Board 卡片 / Autopilot Runs / Needs You |

### 7.2 WebSocket 增量推送（严格防 CPU/重绘退化）
- 沿用 `/ws/threads` 频道，新增轻量事件：
  - `board_run_changed`：`{ boardId, cardId, etag, kind: "attempt" | "track" | "progress" | "done" }`
- **性能铁律**：
  - 工具级进度（`#252`）仅在客户端**打开该看板/卡片视图**时按 2.5s 节流推送（`kind: "progress"`），未打开看板零额外轮询、零磁盘写；
  - 卡片关闭或空闲时零定时重绘，保持 `TestHerdrIdle` / `TestChatIdle` 的 `0.0 builds/s` 基线。

### 7.3 CLI 契约（`bin/alma`）

```bash
# 1. 看板/卡片配置验收标准与 Worktree（直接满足 Discord "yy"）
alma board set "<board>" --worktrees on --worktree-base origin/main \
  --verify "go test ./..." --review-gate on --follow bot:dev-lead

# 2. 启动单卡或持续指标优化（Autopilot）
alma board run <card> --worktree new --base origin/main \
  --verify "go test -bench=BenchmarkFrame ./internal/app" \
  --metric "BenchmarkFrame.*\s+([0-9.]+)\s+ns/op" --direction lower \
  --keep-or-revert --tracks 3 --agents claude:opus,codex,agy \
  --max-time 6h --max-cost 15

# 3. Agent 在执行中可选主动提交一次带标签的假设验收（不调也会在回合 settle 时自动验）
alma board check --hypothesis "Reuse glyph atlas buffer" --tag Renderer

# 4. 随时往 Next 队列塞想法 / 查战报 / 收菜
alma board queue <card> add "Try pre-allocating command encoders"
alma board run-status <card>
alma board land <card> --track t1 --pr --clean-others

# 5. 一键兼容 Karpathy 风格的 program.md（极客入口，不占主界面）
alma board import-program ./program.md --board "<board>"
```

---

## 8. 三端原生 UI/UX 规范（Desktop Go+Mygo · iOS SwiftUI · Android Compose）

### 8.1 设计语言与克制原则
- **沿用 Alma 原生视觉 DNA**：参考 `hdc_swarm.go`（Swarm 面板）与 `lg_board.go` 的克制单色设计，**强调色只留给两类高价值信号**：
  1. **`Needs you`（琥珀/警示色）**：需要人拍板或触发熔断；
  2. **`Kept` 突破（主题主色/翠绿）**：过检保留、刷新 SOTA。
- **表单轻巧（`m_7447b9f0b236`）**：
  - 在 Board Settings / Card Run 弹窗里，**主视图只暴露 3 个直觉控件**：
    1. **Verify command**（带一键自动探测芯片：`go test ./...` / `pnpm test`）
    2. **Autopilot** 开关（开启后出现：并发路数 `1–4`、隔离 Worktree 开关、时间/费用上限）
    3. **Target metric**（折叠或单行可选：「持续优化某个数字」）
  - 冻结路径、简洁度准则、零上下文审稿模型、多路同步模式（`independent/evolve`）、单轮超时、账号轮换全部收进 **`Advanced`**。

### 8.2 Desktop 原生界面（`desktop-native/internal/app/bd_page.go` + 新增 `bd_runs.go`）

在现有 Board 顶部栏增加一个极轻的视图切换段：`Board`（现有四列看板） | `Runs`（当存在验证/迭代记录时亮起微标，如 `3 active` 或 `Morning digest`）。

```text
┌──────────────────────────────────────────────────────────────────────────────────┐
│  Alma Perf Sprint      [ Board | ● Runs ]      [+ New Run]  [Pause]  [Settings]  │
├──────────────────────────────────────────────────────────────────────────────────┤
│  6h 12m / 8h 00m  ██████████████░░░░  │  Attempts 42  │  Kept 9 (33 undone)      │
│  Metric: Frame ms  42.0 → 11.4 (-73%) │  Cost $4.60 / $15.00        [▶ Replay]   │
├────────────────────────────────────────┬─────────────────────────────────────────┤
│  ATTEMPTS (click any tile for Diff)    │  NEXT (3)      TRYING (2)     KEPT (9)  │
│  ▪▪▪■▪▪✕▪■▪▪▪▪▪■▪▪▪▪■▪▪▪✕▪▪■▪▪▪■▪▪▪●  │ ┌───────────┐ ┌───────────┐ ┌─────────┐│
│  (■ Kept  ▪ Undone  ✕ Crash  ● Trying) │ │Skip layout│ │t1 · Opus  │ │#41 11.4 ││
│                                        │ │when height│ │Bash: bench│ │Cache    ││
│  PROGRESS, ATTEMPT BY ATTEMPT          │ │unchanged  │ │███░ 3m/15m│ │glyphs   ││
│  42 ┤●                                 │ └───────────┘ └───────────┘ │-5.8ms   ││
│     │ ·  ·                             │ ┌───────────┐ ┌───────────┐ │+28/-41  ││
│  25 ┤  └──■──·──·                      │ │+ Add idea │ │t2 · Codex │ └─────────┘│
│     │        └──■──·──·                │ └───────────┘ │Edit: app  │ ┌─────────┐│
│  11 ┤              └──■────────■       │               │█░░░ 1m/15m│ │#34 17.2 ││
│     └──────────────────────────► #42   │               └───────────┘ │Batch UV ││
│                                        │               ▾ 33 undone   │ -4.1ms  ││
│  ────────────────────────────────────  │                             └─────────┘│
│  Selected: #41 · Kept · t1 (Opus)      │  [Inspect Diff] [Merge Best] [Open PR] │
│  "Cache glyph path geometry..."        │                                        │
│  +28 -41 · go test PASS · [Open Chat]  │                                        │
└────────────────────────────────────────┴─────────────────────────────────────────┘
```

- **性能硬要求**：
  - 脉冲圆点（`● Trying`）与进度条全部通过 `PaintAlpha` / `Draw` 回调绘制在 30fps 共享节拍网格上（遵循 `32c6395653`、`5adfe9456a`），窗口在后台或无活跃 Track 时 `0 builds/s`；
  - `Attempt Strip` 与 `Progress Curve` 使用 Mygo `ui.Box(...).Draw(...)` 直接 Canvas 绘制（与 `lg_board.go` 画六边形战棋同款架构），500 个尝试格子也能单次绘制零压力。

### 8.3 iOS & Android 原生界面（`ios-native/Alma/Boards/` & `android-native/.../agents/`）
- **竖屏优先的「晨报收菜体验」**：
  - 顶部紧致 **Morning Summary Card**：`Attempts · Kept · Core Delta · Spend`，一目了然。
  - 中部折叠式 **Attempt Strip + 迷你收敛曲线**（手指横向轻扫/点按任意格子弹出底部 Sheet 看该次假设、日志与 Diff）。
  - 下部三段切换（避免手机横向挤爆）：**`Trying` | `Kept (9)` | `Next (3)`**，严格采用懒加载列表 + 键盘弹出自适应收矮（吸取 `postmortem/708` 教训，98 条记录也能 120fps 顺滑滚动）。
  - 底部悬浮收口操作栏：在 `Kept` 页直接点 **「查看 Diff」** 或 **「Merge / Open PR」**；在 `Next` 页支持语音/打字随时塞一条新想法给电脑上正在跑的 Agent。
- **手机 Push 通知（`server-go/internal/mobilepush/`）**：
  - 默认 `digest` 模式，**零打扰**：
    - 整场完成 / 到点收工：`"Alma Perf Sprint 完成：42 次尝试，保留 9 项，Frame 42ms → 11.4ms（点击查看晨报）"`
    - 触发熔断 / `Needs you`：`"Track 1 连续 5 次失败已暂停（权限/环境异常），点击处理"`

### 8.4 会话 Goal 芯片无缝联动（`f0a73e8d2e`）
- 在普通 Herdr 对话的顶部 **Goal 芯片** 弹层里，增加一行可选的 `Verify command` 与 `Keep good, undo bad` 开关。
- 开启后，芯片直接展示 `● 12 tries · 4 kept · 11.4ms`，点开弹层即可看到精简版 **Attempt Strip** 和每次 Diff——单会话用户完全不用切到 Boards 也能享受同等自动迭代体验！

---

## 9. 工程护栏、测试矩阵与分期排期

### 9.1 性能与可靠性硬性验收门禁
1. **零假数据**：UI 绝不使用模拟进度条或伪造动画跳动；验证耗时以真实已运行秒数显示。
2. **闲置零开销**：`TestHerdrIdle` / `TestBoardIdle` 验证无活跃 Run 时 `0 builds/s`、`0` 次额外 Node 唤醒。
3. **远端测试路由**：Go 单测与 `vet` 在 Linux 测试机或独立 macOS 构建机上执行，不阻塞开发机。
4. **回滚开关**：提供环境变量 `ALMA_AUTOPILOT=0` 一键关闭自动验收循环，所有 Board 立即退回纯人工流转模式，零数据丢失。

### 9.2 分期实施计划（每期独立可发版、独立产生用户价值）

| 阶段 | 核心交付 | 覆盖的社区需求 | 验证方式 |
|---|---|---|---|
| **Phase 1：底座补齐** | 1. Board / Lead 卡片级 Worktree 选择（`new/reuse/none` + `base`）+ `.alma/worktree.json`（symlinks/envTemplate）<br>2. Board Agent 解除 4 种硬编码（全 CLI + ACP + Alma）+ `followTarget`<br>3. `herdr` 启动透传 `env` + `sysinfo` 轻量 GPU 探测<br>4. 单轮忙超时 `hc interrupt` + Follow 静默批量防抖 | `"yy"`, `hanley`, `koohoko`, `lix`, `#1100`, `#780`, `#1025`, `#220`, `#867` | Go 单测 + 跨平台（macOS/Linux/Windows）E2E + 真实 worktree/WSL 测试 |
| **Phase 2：Autopilot 引擎与 CLI** | 1. `server-go/internal/autopilot/` 全套纯状态机 + Scope Guard + Verify Harness + Git Keep/Undo + `refs/alma/attempts/*` 归档<br>2. Zero-Context Review Gate<br>3. 多路 Parallel Tracks + Shared Ledger + `evolve` 同步 + 额度感知账号轮换<br>4. `alma board` 新命令 + `program.md` 导入 Skill + Chat Goal 绑定 Verify | `#765`, `#991`, `#438`, `PM-609`, Karpathy `spawn.sh` 全能力 | 状态机 100% 单元测试 + **真机 Dogfooding**：在 Alma 自身一个真实性能/测试基准上通宵跑 4 小时实测 Before→After！ |
| **Phase 3：三端「Runs 脉络与晨报」UI + Legion 打通** | 1. 桌面（`bd_runs.go`）+ iOS + Android 原生 `Runs` 视图（KPI / Attempt Strip / Progress Curve / `Next-Trying-Kept` / Diff 抽屉 / 一键 Land & PR / 10s Replay）<br>2. `Trying` 卡片实时工具步（`#252`）+ 手机晨报 Push<br>3. 跨项目活跃总览入口（`#1141`）+ Board×Legion 打通（`Single boy`）+ Legion 标准术语开关（`#13`） | `#252`, `#1063`, `#1141`, `#13`, `毛丁`, `Single boy` | 桌面/iOS/Android 截图测试（含 100+ 尝试大数据量 + 键盘弹出测试 `PM-708`）+ 性能回归基准 |

---

## 10. 定稿前需要你拍板的 5 个关键决策

请确认或调整以下 5 点（每项均给出推荐默认值），拍板后我就按 `origin/main` 切干净 worktree 开干：

1. **命名与入口**：看板内的新视图命名为 **`Runs`（中文：冲刺 / 脉络）**，自动迭代能力命名为 **`Autopilot`（中文：自动迭代）**，放在 **Board 顶部切换栏** 与 **Chat Goal 弹层** 内，不新增侧边栏一级入口。你觉得「冲刺 / 脉络 / 战报」里哪个中文词最贴合 Alma 气质？（推荐：**`Runs / 脉络`**，最轻巧克制，也最贴近用户心智）
2. **Pass/Fail 与 Keep-or-Revert 的默认行为**：
   - 未设量化指标（纯 `go test` 等 Pass/Fail）时，失败默认 **保留现场打回修（Rework）**，避免大改动被一把回滚；
   - 设了量化指标（性能/体积/报错数/`val_bpb`）时，默认开启 **Keep-or-Revert（未变好即归档 ref + 自动 `git reset`）**。是否认可这个区分？
3. **跨项目总览（`#1141`）与 Legion 术语开关（`#13`）是否顺带纳入 Phase 3**？这两项改造成本极低，但对消除多入口割裂和降低新用户门槛帮助极大。
4. **独立审查（Zero-Context Review Gate）默认模型策略**：默认关闭；用户开启后，是否默认推荐「与当前执行者不同的已配置模型/Agent」（例如 Claude 写 → Codex/Gemini 审），同时允许手动指定？
5. **Phase 2 首个真机 Dogfooding 靶场**：引擎写完后，你希望我们拿 **Alma 自己的哪个真实基准**（例如 `desktop-native` 某项 Benchmark / 某组 flaky 测试清零 / 或是你手头另一个项目）跑第一场通宵实测来验收效果？
