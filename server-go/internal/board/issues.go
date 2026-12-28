package board

// issues.go is electron/board/issues.ts: a board's GitHub or Gitea issues
// (docs/board.md, "Issues"), rule for rule.
//
// Everything goes through the person's own logged-in CLI — gh for GitHub
// (github.com and the Enterprise hosts in gh's hosts.yml), gt (Gitea's
// official CLI, for Gitea 28 and newer) or else tea for Gitea — so Alma keeps no
// token. The repo is the board folder's git remote, read from .git/config.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// IssueRemote is a repo whose issues a board can follow.
type IssueRemote struct {
	Provider string // github | gitea
	Host     string // lower-case, with its port when the remote's https URL has one
	Repo     string // owner/repo
}

// IssueSync is a board's issue sync (shared in the project file): on
// while it is there.
type IssueSync struct {
	IssueRemote
	Label string
	// NoClose: a card reaching Done leaves its issue open (close: false).
	NoClose bool
	// Skip is the issue numbers whose cards were deleted: never taken again.
	Skip []int
}

// IssueRef is the issue a card stands for (shared in the project file).
type IssueRef struct {
	IssueRemote
	Number int
	URL    string
	// Sig is IssueSig of the title and body the card last took from the
	// issue: a card that differs was edited here, and keeps its edit.
	Sig    string
	Closed bool
}

// RemoteIssue is an issue as a CLI lists it.
type RemoteIssue struct {
	Number           int
	Title, Body, URL string
	Open             bool
}

// CLIResult is how a CLI call ended.
type CLIResult struct {
	Code           int
	Stdout, Stderr string
	// Missing: the command is not on this computer.
	Missing  bool
	TimedOut bool
}

// CLIRunner runs a CLI without a shell in dir ("" = anywhere).
type CLIRunner func(ctx context.Context, cmd string, args []string, dir string) CLIResult

const (
	IssueSyncTime  = 3 * time.Minute
	IssueListLimit = 100
	// IssueViewMax linked cards missing from the open list are looked up
	// one by one in a sync, at most.
	IssueViewMax    = 10
	IssueSkipMax    = 500
	labelMax        = 100
	summaryReplyMax = 1000
	cliTimeout      = 60 * time.Second
	cliOutputMax    = 8 * 1024 * 1024
	bodyMax         = 20_000
	remoteTTL       = 30 * time.Second
	noRemote        = "this board's folder has no GitHub or Gitea remote (see `git remote -v`)"
)

func (r IssueRemote) json() *jsonx.Object {
	o := jsonx.NewRecord(3)
	o.Set("provider", r.Provider)
	o.Set("host", r.Host)
	o.Set("repo", r.Repo)
	return o
}

func (s *IssueSync) json() *jsonx.Object {
	o := s.IssueRemote.json()
	if s.Label != "" {
		o.Set("label", s.Label)
	}
	if s.NoClose {
		o.Set("close", false)
	}
	if len(s.Skip) > 0 {
		skip := make([]any, len(s.Skip))
		for i, n := range s.Skip {
			skip[i] = float64(n)
		}
		o.Set("skip", skip)
	}
	return o
}

func (r *IssueRef) json() *jsonx.Object {
	o := r.IssueRemote.json()
	o.Set("number", float64(r.Number))
	o.Set("url", r.URL)
	o.Set("sig", r.Sig)
	if r.Closed {
		o.Set("closed", true)
	}
	return o
}

// ── The repo ────────────────────────────────────────────────────────

var (
	remoteURLRe = lazyre.New(`(?i)^([a-z][a-z0-9+.-]*)://(?:[^@/]*@)?([^/:]+)(?::(\d+))?/(.+)$`)
	remoteScpRe = lazyre.New(`^(?:[^@/]+@)?([^:/]+):([^/].*)$`)
)

