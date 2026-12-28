// A slash command the agent takes: a built-in one, or the user's own
// (GET /api/herdr/commands). Port of AgentCommand in Agents/AgentPaneView.swift.

package me.yetone.alma.agents

import me.yetone.alma.support.JsonValue

data class AgentCommand(val name: String, val description: String, val hint: String? = null) {
    companion object {
        fun from(json: JsonValue): AgentCommand? {
            val name = json["name"]?.string ?: return null
            return AgentCommand(name, json["description"]?.string ?: "", json["hint"]?.string)
        }

        private val zh: Boolean get() = me.yetone.alma.support.L10n.chinese

        /** The descriptions in Chinese when the phone is, as iOS has them
         *  (zh-Hans.lproj/Localizable.strings). */
        private val zhWords = mapOf(
            "Summarize the conversation to free up context" to "压缩对话，腾出上下文",
            "Start a new conversation" to "开始新对话",
            "Choose the model" to "选择模型",
            "Review a pull request" to "审查 Pull Request",
            "Show how much context is used" to "查看上下文用量",
            "Resume an earlier conversation" to "继续之前的对话",
            "Review the current changes" to "审查当前改动",
            "Switch model for this session" to "切换本会话的模型",
            "Switch model for this session only" to "仅为本会话切换模型",
            "Start a new session" to "开始新会话",
            "Clear the conversation context in place, keeping the session" to "清空对话上下文，保留会话",
            "Manually compact the session context" to "手动压缩会话上下文",
            "Summarize the session into a handoff document and compact in place" to "把会话总结成交接文档并就地压缩",
            "Resume a different session" to "切换到另一个会话",
            "Retry the last failed agent turn" to "重试上一轮失败的回合",
            "Toggle plan mode (agent plans before executing)" to "切换计划模式（先计划再执行）",
            "Toggle goal mode (persistent autonomous objective for this session)" to "切换目标模式（为本会话设定持续的自主目标）",
            "Ask a side question" to "问一个旁支问题",
            "Queue a message for after the agent yields" to "排一条消息，等 agent 停下后发送",
            "Toggle fast service" to "切换快速服务",
            "Show estimated context usage breakdown" to "查看上下文用量明细",
            "Show provider usage and limits" to "查看服务商用量和额度",
            "View or modify the agent's todo list" to "查看或修改 agent 的待办",
            "Rename the current session (omit title to generate)" to "重命名当前会话（不填标题则自动生成）",
            "Export session to HTML file" to "把会话导出为 HTML 文件",
            "Restart omp with the same launch flags, resuming this session" to "用相同参数重启 omp 并继续本会话",
            "Quit omp" to "退出 omp",
            "Set reasoning effort (thinking level) for this session" to "设置本会话的推理强度（思考等级）",
            "Toggle loop mode: the next prompt re-submits after every yield" to "切换循环模式：下一条消息在每次停下后重新提交",
            "Have the agent interview you in chat, then set up goal mode" to "让 agent 先在对话里问你几个问题，再设定目标模式",
            "Re-open the plan review for the latest plan (plan mode only)" to "重新打开最近一份计划的审阅（仅计划模式）",
            "Toggle vibe mode (persistent fast/good worker sessions; read-only toolset)" to "切换 vibe 模式（持久的 fast/good worker 会话；只读工具集）",
            "Toggle Ultrafast service on supported OpenAI-family models" to "在支持的 OpenAI 系模型上切换 Ultrafast 服务",
            "Toggle slow mode (flex tier, lower priority)" to "切换慢速模式（flex 档，低优先级）",
            "Toggle listing available skills in the system prompt (session only)" to "切换是否在系统提示里列出可用技能（仅本会话）",
            "Toggle extended context windows" to "切换扩展上下文窗口",
            "Toggle computer use for this session" to "切换本会话的电脑操作",
            "Toggle the advisor (a second model that reviews each turn and injects notes)" to "切换顾问（第二个模型审阅每一轮并加批注）",
            "Force next turn to use a specific tool" to "强制下一轮使用指定工具",
            "Send a prompt later: after a duration, at a time, or when the rate limit resets" to "稍后发送：一段时间后、某个时间点或额度重置时",
            "Freeze all agents (main, subagents, advisor) until resumed" to "冻结所有 agent（主 agent、子 agent、顾问）直到恢复",
            "Run a full background agent on tangential work" to "让一个完整的后台 agent 处理旁支工作",
            "Detect and fix project diagnostics with parallel subagents" to "用并行子 agent 检测并修复项目诊断问题",
            "Forge a rule from a complaint to stop a recurring behavior" to "根据一句抱怨生成规则，阻止反复出现的行为",
            "Build (or reuse) an eval for an LLM flow, then hillclimb it unattended" to "为 LLM 流程构建（或复用）评测，然后无人值守地优化",
            "Commit only the changes this agent and its subagents made" to "只提交这个 agent 和它的子 agent 做的改动",
            "Arm, restart, or cancel a one-shot model handoff" to "设置、重启或取消一次性的模型交接",
            "Save and switch model presets (role models + thinking level)" to "保存和切换模型预设（各角色模型 + 思考等级）",
            "Show or set sampling overrides for this session (provider support varies)" to "查看或设置本会话的采样参数（视服务商支持）",
            "Reset provider stream state without changing the local transcript" to "重置服务商的流状态，不改本地记录",
            "Drop heavy content from context (tool results, large blocks)" to "从上下文丢掉大块内容（工具结果、大段文本）",
            "Delete the current session and start a new one" to "删除当前会话并开始新会话",
            "Rewind to a previous message in a new session, keeping this one unchanged" to "在新会话里回到之前的某条消息，本会话不变",
            "Fork this session, or open it in a multiplexer pane or window" to "分叉本会话，或在多路复用器的窗格或窗口里打开",
            "Navigate session tree (switch branches)" to "浏览会话树（切换分支）",
            "Pin or unpin a session at the top of the resume list" to "在恢复列表顶部置顶或取消置顶会话",
            "Unpin a session from the top of the resume list" to "取消会话在恢复列表顶部的置顶",
            "Move the current session to a different directory" to "把当前会话移到另一个目录",
            "Move this session into a new worktree, changes included" to "把本会话连同改动移到新的 worktree",
            "Add a workspace directory to this session (multi-root)" to "为本会话添加工作目录（多根）",
            "Remove a workspace directory from this session" to "从本会话移除工作目录",
            "List this session's workspace directories" to "列出本会话的工作目录",
            "Session management commands" to "会话管理命令",
            "Show async background jobs status" to "查看后台异步任务状态",
            "Show tools currently visible to the agent" to "查看 agent 当前可见的工具",
            "Inspect and operate memory maintenance" to "查看并维护记忆",
            "Manage saved and session secrets (list, add, rm)" to "管理已保存和本会话的密钥（list、add、rm）",
            "Manage MCP servers (add, list, remove, test)" to "管理 MCP 服务器（add、list、remove、test）",
            "Manage SSH hosts (add, list, remove)" to "管理 SSH 主机（add、list、remove）",
            "Search, install, and update registry skills; review learned skills" to "搜索、安装和更新技能；查看学到的技能",
            "View and manage installed plugins" to "查看和管理已安装的插件",
            "Manage marketplace plugin sources and installed plugins" to "管理插件市场来源和已安装的插件",
            "Reload plugin skills, commands, agents, and MCP" to "重新加载插件的技能、命令、agent 和 MCP",
            "Open Extension Control Center dashboard" to "打开扩展控制中心",
            "Open the agents hub (per-agent model, prewalk, and advisor)" to "打开 agent 中心（各 agent 的模型、prewalk 和顾问）",
            "Open the live Agent Hub (subagents, including finished ones)" to "打开实时 Agent Hub（含已完成的子 agent）",
            "Open the git UI (split diff viewer, staging, commit composer)" to "打开 git 界面（分栏 diff、暂存、提交）",
            "Open a session local:// file in \$EDITOR (picker when no name given)" to "在 \$EDITOR 里打开会话的 local:// 文件（不给名字时弹出选择）",
            "Pick text or code from the conversation to copy" to "从对话里挑文字或代码复制",
            "Open the last link from the conversation in your browser" to "在浏览器里打开对话中的最后一个链接",
            "Copy session transcript to clipboard (and write LLM request JSON to tmp)" to "把会话记录复制到剪贴板（并把 LLM 请求 JSON 写到 tmp）",
            "Share session via an encrypted link (share server or secret gist)" to "通过加密链接分享会话（分享服务器或私密 gist）",
            "Share this session live via a relay" to "通过中继实时分享本会话",
            "Join a shared collab session" to "加入共享的协作会话",
            "Leave the collab session" to "离开协作会话",
            "Open this session's trace in the stats dashboard" to "在统计面板里打开本会话的 trace",
            "Launch the local stats dashboard" to "启动本地统计面板",
            "Plan, run, inspect, import, and compare security scans" to "规划、运行、查看、导入和比较安全扫描",
            "Start Codex-backed realtime voice mode" to "开启基于 Codex 的实时语音模式",
            "Start or stop recording this screen to a replayable file (omp play)" to "开始或停止把屏幕录成可回放的文件（omp play）",
            "Toggle browser eval-prelude headless vs visible mode" to "切换浏览器的无头/可见模式",
            "Forget every file and folder approval Ask and remember has recorded" to "忘掉「询问并记住」记下的所有文件和文件夹授权",
            "Open debug tools selector" to "打开调试工具选择器",
            "Open settings menu" to "打开设置菜单",
            "Open provider setup" to "打开服务商设置",
            "Login with OAuth provider" to "用 OAuth 服务商登录",
            "Logout from OAuth provider" to "退出 OAuth 服务商登录",
            "Show all keyboard shortcuts" to "查看所有快捷键",
            "Show changelog entries" to "查看更新日志",
            "Select model" to "选择模型",
            "Set thinking level" to "设置思考强度",
            "Create a new fork from a previous user message" to "从之前的一条消息分叉出新会话",
            "Duplicate the current session at the current position" to "在当前位置复制本会话",
            "Show session info and stats" to "查看会话信息和统计",
            "Set session display name" to "设置会话名称",
            "Export the session" to "导出会话",
            "Reload extensions, skills, prompts and themes" to "重新加载扩展、技能、提示词和主题",
            "Quit pi" to "退出 pi",
        )

        private fun w(en: String): String =
            if (zh) me.yetone.alma.support.L10n.hant(en) ?: zhWords[en]?.let { me.yetone.alma.support.L10n.zh(it) } ?: en
            else me.yetone.alma.support.L10n.tr(en)

        /** The agent's own commands people reach for most. */
        fun builtIn(agent: String?): List<AgentCommand> = when (agent) {
            "claude" -> listOf(
                AgentCommand("compact", w("Summarize the conversation to free up context")),
                AgentCommand("clear", w("Start a new conversation")),
                AgentCommand("model", w("Choose the model")),
                AgentCommand("review", w("Review a pull request")),
                AgentCommand("context", w("Show how much context is used")),
                AgentCommand("resume", w("Resume an earlier conversation")),
            )
            "codex" -> listOf(
                AgentCommand("compact", w("Summarize the conversation to free up context")),
                AgentCommand("new", w("Start a new conversation")),
                AgentCommand("model", w("Choose the model")),
                AgentCommand("review", w("Review the current changes")),
            )
            // pi's own (Discord: -。-); those that open a full-screen view in its TUI are left out.
            "pi" -> listOf(
                AgentCommand("model", w("Select model"), "<provider/model>"),
                AgentCommand("thinking", w("Set thinking level"), "<level>"),
                AgentCommand("new", w("Start a new session")),
                AgentCommand("resume", w("Resume a different session")),
                AgentCommand("compact", w("Manually compact the session context")),
                AgentCommand("fork", w("Create a new fork from a previous user message")),
                AgentCommand("clone", w("Duplicate the current session at the current position")),
                AgentCommand("session", w("Show session info and stats")),
                AgentCommand("name", w("Set session display name"), "<name>"),
                AgentCommand("export", w("Export the session"), "[path]"),
                AgentCommand("reload", w("Reload extensions, skills, prompts and themes")),
                AgentCommand("quit", w("Quit pi")),
            )
            // omp's own, all of them: one that opens a full-screen view in its TUI shows on the screen.
            "omp" -> listOf(
                AgentCommand("model", w("Switch model for this session")),
                AgentCommand("switch", w("Switch model for this session only"), "[model]"),
                AgentCommand("new", w("Start a new session")),
                AgentCommand("clear", w("Clear the conversation context in place, keeping the session")),
                AgentCommand("compact", w("Manually compact the session context")),
                AgentCommand("handoff", w("Summarize the session into a handoff document and compact in place"), "[focus instructions]"),
                AgentCommand("resume", w("Resume a different session"), "[session id]"),
                AgentCommand("retry", w("Retry the last failed agent turn")),
                AgentCommand("plan", w("Toggle plan mode (agent plans before executing)"), "[prompt]"),
                AgentCommand("goal", w("Toggle goal mode (persistent autonomous objective for this session)")),
                AgentCommand("btw", w("Ask a side question"), "[question]"),
                AgentCommand("queue", w("Queue a message for after the agent yields"), "<message>"),
                AgentCommand("fast", w("Toggle fast service")),
                AgentCommand("context", w("Show estimated context usage breakdown")),
                AgentCommand("usage", w("Show provider usage and limits")),
                AgentCommand("todo", w("View or modify the agent's todo list")),
                AgentCommand("rename", w("Rename the current session (omit title to generate)"), "[title]"),
                AgentCommand("export", w("Export session to HTML file"), "[path]"),
                AgentCommand("restart", w("Restart omp with the same launch flags, resuming this session")),
                AgentCommand("effort", w("Set reasoning effort (thinking level) for this session"), "[level]"),
                AgentCommand("loop", w("Toggle loop mode: the next prompt re-submits after every yield"), "[count]"),
                AgentCommand("guided-goal", w("Have the agent interview you in chat, then set up goal mode")),
                AgentCommand("plan-review", w("Re-open the plan review for the latest plan (plan mode only)")),
                AgentCommand("vibe", w("Toggle vibe mode (persistent fast/good worker sessions; read-only toolset)")),
                AgentCommand("ultrafast", w("Toggle Ultrafast service on supported OpenAI-family models")),
                AgentCommand("slow", w("Toggle slow mode (flex tier, lower priority)")),
                AgentCommand("skillful", w("Toggle listing available skills in the system prompt (session only)")),
                AgentCommand("extended-context", w("Toggle extended context windows")),
                AgentCommand("computer", w("Toggle computer use for this session")),
                AgentCommand("advisor", w("Toggle the advisor (a second model that reviews each turn and injects notes)")),
                AgentCommand("force", w("Force next turn to use a specific tool"), "<tool>"),
                AgentCommand("schedule", w("Send a prompt later: after a duration, at a time, or when the rate limit resets")),
                AgentCommand("pause", w("Freeze all agents (main, subagents, advisor) until resumed")),
                AgentCommand("tan", w("Run a full background agent on tangential work")),
                AgentCommand("cleanse", w("Detect and fix project diagnostics with parallel subagents")),
                AgentCommand("omfg", w("Forge a rule from a complaint to stop a recurring behavior")),
                AgentCommand("ratchet", w("Build (or reuse) an eval for an LLM flow, then hillclimb it unattended")),
                AgentCommand("commit", w("Commit only the changes this agent and its subagents made")),
                AgentCommand("prewalk", w("Arm, restart, or cancel a one-shot model handoff")),
                AgentCommand("modelpreset", w("Save and switch model presets (role models + thinking level)")),
                AgentCommand("sampling", w("Show or set sampling overrides for this session (provider support varies)")),
                AgentCommand("fresh", w("Reset provider stream state without changing the local transcript")),
                AgentCommand("shake", w("Drop heavy content from context (tool results, large blocks)")),
                AgentCommand("delete", w("Delete the current session and start a new one")),
                AgentCommand("branch", w("Rewind to a previous message in a new session, keeping this one unchanged")),
                AgentCommand("fork", w("Fork this session, or open it in a multiplexer pane or window")),
                AgentCommand("tree", w("Navigate session tree (switch branches)")),
                AgentCommand("pin", w("Pin or unpin a session at the top of the resume list")),
                AgentCommand("unpin", w("Unpin a session from the top of the resume list")),
                AgentCommand("move", w("Move the current session to a different directory"), "<path>"),
                AgentCommand("wt", w("Move this session into a new worktree, changes included")),
                AgentCommand("add-dir", w("Add a workspace directory to this session (multi-root)"), "<path>"),
                AgentCommand("remove-dir", w("Remove a workspace directory from this session"), "<path>"),
                AgentCommand("dirs", w("List this session's workspace directories")),
                AgentCommand("session", w("Session management commands")),
                AgentCommand("jobs", w("Show async background jobs status")),
                AgentCommand("tools", w("Show tools currently visible to the agent")),
                AgentCommand("memory", w("Inspect and operate memory maintenance")),
                AgentCommand("secrets", w("Manage saved and session secrets (list, add, rm)")),
                AgentCommand("mcp", w("Manage MCP servers (add, list, remove, test)")),
                AgentCommand("ssh", w("Manage SSH hosts (add, list, remove)")),
                AgentCommand("skills", w("Search, install, and update registry skills; review learned skills")),
                AgentCommand("plugins", w("View and manage installed plugins")),
                AgentCommand("marketplace", w("Manage marketplace plugin sources and installed plugins")),
                AgentCommand("reload-plugins", w("Reload plugin skills, commands, agents, and MCP")),
                AgentCommand("extensions", w("Open Extension Control Center dashboard")),
                AgentCommand("agents", w("Open the agents hub (per-agent model, prewalk, and advisor)")),
                AgentCommand("hub", w("Open the live Agent Hub (subagents, including finished ones)")),
                AgentCommand("git", w("Open the git UI (split diff viewer, staging, commit composer)")),
                AgentCommand("local", w("Open a session local:// file in \$EDITOR (picker when no name given)"), "[name]"),
                AgentCommand("copy", w("Pick text or code from the conversation to copy")),
                AgentCommand("open", w("Open the last link from the conversation in your browser")),
                AgentCommand("dump", w("Copy session transcript to clipboard (and write LLM request JSON to tmp)")),
                AgentCommand("share", w("Share session via an encrypted link (share server or secret gist)")),
                AgentCommand("collab", w("Share this session live via a relay")),
                AgentCommand("join", w("Join a shared collab session")),
                AgentCommand("leave", w("Leave the collab session")),
                AgentCommand("trace", w("Open this session's trace in the stats dashboard")),
                AgentCommand("stats", w("Launch the local stats dashboard")),
                AgentCommand("security", w("Plan, run, inspect, import, and compare security scans")),
                AgentCommand("live", w("Start Codex-backed realtime voice mode")),
                AgentCommand("record", w("Start or stop recording this screen to a replayable file (omp play)")),
                AgentCommand("browser", w("Toggle browser eval-prelude headless vs visible mode")),
                AgentCommand("forget-approvals", w("Forget every file and folder approval Ask and remember has recorded")),
                AgentCommand("debug", w("Open debug tools selector")),
                AgentCommand("settings", w("Open settings menu")),
                AgentCommand("setup", w("Open provider setup")),
                AgentCommand("login", w("Login with OAuth provider")),
                AgentCommand("logout", w("Logout from OAuth provider")),
                AgentCommand("hotkeys", w("Show all keyboard shortcuts")),
                AgentCommand("changelog", w("Show changelog entries")),
                AgentCommand("quit", w("Quit omp")),
            )
            else -> emptyList()
        }

        /** Names starting with what was typed first, then names containing it. */
        fun matching(query: String, all: List<AgentCommand>): List<AgentCommand> {
            val q = query.lowercase()
            if (q.isEmpty()) return all
            val starts = all.filter { it.name.lowercase().startsWith(q) }
            val contains = all.filter { !it.name.lowercase().startsWith(q) && it.name.lowercase().contains(q) }
            return starts + contains
        }

        /** What follows a leading "/" while the command name is being typed. */
        fun slashQuery(text: String): String? {
            if (!text.startsWith("/") || text.any { it.isWhitespace() }) return null
            return text.drop(1)
        }

        /** What the agent's composer lists mentions after (GET
         *  /api/herdr/commands?kind=mentions): '$' for codex's skills, '@'
         *  for Claude Code's subagents (X: @Michael25651150); null for one
         *  with none. As on iOS. */
        fun mentionSigil(agent: String?): Char? = when (agent) {
            "codex" -> '$'
            "claude" -> '@'
            else -> null
        }

        /** The "@name" (or "$name") being typed at the end of the text, at
         *  its start or after a space (a mail address's "@" is none): the
         *  name so far, and the sigil's index. */
        fun mentionQuery(text: String, sigil: Char): Pair<String, Int>? {
            val at = text.lastIndexOf(sigil)
            if (at < 0) return null
            if (at > 0 && !text[at - 1].isWhitespace()) return null
            val name = text.substring(at + 1)
            if (!name.all { it.code < 128 && (it.isLetterOrDigit() || it in "_:.-") }) return null
            return name to at
        }

        /** The mentions whose names match, "agent-" typed in front of a
         *  subagent's or not. Ranks full-name prefixes first, then `:`-segment
         *  prefixes (e.g. `tools:tester` for `test`), then substring matches. */
        fun matchingMentions(query: String, all: List<AgentCommand>, sigil: Char): List<AgentCommand> {
            val raw = if (sigil == '@' && query.lowercase().startsWith("agent-")) query.drop(6) else query
            val q = raw.lowercase()
            if (q.isEmpty()) return all
            val fullPrefix = all.filter { it.name.lowercase().startsWith(q) }
            val segPrefix = all.filter { cmd ->
                val n = cmd.name.lowercase()
                !n.startsWith(q) && n.split(':').any { it.startsWith(q) }
            }
            val contains = all.filter { cmd ->
                val n = cmd.name.lowercase()
                !n.startsWith(q) && !n.split(':').any { it.startsWith(q) } && n.contains(q)
            }
            return fullPrefix + segPrefix + contains
        }

        /** What a picked mention puts in the message: "@agent-<name>", the
         *  form Claude Code takes typed or pasted, or codex's "$<name>". */
        fun mentionText(name: String, sigil: Char): String = if (sigil == '@') "@agent-$name" else "$sigil$name"
    }
}
