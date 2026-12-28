---
description: Three examples to follow, from asking a coding agent for one change, to running two agents and watching them from your phone, to a summary every morning.
---

# Three Examples to Follow

Just opened Alma and not sure where to begin? Pick one of these and follow along. Each takes about ten minutes.

## 1. Have an agent make one change

You need a project folder, and Claude Code, Codex or another coding agent installed and signed in. If you have none, Alma can install one for you.

1. Switch the sidebar to agents with the button at its top (⌘⇧A on a Mac). If it says **Set up coding agents**, click **Set up**: Alma installs Herdr Core and a coding agent. Agents run inside Herdr Core, so they keep going when you close Alma.
2. Open **New workspace…**, choose the project folder, pick an agent under **Start**, and click **Create**.
3. Let it get to know the project first:

   ```
   Read through this project and tell me what it does and how to run it. Don't change any code yet.
   ```

4. Then give it one small, concrete task, and say when it counts as done:

   ```
   Clicking Save twice on the settings page submits the form twice. Fix it, add a test, and once the tests pass tell me what you changed.
   ```

5. When it finishes, open **Changes** in the panel on the right and go through the files. If something isn't right, say so in the chat.
6. Once you're happy, write a message under **Commit** and click **Commit**.

::: tip
When an agent asks you something, it moves up to **Needs you** in the sidebar and you get a notification. There is no need to sit and watch it.
:::

## 2. Run two agents and watch them from your phone

You need the project from the first example, which must be a git repository, and a phone.

1. In the workspace's menu, open **Worktree…** and turn on **New chats get their own worktree**. Each new chat then works in its own copy of the code, so they can't overwrite each other.
2. Start a new chat and give it the first task. Alma creates the worktree when you send the first message.
3. Start another chat, with a different agent if you like, and give it the second task. Choose two tasks that have little to do with each other, such as a bug fix and a page of docs.
4. On the computer, open **Settings › Remote Access** and [pair your phone](/guide/mobile#pair-with-your-computer) by scanning the code.
5. Walk away. Your phone gets a notification when an agent needs you or finishes. Tap it to read the chat and reply.
6. Back at the computer, look at **Changes** for each of them and merge the one you want.

::: tip
While agents work, Alma keeps the computer from going to sleep for being idle. A laptop still sleeps when you close the lid, so leave it open and plugged in.
:::

## 3. Get a summary every morning

This one uses Alma's own chat, so it needs no coding agent. You do need to [set up a provider](/guide/quick-start) first.

1. Switch the sidebar back to chats, start a new one, and try it by hand first:

   ```
   Search for AI news from the last day. Pick five items, one sentence each, with a link to the source.
   ```

2. Adjust it until you like it, for example "only what's about coding tools" or "start with the conclusion".
3. Then ask for it on a schedule:

   ```
   From now on, give me this every weekday at 9 in the morning.
   ```

4. Open **Settings › Scheduled Tasks** to see the task and when it runs next. **Run now** tries it right away.

Alma has to be running on the computer at that time. To make it independent of your computer, install [Alma Server](/guide/server) on a machine that is always on.

## Next

- [herdr GUI client](/features/herdr): workspaces, other computers, and where agents run
- [Skills](/features/skills): write down instructions you keep repeating, and Alma picks them up when they fit
- [Scheduled tasks](/features/scheduled-tasks): one-time, interval and calendar schedules
