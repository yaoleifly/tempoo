package herdr

import (
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/yetone/alma/server-go/internal/herdrtranscript"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/routetest"
)

// accountsIn is a list in home, forgotten again for the tests after it.
func accountsIn(t *testing.T, home string) *AgentAccounts {
	t.Helper()
	t.Cleanup(func() { herdrtranscript.SetAccountDirs(nil, nil); herdrtranscript.SetAccountNames(nil) })
	return NewAgentAccounts(filepath.Join(home, "accounts.json"), home, nil)
}

func writeAt(t *testing.T, text string, path ...string) string {
	t.Helper()
	p := filepath.Join(path...)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestAccountsStore(t *testing.T) {
	home := t.TempDir()
	writeAt(t, "be kind", home, ".claude", "CLAUDE.md")
	writeAt(t, "---\n", home, ".claude", "skills", "hello", "SKILL.md")
	writeAt(t, `{"env":{"ANTHROPIC_BASE_URL":"http://gateway"}}`, home, ".claude", "settings.json")
	a := accountsIn(t, home)
	work, err := a.Add("claude", "  Work  account ", "")
	if err != nil {
		t.Fatal(err)
	}
	if work.Name != "Work account" || work.Dir != filepath.Join(home, ".claude-work-account") || work.ID == "" {
		t.Fatalf("%+v", work)
	}
	// The person's instructions and skills come along, their settings (a
	// gateway, a key) don't.
	if runtime.GOOS != "windows" {
		if b, err := os.ReadFile(filepath.Join(work.Dir, "CLAUDE.md")); err != nil || string(b) != "be kind" {
			t.Errorf("CLAUDE.md: %q %v", b, err)
		}
		if _, err := os.Stat(filepath.Join(work.Dir, "skills", "hello", "SKILL.md")); err != nil {
			t.Error(err)
		}
	}
	if _, err := os.Lstat(filepath.Join(work.Dir, "settings.json")); err == nil {
		t.Error("the default login's settings were given to the account")
	}
	// A name with nothing for a folder in it.
	zh, err := a.Add("codex", "工作", "")
	if err != nil || zh.Dir != filepath.Join(home, ".codex-2") {
		t.Fatalf("%+v %v", zh, err)
	}
	// Two of one name get a folder each.
	again, err := a.Add("claude", "work account", "")
	if err != nil || again.Dir != filepath.Join(home, ".claude-work-account-2") {
		t.Fatalf("%+v %v", again, err)
	}
	for _, c := range []struct{ agent, name, dir, why string }{
		{"agy", "x", "", "claude and codex"},
		{"claude", "  ", "", "name is required"},
		{"claude", strings.Repeat("x", 41), "", "too long"},
		{"claude", "x", "relative/dir", "full path"},
		{"claude", "x", "~", "folder of its own"},
		{"claude", "x", "~/.claude/", "default account's"},
		{"claude", "x", filepath.Join(home, ".claude-work-account"), "another account's"},
		{"claude", "x", filepath.Join(home, "a\nrm -rf b"), "can't be used"},
		{"claude", "x", filepath.Join(home, ".claude", "settings.json"), "not a folder"},
	} {
		if _, err := a.Add(c.agent, c.name, c.dir); err == nil || !strings.Contains(err.Error(), c.why) {
			t.Errorf("Add(%q, %q, %q): %v, want %q", c.agent, c.name, c.dir, err, c.why)
		}
	}
	if _, err := a.Rename(zh.ID, "Private"); err != nil {
		t.Fatal(err)
	}
	if err := a.Remove(again.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(again.Dir); err != nil {
		t.Error("removing an account took its folder away")
	}
	if err := a.Remove(again.ID); err == nil {
		t.Error("removed twice")
	}

	// Another server on this herdr reads the same list, and sees a change
	// the first one makes.
	now := 1000.0
	b := NewAgentAccounts(filepath.Join(home, "accounts.json"), home, func() float64 { return now })
	if got := b.List(); len(got) != 2 || got[0] != work || got[1].Name != "Private" {
		t.Fatalf("%+v", got)
	}
	time.Sleep(20 * time.Millisecond)
	if got := herdrtranscript.AccountName(work.Dir + "/"); got != "Work account" {
		t.Errorf("the login's name by its folder: %q", got)
	}
	if _, err := a.Rename(work.ID, "Company"); err != nil {
		t.Fatal(err)
	}
	now += 3000
	if x, ok := b.Get(work.ID); !ok || x.Name != "Company" {
		t.Fatalf("%+v %v", x, ok)
	}
	// Its chats are looked for in the account's folder from now on.
	if dirs := herdrtranscript.ClaudeConfigDirs(home, nil, ""); !slices.Contains(dirs, work.Dir) {
		t.Errorf("claude's folders: %v", dirs)
	}
	if homes := herdrtranscript.SeenCodexHomes(); !slices.Contains(homes, zh.Dir) {
		t.Errorf("codex's folders: %v", homes)
	}
}

func TestAccountOfASession(t *testing.T) {
	home := t.TempDir()
	a := accountsIn(t, home)
	work, _ := a.Add("claude", "Work", "")
	private, _ := a.Add("codex", "Private", "")
	const own, mine, both, cx = "11111111-1111-4111-8111-111111111111", "22222222-2222-4222-8222-222222222222",
		"44444444-4444-4444-8444-444444444444", "33333333-3333-4333-8333-333333333333"
	writeAt(t, "{}\n", home, ".claude", "projects", "-code-app", own+".jsonl")
	writeAt(t, "{}\n", home, ".claude", "projects", "-code-app", both+".jsonl")
	writeAt(t, "{}\n", work.Dir, "projects", "-code-app", mine+".jsonl")
	writeAt(t, "{}\n", work.Dir, "projects", "-code-app", both+".jsonl")
	writeAt(t, "{}\n", private.Dir, "sessions", "2026", "12", "26", "rollout-2026-12-26T10-00-00-"+cx+".jsonl")
	for _, c := range []struct {
		agent, args, asked, want string
	}{
		{"claude", "", "", ""},
		{"claude", "", work.ID, work.ID},
		// The session says where it is, whatever was asked for.
		{"claude", "--model opus --resume " + mine, "", work.ID},
		{"claude", "--resume=" + mine, "", work.ID},
		{"claude", "-r " + mine, "", work.ID},
		{"claude", "--resume " + own, "", ""},
		{"claude", "--resume " + own, work.ID, ""},
		// One copied to both folders goes on where it was.
		{"claude", "--resume " + both, "", ""},
		{"claude", "--resume " + both, work.ID, work.ID},
		// In none of them: what was asked for.
		{"claude", "--resume 55555555-5555-4555-8555-555555555555", work.ID, work.ID},
		{"claude", "--continue --resume --model opus", work.ID, work.ID},
		{"codex", "resume " + cx, "", private.ID},
		{"codex", "--yolo resume " + cx, "", private.ID},
		{"codex", "--yolo", "", ""},
		{"agy", "--resume " + mine, "", ""},
	} {
		x, ok, err := a.For(c.agent, strings.Fields(c.args), c.asked)
		if err != nil || x.ID != c.want || ok != (c.want != "") {
			t.Errorf("For(%s %s, asked %q) = %+v %v %v, want %q", c.agent, c.args, c.asked, x, ok, err, c.want)
		}
	}
	for _, c := range [][2]string{{"claude", "gone"}, {"claude", private.ID}, {"agy", work.ID}} {
		if _, _, err := a.For(c[0], nil, c[1]); err == nil {
			t.Errorf("For(%s, asked %s) went on without the account", c[0], c[1])
		}
	}
	var none *AgentAccounts
	if x, ok, err := none.For("claude", []string{"--resume", mine}, ""); ok || err != nil || x.ID != "" {
		t.Error("no list")
	}
}

// TestAccountLineInShells runs the line as it is typed: the agent gets its
// folder, and the next command at the same prompt doesn't.
func TestAccountLineInShells(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "it's a $HOME folder")
	x := AgentAccount{ID: "a", Agent: "claude", Name: "Work", Dir: dir}
	ran := 0
	for _, sh := range []string{"zsh", "bash", "sh", "dash", "ksh", "fish", "tcsh", "csh"} {
		exe, err := exec.LookPath(sh)
		if err != nil {
			continue
		}
		show := `sh -c 'printf "%s|" "$CLAUDE_CONFIG_DIR"'`
		cmd := exec.Command(exe, "-c", onAccount(sh, show, x)+"; "+show)
		cmd.Env = append(slices.DeleteFunc(os.Environ(), func(e string) bool { return strings.HasPrefix(e, "CLAUDE_CONFIG_DIR=") }), "HOME="+t.TempDir())
		out, err := cmd.CombinedOutput()
		if err != nil || string(out) != dir+"||" {
			t.Errorf("%s: %q %v", sh, out, err)
		}
		ran++
	}
	if ran == 0 && runtime.GOOS != "windows" {
		t.Error("no shell to try")
	}
	win := AgentAccount{Agent: "codex", Dir: `C:\Users\O'Neil\.codex-work`}
	if got := onAccount("pwsh", "codex --yolo", win); got != `$almaWas=$env:CODEX_HOME; $env:CODEX_HOME='C:\Users\O''Neil\.codex-work'; try { codex --yolo } finally { $env:CODEX_HOME=$almaWas }` {
		t.Error(got)
	}
	if got := onAccount("cmd", "codex --yolo", win); got != `set "CODEX_HOME=C:\Users\O'Neil\.codex-work" && codex --yolo & set "CODEX_HOME="` {
		t.Error(got)
	}
	if runtime.GOOS == "windows" {
		for _, sh := range []string{"pwsh", "powershell"} {
			exe, err := exec.LookPath(sh)
			if err != nil {
				continue
			}
			show := `cmd /c "echo [%CLAUDE_CONFIG_DIR%]"`
			out, err := exec.Command(exe, "-NoProfile", "-Command", onAccount(sh, show, x)+"; "+show).CombinedOutput()
			if got := strings.Fields(strings.ReplaceAll(string(out), " ", "_")); err != nil || len(got) != 2 || !strings.Contains(got[0], "it's_a") || got[1] != "[%CLAUDE_CONFIG_DIR%]" {
				t.Errorf("%s: %q %v", sh, out, err)
			}
		}
	}
}

// TestStartOnAnAccount: agent.start types the account's folder before the
// agent, labels the terminal, and a plain start later takes the label off.
func TestStartOnAnAccount(t *testing.T) {
	home := t.TempDir()
	a := accountsIn(t, home)
	work, _ := a.Add("claude", "Work", "")
	const mine = "22222222-2222-4222-8222-222222222222"
	writeAt(t, "{}\n", work.Dir, "projects", "-work", mine+".jsonl")
	prefix := "CLAUDE_CONFIG_DIR=" + shellQuote(work.Dir) + " "
	for _, c := range []struct {
		name, had, account string
		args               []any
		line, label        string
	}{
		{name: "default", line: "claude\r"},
		{name: "chosen", account: work.ID, line: prefix + "claude\r", label: work.ID},
		{name: "its session", args: []any{"--resume", mine}, line: prefix + "claude --resume " + mine + "\r", label: work.ID},
		{name: "same again", had: work.ID, account: work.ID, line: prefix + "claude\r"},
		{name: "default after an account", had: work.ID, line: "claude\r", label: "-"},
	} {
		t.Run(c.name, func(t *testing.T) {
			term := leftTerm(t, "", "zsh")
			if c.had != "" {
				term.Set("labels", obj(AccountLabel, c.had))
			}
			hc := &ccall2HC{terminals: []any{term}, screens: obj("t1", []any{"~ % "}), gets: map[string]int{}}
			src := leftSource(t, hc, false, "")
			src.accounts = a
			p := obj("pane_id", "hc:t1", "kind", "claude", "timeout_ms", 1000.0)
			if c.args != nil {
				p.Set("args", c.args)
			}
			if c.account != "" {
				p.Set("account", c.account)
			}
			_, _ = src.Call("agent.start", p, time.Second)
			var typed []string
			for _, call := range hc.calls {
				if l := asList(call); len(l) > 2 && l[0] == "type" {
					typed = append(typed, ccStr(l[2]))
				}
			}
			if !slices.Contains(typed, c.line) {
				t.Errorf("typed %q, want %q", typed, c.line)
			}
			want := ""
			switch c.label {
			case "":
			case "-":
				want = `{"` + AccountLabel + `":""}`
			default:
				want = `{"` + AccountLabel + `":"` + c.label + `"}`
			}
			got := ""
			for _, l := range hc.labels {
				if strings.Contains(l, AccountLabel) {
					got += l
				}
			}
			if (want == "") != (got == "") || !strings.Contains(got, want) {
				t.Errorf("labels %q, want %q", hc.labels, want)
			}
		})
	}
	t.Run("gone", func(t *testing.T) {
		hc := &ccall2HC{terminals: []any{leftTerm(t, "", "zsh")}, screens: obj("t1", []any{"~ % "}), gets: map[string]int{}}
		src := leftSource(t, hc, false, "")
		src.accounts = a
		_, err := src.Call("agent.start", obj("pane_id", "hc:t1", "kind", "claude", "account", "nope"), time.Second)
		if err == nil || !strings.Contains(err.Error(), "isn't there any more") {
			t.Errorf("%v", err)
		}
		for _, call := range hc.calls {
			if l := asList(call); l[0] == "type" {
				t.Errorf("typed %v on the default login instead", l)
			}
		}
	})
}

// TestAccountRoutes: the list as the settings page reads it, and a chat's
// account on its pane.
func TestAccountRoutes(t *testing.T) {
	t.Cleanup(func() { herdrtranscript.SetAccountDirs(nil, nil); herdrtranscript.SetAccountNames(nil) })
	dir, home := t.TempDir(), t.TempDir()
	const mine = "22222222-2222-4222-8222-222222222222"
	// A login the person set up by hand before.
	writeAt(t, `{"oauthAccount":{"emailAddress":"me@work.example"}}`, home, ".claude-work", ".claude.json")
	writeAt(t, "{}\n", home, ".claude-work", "projects", "-code-app", mine+".jsonl")
	writeAt(t, "{}", home, ".claude-backup", "settings.json")
	snap := jobj(t, `{"workspaces":[{"workspace_id":"w1","label":"app"}],"tabs":[{"tab_id":"w1:t1","workspace_id":"w1"}],
		"panes":[{"pane_id":"w1:p1","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","cwd":"/code/app",
			"agent_session":{"agent":"claude","kind":"id","value":"`+mine+`"}},
		{"pane_id":"w1:p2","tab_id":"w1:t1","workspace_id":"w1","agent":"claude","cwd":"/code/app"}]}`)
	r, _ := routeRuntime(t, dir, home, snap, func(int) {})
	reg := router.New("")
	s := &Service{DataDir: dir, Hub: newHub().hub, Runtime: r}
	s.Register(reg)

	workDir := filepath.Join(home, ".claude-work")
	got := routetest.Obj(t, reg, "GET", "/api/herdr/accounts", "", 200)
	wantJSON(t, got, `{"accounts":[],"found":[{"name":"work","agent":"claude","dir":`+js(workDir)+`,"signed_in":true,"email":"me@work.example"}],"off":true}`)
	made := objOf(routetest.Obj(t, reg, "POST", "/api/herdr/accounts", `{"agent":"claude","name":"Work","dir":`+js(workDir)+`}`, 200).Val("account"))
	id, _ := strAt(made, "id")
	wantJSON(t, routetest.Obj(t, reg, "GET", "/api/herdr/accounts", "", 200),
		`{"accounts":[{"id":"`+id+`","name":"Work","agent":"claude","dir":`+js(workDir)+`,"signed_in":true,"email":"me@work.example"}],"found":[],"off":true}`)
	pane := objOf(asList(snap.Val("panes"))[0])
	if x, ok := r.paneAccount("w1:p1", pane); !ok || x.ID != id {
		t.Errorf("the chat's account: %+v %v", x, ok)
	}
	if x, ok := r.paneAccount("w1:p2", objOf(asList(snap.Val("panes"))[1])); ok {
		t.Errorf("a chat with no session: %+v", x)
	}
	wantJSON(t, r.Sources.Extras("w1:p1", pane).Val("account"), `{"id":"`+id+`","name":"Work"}`)
	routetest.Obj(t, reg, "PUT", "/api/herdr/accounts/"+id, `{"name":"Company"}`, 200)
	routetest.Obj(t, reg, "PUT", "/api/herdr/accounts/"+id, `{"name":""}`, 400)
	routetest.Obj(t, reg, "PUT", "/api/herdr/accounts/none", `{"name":"x"}`, 400)
	routetest.Obj(t, reg, "POST", "/api/herdr/accounts", `{"agent":"pi","name":"x"}`, 400)
	routetest.Obj(t, reg, "DELETE", "/api/herdr/accounts/"+id, "", 200)
	if _, ok := r.paneAccount("w1:p1", pane); ok {
		t.Error("a removed account is still shown")
	}
	if _, err := os.Stat(workDir); err != nil {
		t.Error(err)
	}
}

func TestAccountLogin(t *testing.T) {
	dir := t.TempDir()
	x := AgentAccount{Agent: "codex", Dir: dir}
	if in, _ := accountLogin(x); in {
		t.Error("signed in with nothing there")
	}
	claims := base64.RawURLEncoding.EncodeToString([]byte(`{"email":"a@b.example"}`))
	writeAt(t, `{"tokens":{"id_token":"h.`+claims+`.s"}}`, dir, "auth.json")
	if in, email := accountLogin(x); !in || email != "a@b.example" {
		t.Error(in, email)
	}
	writeAt(t, `{"OPENAI_API_KEY":"k"}`, dir, "auth.json")
	if in, email := accountLogin(x); !in || email != "" {
		t.Error(in, email)
	}
}

// A new account's first chat opens on the CLI's own sign-in, which the first
// message must not answer (claude 2.1.356, codex 0.180.0).
func TestSignInScreensWaitOnThePerson(t *testing.T) {
	for name, screen := range map[string]string{
		"claude's first run": ` Let's get started.

 Choose the text style that looks best with your terminal
 To change this later, run /theme

 ❯ ✔ Auto (match terminal)
     Dark mode
     Light mode
     Dark mode (colorblind-friendly)
     Light mode (colorblind-friendly)
     Dark mode (ANSI colors only)
     Light mode (ANSI colors only)

 ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌
  1  function greet() {
  2 -  console.log("Hello, World!");
  2 +  console.log("Hello, Claude!");
  3  }
 ╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌╌

 ↑/↓ to navigate · enter to continue · ctrl+t to disable highlighting`,
		"claude's sign-in": ` Claude Code can be used with your Claude subscription or billed based on API usage through your Console
 account.

 Select login method:

 ❯ 1. Claude account with subscription · Individual, Team, or Enterprise
   2. Anthropic Console account · API usage billing
   3. 3rd-party platform · Bedrock, Microsoft Foundry, Google Vertex AI`,
		"codex's sign-in": `  Welcome to Codex, OpenAI's command-line coding agent

  Choose how you want to use Codex.

> 1. Sign in with ChatGPT
     Usage included with Plus, Pro, Business, and Enterprise plans

  2. Sign in with Device Code
     Sign in from another device with a one-time code

  3. Sign in another way
     Use an API key or another provider

  Press enter to continue`,
		"claude's code": " Browser didn't open? Use the url below to sign in (c to copy)\n\nhttps://claude.com/oauth/authorize?code=true\n\n Paste code here if prompted > \n\n Esc to cancel\n",
		"claude's done": " Logged in as a@b.example\n Login successful. Press Enter to continue…\n\n",
	} {
		if !WaitsOnPerson(screen) {
			t.Errorf("%s is taken for a composer", name)
		}
	}
	// The same words in a conversation, over the composer.
	rule := strings.Repeat("─", 60)
	for _, words := range []string{"Select login method:\n  1. Claude account", "Paste code here if prompted >", "Press Enter to continue…"} {
		if screen := "⏺ The page says:\n\n  " + words + "\n\n" + rule + "\n❯ \n" + rule + "\n  ? for shortcuts\n"; WaitsOnPerson(screen) {
			t.Errorf("%q in the conversation is taken for a question", words)
		}
	}
}
