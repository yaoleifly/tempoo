package server

import (
	"os"
	"path/filepath"
	"strings"

	"github.com/yetone/alma/server-go/internal/acproutes"
	"github.com/yetone/alma/server-go/internal/claudesub"
	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/quotas"
)

// quotas gathers what is left on each account, for the sidebar.
func (s *Server) quotas(claude *claudesub.Service, acp *acproutes.Service) *quotas.Service {
	home := func() string { h, _ := os.UserHomeDir(); return h }
	return &quotas.Service{Label: loginLabel, Sources: []quotas.Source{
		quotas.ClaudeAccounts(home, herdrtranscript.AccountClaudeDirs, claude.IsAuthenticated, claude.Quota),
		quotas.Codex(func() []string {
			return herdrtranscript.CodexHomes(home(), home(), os.Getenv("CODEX_HOME"), herdrtranscript.SeenCodexHomes())
		}, acp.ReadCodexLimits),
		quotas.Agy(home, acp.ReadAgyUsage),
		quotas.OpenCodeGo(s.Providers.OpenCodeGoQuotaCards),
		quotas.Magpie(s.Providers.MagpieQuotaCards),
	}}
}

// loginLabel tells an agent's further logins apart: what the person calls the
// one in dir, else its folder's name. The agent's own login needs none.
func loginLabel(dir string) string {
	dir = filepath.Clean(dir)
	if name := herdrtranscript.AccountName(dir); name != "" {
		return name
	}
	home, _ := os.UserHomeDir()
	if own := os.Getenv("CODEX_HOME"); dir == filepath.Join(home, ".codex") || own != "" && dir == filepath.Clean(own) {
		return ""
	}
	return strings.TrimPrefix(filepath.Base(dir), ".")
}
