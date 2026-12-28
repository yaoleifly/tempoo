# Postmortem: 技能列表显示与内置技能进化存储修复

## 事故概述

| 属性 | 值 |
|------|-----|
| **事故 ID** | PM-735 |
| **严重级别** | P2 - 中等 (功能缺陷/数据持久化问题) |
| **影响范围** | 使用 `alma skill list` 或 skill-search 查找技能的 CLI 用户与模型代理;对内置技能进行进化的所有用户 |
| **发生时间** | 2026-12-28(两处问题均于同日经 Discord 反馈) |
| **持续时间** | 同日修复(两笔修复提交于同一时刻,未记录首次发生时间) |
| **修复 Commits** | 2 个 |

## 事故描述

本次事故由两个相互独立但同批提交修复的技能系统缺陷组成:

**缺陷一 — 关闭的技能仍在可用列表中出现**:在设置中被用户关闭的技能,仍被 `alma skill list` 毫无标记地列在可用技能清单里。skill-search 指引模型"先跑 `alma skill list`",因此模型会把已关闭的技能误认为可用技能而去尝试加载,浪费推理与工具调用,也可能给用户造成困惑。

**缺陷二 — 内置技能进化误写入应用目录**:当 AI 对某个内置技能进行"进化"(根据对话提炼技能改进)时,新内容被直接写进技能所在的文件夹。对于内置技能而言,该文件夹位于应用安装目录(如 `resources/bundled-skills/`)内。这导致:更新 Alma 后进化内容全部丢失;应用签名校验可能被破坏;在应用目录只读的部署环境下写入直接失败。仅把内容改存到个人技能目录也不够,因为同名时内置技能具有加载优先级,用户的那份副本不会生效。

## 时间线

| 时间 | 事件 | Commit |
|------|------|--------|
| 2026-12-28 02:50 | fix(skills): alma skill list 将被关闭的技能在单独一行列出,模型不再尝试使用它们(Discord: zgjja) | `ad18dea88` |
| 2026-12-28 02:50 | fix(skills): 内置技能进化保存到用户个人技能目录并从那里加载,不再写入应用目录(Discord: jujuxia) | `41013e36f` |

## 根因分析

### 问题 1: `alma skill list` 未过滤 `enabled === false` 的技能

**文件**: `bin/alma`

**问题**: CLI 命令迭代技能列表时无条件遍历并打印所有技能,从未检查 `enabled` 属性。被关闭的技能在输出中与开启技能没有任何区分,模型读到列表后会将其视为可用技能。

```javascript
// 问题代码
if (cmd === 'skill' && (args[1] === 'list' || !args[1])) {
    const skills = await api('GET', '/api/skills');
    if (Array.isArray(skills)) {
        for (const s of skills) {
            console.log(`${s.name || s.id}  [${s.source || 'unknown'}]  ${s.description || ''}`);
        }
    } else {
        prettyPrint(skills);
    }
}
```

**修复**:跳过关闭的技能,并在最后一行单独列出关闭技能,明确标注"用户已关闭、不可用"。

```javascript
// 修复代码
if (cmd === 'skill' && (args[1] === 'list' || !args[1])) {
    const skills = await api('GET', '/api/skills');
    if (Array.isArray(skills)) {
        // A skill turned off in Settings is not one to use: an agent looking
        // for a skill took it from this list (Discord: zgjja).
        for (const s of skills) {
            if (s.enabled === false) continue;
            console.log(`${s.name || s.id}  [${s.source || 'unknown'}]  ${s.description || ''}`);
        }
        const off = skills.filter(s => s.enabled === false).map(s => s.name || s.id);
        if (off.length) console.log(`\nTurned off by the user, not available: ${off.join(', ')}`);
    } else {
        prettyPrint(skills);
    }
}
```

**设计权衡**:不直接藏起被关闭的技能,是因为只要模型不知道某技能是"用户主动关掉的",就会以为它没安装,然后去 skills.sh 再装一份。于是修复选择了"排除在主列表 + 末行点名"的方式,让模型既不用它,也明白它已存在只是被关闭,从而不去重装。

**Help 文本同步更新**:

```bash
# 问题代码
  alma skill list                      List installed skills

# 修复代码
  alma skill list                      List installed skills; the ones turned off are named on the last line
```

---

### 问题 2: skill-search 指引未告知模型如何处理关闭技能

**文件**: `electron/skills/bundled/skill-search/SKILL.md`

**问题**: skill-search 内置技能指示模型"先检查已安装技能",但没有说明 `alma skill list` 输出中新加的最后一行含义。即使列表修好了,若模型不知道忽略最后一行,依然会尝试加载被关闭的技能。

**修复**:在 skill-search 的指引中明确写明:最后一行是用户关闭的技能,不要加载、不要读它们文件、也不要重新安装;如果只有关闭的那个合适,就如实告诉用户它当前处于关闭状态。

