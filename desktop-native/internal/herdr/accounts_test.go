package herdr

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"
)

// A chat started on an account sends it with agent.start, and never falls
// back to typing the plain command, which would start the default login.
func TestStartOnAccount(t *testing.T) {
	var mu sync.Mutex
	var calls []string
	var account any
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		_ = json.NewDecoder(r.Body).Decode(&body)
		method, _ := body["method"].(string)
		params, _ := body["params"].(map[string]any)
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, method)
		w.Header().Set("Content-Type", "application/json")
		switch method {
		case "tab.create":
			_, _ = w.Write([]byte(`{"result":{"pane_id":"hc:t9"}}`))
		case "agent.start":
			account = params["account"]
			if fail {
				_, _ = w.Write([]byte(`{"error":{"code":"start_failed","message":"no such account"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"result":{"ok":true}}`))
		default:
			_, _ = w.Write([]byte(`{"result":{}}`))
		}
	}))
	defer srv.Close()
	store := NewStore(BackendFor(LocalHostID, srv.URL, ""))
	start := func(opt StartOptions) error {
		mu.Lock()
		calls, account = nil, nil
		mu.Unlock()
		_, err := store.NewAgentTabPromptOn(context.Background(), Workspace{ID: "hc:w1"}, "", "claude", false, "hello", opt, nil)
		return err
	}
	if err := start(StartOptions{Account: "a1"}); err != nil || account != "a1" {
		t.Fatalf("on a1: account %v, err %v", account, err)
	}
	if err := start(StartOptions{}); err != nil || account != nil {
		t.Fatalf("on the default: account %v, err %v", account, err)
	}
	fail = true
	if err := start(StartOptions{Account: "gone"}); err == nil {
		t.Fatal("a start the computer refused went on")
	}
	for _, typed := range []string{"pane.send_text", "pane.send_input", "pane.send_keys", "pane.run", "agent.prompt"} {
		if slices.Contains(calls, typed) {
			t.Fatalf("%s after a refused start on an account: %v", typed, calls)
		}
	}
}

func TestStateAccounts(t *testing.T) {
	var v any
	if err := json.Unmarshal([]byte(`{"accounts":[{"id":"a1","name":"Work","agent":"claude"},{"id":"c1","name":"Second","agent":"codex"},{"name":"no id","agent":"claude"}]}`), &v); err != nil {
		t.Fatal(err)
	}
	st := State{Accounts: parseAccounts(v.(map[string]any)["accounts"])}
	if got := st.AccountsOf("claude"); len(got) != 1 || got[0] != (AgentAccount{ID: "a1", Name: "Work", Agent: "claude"}) {
		t.Fatalf("claude's = %v", got)
	}
	if got := st.AccountsOf("agy"); len(got) != 0 {
		t.Fatalf("agy's = %v", got)
	}
}
