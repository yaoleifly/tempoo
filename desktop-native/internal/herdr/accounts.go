package herdr

// accounts.go: the further logins of Claude Code and Codex on a host (the
// server's /api/herdr/accounts). The default login is none of them.

// AgentAccount is one: its id and name, and the agent it is a login of.
type AgentAccount struct {
	ID, Name, Agent string
}

// StartOptions is what a new agent starts with: the permission mode ("ask",
// "bypass", or "" for the global default), the id of the account ("" is the
// default login), and the arguments its model and thinking pickers add.
type StartOptions struct {
	PermMode string
	Account  string
	Launch   []string
}

func parseAccount(v any) AgentAccount {
	o, ok := v.(map[string]any)
	if !ok {
		return AgentAccount{}
	}
	a := AgentAccount{ID: jstr(o, "id"), Name: jstr(o, "name"), Agent: jstr(o, "agent")}
	if a.ID == "" || a.Name == "" {
		return AgentAccount{}
	}
	return a
}

func parseAccounts(v any) []AgentAccount {
	l, _ := v.([]any)
	var out []AgentAccount
	for _, x := range l {
		if a := parseAccount(x); a.ID != "" {
			out = append(out, a)
		}
	}
	return out
}

// AccountsOf is the accounts of agent.
func (st State) AccountsOf(agent AgentKind) []AgentAccount {
	var out []AgentAccount
	for _, a := range st.Accounts {
		if a.Agent == string(agent) {
			out = append(out, a)
		}
	}
	return out
}