```markdown
# 问题指引
   A skill you need may already be installed but not selected for this conversation.

# 修复指引
   A skill you need may already be installed but not selected for this conversation. The last line names the skills the user turned off: don't load them, read their files, or install them again. If only one of those fits, tell the user it is off.
```

---

### 问题 3: `saveExtractedSkill` 直接写入技能所在路径

**文件**: `electron/skill-extraction.ts`、`server-go/internal/afterturn/skillextract.go`

**问题**: 技能进化逻辑更新已有技能时,直接把新内容覆写到 `existingSkillPath`。该逻辑没有区分技能的来源。当技能来自应用内置目录(app 的 `resources/bundled-skills/`)时,写入会落在应用自身文件夹内——这是一个不可变的只读资源目录。

Node 侧问题代码:

```typescript
// 问题代码
let skillDir: string;
let action: 'created' | 'updated';

if (existingSkillPath && fs.existsSync(existingSkillPath)) {
    // Update existing skill
    skillDir = existingSkillPath;   // ← 直接写入内置技能路径
    action = 'updated';
}
```

Go 侧问题代码:

```go
// 问题代码
if existingPath != "" && exists(existingPath) {
    dir, action = existingPath, "updated"   // ← 直接写入内置技能路径
}
```

**修复**:引入 `writableSkillDir`(Node)/ `Writable`(Go),统一将"技能所在文件夹"解析为"可写的个人副本文件夹"。需要更新的技能若位于应用内置目录,则先复制整个技能文件夹到个人技能目录,此后所有更新都落在该副本上,应用目录本身保持不变。

Node 侧修复:

```typescript
// 修复代码
let skillDir: string;
let action: 'created' | 'updated';
let copied = false; // skillDir is a copy of a built-in skill made here

if (existingSkillPath && fs.existsSync(existingSkillPath)) {
    // Update existing skill
    ({ dir: skillDir, made: copied } = await skillsManager.writableSkillDir(existingSkillPath));
    action = 'updated';
}
```

Go 侧修复:

```go
// 修复代码
var dir, action string
var copied bool // dir is a copy of a built-in skill made here
if existingPath != "" && exists(existingPath) {
    var err error
    if dir, copied, err = s.Skills.Writable(ctx, existingPath); err != nil {
        return fail(err)
    }
    action = "updated"
}
```

**失败回滚方面的改进(两侧同步)**:

```typescript
// 修复前:只在新建时删除残留
if (action === 'created') fs.rmSync(skillDir, { recursive: true, force: true });

// 修复后:新建或"本次刚复制的副本"失败时都要清理
if (action === 'created' || copied) fs.rmSync(skillDir, { recursive: true, force: true });
```

```go
// 修复前
if action == "created" {
    _ = os.RemoveAll(dir)
}

// 修复后
if action == "created" || copied {
    _ = os.RemoveAll(dir)
}
```

其含义是:复制出来的个人副本如果进化后的内容无法载入,不能留着它每次 reload 都失败;内置技能本体原本就没变,也无需回滚。

---

### 问题 4: 个人技能同名时被内置技能无条件遮蔽,副本不生效

**文件**: `electron/skills/skillsManager.ts`

**问题**: 技能加载阶段,个人技能目录中与内置技能同名的条目被直接跳过:

```typescript
// 问题代码
for (const skill of personalSkills) {
    const key = skill.name.toLowerCase();
    if (bundledNames.has(key)) continue;   // ← 无条件跳过同名个人技能
    skillsByName.set(key, skill);
}
```

这意味着仅仅把内置技能的进化副本存进个人目录还不够——加载时内置技能优先,存过去的那份永远不会生效。

**修复**: 引入标记文件 `.replaces-built-in`。只有带此标记的个人技能才允许遮蔽同名的内置技能;不带标记的用户自己创建的普通同名技能,行为保持和以前一样(不遮蔽内置技能)。

```typescript
// 修复代码
/** In a personal skill's folder: it stands in for the built-in skill of the same name (writableSkillDir). */
const OWN_COPY_FILE = '.replaces-built-in';

for (const skill of personalSkills) {
    const key = skill.name.toLowerCase();
    // The user's version of a built-in skill stands in for it.
    if (bundledNames.has(key) && (pinned(key) || !fs.existsSync(path.join(skill.path, OWN_COPY_FILE)))) continue;
    skillsByName.set(key, skill);
}
```

**`writableSkillDir` 核心逻辑(Node 侧完整实现)**:

