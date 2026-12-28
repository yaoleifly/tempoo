# General Settings

Basic application settings and behavior.

## Tool Model

The Tool Model is a small, fast model that does Alma's helper work, separate from the model you chat with. Several of its jobs run before a reply starts, so a slow tool model makes every reply start late.

### What it does

- **Tool and skill picks**: in Auto mode, chooses the tools and skills for each message before the reply starts. Skills can have their own model in **Settings** → **Chat**.
- **Memory**: rewrites your message into a search query before the reply, and extracts and tidies memories afterwards. **Settings** → **Memory** can set its own model.
- **Bash risk checks**: rates a shell command's risk before it runs.
- **ToolSearch**: finds a tool the AI asks for mid-reply.
- **Names**: chat titles and worktree branch names.
- **Background work**: follow-up suggestions, skill extraction, activity summaries, and the Discord, Telegram and Feishu bots.

### Time limits

- The reply waits **at most 2 seconds** for the tool and skill picks. If they're late, it starts with the everyday tools and the chat's earlier ones, and uses ToolSearch for the rest. See [How Auto works](/features/tools#how-auto-works).
- The memory query rewrite gets **1.5 seconds**. After that, Alma searches with your message as written.
- A Bash risk check gets 10 seconds. If it fails, Alma asks before running the command.

### Choosing a model

Pick a fast model without reasoning:

| Provider | Model |
|----------|-------|
| OpenAI | `gpt-4o-mini` |
| Anthropic | `claude-haiku-4-5` |
| Google | `gemini-2.5-flash`, `gemini-2.0-flash` |

Alma asks the tool model for as little reasoning as its provider allows: low effort for OpenAI reasoning models (GPT-5, GPT-6, o-series, including through Codex), thinking off for Gemini 2.5 Flash and DeepSeek, and the minimum for Gemini 2.5 Pro and Gemini 3. Claude models don't think unless asked. Even at low effort a reasoning model thinks before it answers, so it is slower than the models above.

### Auto-detection

With no Tool Model set, Alma picks one from your enabled providers that have a key or sign-in:

1. It tries OpenAI, then Anthropic, then Google providers. Plugin providers count by the API they use.
2. It takes the provider's first preferred model: `gpt-4o-mini`, `claude-haiku-4-5`, or `gemini-2.5-flash`.
3. A provider with a custom base URL is used only if its model list has a preferred model.

If nothing matches, there is no tool model. Auto mode then uses the everyday tools, and Bash commands ask before running. The detected model is marked **Recommended** in the picker. After picking a model yourself, click ↺ on that row, or **Pick automatically** at the top of the list, to go back to it.

### Testing

Click **Test Model** to run a real tool pick. Alma shows the picked tools, the time, and a verdict:

| Verdict | When |
|---------|------|
| **Model Unusable** | Over 5 seconds |
| **Model Too Expensive** | Over $0.80 per million input tokens or $4 per million output tokens |
| **Model Too Slow** | Over 2.5 seconds |
| **Test Passed** | Otherwise |

## Language

Choose the interface language:
- **English** (en)
- **Chinese** (zh)
- **Japanese** (ja)

Changes take effect immediately.

## Startup

### Auto-Start
Launch Alma automatically when you log in to your computer.

### Start Minimized
Start in the system tray instead of opening a window.

## Window Behavior

### Minimize to Tray
When minimizing the window, minimize to system tray instead of taskbar.

### Close to Tray
When clicking the close button, minimize to tray instead of quitting the application.

::: tip
These options are useful for keeping Alma running in the background for quick access via the Quick Chat shortcut.
:::

## Quick Chat

### Hide on Blur
When the Quick Chat window loses focus, automatically hide it.

When enabled, the Quick Chat window will close when you click outside of it. When disabled, it stays visible until you explicitly close it.
