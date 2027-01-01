# 779: Cursor 改名后，Alma 认不出它

2026-12-29 · X: @ftfy6476 · 桌面端「用以下应用打开工作区」

## What happened

- macOS 上 Cursor 更新之后，「用以下应用打开工作区」里没有它了。
- 列表里也没有的编辑器（比如 Winc），用户没有办法加进来。

## Cause

- Cursor 的 macOS 应用从 2026-11-30 起改名为 `Grok Build.app`，Alma 只按 `Cursor.app` 这个文件名找。
- 应用标识、`cursor` 命令和 `cursor://` 链接都没有变，所以变的只有这一处。
- 编辑器列表写死在代码里，没有让用户自己选的入口。

## Fix

- `edRenamed` 记下改过的名字：先找新名字，再找旧名字。找到哪个，就显示哪个的名字，并按它的完整路径打开。两个应用可能同时留在电脑上，这时用新的。
- 列表最后多了一项「选择应用…」，设置里和标题栏图标的右键菜单里都有。选中的应用会留在列表里。
- 选的应用本来就是 Alma 认识的，就直接选中那一项。选的文件不能运行，就提示，原来的选择不变。
- 跳到某一行：基于 VS Code 的编辑器自带 `product.json`，里面写着自己的链接协议，照它来跳。其他应用只打开文件。

## Checks

- `TestEdMacFind`：只有旧名字、两个名字都在、从没改过名的，各一例。
- `TestEdOwnApp`、`TestEdProduct`、`TestEdAppName`，加上设置页从头走到尾的 `TestEdChooseInSettings`，并看过截图。
- 改名的事实是从官网下载的 3.36.17 安装包里读出来的（`Info.plist`、`product.json`）。

## Lesson

- 应用的文件名会变，应用标识不会。按名字找别人的应用时，要想到它会改名。
- 写死的列表总会缺一项，要给用户一个自己选的入口。

## Not covered

- 没有在真实电脑上用 Grok Build 和 Winc 点开试过。
- Windows 上安装包改了名，安装目录还是 `cursor`，所以没有改动。
