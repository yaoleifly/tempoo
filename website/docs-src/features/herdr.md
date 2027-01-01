---
title: herdr GUI client
description: Alma is a GUI client for herdr on macOS, Windows, Linux, iPhone and Android. Every Claude Code, Codex and pi agent shows up as a clean chat; the ones that need you rise to the top.
---

# herdr GUI client

[herdr](https://herdr.dev) is the runtime your coding agents live on: Claude Code, Codex, pi and the rest run in its panes, in workspaces and tabs, and keep running when you close the terminal. Alma is a GUI client for it, on **macOS, Windows, Linux, iPhone and Android**.

Agents keep running in herdr exactly as before. Alma connects to the herdr server on your computer and shows every pane as something you can read and answer.

## Getting started

1. Install and start herdr ([herdr.dev](https://herdr.dev)).
2. [Install Alma](/guide/installation) and open it.
3. Switch the sidebar to agents with the toggle at the top (⌘⇧A on the Mac).

There is nothing to configure. Alma looks for herdr's socket the same way herdr does:

| Where | Used when |
| --- | --- |
| `HERDR_SOCKET_PATH` or `HERDR_SOCKET` | Set in Alma's environment or your login shell |
| `<config>/herdr/sessions/<name>/herdr.sock` | `HERDR_SESSION` names a session |
| `<config>/herdr/herdr.sock` | The default session |

`<config>` is `XDG_CONFIG_HOME` if set, `%APPDATA%` on Windows, and `~/.config` otherwise. On Windows herdr listens on a named pipe, and Alma connects to that.

Alma also reads your login shell's environment, so a herdr started from a terminal is found even when Alma was opened from the Dock or the Start menu.

## Every agent as a chat

Pick a pane in the sidebar and Alma shows the agent's session as a conversation instead of a terminal:

- **Claude Code**, **Codex**, **pi**, **omp**, **Antigravity** (agy), **OpenCode**, **Grok Build** and **CodeBuddy Code** transcripts are read directly, with tool calls, subagents and file changes laid out in order. Any other agent shows as its live terminal.
- Type in the composer to answer. What you send goes to the agent in its pane, as if you had typed it there.
- Pick the agent's model and reasoning effort under the composer, for Claude Code, Codex, OpenCode 2 and others that can switch.
- Switch to the **screen** view any time to see the real terminal.

## Who needs you

The sidebar groups agents by status:

- **Needs input**: the agent asked you something and is waiting.
- **Working**: the agent is in the middle of a turn.
- **Done**: the agent finished, with unread turns marked.

Alma sends a desktop notification when an agent needs you or finishes. Mute a workspace or a tab from its menu when you don't want to hear from it.

While an agent works, Alma keeps the computer from going to sleep on its own, so a long run isn't cut short when you step away. The display still turns off, and closing a laptop's lid still puts it to sleep. The switch is **Settings › General › Keep the computer awake while agents work**.

## How much quota is left

The foot of the sidebar shows what each account has left, so you don't have to open them one by one. Each vendor shows its tightest window (for Antigravity, of Gemini's own quota), and with several accounts at one vendor, the account with the most left. Click it for every account, with what is left in each window and when it resets. Click a window there to have its figure in the sidebar instead: the 5 hours or the week, or both. Pin the accounts you always want to see.

- **Claude Code**, **Codex** and **Antigravity** need no setup: Alma reads the usage they record on this computer. When an agent hasn't run for a while, its figure says what time it is from. While you use Claude Code and its record is old, Alma asks Anthropic with Claude Code's own login, at most once every 10 minutes.
- The logins inside **WSL** and on the [other computers](#other-computers) you added are read the same way while they are connected, with the computer's name beside them. For Claude Code there, Alma only reads the record and never asks Anthropic.
- With **Magpie** as a provider, the accounts it manages are listed too, including those with only a balance.

To turn it off, open it and click the crossed-out eye. Alma then no longer reads or asks for these figures in the background, for your phone either. Turn it on again with **Quota left** under **Settings › General › Features to show**.

## One agent, several accounts

Claude Code and Codex can be signed in to several accounts on this computer at once. Add one under **Settings › General › Agent accounts** and give it a name. A new chat then lets you pick the account below the message box; on a phone it is in the **More** menu next to it.

- The first time you start on a new account, the agent asks you to sign in, in its own terminal. Until you have, your message stays in the box and isn't sent.
- Each account has a folder of its own with its sign-in, settings and conversations, so they don't affect each other. Folders you already made, like `~/.claude-*` or `~/.codex-*`, are listed when you add an account and can be used as they are.
- A chat stays on the account it started on, also when it restarts, wakes up or is reopened from the archive.
- Removing an account only takes it out of Alma. Its folder stays where it is.

The agent signs in by itself, so no API key is needed. This needs Herdr Core, and works in workspaces on this computer.

## Workspaces and tabs

Everything herdr has, Alma has too:

- **New tab** starts an agent in the current workspace.
- **New workspace** picks a folder (recent ones are listed) and what to start in it.
- Rename, reorder, mute and close workspaces and tabs from their menus. Closing a tab quits its agent; the session stays on the computer.
- Sort the sidebar as in herdr, by status, or by name.
- The filter icon beside the tabs on the desktop shows one workspace at a time, or only what is unread. **Group and sort › Workspace style** puts the workspaces over the list instead, as chips, cards, a deck or a dropdown, or turns the list into a tree.
- The computer at the bottom right of the sidebar is the one you see. Click it to switch to another or add one.
- **Worktree…** in a workspace's menu gives every new chat its own copy of the code, on a branch of its own. If the folder isn't a repository but holds a few side by side, such as `api` and `web`, a chat gets a worktree of each, all on the same new branch, with files like `AGENTS.md` copied along.

## Herdr Core and the herdr TUI

Alma runs agents in Herdr Core. If you already have chats in the herdr TUI, a note above the list offers to move them.

- Alma asks before it moves everything. The chats leave the herdr TUI and reopen on Herdr Core with their conversations; in a terminal, `hc` attaches to them.
- To go back, choose **Move all to herdr TUI…** in the menu of the filter icon beside the list's tabs on the computer, or in the list's **More** menu on the phone, while the herdr TUI is running. On the computer, right-click a chat to move just that one.
- A chat that is at work stays where it is. When it is done, **Move the rest** takes it along. Chats on an extra agent account stay on Herdr Core.
- **Settings › General › New workspaces open in** decides where new ones start.

## Other computers

One Alma can drive the agents of several computers. In **Add computer…**, paste the pairing link from **Settings › Remote Access** in Alma on the other computer. Alma connects straight over the local network when it can, and through the end-to-end encrypted Alma relay otherwise.

A computer without Alma works too, as long as you can `ssh` to it: enter `user@host` (or a name from your `~/.ssh/config`) in the same dialog. If it wants a password, the dialog asks once and uses it to put this computer's SSH key there; Alma doesn't keep it. If Herdr Core isn't there yet, Alma offers to install it. That computer then shows in **New Workspace**, where you pick its folder and an agent installed on it; what runs there goes on when your own computer sleeps. This needs Herdr Core on the computer Alma runs on, and is for macOS and Linux computers at the other end. **Delete** on a chat there ends it on that computer and leaves the agent's own session files in place. New worktrees and model choices aren't offered there yet.

To see the list computer by computer, click the filter icon beside the list's tabs on the desktop and choose **Group and sort › Group by workspace**: each computer you reach over SSH gets a heading with its workspaces under it, and the **+** on the heading starts a workspace there.

## On iPhone and Android

The iPhone app (in beta, through [TestFlight](https://testflight.apple.com/join/rSzrhtBH)) and the [Android app](https://alma.now/#download) pair with Alma on your computer and bring the same agents with them:

- Read and answer every agent, and start new ones.
- Get a push notification when an agent needs you. For an approval it names the command and what it is for, with Allow and Deny under it.
- **Remote Screen**: see and control the computer's screen from the phone, on macOS, Windows or Linux. A Mac needs Screen Recording and Accessibility allowed for Alma; GNOME and KDE on Wayland ask once, on the computer, to share the screen (turn on Allow Remote Interaction there).
- **Simulator**: watch and drive an iOS Simulator or Android emulator running on that computer.

## Troubleshooting

**"herdr isn't running"**: start herdr on that computer. If it runs a named session or a custom socket, make sure `HERDR_SESSION` or `HERDR_SOCKET_PATH` is set in your login shell, then choose **Reconnect**.

**"Update Alma on that computer"**: the other computer runs an older Alma than this one. Update it there.
