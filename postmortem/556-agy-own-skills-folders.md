# 556 agy 里的 /swarm 仍可能是 Alma 的

- 日期：2026-12-26
- 平台：桌面 / 服务端
- 反馈：Discord，xiaoyumuxi："蜂群模式为什么总是启动成 alma 的呀，我只想要 agy 自己的蜂群"

## 现象

Antigravity CLI（agy）有自己的 `/swarm`。Alma 早就不往 `~/.agents/skills` 写自己的 `alma-swarm`（agy 会读那里，见 `skillStaysOut` / `skillLandsOut`），但仍有人在 agy 里启动出 Alma 的蜂群。

## 根因

默认安装没有问题：agy 1.6.4 的 `/skills` 面板里只有它自己的 swarm。

但 agy 还读自己的目录：`~/.gemini/skills`、`~/.gemini/antigravity-cli/skills`，它的文档还写了 `~/.gemini/config/skills`。原来的规则只认 `~/.agents/skills`，这几处有两条路会混进 Alma 的 swarm：

1. 目录（或其中的 `alma-swarm`）链接到 `~/.claude/skills`，很多人这样在几个工具间共用技能。
2. agy 自带的"迁移设置"把 Claude Code 的技能拷了过来，拷来的那份 Alma 不知道，也就一直留着。

反馈者是哪一种没有确认，两种都补上。

## 修复

- `AgySkillDirs`（Go）/ `agySkillDirs`（Node）：上面三个目录里存在的那些。swarm 不进这些目录，Alma 写的副本（带标记，名字是 `alma-swarm` 或 `swarm`）会被拿走，用户自己的不动。
- 其他技能不往这里写：agy 从 `~/.agents/skills` 就能看到。
- agy 的目录如果就是 `~/.claude/skills`（链接），Claude Code 那边也不再有 Alma 的 swarm，和之前 `~/.agents/skills` 的处理一致。

## 教训

- "不要放进某个目录"的规则，要按"哪个程序会读哪些目录"来写，不能只写碰到过的那一个。
- 查这类问题先看那个程序自己列出的清单（agy 的 `/skills`），比猜目录可靠。