// ParseRemoteURL is parseRemoteUrl: host and owner/repo of a git remote URL
// (https, ssh:// or scp-like git@host:owner/repo); ok false for anything else.
func ParseRemoteURL(raw string) (host, repo string, ok bool) {
	s := trim(raw)
	var rest string
	if m := remoteURLRe.FindStringSubmatch(s); m != nil {
		scheme := strings.ToLower(m[1])
		if scheme != "https" && scheme != "http" && scheme != "ssh" && scheme != "git+ssh" && scheme != "git" {
			return "", "", false
		}
		// An ssh port is not the web's.
		host = m[2]
		if m[3] != "" && (scheme == "https" || scheme == "http") {
			host = m[2] + ":" + m[3]
		}
		rest = m[4]
	} else {
		m := remoteScpRe.FindStringSubmatch(s)
		// C:/repo is a Windows folder, not a host.
		if m == nil || len16(m[1]) < 2 {
			return "", "", false
		}
		host, rest = m[1], m[2]
	}
	rest = strings.TrimRight(rest, "/")
	if strings.HasSuffix(strings.ToLower(rest), ".git") {
		rest = rest[:len(rest)-4]
	}
	var parts []string
	for _, p := range strings.Split(rest, "/") {
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) < 2 {
		return "", "", false
	}
	repo = parts[len(parts)-2] + "/" + parts[len(parts)-1]
	if hasSpace(repo) || hasSpace(host) {
		return "", "", false
	}
	return strings.ToLower(host), repo, true
}

var gitdirRe = lazyre.New(`(?m)^gitdir:[\t\n\v\f\r ]*(.+?)[\t\n\v\f\r ]*$`)

func resolvePath(base, p string) string {
	if !filepath.IsAbs(p) {
		p = filepath.Join(base, p)
	}
	return filepath.Clean(p)
}

// GitConfigFile is the git config file of the repo dir is in (a
// worktree's is its main checkout's); "" outside one.
func GitConfigFile(dir string) string {
	d := dir
	for i := 0; i < 64; i++ {
		dot := filepath.Join(d, ".git")
		if st, err := os.Stat(dot); err == nil {
			if st.IsDir() {
				return filepath.Join(dot, "config")
			}
			raw, err := os.ReadFile(dot)
			if err != nil {
				return ""
			}
			m := gitdirRe.FindStringSubmatch(string(raw))
			if m == nil {
				return ""
			}
			gitDir := resolvePath(d, m[1])
			common := gitDir
			if c, err := os.ReadFile(filepath.Join(gitDir, "commondir")); err == nil {
				common = resolvePath(gitDir, trim(string(c)))
			}
			return filepath.Join(common, "config")
		}
		up := filepath.Dir(d)
		if up == d {
			break
		}
		d = up
	}
	return ""
}

var (
	sectionRe = lazyre.New(`^\s*\[\s*([^\]\s"]+)(?:\s+"([^"]*)")?\s*\]`)
	urlKeyRe  = lazyre.New(`(?i)^\s*url\s*=\s*(.*?)\s*$`)
	lineRe    = lazyre.New(`\r?\n`)
)

// ConfigRemotes is the remotes' URLs in a git config's text, by remote
// name, in order.
func ConfigRemotes(text string) [][2]string {
	var out [][2]string
	remote, in := "", false
	for _, line := range lineRe.Split(text, -1) {
		if m := sectionRe.FindStringSubmatchIndex(line); m != nil {
			name := line[m[2]:m[3]]
			in = strings.ToLower(name) == "remote" && m[4] >= 0
			if in {
				remote = line[m[4]:m[5]]
			}
			continue
		}
		if !in {
			continue
		}
		kv := urlKeyRe.FindStringSubmatch(line)
		if kv == nil {
			continue
		}
		dup := false
		for _, r := range out {
			if r[0] == remote {
				dup = true
			}
		}
		if !dup {
			u := kv[1]
			if len(u) >= 2 && strings.HasPrefix(u, `"`) && strings.HasSuffix(u, `"`) {
				u = u[1 : len(u)-1]
			}
			out = append(out, [2]string{remote, u})
		}
	}
	return out
}

// GitRemote is the remote a board's issues are on: upstream (a fork's
// issues live there), else origin, else the first.
func GitRemote(dir string) (host, repo string, ok bool) {
	file := GitConfigFile(dir)
	if file == "" {
		return "", "", false
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		return "", "", false
	}
	remotes := ConfigRemotes(string(raw))
	pick := ""
	found := false
	for _, want := range []string{"upstream", "origin"} {
		for _, r := range remotes {
			if !found && r[0] == want {
				pick, found = r[1], true
			}
		}
	}
	if !found && len(remotes) > 0 {
		pick, found = remotes[0][1], true
	}
	if !found {
		return "", "", false
	}
	return ParseRemoteURL(pick)
}

