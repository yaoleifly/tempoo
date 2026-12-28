# 565 · Linux 上聊天里的图片全是灰的

- 日期：2026-12-26
- 平台：Linux（服务器版和桌面版）
- 反馈：Discord 上的 yyyyyvcd

## 现象

Linux 服务器版，Codex 聊天里看过的图片只剩一块灰底。直接请求
`/api/herdr/image/<名字>.png` 得到 404，文件却好好地在磁盘上。

## 根因

Express 的 `res.sendFile(<绝对路径>)` 默认不发「点文件」，而它检查的是
**整条路径**的每一段，不只是文件名。Linux 的数据目录默认是
`~/.local/share/alma` 或 `~/.config/alma`，路径里本来就有点目录，于是每一张
图都 404。macOS 和 Windows 的数据目录不带点，所以一直没人发现。

Go 版照搬了这条检查（`containsDotFile`），碰到就交还给 Node，Node 再答一次
404。走同一条路的还有团队聊天的图片、活动记录的截图。

## 修复

- Go：`herdr` 的图片接口、`team.SendFile` / `SendFileCC` 不再检查整条路径。
  文件名在此之前已经按固定格式（或「必须在目录之内」）查过。
- Node：四处 `res.sendFile(绝对路径)` 加上 `{ dotfiles: 'allow' }`。
- 测试：图片、团队文件、活动截图三组测试的数据都改放在 `.local/share`、
  `.config` 这样的目录下。

## 教训

- `sendFile` 传绝对路径时，要么给 `root`，要么写明 `dotfiles: 'allow'`；
  该查的是用户给的那一段，不是我们自己的目录。
- 测试用的临时目录要像真实环境：Linux 的数据目录带点。
