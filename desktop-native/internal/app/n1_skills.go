package app

import (
	"github.com/egoist/mygo/ui"
	"github.com/yetone/alma/desktop-native/internal/i18n"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// a38188b1: ~/.agents/skills gets its own "agents" source (after Codex in
// both Settings → Skills and the composer's SkillSelectorPanel), and a
// whole folder of another tool's skills can be turned off.

func init() {
	for i, s := range skSources {
		if s.src == "codex" {
			n := skSources[i]
			n.src, n.key, n.fb = "agents", "settings.skills.agentsSkills", "Agent skills"
			skSources = append(skSources[:i+1], append([]struct {
				src, key, fb string
				icon         *ui.SVG
			}{n}, skSources[i+1:]...)...)
			break
		}
	}
	for i, g := range cmpSkillGroups {
		if g.source == "codex" {
			n := cmpSkillGroups[i]
			n.source, n.key, n.fallback = "agents", "chat.skills.agents", "Agent skills"
			cmpSkillGroups = append(cmpSkillGroups[:i+1], append([]struct {
				source, key, fallback string
				icon                  *ui.SVG
			}{n}, cmpSkillGroups[i+1:]...)...)
			break
		}
	}
}

// n1SkillFolders is SKILL_FOLDERS: settings key, label, path.
var n1SkillFolders = []struct{ folder, key, fb, path, source string }{
	{"claudeCode", "settings.skills.claudeCodeSkills", "Claude Code skills", "~/.claude/skills", "claude-code"},
	{"codex", "settings.skills.codexSkills", "Codex CLI", "~/.codex/skills", "codex"},
	{"agents", "settings.skills.agentsSkills", "Agent skills", "~/.agents/skills", "agents"},
	{"claudePlugins", "settings.skills.marketplaceSkills", "Marketplace skills", "~/.claude/plugins", "marketplace"},
}

// n1SkillFolderOn is folderOn for a skill source: a folder turned off shows
// none of its skills right away; the list reloads without it once saved.
func (a *App) n1SkillFolderOn(source string) bool {
	for _, f := range n1SkillFolders {
		if f.source == source {
			return a.sw.get("skillFolders."+f.folder) != false
		}
	}
	return true
}

// n1SkillFoldersFold is the skill folders of other tools, each with a
// switch: folded, as one sets them once.
func (a *App) n1SkillFoldersFold(c *ui.Context, p *theme.Palette) {
	s := &a.sw
	if s.local == nil {
		return // settings && onUpdate
	}
	sFold(c, p, "skill-folders", i18n.T("settings.skills.folders.title", "Skill folders from other tools"), nil, false, func() {
		for _, f := range n1SkillFolders {
			on := a.n1SkillFolderOn(f.source)
			if sSwitchRow(c.Key("n1-skf-"+f.folder), p, i18n.T(f.key, f.fb), f.path, on, false) {
				m := map[string]any{}
				if cur, ok := s.get("skillFolders").(map[string]any); ok {
					for k, v := range cur {
						m[k] = v
					}
				}
				m[f.folder] = !on
				s.set("skillFolders", m)
			}
		}
	})
}