// HostListed: host is named in a CLI's config text (a hosts.yml key, a
// login's url). Only host names are looked for; nothing is kept.
func HostListed(text, host string) bool {
	t, h := strings.ToLower(text), strings.ToLower(host)
	if h == "" {
		return false
	}
	edge := func(i int) bool {
		if i < 0 || i >= len(t) {
			return true
		}
		c := t[i]
		return !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '.' || c == '-')
	}
	for i := strings.Index(t, h); i >= 0; {
		if edge(i-1) && edge(i+len(h)) {
			return true
		}
		j := strings.Index(t[i+1:], h)
		if j < 0 {
			break
		}
		i += 1 + j
	}
	return false
}

// CLIEnv is where the CLIs' configs are: the environment, home and OS.
type CLIEnv struct {
	Env      func(string) string
	Home     string
	Platform string // runtime.GOOS
}

func hostEnv() CLIEnv {
	home, _ := os.UserHomeDir()
	return CLIEnv{Env: os.Getenv, Home: home, Platform: runtime.GOOS}
}

func (e CLIEnv) get(k string) string {
	if e.Env == nil {
		return ""
	}
	return e.Env(k)
}

func (e CLIEnv) appData() string {
	if v := e.get("APPDATA"); v != "" {
		return v
	}
	return e.get("AppData")
}

// GhHostsFiles is gh's hosts.yml (the GitHub hosts it is logged in to).
func GhHostsFiles(e CLIEnv) []string {
	if d := e.get("GH_CONFIG_DIR"); d != "" {
		return []string{filepath.Join(d, "hosts.yml")}
	}
	var files []string
	if x := e.get("XDG_CONFIG_HOME"); x != "" {
		files = append(files, filepath.Join(x, "gh", "hosts.yml"))
	}
	if e.Platform == "windows" && e.appData() != "" {
		files = append(files, filepath.Join(e.appData(), "GitHub CLI", "hosts.yml"))
	}
	return append(files, filepath.Join(e.Home, ".config", "gh", "hosts.yml"))
}

// GiteaConfigFiles is gt's and tea's config files (the Gitea hosts they
// are logged in to).
func GiteaConfigFiles(e CLIEnv) []string {
	var dirs []string
	if d := e.get("GITEA_CLI_CONFIG_DIR"); d != "" {
		dirs = append(dirs, d)
	}
	if x := e.get("XDG_CONFIG_HOME"); x != "" {
		dirs = append(dirs, filepath.Join(x, "gitea-cli"))
	}
	dirs = append(dirs, filepath.Join(e.Home, ".config", "gitea-cli"), filepath.Join(e.Home, "Library", "Application Support", "gitea-cli"))
	if e.Platform == "windows" && e.appData() != "" {
		dirs = append(dirs, filepath.Join(e.appData(), "gitea-cli"))
	}
	var files []string
	for _, d := range dirs {
		files = append(files, filepath.Join(d, "hosts.yml"), filepath.Join(d, "config.yml"))
	}
	if x := e.get("XDG_CONFIG_HOME"); x != "" {
		files = append(files, filepath.Join(x, "tea", "config.yml"))
	}
	files = append(files, filepath.Join(e.Home, ".config", "tea", "config.yml"), filepath.Join(e.Home, "Library", "Application Support", "tea", "config.yml"))
	if e.Platform == "windows" && e.appData() != "" {
		files = append(files, filepath.Join(e.appData(), "tea", "config.yml"))
	}
	return append(files, filepath.Join(e.Home, ".tea", "tea.yml"))
}

func listedIn(files []string, host string) bool {
	for _, f := range files {
		if raw, err := os.ReadFile(f); err == nil && HostListed(string(raw), host) {
			return true
		}
	}
	return false
}

var (
	portRe       = lazyre.New(`:\d+$`)
	giteaNameRe  = lazyre.New(`gitea|forgejo|codeberg`)
	githubNameRe = lazyre.New(`(^|[.-])github([.-]|$)`)
)

