# 663 · 手机上按 Super+W，Omarchy 弹出的是系统菜单

- **日期**：2026-12-27
- **平台**：iOS、Android（远程屏幕的按键）；Linux 电脑端（Wayland：Hyprland、Sway 等）
- **反馈**：midas（Discord，12-27）：「ios 手机客户端使用远程 omarchy 无法传入 super w 等快捷按键」；追问后说「电脑端有反应显示菜单」

## 现象

手机连着 Omarchy（Arch + Hyprland），在远程屏幕里发 Super+W，窗口不关，电脑上弹出一个菜单。Omarchy 里 Super+W 是关窗口，Super+Escape 才是系统菜单。

## 根因

两处，各自都足以让它失灵。

**一、手机上没有 Super。** 按键栏、快捷行和笔记本键盘上只有 ⌘。连 Linux 时 ⌘ 是故意当 Ctrl 用的（⌘C 在 Linux 上得是 Ctrl+C），所以手机上按「⌘ W」到电脑上是 Ctrl+W。除了 ⌘Space 会换成 Super+Space，手机上没有办法按出 Super；手机端把写成 `super+…` 的组合也解析成 ⌘，同样变成 Ctrl。

**二、电脑这头发的键码是错的。** Wayland 上按键走 `wtype`。它每次运行都现做一张键位表，只放这次要用的键，第一个键的键码就是 1。普通程序按键位表把键码换成字母，看不出问题；Hyprland 比对快捷键时默认看的是**键码**（Sway 的 `bindcode` 也是），而 evdev 的 1 就是 Escape。于是 Super+W 到了 Hyprland 那里成了 Super+Escape：系统菜单。别的组合也一样，打字则一切正常，所以一直没被发现。

## 修复

- 电脑端（`server-go/internal/linuxscreen/wlkeyboard.go`、`wlkeymap_unix.go`）：组合键和功能键不再经过 `wtype`，自己用 `zwp_virtual_keyboard_manager_v1` 建一个虚拟键盘，带一张完整的美式键位表，发真实键盘的 evdev 键码。合成器没有这个协议、或键不在表里，退回 `wtype`。打字仍然走 `wtype`，它能打出键位表以外的字。
- 手机端（iOS `ScreenKeys.swift` 等，Android `ScreenKeys.kt` 等）：多一个真正的 `super` 修饰键。电脑是 Linux 时，按键栏、快捷行和笔记本键盘上原来 ⌘ 的位置换成 Super，可以按住、可以锁定；笔记本键盘上另有 Ctrl 和 Alt。换快捷键预设时，如果主键变了，按住的键一并松开，免得一个看不见的键还按着。Mac 和 Windows 照旧。

## 验证

- 无界面的真实 Sway 1.9，快捷键按键码绑定：super+w、super+escape、super+shift+q、super+space、super+1、super+方向键、alt+tab、ctrl+tab 都触发各自的绑定；普通打字正常。
- 单元测试：键码与修饰位、键位表、退回 `wtype`；两台手机的按键拼写、三处键盘的布局、换预设松键；两端各看过截图。
- **没有**在真正的 Hyprland 上试过。
- 已知限制：键码按美式键盘算。合成器配的是别的布局、快捷键又按键码绑定时，字母位置可能对不上。

## 教训

- 「字打得出来」不等于「键按对了」。程序看字符，合成器看键码，两条路要分开测。
- 借用一个打字工具去按快捷键之前，先看它发的键码从哪里来。
- 修饰键的换算（⌘ → Ctrl）要留一条不换算的路，不然被换掉的那个键在另一头就永远按不出来。
