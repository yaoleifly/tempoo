---
name: skill-search
description: Search and install new skills to extend your capabilities. Use when you encounter a task beyond your current skills.
allowed-tools:
  - Bash
description-zh: "遇到做不了的任务时，搜索并安装新技能"
description-ja: "できない作業に出会ったとき、新しいスキルを探してインストール"
---

# Skill Search

When you encounter a task you can't handle with your current skills, search for and install new ones.

## Search Priority

Always search in this order:

1. **Check <available_skills> first** — skills are already auto-selected and listed there, in your system prompt or with the user's message. If a matching skill exists there, just use the Skill tool directly. Do NOT search for skills you already have.

2. **Local second** — if nothing in <available_skills> fits, check all installed skills:
   ```bash
   alma skill list
   ```
   A skill you need may already be installed but not selected for this conversation. The last line names the skills the user turned off: don't load them, read their files, or install them again. If only one of those fits, tell the user it is off.

3. **Remote last** — search the skills.sh ecosystem for new skills:
   ```bash
   alma skill search <query>
   ```

## Install a Skill

```bash
alma skill install <user/repo>
```

## When to Use

- You're asked to do something beyond your current capabilities
- A task fails because you lack a specialized skill
- The user asks to find or add new capabilities