// ProviderOf is whose issues a host has: github (github.com, a host gh
// knows, or one named for it), gitea (a host gt or tea knows, or one named
// for Gitea, Forgejo or Codeberg); "" for neither.
func ProviderOf(host string, e CLIEnv) string {
	h := strings.ToLower(host)
	name := portRe.ReplaceAllString(h, "")
	switch {
	case name == "github.com":
		return "github"
	case listedIn(GhHostsFiles(e), name):
		return "github"
	case listedIn(GiteaConfigFiles(e), h):
		return "gitea"
	case giteaNameRe.MatchString(name):
		return "gitea"
	case githubNameRe.MatchString(name):
		return "github"
	}
	return ""
}

// IssueRemoteOf is issueRemote: the issues dir's repo has, when its remote
// is on GitHub or Gitea.
func IssueRemoteOf(dir string, e CLIEnv) (IssueRemote, bool) {
	if dir == "" {
		return IssueRemote{}, false
	}
	host, repo, ok := GitRemote(dir)
	if !ok {
		return IssueRemote{}, false
	}
	p := ProviderOf(host, e)
	if p == "" {
		return IssueRemote{}, false
	}
	return IssueRemote{Provider: p, Host: host, Repo: repo}, true
}

// FolderIssueRemote is boardView's issueRemote for a board's cwd, workspace
// and the folder kept for that (the idle reader's): its folder's repo, as this computer sees it.
func FolderIssueRemote(cwd, workspace, folder string, workspaces func() []Workspace) (*jsonx.Object, bool) {
	dir, err := BoardFolder(cwd, workspace, folder, workspaces)
	if err != nil {
		return nil, false
	}
	r, ok := IssueRemoteOf(dir, hostEnv())
	if !ok {
		return nil, false
	}
	return r.json(), true
}

// ── Cards and issues ────────────────────────────────────────────────

// IssueKey is an issue's key: the same on every computer.
func IssueKey(host, repo string, n int) string {
	return strings.ToLower(host) + "/" + strings.ToLower(repo) + "#" + strconv.Itoa(n)
}

func sameRepo(a, b IssueRemote) bool {
	return strings.EqualFold(a.Host, b.Host) && strings.EqualFold(a.Repo, b.Repo)
}

// IssueSig is what a card took from its issue, as a short hash.
func IssueSig(title, body string) string {
	h := sha256.Sum256([]byte(title + "\n" + body))
	return hex.EncodeToString(h[:])[:16]
}

// IssueCardID is the id of the card an issue makes on a board: two
// teammates importing it make the same card.
func IssueCardID(boardID, key string) string {
	h := sha256.Sum256([]byte(boardID + "|" + key))
	s := strconv.FormatUint(uint64(binary.BigEndian.Uint32(h[:4])), 36)
	for len(s) < 6 {
		s = "0" + s
	}
	return "c_" + s[len(s)-6:]
}

var prRe = lazyre.New("https?://[^\\s<>()\\[\\]\"'`]+/pulls?/\\d+")

// IssueSummary is the comment a card reaching Done leaves on its issue:
// where it was done, its chat's last words, and a pull request they link.
func IssueSummary(boardName string, lastReply *string) string {
	lines := []string{`Done in Alma (board "` + boardName + `").`}
	reply := ""
	if lastReply != nil {
		reply = trim(*lastReply)
	}
	if reply != "" {
		lines = append(lines, "", clip(reply, summaryReplyMax))
	}
	if pr := prRe.FindString(reply); pr != "" {
		lines = append(lines, "", "PR: "+pr)
	}
	return strings.Join(lines, "\n")
}

var repoRe = lazyre.New(`^[^/]+/[^/]+$`)

func remoteFrom(o *jsonx.Object) (IssueRemote, bool) {
	p, _ := o.Val("provider").(string)
	host, isStr := o.Val("host").(string)
	repo, isRepo := o.Val("repo").(string)
	if p != "github" && p != "gitea" {
		return IssueRemote{}, false
	}
	if !isStr || trim(host) == "" || hasSpace(host) {
		return IssueRemote{}, false
	}
	if !isRepo || !repoRe.MatchString(repo) || hasSpace(repo) {
		return IssueRemote{}, false
	}
	return IssueRemote{Provider: p, Host: strings.ToLower(host), Repo: repo}, true
}

