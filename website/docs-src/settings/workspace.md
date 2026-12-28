# Workspace Settings

Manage workspaces for organizing your projects and conversations.

## What Are Workspaces?

Workspaces are directory-based contexts that help organize your conversations around specific projects or folders. When you set a workspace, the AI gains context about files in that directory.

## Managing Workspaces

### Adding a Workspace

1. Click **Add Workspace**
2. Select a directory from your file system
3. The workspace appears in your list

### Setting a Default Workspace

Click the star icon on any workspace to set it as default. The default workspace is automatically selected for new conversations.

Click the star again to clear the default.

### Editing a Workspace

1. Click the edit (pencil) icon
2. Change the workspace name
3. Press Enter or click the checkmark to save

### Deleting a Workspace

1. Click the delete (trash) icon
2. Confirm the deletion

::: warning
You cannot delete the default workspace. Clear the default first, then delete.

You cannot delete a workspace that has associated chat threads.
:::

### Opening in Finder/Explorer

Click the folder icon to open the workspace directory in your system's file manager.

## Git defaults for all projects

Open **Settings → Projects → Advanced**. Leave a field blank to keep the automatic behavior. These settings do not change the **Worktree folder**.

- **Default Git remote**: Enter a name such as `upstream`, not a URL. If the project has no such remote, Alma chooses one automatically.
- **Default base branch**: Enter a branch such as `develop` or use `HEAD` to start worktrees from the current checkout. A project's own base branch takes priority.
- **Branch prefix**: For example, `team/` turns a generated branch name `fix-login` into `team/fix-login`. Names you enter stay unchanged. The prefix can be up to 99 bytes, and remote and base branch names up to 100 bytes each.
- **Push after commit** is off by default. Turn it on to push the current branch after a commit in the desktop or web Git panel. Alma never force pushes. This switch does not apply to mobile clients.
- **Commit message instructions**: Add up to 4,000 characters of guidance for AI-generated messages, such as “Include the issue number.”

If a push fails, the commit stays local. Fix the problem or add a remote, then choose **Retry push**. You do not need to commit again. If the branch changed, check out the branch with your commit and choose **Push**.

## Temporary Workspaces

Temporary workspaces are created automatically when you open files from directories not in your workspace list.

### Show Temporary Workspaces

Toggle this option to see temporary workspaces in the list.

### Show in List

For temporary workspaces, you can toggle whether they appear in the workspace selector dropdown.

## Workspace Context

When a workspace is active:
- The AI can reference files in that directory
- File paths are relative to the workspace root
- Tools like file search are scoped to the workspace

::: tip
Set up workspaces for your main projects to keep conversations organized and give the AI relevant context.
:::
