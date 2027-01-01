# 设置概览

Alma 通过设置面板提供广泛的自定义选项。

## 访问设置

- 按 `Cmd+,` (macOS) 或 `Ctrl+,` (Windows)
- 点击侧边栏的**齿轮图标**

## 设置分类

| 分类 | 内容 |
|------|------|
| [通用](/zh/settings/general) | 工具模型、语言、启动和窗口行为 |
| [提供商](/zh/settings/providers) | AI 服务商、API 密钥和订阅登录（Codex、Cursor） |
| Agents | 子代理可以委派的专家团队及其模型 |
| 渠道 | 通过 Telegram、Discord、飞书/Lark、微信或邮件和 Alma 对话 |
| Git | 生成提交信息用的模型和语言 |
| [聊天](/zh/settings/chat) | 回复参数、工具、音效 |
| 图像生成 | 生成和编辑图片用的模型 |
| [快捷提示](/zh/settings/prompts) | 常用提示词 |
| [记忆](/zh/settings/memory) | 记忆和检索 |
| [MCP 服务器](/zh/settings/mcp) | Model Context Protocol 服务器 |
| [技能](/zh/settings/skills) | 已安装的技能 |
| 插件 | 已安装的插件和插件市场 |
| 钩子 | 在代理生命周期事件上运行的 shell 命令 |
| [定时任务](/zh/features/scheduled-tasks) | 周期任务和一次性任务、运行记录 |
| [语音](/zh/settings/whisper) | 语音转文字和朗读声音 |
| [网络搜索](/zh/settings/websearch) | 搜索引擎 |
| 浏览器扩展 | [让 Alma 使用你自己的浏览器](/zh/features/chrome-relay) |
| [远程访问](/zh/guide/mobile) | 配对 iPhone 或 Android 手机 |
| 团队 | [共享代理和对话](/zh/features/team) |
| [用户界面](/zh/settings/ui) | 外观、字体、布局 |
| [配色方案](/zh/settings/themes) | 主题、深色和浅色模式 |
| [网络](/zh/settings/network) | 代理和连接 |
| [快捷键](/zh/settings/keybindings) | 键盘快捷键 |
| 密钥 | 加密保存、以环境变量交给代理的令牌，写入后不可读回 |
| 数据 | 存储位置、备份、导出和导入 |
| 权限 | Alma 在这台电脑上获得的系统权限 |
| 使用量 | 各模型的 token 用量和费用 |
| [关于](/zh/settings/about) | 版本、更新和手机 App |

## 快捷设置

部分设置可以直接从聊天界面访问：

- **模型选择**：点击聊天标题中的模型名称
- **工具**：点击输入区域的工具图标
- **扩展思考**：点击大脑图标切换扩展思考
- **工作区**：点输入框里的「+」，再点「选择项目」

## 设置存储

设置存储在本地：
- macOS: `~/Library/Application Support/alma/`
- Windows: `%APPDATA%/alma/`
- Linux: `~/.config/alma/`

## 备份、导出和导入

**设置 › 数据** 里可以选择 Alma 的数据存放位置、开启自动备份，以及导出或导入设置、服务商、聊天记录、Prompt Apps、项目、MCP 服务器、主题和记忆。导出时可以自己勾选要包含哪些。

## 键盘快捷键

在**设置** → **快捷键**中自定义键盘快捷键。

| 操作 | 默认值 (macOS) | 默认值 (Windows) |
|------|----------------|------------------|
| 新建聊天 | `Cmd+N` | `Ctrl+N` |
| 设置 | `Cmd+,` | `Ctrl+,` |
| 切换侧边栏 | `Cmd+B` | `Ctrl+B` |
| 搜索对话 | `Cmd+F` | `Ctrl+F` |
| 快捷聊天 | `Cmd+Shift+Space` | `Ctrl+Shift+Space` |
| 切换 Whisper | `Cmd+Shift+V` | `Ctrl+Shift+V` |