```typescript
async writableSkillDir(dir: string): Promise<{ dir: string; made: boolean }> {
    const bundledDir = await this.resolveBundledSkillsDir();
    const name = bundledDir ? path.relative(bundledDir, dir) : '';
    if (!name || name.startsWith('..') || path.isAbsolute(name)) return { dir, made: false };
    if (PINNED_BUNDLED_SKILLS.has(name.toLowerCase())) throw new Error(`The built-in skill ${name} can't be changed`);
    this.ensurePersonalSkillsDir();
    for (let i = 1; i < 100; i++) {
        const own = path.join(this.personalSkillsPath, i === 1 ? name : `${name}-${i}`);
        if (fs.existsSync(path.join(own, OWN_COPY_FILE))) return { dir: own, made: false };
        // A folder of that name without the mark is a skill of the user's own.
        if (fs.lstatSync(own, { throwIfNoEntry: false })) continue;
        try {
            fs.cpSync(dir, own, { recursive: true });
            fs.writeFileSync(path.join(own, OWN_COPY_FILE), `${name}\n`, 'utf-8');
        } catch (error) {
            fs.rmSync(own, { recursive: true, force: true });
            throw error;
        }
        return { dir: own, made: true };
    }
    throw new Error(`No folder for a copy of ${name}`);
}
```

关键规则:
- 用户个人目录里已经存在同名普通技能(无标记)时,不覆盖它,而是换用 `name-2`、`name-3`……的目录名复制副本。
- 副本文件夹内含 `.replaces-built-in` 文件,这就是它在加载时遮蔽内置同名技能的凭证。
- 用户删掉这份副本,内置技能自然恢复。

---

### 问题 5: Herdr(不可进化的内置技能)缺乏写入保护

**文件**: `electron/skill-extraction.ts`、`server-go/internal/afterturn/skillextract.go`

**问题**: 原先没有任何机制阻止对 Herdr 这类"必须与应用保持一致的内置技能"进行进化。Herdr 作为固定内置技能,一旦被写入学习内容,可能会破坏其与应用的绑定关系。

**修复**: 在进化的查找阶段就跳过 Herdr,而不是等到写入阶段才报错。Node 侧通过 `PINNED_BUNDLED_SKILLS` 的 `writableSkillDir` 抛出异常;Go 侧在 `extractSkill` 中提前拦截:

```go
// 修复代码
if n, _ := sk.Val("name").(string); jsLower(n) == want {
    if sk.Val("source") == "bundled" && skills.Pinned(n) {
        log.Printf("[SkillExtraction] Not worthy: %s is a built-in skill that stays as it is", n)
        progress("skipped", "No reusable patterns found", nil)
        stamp()
        return nil
    }
    existingContent = skills.FullContent(sk)
    existingPath, _ = sk.Val("path").(string)
    break
}
```

---

## 修复事故的 Commits

| Commit | 描述 |
|--------|------|
| `ad18dea88` | fix(skills): alma skill list 将被关闭的技能在单独一行列出,模型不再尝试使用它们(Discord: zgjja) |
| `41013e36f` | fix(skills): 内置技能进化保存到用户个人技能目录并从那里加载,不再写入应用目录(Discord: jujuxia) |

## 复现步骤

**缺陷一(关闭技能仍列出)**

1. 打开设置,关闭一个技能(如 `stock-news`)
2. 在终端执行 `alma skill list`
3. 观察输出:被关闭的技能与 `weather`、`notes` 等开启技能并列显示,没有任何"已关闭"标记
4. 模型通过 skill-search 读到列表后,误以为 `stock-news` 可用并尝试加载

**缺陷二(内置技能进化写入应用目录)**

1. 创建一个使用内置技能(如 `deck` 卡片生成)的对话
2. 让 AI 对该技能进行进化(提炼改进技能说明/脚本)
3. 观察写入路径:`resources/bundled-skills/deck/SKILL.md` 被直接覆写
4. 更新 Alma 后,进化内容全部丢失;或在应用目录只读的环境下写入直接失败;应用签名校验不通过

## 修复方案

### 1. 显式区分可用与不可用,而非简单隐藏

对于 `alma skill list`,采用"排除主列表 + 末行点名"策略。这样既能阻止模型使用关闭技能,又能让模型理解"该技能已存在但被用户关闭",从而不去远程重新安装。

### 2. 不可变资源与用户数据的目录分离

内置技能所在应用目录属于不可变资源,任何运行时产生的用户数据(包括技能进化结果)都不能写入。修复通过 `writableSkillDir` / `Writable` 统一裁决写入位置:内置技能 → 个人技能副本;个人技能 → 原位置;项目技能 → 原位置。

### 3. 用标记文件而非位置控制加载优先级

引入 `.replaces-built-in` 标记文件作为"个人副本遮蔽内置技能"的唯一凭证。这样既保证用户对内置技能的进化副本生效,又不会意外让用户自建的同名技能冲掉内置技能。

### 4. 失败回滚与副本清理

- 新建副本后写入失败 → 删除整个副本目录
- 进化后 reload 校验不通过 → 若本次刚新建副本则删除,否则恢复旧文件内容
- 保证不会留下一个每次重载都失败的半成品技能

### 5. Node 与 Go 双实现同步

技能加载与进化逻辑同时存在于 Electron(Node/TypeScript)与服务端(Go)两套实现中。本次修复在两侧同步完成,并分别补充测试用例。

## 用户影响

| 影响类型 | 严重程度 | 描述 |
|---------|---------|------|
| **模型误用关闭技能** | 中 | 模型尝试加载用户已关闭的技能,浪费推理与工具调用 |
| **用户困惑** | 低 | `alma skill list` 输出无法区分哪些技能已关闭 |
| **进化数据丢失** | 高 | 内置技能的进化写入应用目录,应用更新后全部丢失 |
| **应用完整性风险** | 高 | 写入应用目录可能破坏签名校验,影响应用启动/更新 |
| **写入失败** | 中 | 应用目录只读时技能进化直接报错失败 |
| **用户自有同名技能被覆盖风险** | 中 | 早期版本遗留的"同名副本"可能错误遮蔽今天的内置技能 |

## 经验教训

### 1. 信息列表必须真实反映可用状态

`alma skill list` 是技能发现流程的权威来源,任何消费者(尤其是模型)都依赖它的准确性。被关闭的技能若不加以标注,等于向模型提供虚假信息。

**行动项**: 为所有 CLI 列表类命令添加"默认值/关闭状态"的测试用例,任何新增列表字段必须显式决定是否参与过滤。

### 2. 不可变资源与可变用户数据必须物理隔离

内置技能属于应用本身,用户进化产出属于个人数据。把运行时产生的数据写入应用目录,会造成数据丢失、签名破坏、只读环境失败等多重后果。

**行动项**: 在代码审查中增加规则:所有写入路径必须经过"可写目录解析"层,禁止直接使用 `existingSkillPath` 之类的只读来源路径做写入。

### 3. 同名资源的加载优先级需要可标记的例外

"内置优先"是一刀切的简单规则,但用户对内置技能的个性化修改必须是一个受控例外。通过显式标记文件(`.replaces-built-in`)而非单纯目录位置来决定优先级,既保留默认行为的稳定性,又让"用户拥有的副本"这一特殊情况可控。

**行动项**: 审查所有资源加载中的"优先级硬编码",评估是否需要用显式标记替代位置判断。

### 4. 双实现必须同步演进

同一技能系统在 Node 与 Go 两边各有一套实现,如果只修一边,另一平台仍然存在数据丢失/签名破坏风险。

**行动项**: 将"Node/Go 双实现同步检查"加入技能系统的 Definition of Done;为两套实现建立对等的测试用例清单。

## 预防措施

### 短期

- [x] 添加 `alma skill list` 的 CLI 集成测试,覆盖"有关闭技能"和"全部开启"两种场景
- [x] 添加 Node `skillsManager.ownCopy.test.ts` 与 Go `owncopy_test.go` 测试,验证副本写入、二次更新、用户同名技能不受影响
- [ ] 审查其他写入路径,确认没有遗漏的"直接写入应用目录"场景
- [ ] 在真实应用环境跑一次完整的内置技能进化,验证签名与更新行为

### 长期

- [ ] 重构技能加载优先级为显式优先级系统,消除依赖"目录来源顺序"的隐式规则
- [ ] 建立"不可变资源目录"清单与静态检测(如 ESLint/Go vet 规则),禁止对 bundled 目录的任何写入
- [ ] 为技能进化建立端到端测试(真实对话 → 进化 → reload → 应用更新)
- [ ] 统一 Node 与 Go 的技能系统测试矩阵,防止双实现漂移

## 相关文档

- `bin/alma` - CLI 技能列表命令修复(关闭技能过滤与末行标注)
- `electron/alma-cli-skill-list.test.ts` - CLI 技能列表集成测试
- `electron/skills/bundled/skill-search/SKILL.md` - 技能搜索指引更新
- `postmortem/731-switched-off-skills-were-still-listed.md` - 事故 731 事后记录
- `electron/skill-extraction.ts` - Node 侧技能进化保存逻辑
- `electron/skills/skillsManager.ts` - Node 侧技能加载与副本管理(`writableSkillDir`、`.replaces-built-in`)
- `electron/skills/skillsManager.ownCopy.test.ts` - Node 侧副本管理测试
- `postmortem/733-a-built-in-skill-evolved-inside-the-app.md` - 事故 733 事后记录
- `server-go/internal/afterturn/afterturn.go` - Go 侧 SkillRegistry 接口(新增 `Writable`)
- `server-go/internal/afterturn/skillextract.go` - Go 侧技能进化保存逻辑(含 Herdr 拦截)
- `server-go/internal/skills/owncopy.go` - Go 侧个人副本管理
- `server-go/internal/skills/owncopy_test.go` - Go 侧副本管理测试