func wholePositive(v any) (int, bool) {
	n, ok := v.(float64)
	if !ok || n <= 0 || n != float64(int64(n)) || n > 1<<53 {
		return 0, false
	}
	return int(n), true
}

// IssueSyncFrom is a board's issues as a project file or a client has
// them; nil when they are not.
func IssueSyncFrom(v any) *IssueSync {
	o, ok := jsonx.AsObject(v)
	if !ok || o == nil {
		return nil
	}
	r, ok := remoteFrom(o)
	if !ok {
		return nil
	}
	out := &IssueSync{IssueRemote: r}
	if l, isStr := o.Val("label").(string); isStr && trim(l) != "" {
		out.Label = slice16(trim(l), labelMax)
	}
	if c, isBool := o.Val("close").(bool); isBool && !c {
		out.NoClose = true
	}
	if list, isList := o.Val("skip").([]any); isList {
		out.Skip = skipList(list)
	}
	return out
}

func skipList(list []any) []int {
	seen := map[int]bool{}
	var skip []int
	for _, x := range list {
		if n, ok := wholePositive(x); ok && !seen[n] {
			seen[n] = true
			skip = append(skip, n)
		}
	}
	sort.Ints(skip)
	if len(skip) > IssueSkipMax {
		skip = skip[len(skip)-IssueSkipMax:]
	}
	return skip
}

// IssueRefFrom is a card's issue as a project file has it; nil when it is
// not one.
func IssueRefFrom(v any) *IssueRef {
	o, ok := jsonx.AsObject(v)
	if !ok || o == nil {
		return nil
	}
	r, ok := remoteFrom(o)
	if !ok {
		return nil
	}
	n, ok := wholePositive(o.Val("number"))
	if !ok {
		return nil
	}
	ref := &IssueRef{IssueRemote: r, Number: n, URL: str(o, "url"), Sig: str(o, "sig")}
	ref.Closed = o.Val("closed") == true
	return ref
}

func sameSync(a, b *IssueSync) bool {
	if a == nil || b == nil {
		return a == b
	}
	if a.IssueRemote != b.IssueRemote || a.Label != b.Label || a.NoClose != b.NoClose || len(a.Skip) != len(b.Skip) {
		return false
	}
	for i := range a.Skip {
		if a.Skip[i] != b.Skip[i] {
			return false
		}
	}
	return true
}

func sameRef(a, b *IssueRef) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// ── The CLIs ────────────────────────────────────────────────────────

// CLIPath is PATH with the folders CLIs are installed in, which an app
// started from the Dock or Finder does not have.
func CLIPath(e CLIEnv) string {
	sep := ":"
	if e.Platform == "windows" {
		sep = ";"
	}
	raw := e.get("PATH")
	if raw == "" {
		raw = e.get("Path")
	}
	var have []string
	for _, d := range strings.Split(raw, sep) {
		if d != "" {
			have = append(have, d)
		}
	}
	if e.Platform == "windows" {
		return strings.Join(have, sep)
	}
	out := append([]string(nil), have...)
	for _, d := range []string{"/opt/homebrew/bin", "/usr/local/bin", "/home/linuxbrew/.linuxbrew/bin", filepath.Join(e.Home, ".local", "bin"), filepath.Join(e.Home, "go", "bin"), filepath.Join(e.Home, "bin"), "/usr/bin", "/bin"} {
		if !contains(have, d) {
			out = append(out, d)
		}
	}
	return strings.Join(out, sep)
}

// capped keeps the first cliOutputMax bytes written to it.
type capped struct{ bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if room := cliOutputMax - c.Len(); room > 0 {
		if len(p) > room {
			c.Buffer.Write(p[:room])
		} else {
			c.Buffer.Write(p)
		}
	}
	return len(p), nil
}

