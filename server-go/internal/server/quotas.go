package server

import (
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/yetone/alma/server-go/internal/acproutes"
	"github.com/yetone/alma/server-go/internal/claudesub"
	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/quotas"
	"github.com/yetone/alma/server-go/internal/toolmodel"
)

// quotas gathers what is left on each account, for the sidebar.
func (s *Server) quotas(claude *claudesub.Service, acp *acproutes.Service) *quotas.Service {
	home := func() string { h, _ := os.UserHomeDir(); return h }
	computers := func() ([]quotas.Machine, bool) {
		if s.herdrSvc == nil {
			return nil, true
		}
		l, ok := s.herdrSvc.Computers()
		out := make([]quotas.Machine, len(l))
		for i, c := range l {
			out[i] = quotas.Machine(c)
		}
		return out, ok
	}
	on := func(machine, line string, timeoutS int) ([]byte, error) {
		return s.herdrSvc.ExecOn(machine, line, timeoutS)
	}
	return &quotas.Service{Label: loginLabel, Off: s.quotasHidden, Sources: []quotas.Source{
		quotas.ClaudeAccounts(home, herdrtranscript.AccountClaudeDirs, claude.IsAuthenticated, claude.Quota),
		quotas.Codex(func() []string {
			return herdrtranscript.CodexHomes(home(), home(), os.Getenv("CODEX_HOME"), herdrtranscript.SeenCodexHomes())
		}, acp.ReadCodexLimits),
		quotas.Agy(home, acp.ReadAgyUsage),
		quotas.Machines(computers, on),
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

// quotasHidden reports whether the person took "Quota left" out of Settings →
// General → Features to show (X: @daijie).
func (s *Server) quotasHidden() bool {
	db := s.DB()
	if db == nil {
		return false
	}
	v, err := toolmodel.Setting(db, "general", "hiddenFeatures")
	ids, _ := v.([]any)
	return err == nil && slices.Contains(ids, any("quota"))
}
