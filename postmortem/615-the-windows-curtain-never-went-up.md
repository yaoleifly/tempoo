# 615 Windows 的隐私屏从来没升起来过

- 日期：2026-12-26
- 平台：桌面端（Windows），连带 iOS、Android 的远程屏幕设置
- 反馈：Discord: SayaGoodBye（附了完整的复现说明）

## 现象

手机连着 Windows 上的 Alma，打开「隐私屏」没有任何反应。日志里每次都是同一句：`SetWindowDisplayAffinity` 失败，错误 8（`ERROR_NOT_ENOUGH_MEMORY`）。功能 12-08 上线，在这台电脑上试了 29 次，没有一次成功。

手机这边更糟：电脑一回「不支持」，设置里的「隐私屏」整行就不见了。选择还是「开」，但既看不见也关不掉，只有重新进设置的头一秒能瞥见它。

## 根因

两处，互相遮着：

1. 遮罩窗口带 `WS_EX_LAYERED`。这种窗口在第一次 `SetLayeredWindowAttributes`（或 `UpdateLayeredWindow`）之前没有合成表面。代码先建窗口，再调 `SetWindowDisplayAffinity`，最后才设分层属性；DWM 找不到表面，就回错误 8。名字叫「内存不足」，跟内存毫无关系。顺序反过来就成功。
2. 手机把「不支持」当成「没有这个功能」：状态是 `unsupported` 就不显示这一行。于是一次失败的原因，用户永远看不到。

第一处能藏三周，是因为第二处把唯一的提示也收走了，而 Windows 上真的升起遮罩的那个测试要手动开，平时的检查碰不到这段代码。

## 修复

- `sl_privacy_windows.go` 的 `create()`：建窗口 → 分层属性 → 显示亲和性 → 显示。`TestSlpWindowsAttributesBeforeAffinity` 在任何系统上都检查这个先后。
- iOS、Android：只要电脑报了状态，这一行就在；没能打开时开关保持「开」（可以关掉），下面写「这台电脑没能打开隐私屏」。

这次的 Windows 部分没有在真的 Windows 电脑上跑过，依据是反馈者在自己电脑上做的对照：同样的窗口，先设属性就成功，后设就每次都是错误 8。

## 教训

- 分层窗口的一切显示属性，都在 `SetLayeredWindowAttributes` 之后设。
- Win32 错误码的名字常常不是原因，先问「这个对象此刻完整了吗」。
- 功能失败时，不能把它的开关一起藏掉：藏掉的是用户唯一能看到的线索，也是唯一能关掉它的地方。