// lookCLI finds cmd on path (exec.LookPath reads the process's PATH, not
// the one the CLI runs with).
func lookCLI(cmd, path string) string {
	if runtime.GOOS == "windows" {
		p, err := exec.LookPath(cmd)
		if err != nil {
			return ""
		}
		return p
	}
	for _, d := range filepath.SplitList(path) {
		p := filepath.Join(d, cmd)
		if st, err := os.Stat(p); err == nil && !st.IsDir() && st.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// RunCLI is runCli: a CLI run without a shell, its output (capped), how it
// ended, and whether it is installed.
func RunCLI(ctx context.Context, cmd string, args []string, dir string) CLIResult {
	e := hostEnv()
	path := CLIPath(e)
	bin := lookCLI(cmd, path)
	if bin == "" {
		return CLIResult{Code: -1, Stderr: cmd + ": not found", Missing: true}
	}
	ctx, cancel := context.WithTimeout(ctx, cliTimeout)
	defer cancel()
	c := exec.CommandContext(ctx, bin, args...)
	if dir != "" && isDir(dir) {
		c.Dir = dir
	}
	env := []string{}
	for _, kv := range os.Environ() {
		k := kv
		if i := strings.IndexByte(kv, '='); i > 0 {
			k = kv[:i]
		}
		switch strings.ToUpper(k) {
		case "PATH", "GH_PROMPT_DISABLED", "GH_NO_UPDATE_NOTIFIER", "NO_COLOR", "GIT_TERMINAL_PROMPT", "TERM":
			continue
		}
		env = append(env, kv)
	}
	c.Env = append(env, "PATH="+path, "GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1", "GIT_TERMINAL_PROMPT=0", "TERM=dumb")
	hideWindow(c)
	var out, errb capped
	c.Stdout, c.Stderr = &out, &errb
	err := c.Run()
	r := CLIResult{Stdout: out.String(), Stderr: errb.String()}
	if ctx.Err() == context.DeadlineExceeded {
		r.TimedOut = true
	}
	var exit *exec.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		r.Code = exit.ExitCode()
	default:
		r.Code = -1
		if r.Stderr == "" {
			r.Stderr = err.Error()
		}
		r.Missing = errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist)
	}
	return r
}

func firstLine(s string) string {
	for _, l := range lineRe.Split(s, -1) {
		if l = trim(l); l != "" {
			return l
		}
	}
	return ""
}

var (
	authRe      = lazyre.New(`(?i)not logged in|auth login|authenticat|unauthori[sz]ed|\b401\b|bad credentials|no login|login add|token`)
	rateRe      = lazyre.New(`(?i)rate limit|\b429\b`)
	goneRe      = lazyre.New(`(?i)not found|could not resolve|\b404\b|no such issue`)
	closedRe    = lazyre.New(`(?i)already closed`)
	createdRe   = lazyre.New(`https?://\S+?/issues/(\d+)`)
	createdNoRe = lazyre.New(`#(\d+)`)
)

// CLIProblem is what went wrong with a CLI call, said with the command
// that fixes it.
func CLIProblem(cli, host, verb string, r CLIResult) string {
	web := "https://" + host
	if r.Missing {
		if cli == "gh" {
			return "GitHub CLI `gh` is not installed: get it from https://cli.github.com, then run `gh auth login`"
		}
		return "no Gitea CLI is installed: get `gt` from https://gitea.com/gitea/cli, then run `gt auth login --host " + web + "`"
	}
	if r.TimedOut {
		return "`" + cli + "` did not answer in " + strconv.Itoa(int(cliTimeout/time.Second)) + " s"
	}
	text := r.Stderr + "\n" + r.Stdout
	if (cli != "tea" && r.Code == 4) || authRe.MatchString(text) {
		switch cli {
		case "gh":
			return "`gh` is not logged in to " + host + ": run `gh auth login --hostname " + portRe.ReplaceAllString(host, "") + "`"
		case "gt":
			return "`gt` is not logged in to " + host + ": run `gt auth login --host " + web + "`"
		}
		return "`tea` has no login for " + host + ": run `tea login add --url " + web + "`"
	}
	if rateRe.MatchString(text) {
		return host + "'s rate limit was reached; Alma tries again in a few minutes"
	}
	line := firstLine(r.Stderr)
	if line == "" {
		line = firstLine(r.Stdout)
	}
	if line == "" {
		line = "exit code " + strconv.Itoa(r.Code)
	}
	return "`" + cli + " " + verb + "` failed: " + clip(line, 200)
}

