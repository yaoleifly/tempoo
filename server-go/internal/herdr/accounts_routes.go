package herdr

// accounts_routes.go: /api/herdr/accounts, the further logins of Claude Code
// and Codex on this computer (accounts.go).

import (
	"errors"
	"net/http"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// accountsJSON is what a menu that starts an agent needs of them.
func accountsJSON(list []AgentAccount) []any {
	out := make([]any, 0, len(list))
	for _, x := range list {
		out = append(out, obj("id", x.ID, "name", x.Name, "agent", x.Agent))
	}
	return out
}

func accountJSON(x AgentAccount) *jsonx.Object {
	in, email := accountLogin(x)
	o := obj("id", x.ID, "name", x.Name, "agent", x.Agent, "dir", x.Dir, "signed_in", in)
	if email != "" {
		o.Set("email", email)
	}
	return o
}

// accountsList is GET /api/herdr/accounts: {accounts, found, off?}. found is
// the folders in the home folder that already hold another login; off is
// that nothing here can start on one (only Herdr Core can).
func (s *Service) accountsList(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	accounts, found := []any{}, []any{}
	for _, x := range s.Runtime.Accounts.List() {
		accounts = append(accounts, accountJSON(x))
	}
	for _, x := range s.Runtime.Accounts.Found() {
		o := accountJSON(x)
		o.Delete("id")
		found = append(found, o)
	}
	out := obj("accounts", accounts, "found", found)
	if s.Runtime.CoreSource == nil {
		out.Set("off", true)
	}
	httpx.JSON(w, r, http.StatusOK, out)
	return nil
}

// accountAdd is POST /api/herdr/accounts {agent, name, dir?}.
func (s *Service) accountAdd(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		rpcError(w, r, 400, "bad_request", "expected a JSON object")
		return nil
	}
	x, err := s.Runtime.Accounts.Add(trimmedStr(b.Val("agent")), trimmedStr(b.Val("name")), trimmedStr(b.Val("dir")))
	return s.accountAnswer(w, r, x, err)
}

// accountRename is PUT /api/herdr/accounts/:id {name}.
func (s *Service) accountRename(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		rpcError(w, r, 400, "bad_request", "expected a JSON object")
		return nil
	}
	x, err := s.Runtime.Accounts.Rename(router.Param(r, "id"), trimmedStr(b.Val("name")))
	return s.accountAnswer(w, r, x, err)
}

// accountRemove is DELETE /api/herdr/accounts/:id. The folder stays on disk.
func (s *Service) accountRemove(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	return s.accountAnswer(w, r, AgentAccount{}, s.Runtime.Accounts.Remove(router.Param(r, "id")))
}

func (s *Service) accountAnswer(w http.ResponseWriter, r *http.Request, x AgentAccount, err error) error {
	var bad badAccount
	if errors.As(err, &bad) {
		rpcError(w, r, 400, bad.Code, bad.Msg)
		return nil
	}
	if err != nil {
		return err
	}
	// Every menu that starts an agent lists them, and the chats show them.
	s.Runtime.Hub.Notify(obj("type", "accounts"))
	s.Runtime.Hub.Redecorate()
	if x.ID == "" {
		httpx.JSON(w, r, http.StatusOK, obj("ok", true))
		return nil
	}
	httpx.JSON(w, r, http.StatusOK, obj("account", accountJSON(x)))
	return nil
}
