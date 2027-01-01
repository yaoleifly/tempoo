# 工具使用

工具让 AI 能动手做事：读写文件、执行命令、搜索网页、操作浏览器。Alma 只保留一小组内置工具。其余能力（待办列表、规划模式、Notebook、记忆、定时任务、生图等）都是 [技能](/zh/features/skills)，AI 需要时通过 **Skill** 工具加载。

## 内置工具

| 分类 | 工具 |
|------|------|
| 文件 | **Read**、**Write**、**Edit**、**Glob**、**Grep** |
| Shell | **Bash**、**BashOutput**（读取后台命令的输出）、**KillShell** |
| 网络 | **WebSearch**、**WebFetch** |
| 代理 | **Task** / **TaskOutput**（子代理）、**Skill**、**SlashCommand**、**ToolSearch**、**AskUserQuestion**、**AttemptCompletion** |
| 图表与组件 | **pieChart**、**barChart**、**widgetRenderer**、**widgetReadme** |
| 浏览器 | **BrowserOpen**、**BrowserClick**、**BrowserType**、**BrowserScreenshot**、**BrowserRead**、**BrowserReadDom**、**BrowserEval**、**BrowserBack**、**BrowserForward**、**BrowserReload**、**BrowserClose** |
| 你的浏览器 | **ChromeRelayListTabs**、**ChromeRelayNavigate**、**ChromeRelayClick**、**ChromeRelayType**、**ChromeRelayScreenshot**、**ChromeRelayRead**、**ChromeRelayReadDom**、**ChromeRelayEval**、**ChromeRelayScroll**、**ChromeRelayBack**、**ChromeRelayForward**、**ChromeRelayUpload** |
| 演示文稿 | **PresentationCreate**、**PresentationUpsertSlide**、**PresentationRender**、**PresentationReview** 及其辅助工具 |

Browser 系列工具操作 Alma 打开的一个可见浏览器窗口。ChromeRelay 系列工具通过[浏览器扩展](/zh/features/chrome-relay)使用你自己的浏览器，沿用已有的登录状态，只在自己的标签页组里操作。它们的操作会返回一份回执（匹配到的元素、触发的跳转、新开的标签页），而不只是一个成功标志。

**ToolSearch** 让 AI 在回复中途找到并启用一开始没给它的工具。

来自 [MCP 服务器](/zh/features/mcp) 的工具显示为 `serverName__toolName`。

## 选择工具

点击输入框里的 **工具**：

- **自动**：Alma 为每条消息挑选工具，这是默认设置。
- 或者按分类（网络与搜索、项目与文件、Shell 与进程、规划与指令）勾选需要的工具。也可以用 **全选** 和 **全不选**。

新对话的初始选择来自 **设置** → **聊天** → **默认工具选择**：自动、全部工具（所有内置工具加上已启用的 MCP 服务器）或禁用工具。iOS 和 Android 应用没有工具选择器，沿用对话保存的选择，没有则用这个默认值。

### 自动模式如何工作

1. 回复开始前，[工具模型](/zh/settings/general#tool-model) 读取你的消息并挑选工具，同时查找相关技能和记忆。
2. 回复**最多等 2 秒**。
3. 超时的话，回复不再等待，直接带着常用工具（**Read**、**Edit**、**Write**、**Bash**、**Task**、**Skill** 及其辅助工具）和对话已有的工具开始。AI 需要别的工具时用 **ToolSearch** 启用。迟到的结果会被丢弃。

自动模式下 AI 始终拥有 **ToolSearch**、**AskUserQuestion** 以及图表和组件工具。手动勾选时只有你选中的工具，外加图表和组件工具与 **AskUserQuestion**。

::: tip
如果自动模式下回复开始得慢，打开 **设置** → **通用** → **工具模型**，点击 **测试模型**。工具模型慢于 2 秒，每条消息都要白等满 2 秒。
:::

## 权限

只有 Shell 命令会先询问。读取、搜索和编辑文件都直接执行。

**Bash** 命令执行前：

- 普通的只读命令直接执行。
- 命中危险规则的命令（删除或覆盖文件、改动仓库、安装软件）会询问。
- 其他命令交给工具模型评估风险。没有工具模型或评估失败时，Alma 会询问。

询问时可以选择 **允许**、**始终允许**、**拒绝** 或 **拒绝并说明原因**。

每个对话都有自己的**权限模式**，在输入框里切换：电脑上在「+」菜单里，手机上在「更多」（⋯）菜单里：

- **每次确认**：工具运行前先询问。没改过设置时，对话都是这一项。
- **自动模式**：只有危险命令才询问。
- **完全授权**：这个对话里不再询问。

选了后两项，按钮旁边会显示当前模式，点它可以换回来。

想对所有对话生效，在 **设置** → **通用** → **工具权限** 中：

- **默认权限模式**：没有单独选过权限模式的对话都按它来，手机的设置里也有这一项。单独选过的对话保持自己的模式。选「完全授权」后，所有操作都不再询问。
- **只在高危命令时询问**：工具模型评为低或中风险的命令不再弹出询问。

## 搜索引擎

**设置** → **网络搜索** 可以选择 WebSearch 使用的引擎：Google（默认）、小红书或 DeepSeek。

## 故障排除

**"工具不可用"**
- 手动勾选时，确认已勾选该工具。
- 文件工具需要设置工作区。
- MCP 工具需要对应服务器已连接。

**回复开始得慢**
- 按上文测试你的工具模型。