func repoArg(cli string, r IssueRemote) string {
	switch {
	case cli == "tea":
		return r.Repo
	case cli == "gh" && r.Host == "github.com":
		return r.Repo
	}
	return r.Host + "/" + r.Repo
}

func parseIssues(cli, stdout string) ([]RemoteIssue, bool) {
	text := trim(stdout)
	if text == "" {
		text = "[]"
	}
	var raw any
	if err := json.Unmarshal([]byte(text), &raw); err != nil {
		return nil, false
	}
	list, isList := raw.([]any)
	if !isList {
		list = []any{raw}
	}
	out := []RemoteIssue{}
	for _, x := range list {
		if i, ok := issueFrom(cli, x); ok {
			out = append(out, i)
		}
	}
	return out, true
}

// jsNumber is Number(v) for a JSON value.
func jsNumber(v any) float64 {
	switch x := v.(type) {
	case float64:
		return x
	case string:
		t := trim(x)
		if t == "" {
			return 0
		}
		n, err := strconv.ParseFloat(t, 64)
		if err != nil {
			return -1
		}
		return n
	case bool:
		if x {
			return 1
		}
		return 0
	case nil:
		return 0
	}
	return -1
}

func issueFrom(cli string, x any) (RemoteIssue, bool) {
	o, isObj := x.(map[string]any)
	if !isObj {
		return RemoteIssue{}, false
	}
	nv, has := o["number"]
	if cli == "tea" {
		if iv, hasIndex := o["index"]; hasIndex && iv != nil {
			nv, has = iv, true
		}
	}
	if !has {
		return RemoteIssue{}, false
	}
	n := jsNumber(nv)
	if n <= 0 || n != float64(int64(n)) {
		return RemoteIssue{}, false
	}
	s := func(k string) string {
		v, _ := o[k].(string)
		return v
	}
	return RemoteIssue{Number: int(n), Title: s("title"), Body: s("body"), URL: s("url"), Open: strings.ToLower(s("state")) == "open"}, true
}

// IssueCLI is IssueCli: a board's issues through the CLI its host takes;
// every call answers its result or an error to show.
type IssueCLI struct {
	run CLIRunner
	// gtIsGitea: gt answered as Gitea's CLI (the name is Graphite's too).
	gtIsGitea atomic.Bool
}

// NewIssueCLI runs the CLIs through run.
func NewIssueCLI(run CLIRunner) *IssueCLI { return &IssueCLI{run: run} }

var giteaWordRe = lazyre.New(`(?i)gitea`)

func (c *IssueCLI) cli(ctx context.Context, provider, dir string) string {
	if provider == "github" {
		return "gh"
	}
	if c.gtIsGitea.Load() {
		return "gt"
	}
	r := c.run(ctx, "gt", []string{"issue", "--help"}, dir)
	if !r.Missing && r.Code == 0 && giteaWordRe.MatchString(r.Stdout+r.Stderr) {
		c.gtIsGitea.Store(true)
		return "gt"
	}
	return "tea"
}

// List is the repo's issues in state (open or closed), newest first, at
// most IssueListLimit; the error to show, or "".
func (c *IssueCLI) List(ctx context.Context, r IssueRemote, state, label, dir string) ([]RemoteIssue, string) {
	cli := c.cli(ctx, r.Provider, dir)
	var args []string
	if cli == "tea" {
		args = []string{"issues", "list", "--repo", repoArg(cli, r), "--state", state, "--limit", strconv.Itoa(IssueListLimit), "--fields", "index,title,body,state,url", "--output", "json"}
	} else {
		args = []string{"issue", "list", "--repo", repoArg(cli, r), "--state", state, "--limit", strconv.Itoa(IssueListLimit), "--json", "number,title,body,url,state"}
	}
	if label != "" {
		if cli == "tea" {
			args = append(args, "--labels", label)
		} else {
			args = append(args, "--label", label)
		}
	}
	res := c.run(ctx, cli, args, dir)
	if res.Missing || res.Code != 0 {
		return nil, CLIProblem(cli, r.Host, "issue list", res)
	}
	issues, ok := parseIssues(cli, res.Stdout)
	if !ok {
		return nil, "`" + cli + " issue list` answered something that is not JSON"
	}
	return issues, ""
}

