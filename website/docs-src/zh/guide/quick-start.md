# 快速开始

5 分钟内开始使用 Alma。

## 1. 配置服务商

首次启动 Alma 时，你需要配置至少一个 AI 服务商。

1. 打开 **设置**（`Cmd/Ctrl + ,`）
2. 进入 **服务商** 选项卡
3. 选择一个服务商（如 OpenAI）
4. 输入你的 API 密钥
5. 点击 **保存**

::: tip
如果你没有 API 密钥，可以从服务商的官网获取：
- [OpenAI API Keys](https://platform.openai.com/api-keys)
- [Anthropic Console](https://console.anthropic.com/)
- [Google AI Studio](https://makersuite.google.com/app/apikey)
:::

## 2. 配置 Tool Model

Tool Model 用于处理后台操作，如工具选择、记忆和对话标题生成。它应该**快速、高效、便宜**——千万别选又慢又贵的模型（比如推理模型或大型对话模型），否则每次后台操作都会拖慢整个体验。

1. 前往 **设置** → **通用**
2. 找到 **Tool Model** 部分
3. 选择一个快速模型（如 `gpt-4o-mini` 或 `claude-haiku-4-5`）
4. 点击 **测试** 验证性能

::: tip
参见 [Tool Model 设置](/zh/settings/general#tool-model) 了解详细配置指南和推荐模型。
:::

## 3. 选择聊天模型

1. 点击聊天输入框上方的模型选择器
2. 选择一个模型（如 `gpt-4o-mini` 或 `claude-3-5-sonnet`）

## 4. 开始聊天

在输入框中输入消息，按 **Enter** 发送。

```
你好！你能做什么？
```

## 5. 尝试工具

启用工具让 AI 能够执行操作：

1. 点击输入框中的 **工具** 图标
2. 选择 **自动** 模式
3. 尝试这些请求：

```
搜索一下最新的 AI 新闻
```

```
读取 package.json 文件
```

## 6. 设置工作区

将聊天与项目目录关联：

1. 点击侧边栏中的工作区图标
2. 选择一个项目文件夹
3. AI 现在可以访问你的文件了

## 下一步

- [跟着做：三个例子](/zh/guide/examples) - 从改一处代码到每天早上的摘要
- [聊天界面](/zh/guide/chat) - 深入了解聊天功能
- [功能概览](/zh/features/) - 探索所有功能
- [服务商设置](/zh/providers/) - 配置更多服务商