// Check is what became of issues missing from the open list: gh and gt
// look each up (at most IssueViewMax); tea, which has no JSON for one
// issue, lists the recently closed. An issue it cannot tell about is left
// out.
func (c *IssueCLI) Check(ctx context.Context, r IssueRemote, numbers []int, dir string) ([]RemoteIssue, string) {
	if len(numbers) == 0 {
		return []RemoteIssue{}, ""
	}
	cli := c.cli(ctx, r.Provider, dir)
	if cli == "tea" {
		closed, e := c.List(ctx, r, "closed", "", dir)
		if e != "" {
			return nil, e
		}
		want := map[int]bool{}
		for _, n := range numbers {
			want[n] = true
		}
		out := []RemoteIssue{}
		for _, i := range closed {
			if want[i.Number] {
				out = append(out, i)
			}
		}
		return out, ""
	}
	out := []RemoteIssue{}
	for i, n := range numbers {
		if i >= IssueViewMax {
			break
		}
		res := c.run(ctx, cli, []string{"issue", "view", strconv.Itoa(n), "--repo", repoArg(cli, r), "--json", "number,title,body,url,state"}, dir)
		if res.Missing || res.Code != 0 {
			// One gone (deleted, moved) is not the board's problem; a CLI that cannot answer is.
			if goneRe.MatchString(res.Stderr + res.Stdout) {
				continue
			}
			return nil, CLIProblem(cli, r.Host, "issue view", res)
		}
		if got, ok := parseIssues(cli, res.Stdout); ok && len(got) > 0 {
			out = append(out, got[0])
		}
	}
	return out, ""
}

// Close leaves comment on the issue and closes it (one already closed is
// left as it is); the error to show, or "".
func (c *IssueCLI) Close(ctx context.Context, r IssueRemote, n int, comment, dir string) string {
	cli := c.cli(ctx, r.Provider, dir)
	done := func(res CLIResult) bool {
		return !res.Missing && (res.Code == 0 || closedRe.MatchString(res.Stderr+res.Stdout))
	}
	num := strconv.Itoa(n)
	if cli == "tea" {
		said := c.run(ctx, "tea", []string{"comment", num, comment, "--repo", repoArg(cli, r)}, dir)
		if said.Missing || said.Code != 0 {
			return CLIProblem(cli, r.Host, "comment", said)
		}
		res := c.run(ctx, "tea", []string{"issues", "close", num, "--repo", repoArg(cli, r)}, dir)
		if done(res) {
			return ""
		}
		return CLIProblem(cli, r.Host, "issues close", res)
	}
	res := c.run(ctx, cli, []string{"issue", "close", num, "--repo", repoArg(cli, r), "--comment", comment}, dir)
	if done(res) {
		return ""
	}
	return CLIProblem(cli, r.Host, "issue close", res)
}

// Create opens an issue: its number and address, or the error to show.
func (c *IssueCLI) Create(ctx context.Context, r IssueRemote, title, body, label, dir string) (int, string, string) {
	cli := c.cli(ctx, r.Provider, dir)
	var args []string
	verb := "issue create"
	if cli == "tea" {
		verb = "issues create"
		args = []string{"issues", "create", "--repo", repoArg(cli, r), "--title", title, "--description", body}
	} else {
		args = []string{"issue", "create", "--repo", repoArg(cli, r), "--title", title, "--body", body}
	}
	if label != "" {
		if cli == "tea" {
			args = append(args, "--labels", label)
		} else {
			args = append(args, "--label", label)
		}
	}
	res := c.run(ctx, cli, args, dir)
	if res.Missing || res.Code != 0 {
		return 0, "", CLIProblem(cli, r.Host, verb, res)
	}
	text := res.Stdout + "\n" + res.Stderr
	if m := createdRe.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n, m[0], ""
	}
	if m := createdNoRe.FindStringSubmatch(text); m != nil {
		n, _ := strconv.Atoi(m[1])
		return n, "https://" + r.Host + "/" + r.Repo + "/issues/" + m[1], ""
	}
	return 0, "", "`" + cli + "` opened the issue but did not say its number"
}
