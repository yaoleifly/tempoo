package board

// projects.go is electron/board/projects.ts: a board synced with a GitHub
// Project (v2) or a Gitea project board (docs/board.md, "Projects"), rule
// for rule.
//
// Like issues.go, everything goes through the person's own logged-in CLI:
// `gh api graphql` for GitHub (the `project` scope: `gh auth refresh -s
// project`), `gt api` (or `tea api`) for Gitea 28 and newer, whose REST API
// has project boards. Alma keeps no token.
//
// A board's columns stand for the options of the project's single-select
// Status field (GitHub) or for the project's columns (Gitea), matched by
// name. Who wins when both sides moved: ReconcileItem.

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/cron"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
)

// ProjectColumns is the board columns a project's statuses stand for.
var ProjectColumns = []string{"todo", "doing", "review", "done"}

// ProjectLink is a board's project (shared in the project file): on while
// it is there.
type ProjectLink struct {
	Provider string // github | gitea
	// Host is lower-case, as the board's issue remote has it.
	Host string
	// Owner is the user or organization the project belongs to.
	Owner string
	// Repo is, on Gitea, the owner/repo a repo's own project belongs to
	// ("" = an organization's).
	Repo string
	// Number is GitHub's project number; Gitea's project id.
	Number int
	// Title is the project's title when it was picked (shown only).
	Title string
	// Field is, on GitHub, the single-select field the columns stand for
	// ("" = Status).
	Field string
	// Map is option (GitHub) or column (Gitea) names by board column, over
	// the defaults.
	Map map[string]string
	// Skip is the items whose cards were deleted: never taken again.
	Skip []string
}

// ItemRef is the project item a card stands for (shared in the project
// file).
type ItemRef struct {
	// ID is GitHub's item node id; Gitea's issue id.
	ID string
	// Status is the status the card and the item last agreed on ("" =
	// none; nil = they never agreed): which of them moved since.
	Status *string
	// MovedAt is when the card last moved here (ISO): the later of it and
	// the item's own move wins.
	MovedAt string
	// Sig is IssueSig of the title and body the card last took from the
	// item.
	Sig string
}

// ProjectOption is a status: a single-select option (GitHub) or a column
// (Gitea).
type ProjectOption struct {
	ID, Name string
}

// RemoteItem is a project's item as the CLI reads it.
type RemoteItem struct {
	ID   string
	Kind string // issue | pr | draft
	// Title, Body and URL are its content's.
	Title, Body, URL string
	// Repo and Number: an issue's or pull request's.
	Repo   string
	Number int
	Closed bool
	// Status is its option or column name ("" = none).
	Status string
	// StatusAt is when its status was set (GitHub only).
	StatusAt string
}

// RemoteProject is a project as the CLI reads it.
type RemoteProject struct {
	ID, Title, URL string
	// FieldID is GitHub's status field's id.
	FieldID string
	Options []ProjectOption
	// DefaultOption is, on Gitea, the column an issue added with no column
	// of its own goes to.
	DefaultOption string
	Items         []RemoteItem
	// Complete: every item was read (a huge project is cut at
	// ProjectItemsMax).
	Complete bool
}

// ProjectSummary is a project a board can follow.
type ProjectSummary struct {
	Owner, Repo string
	Number      int
	Title, URL  string
	Closed      bool
}

const (
	ProjectItemsMax = 500
	ProjectSkipMax  = 500
	projectPage     = 100
	giteaPage       = 50
	DefaultField    = "Status"
)

// DefaultStatus is the option names each column takes when the board names
// none.
var DefaultStatus = map[string][]string{
	"todo":   {"todo", "to do"},
	"doing":  {"in progress", "doing"},
	"review": {"in review", "review"},
	"done":   {"done"},
}

// StatusNorm is a status name as names are compared: case, spaces, dashes
// and underscores aside.
func StatusNorm(s string) string {
	var b strings.Builder
	gap := false
	for _, r := range s {
		if r == '_' || r == '-' || jsonx.IsJSSpace(r) {
			if !gap {
				b.WriteByte(' ')
			}
			gap = true
			continue
		}
		gap = false
		b.WriteRune(r)
	}
	return strings.ToLower(trim(b.String()))
}

// OptionFor is the option a board column stands for: the board's own name
// for it, else a default; Review falls back to In progress's. nil for none.
func OptionFor(options []ProjectOption, column string, m map[string]string) *ProjectOption {
	if named := m[column]; named != "" {
		for i := range options {
			if StatusNorm(options[i].Name) == StatusNorm(named) {
				return &options[i]
			}
		}
		return nil
	}
	for _, n := range DefaultStatus[column] {
		for i := range options {
			if StatusNorm(options[i].Name) == n {
				return &options[i]
			}
		}
	}
	if column == "review" {
		return OptionFor(options, "doing", m)
	}
	return nil
}

// ColumnFor is the board column an option stands for (the first whose
// option it is); "" for one no column has.
func ColumnFor(options []ProjectOption, status string, m map[string]string) string {
	if status == "" {
		return ""
	}
	for _, c := range ProjectColumns {
		if o := OptionFor(options, c, m); o != nil && StatusNorm(o.Name) == StatusNorm(status) {
			return c
		}
	}
	return ""
}

// Reconcile is what a sync does for a card and its item: Act same (both
// say the same), move (the item moved: the card goes to Column), keep (the
// item moved to a status no column stands for: the card stays, the status
// is agreed), push (the card moved: the item takes Option) or hold (the
// card moved to a column no option stands for).
type Reconcile struct {
	Act    string
	Column string
	Option ProjectOption
}

// ReconcileItem is who wins between a card and its item. The side that
// moved since they last agreed (ref.Status; a card moved only once it has
// MovedAt) wins; when both moved (or they never agreed), the later move
// does — the item's status time (GitHub's field value updatedAt) against
// the card's MovedAt — and a card never moved here takes the item's. Gitea
// keeps no time for a column change: there a card moved here wins a
// conflict.
func ReconcileItem(column string, ref ItemRef, item RemoteItem, options []ProjectOption, m map[string]string) Reconcile {
	mine := OptionFor(options, column, m)
	theirs := item.Status
	if mine != nil && StatusNorm(mine.Name) == StatusNorm(theirs) {
		return Reconcile{Act: "same"}
	}
	later := func() bool {
		if ref.MovedAt == "" {
			return true
		}
		at, ok := cron.DateParseISO(item.StatusAt)
		moved, okMoved := cron.DateParseISO(ref.MovedAt)
		// Date.parse of what it cannot read is NaN, and NaN > x is false.
		return ok && okMoved && at > moved
	}
	var remote bool
	if ref.Status == nil {
		remote = later()
	} else {
		remoteMoved := StatusNorm(*ref.Status) != StatusNorm(theirs)
		mineName := ""
		if mine != nil {
			mineName = mine.Name
		}
		// A card counts as moved only once it moved here: one put in To do for an item with no status did not.
		localMoved := ref.MovedAt != "" && StatusNorm(*ref.Status) != StatusNorm(mineName)
		switch {
		case remoteMoved && !localMoved:
			remote = true
		case localMoved && !remoteMoved:
			remote = false
		default:
			remote = later()
		}
	}
	if remote {
		if to := ColumnFor(options, theirs, m); to != "" {
			return Reconcile{Act: "move", Column: to}
		}
		return Reconcile{Act: "keep"}
	}
	if mine != nil {
		return Reconcile{Act: "push", Option: *mine}
	}
	return Reconcile{Act: "hold"}
}

// itemKey is the issue key (IssueKey) of an item that is an issue or pull
// request; "" for a draft.
func itemKey(host string, i RemoteItem) string {
	if i.Repo == "" || i.Number == 0 {
		return ""
	}
	return IssueKey(host, i.Repo, i.Number)
}

// draftKey is the issue-card key of a draft item: its card's id comes from
// it as an issue's does.
func draftKey(itemID string) string { return "item:" + itemID }

var (
	ownerRe     = lazyre.New(`^[^/\s]+$`)
	ownerRepoRe = lazyre.New(`^[^/\s]+/[^/\s]+$`)
)

func isOwner(s string) bool { return ownerRe.MatchString(s) && !hasSpace(s) }

func isOwnerRepo(s string) bool { return ownerRepoRe.MatchString(s) && !hasSpace(s) }

// ProjectLinkFrom is a board's projectSync as a project file has it; nil
// when it is not one.
func ProjectLinkFrom(v any) *ProjectLink {
	o, ok := jsonx.AsObject(v)
	if !ok || o == nil {
		return nil
	}
	p, _ := o.Val("provider").(string)
	if p != "github" && p != "gitea" {
		return nil
	}
	host, isStr := o.Val("host").(string)
	if !isStr || trim(host) == "" || hasSpace(host) {
		return nil
	}
	owner, isStr := o.Val("owner").(string)
	if !isStr || !isOwner(owner) {
		return nil
	}
	n, ok := wholePositive(o.Val("number"))
	if !ok {
		return nil
	}
	l := &ProjectLink{Provider: p, Host: strings.ToLower(host), Owner: owner, Number: n}
	if r, isStr := o.Val("repo").(string); p == "gitea" && isStr && isOwnerRepo(r) {
		l.Repo = r
	}
	if t, isStr := o.Val("title").(string); isStr && trim(t) != "" {
		l.Title = slice16(trim(t), 200)
	}
	if f, isStr := o.Val("field").(string); p == "github" && isStr && trim(f) != "" {
		l.Field = slice16(trim(f), 100)
	}
	if m, isObj := jsonx.AsObject(o.Val("map")); isObj && m != nil {
		out := map[string]string{}
		for _, c := range ProjectColumns {
			if x, isStr := m.Val(c).(string); isStr && trim(x) != "" {
				out[c] = slice16(trim(x), 100)
			}
		}
		if len(out) > 0 {
			l.Map = out
		}
	}
	if list, isList := o.Val("skip").([]any); isList {
		var ids []string
		for _, x := range list {
			if s, isStr := x.(string); isStr && s != "" && len16(s) <= 200 {
				ids = append(ids, s)
			}
		}
		l.Skip = itemSkip(ids)
	}
	return l
}

// itemSkip is a skip list as kept: each id once, sorted, the last
// ProjectSkipMax.
func itemSkip(ids []string) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range ids {
		if !seen[s] {
			seen[s] = true
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool { return lessJS(out[i], out[j]) })
	if len(out) > ProjectSkipMax {
		out = out[len(out)-ProjectSkipMax:]
	}
	return out
}

// ItemRefFrom is a card's item as a project file has it; nil when it is
// not one.
func ItemRefFrom(v any) *ItemRef {
	o, ok := jsonx.AsObject(v)
	if !ok || o == nil {
		return nil
	}
	id, isStr := o.Val("id").(string)
	if !isStr || id == "" || len16(id) > 200 {
		return nil
	}
	ref := &ItemRef{ID: id}
	if s, isStr := o.Val("status").(string); isStr {
		s = slice16(s, 100)
		ref.Status = &s
	}
	if m, isStr := o.Val("movedAt").(string); isStr {
		if _, ok := cron.DateParseISO(m); ok {
			ref.MovedAt = m
		}
	}
	if s, isStr := o.Val("sig").(string); isStr && s != "" {
		ref.Sig = s
	}
	return ref
}

func (l *ProjectLink) json() *jsonx.Object {
	o := jsonx.NewRecord(9)
	o.Set("provider", l.Provider)
	o.Set("host", l.Host)
	o.Set("owner", l.Owner)
	o.Set("number", float64(l.Number))
	if l.Repo != "" {
		o.Set("repo", l.Repo)
	}
	if l.Title != "" {
		o.Set("title", l.Title)
	}
	if l.Field != "" {
		o.Set("field", l.Field)
	}
	if len(l.Map) > 0 {
		m := jsonx.NewRecord(4)
		for _, c := range ProjectColumns {
			if v, ok := l.Map[c]; ok {
				m.Set(c, v)
			}
		}
		o.Set("map", m)
	}
	if len(l.Skip) > 0 {
		skip := make([]any, len(l.Skip))
		for i, s := range l.Skip {
			skip[i] = s
		}
		o.Set("skip", skip)
	}
	return o
}

func (r *ItemRef) json() *jsonx.Object {
	o := jsonx.NewRecord(4)
	o.Set("id", r.ID)
	if r.Status != nil {
		o.Set("status", *r.Status)
	}
	if r.MovedAt != "" {
		o.Set("movedAt", r.MovedAt)
	}
	if r.Sig != "" {
		o.Set("sig", r.Sig)
	}
	return o
}

func (p ProjectSummary) json() *jsonx.Object {
	o := jsonx.NewRecord(6)
	o.Set("owner", p.Owner)
	if p.Repo != "" {
		o.Set("repo", p.Repo)
	}
	o.Set("number", float64(p.Number))
	o.Set("title", p.Title)
	if p.URL != "" {
		o.Set("url", p.URL)
	}
	if p.Closed {
		o.Set("closed", true)
	}
	return o
}

func sameLink(a, b *ProjectLink) bool {
	if a == nil || b == nil {
		return a == b
	}
	return jsonx.MarshalString(a.json()) == jsonx.MarshalString(b.json())
}

func sameItemRef(a, b *ItemRef) bool {
	if a == nil || b == nil {
		return a == b
	}
	return jsonx.MarshalString(a.json()) == jsonx.MarshalString(b.json())
}

// ProjectRef is a project as a person names it.
type ProjectRef struct {
	Owner, Repo string
	Number      int
}

var (
	ghProjectURLRe    = lazyre.New(`(?i)^https?://[^/]+(?:/.*)?/(?:orgs|users)/([^/\s]+)/projects/(\d+)(?:/views/\d+)?$`)
	giteaOrgURLRe     = lazyre.New(`(?i)^https?://[^/]+(?:/.*)?/([^/\s]+)/-/projects/(\d+)$`)
	giteaRepoURLRe    = lazyre.New(`(?i)^https?://[^/]+(?:/.*)?/([^/\s]+)/([^/\s]+)/projects/(\d+)$`)
	projectRefRe      = lazyre.New(`^(?:([^/\s:]+)/)?(?:([^/\s:]+)/)?#?(\d+)$`)
	trailingSlashesRe = lazyre.New(`/+$`)
)

// ParseProjectRef is a project as a person names it: its number (the repo
// owner's), owner/number, owner/repo/number (a Gitea repo's own project),
// or its address on GitHub (…/orgs|users/<owner>/projects/<n>) or Gitea
// (…/<owner>/-/projects/<n>, …/<owner>/<repo>/projects/<n>). ok false for
// anything else.
func ParseProjectRef(raw string) (ProjectRef, bool) {
	s := trim(raw)
	if i := strings.IndexByte(s, '?'); i >= 0 {
		s = s[:i]
	}
	s = trailingSlashesRe.ReplaceAllString(s, "")
	num := func(x string) int {
		n, err := strconv.ParseFloat(x, 64)
		if err != nil || n <= 0 || n != float64(int64(n)) || n > 1<<53 {
			return 0
		}
		return int(n)
	}
	if m := ghProjectURLRe.FindStringSubmatch(s); m != nil {
		if n := num(m[2]); n > 0 {
			return ProjectRef{Owner: m[1], Number: n}, true
		}
		return ProjectRef{}, false
	}
	if m := giteaOrgURLRe.FindStringSubmatch(s); m != nil {
		if n := num(m[2]); n > 0 {
			return ProjectRef{Owner: m[1], Number: n}, true
		}
		return ProjectRef{}, false
	}
	if m := giteaRepoURLRe.FindStringSubmatch(s); m != nil {
		if n := num(m[3]); n > 0 {
			return ProjectRef{Owner: m[1], Repo: m[1] + "/" + m[2], Number: n}, true
		}
		return ProjectRef{}, false
	}
	m := projectRefRe.FindStringSubmatch(s)
	if m == nil || num(m[3]) == 0 {
		return ProjectRef{}, false
	}
	n := num(m[3])
	if m[2] != "" {
		return ProjectRef{Owner: m[1], Repo: m[1] + "/" + m[2], Number: n}, true
	}
	return ProjectRef{Owner: m[1], Number: n}, true
}

// sameProject: two links naming the same project.
func sameProject(a, b *ProjectLink) bool {
	return a != nil && b != nil && a.Provider == b.Provider && a.Host == b.Host && strings.EqualFold(a.Owner, b.Owner) && a.Number == b.Number && strings.EqualFold(a.Repo, b.Repo)
}

// ── The CLIs ────────────────────────────────────────────────────────

var readQuery = `query($owner: String!, $number: Int!, $field: String!, $after: String, $items: Boolean!) {
  repositoryOwner(login: $owner) {
    ... on ProjectV2Owner {
      projectV2(number: $number) {
        id title url closed
        field(name: $field) { __typename ... on ProjectV2SingleSelectField { id name options { id name } } }
        items(first: ` + strconv.Itoa(projectPage) + `, after: $after) @include(if: $items) {
          pageInfo { hasNextPage endCursor }
          nodes {
            id type isArchived
            fieldValueByName(name: $field) { ... on ProjectV2ItemFieldSingleSelectValue { name optionId updatedAt } }
            content {
              __typename
              ... on DraftIssue { title body }
              ... on Issue { number title body url state repository { nameWithOwner } }
              ... on PullRequest { number title body url state repository { nameWithOwner } }
            }
          }
        }
      }
    }
  }
}`

const listQuery = `query($owner: String!) {
  repositoryOwner(login: $owner) {
    ... on ProjectV2Owner {
      projectsV2(first: 50, orderBy: {field: UPDATED_AT, direction: DESC}) { nodes { number title url closed } }
    }
  }
}`

const moveMutation = `mutation($project: ID!, $item: ID!, $field: ID!, $option: String!) {
  updateProjectV2ItemFieldValue(input: {projectId: $project, itemId: $item, fieldId: $field, value: {singleSelectOptionId: $option}}) { projectV2Item { id } }
}`

const contentQuery = `query($url: URI!) { resource(url: $url) { __typename ... on Issue { id } ... on PullRequest { id } } }`

const addMutation = `mutation($project: ID!, $content: ID!) { addProjectV2ItemById(input: {projectId: $project, contentId: $content}) { item { id } } }`

const draftMutation = `mutation($project: ID!, $title: String!, $body: String) { addProjectV2DraftIssue(input: {projectId: $project, title: $title, body: $body}) { projectItem { id } } }`

func ghHost(host string) string { return portRe.ReplaceAllString(host, "") }

var (
	scopeRe        = lazyre.New(`(?i)INSUFFICIENT_SCOPES|required scopes|read:project`)
	noProjectRe    = lazyre.New(`(?i)could not resolve to a projectv2`)
	noOwnerRe      = lazyre.New(`(?i)could not resolve to a (user|organization|repositoryowner)|repositoryOwner.*null`)
	giteaMissingRe = lazyre.New(`(?i)\b404\b|not found`)
)

// projectWho is what a project's errors name.
type projectWho struct {
	Host, Owner string
	Number      int
}

func whoOf(l ProjectLink) projectWho { return projectWho{l.Host, l.Owner, l.Number} }

// ProjectProblem is what went wrong with a project call, said with the
// command that fixes it.
func ProjectProblem(cli string, who projectWho, verb string, r CLIResult) string {
	text := r.Stderr + "\n" + r.Stdout
	n := strconv.Itoa(who.Number)
	if !r.Missing && !r.TimedOut {
		if cli == "gh" && scopeRe.MatchString(text) {
			host := ghHost(who.Host)
			flag := ""
			if host != "github.com" {
				flag = " --hostname " + host
			}
			return "`gh` may not use GitHub Projects yet: run `gh auth refresh -s project" + flag + "`"
		}
		if cli == "gh" && noProjectRe.MatchString(text) {
			return who.Owner + " has no GitHub project " + n
		}
		if cli == "gh" && noOwnerRe.MatchString(text) {
			return who.Host + " has no user or organization " + who.Owner
		}
		if cli != "gh" && giteaMissingRe.MatchString(text) {
			return who.Host + " has no project " + n + " for " + who.Owner + " (project boards need Gitea 28 or newer)"
		}
	}
	return CLIProblem(cli, who.Host, verb, r)
}

func objOf(v any) map[string]any {
	o, _ := v.(map[string]any)
	return o
}

func strOf(v any) string {
	s, _ := v.(string)
	return s
}

// jsString is String(v) for a JSON number or string.
func jsString(v any) string {
	switch x := v.(type) {
	case float64:
		return strconv.FormatFloat(x, 'f', -1, 64)
	case string:
		return x
	}
	return ""
}

func listOf(v any) []any {
	l, _ := v.([]any)
	return l
}

// ProjectCLI is ProjectCli: a board's project through `gh api graphql`
// (GitHub) or `gt api` / `tea api` (Gitea); every call answers its result
// or an error to show.
type ProjectCLI struct {
	run    CLIRunner
	issues *IssueCLI
}

// NewProjectCLI runs the CLIs through run, asking issues which Gitea CLI
// there is.
func NewProjectCLI(run CLIRunner, issues *IssueCLI) *ProjectCLI {
	return &ProjectCLI{run: run, issues: issues}
}

// GiteaCLI is the Gitea CLI on this computer: gt when it answers as
// Gitea's, else tea.
func (c *IssueCLI) GiteaCLI(ctx context.Context, dir string) string {
	return c.cli(ctx, "gitea", dir)
}

func (c *ProjectCLI) graphql(ctx context.Context, who projectWho, verb string, vars [][2]string, dir string) (map[string]any, string) {
	args := []string{"api", "graphql", "--hostname", ghHost(who.Host)}
	for _, kv := range vars {
		flag := "-f"
		if kv[0] == "number" || kv[0] == "items" {
			flag = "-F"
		}
		args = append(args, flag, kv[0]+"="+kv[1])
	}
	r := c.run(ctx, "gh", args, dir)
	text := trim(r.Stdout)
	if text == "" {
		text = "null"
	}
	var answer map[string]any
	if json.Unmarshal([]byte(text), &answer) != nil {
		answer = nil
	}
	errs := listOf(answer["errors"])
	if r.Missing || r.Code != 0 || len(errs) > 0 {
		said := make([]string, len(errs))
		for i, e := range errs {
			o := objOf(e)
			said[i] = strOf(o["type"]) + " " + strOf(o["message"])
		}
		failed := r
		failed.Stderr = r.Stderr + "\n" + strings.Join(said, "\n")
		if failed.Code == 0 {
			failed.Code = 1
		}
		return nil, ProjectProblem("gh", who, verb, failed)
	}
	data := objOf(answer["data"])
	if data == nil {
		return nil, "`gh " + verb + "` answered something that is not JSON"
	}
	return data, ""
}

type giteaField struct {
	name  string
	value int
}

func (c *ProjectCLI) gitea(ctx context.Context, who projectWho, endpoint string, fields []giteaField, dir string, post bool) (any, string, string) {
	cli := c.issues.GiteaCLI(ctx, dir)
	args := []string{"api"}
	if cli == "gt" {
		args = append(args, "--host", "https://"+who.Host)
	}
	if post {
		args = append(args, "-X", "POST")
	}
	for _, f := range fields {
		args = append(args, "-F", f.name+"="+strconv.Itoa(f.value))
	}
	args = append(args, endpoint)
	r := c.run(ctx, cli, args, dir)
	if r.Missing || r.Code != 0 {
		return nil, cli, ProjectProblem(cli, who, "api", r)
	}
	text := trim(r.Stdout)
	if text == "" {
		return nil, cli, ""
	}
	var data any
	if json.Unmarshal([]byte(text), &data) != nil {
		return nil, cli, "`" + cli + " api` answered something that is not JSON"
	}
	return data, cli, ""
}

// List is the owner's projects (GitHub), or the repo's and the
// organization's (Gitea).
func (c *ProjectCLI) List(ctx context.Context, r IssueRemote, owner, dir string) ([]ProjectSummary, string) {
	who := projectWho{Host: r.Host, Owner: owner}
	projects := []ProjectSummary{}
	if r.Provider == "github" {
		data, e := c.graphql(ctx, who, "api graphql", [][2]string{{"query", listQuery}, {"owner", owner}}, dir)
		if e != "" {
			return nil, e
		}
		for _, n := range listOf(objOf(objOf(data["repositoryOwner"])["projectsV2"])["nodes"]) {
			o := objOf(n)
			num, isNum := o["number"].(float64)
			if o == nil || !isNum {
				continue
			}
			projects = append(projects, ProjectSummary{Owner: owner, Number: int(num), Title: strOf(o["title"]), URL: strOf(o["url"]), Closed: o["closed"] == true})
		}
		return projects, ""
	}
	take := func(data any, repo string) {
		for _, p := range listOf(data) {
			o := objOf(p)
			id, isNum := o["id"].(float64)
			if o == nil || !isNum {
				continue
			}
			projects = append(projects, ProjectSummary{Owner: owner, Repo: repo, Number: int(id), Title: strOf(o["title"]), URL: strOf(o["html_url"]), Closed: o["state"] == "closed" || o["is_closed"] == true})
		}
	}
	repo := ""
	if strings.EqualFold(strings.Split(r.Repo, "/")[0], owner) {
		repo = r.Repo
	}
	if repo != "" {
		data, _, e := c.gitea(ctx, who, "repos/"+repo+"/projects?state=open&limit="+strconv.Itoa(giteaPage), nil, dir, false)
		if e != "" {
			return nil, e
		}
		take(data, repo)
	}
	// A user is no organization: its projects are not the board's to sync.
	data, _, e := c.gitea(ctx, who, "orgs/"+owner+"/projects?state=open&limit="+strconv.Itoa(giteaPage), nil, dir, false)
	if e != "" {
		if repo == "" || !strings.Contains(e, "has no project") {
			return nil, e
		}
	} else {
		take(data, "")
	}
	return projects, ""
}

// Read is the project with its options and (unless items is false) its
// items.
func (c *ProjectCLI) Read(ctx context.Context, l ProjectLink, dir string, items bool) (*RemoteProject, string) {
	if l.Provider == "github" {
		return c.readGitHub(ctx, l, dir, items)
	}
	return c.readGitea(ctx, l, dir, items)
}

func (c *ProjectCLI) readGitHub(ctx context.Context, l ProjectLink, dir string, items bool) (*RemoteProject, string) {
	field := l.Field
	if field == "" {
		field = DefaultField
	}
	n := strconv.Itoa(l.Number)
	var project *RemoteProject
	after := ""
	for {
		vars := [][2]string{{"query", readQuery}, {"owner", l.Owner}, {"number", n}, {"field", field}, {"items", strconv.FormatBool(items)}}
		if after != "" {
			vars = append(vars, [2]string{"after", after})
		}
		data, e := c.graphql(ctx, whoOf(l), "api graphql", vars, dir)
		if e != "" {
			return nil, e
		}
		owner := objOf(data["repositoryOwner"])
		if owner == nil {
			return nil, l.Host + " has no user or organization " + l.Owner
		}
		p := objOf(owner["projectV2"])
		if p == nil {
			return nil, l.Owner + " has no GitHub project " + n
		}
		if project == nil {
			f := objOf(p["field"])
			if f == nil {
				return nil, "GitHub project " + l.Owner + "/" + n + ` has no field "` + field + `"`
			}
			if f["__typename"] != "ProjectV2SingleSelectField" {
				return nil, `field "` + field + `" of GitHub project ` + l.Owner + "/" + n + " is not a single-select field"
			}
			options := []ProjectOption{}
			for _, o := range listOf(f["options"]) {
				if x := objOf(o); x != nil && strOf(x["id"]) != "" {
					options = append(options, ProjectOption{ID: strOf(x["id"]), Name: strOf(x["name"])})
				}
			}
			project = &RemoteProject{ID: strOf(p["id"]), Title: strOf(p["title"]), URL: strOf(p["url"]), FieldID: strOf(f["id"]), Options: options, Items: []RemoteItem{}, Complete: true}
		}
		if !items {
			return project, ""
		}
		conn := objOf(p["items"])
		for _, x := range listOf(conn["nodes"]) {
			if it, ok := githubItem(x); ok {
				project.Items = append(project.Items, it)
			}
		}
		page := objOf(conn["pageInfo"])
		if page["hasNextPage"] != true || strOf(page["endCursor"]) == "" {
			return project, ""
		}
		if len(project.Items) >= ProjectItemsMax {
			project.Complete = false
			return project, ""
		}
		after = strOf(page["endCursor"])
	}
}

func giteaPrefix(l ProjectLink) string {
	owner := "orgs/" + l.Owner
	if l.Repo != "" {
		owner = "repos/" + l.Repo
	}
	return owner + "/projects/" + strconv.Itoa(l.Number)
}

func (c *ProjectCLI) readGitea(ctx context.Context, l ProjectLink, dir string, items bool) (*RemoteProject, string) {
	who := whoOf(l)
	base := giteaPrefix(l)
	meta, cli, e := c.gitea(ctx, who, base, nil, dir, false)
	if e != "" {
		return nil, e
	}
	p := objOf(meta)
	if p == nil {
		return nil, "`" + cli + " api` answered something that is not a project"
	}
	cols, _, e := c.gitea(ctx, who, base+"/columns?limit="+strconv.Itoa(giteaPage), nil, dir, false)
	if e != "" {
		return nil, e
	}
	options := []ProjectOption{}
	def := ""
	for _, x := range listOf(cols) {
		o := objOf(x)
		if _, isNum := o["id"].(float64); o == nil || !isNum {
			continue
		}
		options = append(options, ProjectOption{ID: jsString(o["id"]), Name: strOf(o["title"])})
		if o["default"] == true {
			def = jsString(o["id"])
		}
	}
	id := strconv.Itoa(l.Number)
	if v, has := p["id"]; has && v != nil {
		id = jsString(v)
	}
	project := &RemoteProject{ID: id, Title: strOf(p["title"]), URL: strOf(p["html_url"]), Options: options, DefaultOption: def, Items: []RemoteItem{}, Complete: true}
	if !items {
		return project, ""
	}
	for _, col := range options {
		for page := 1; ; page++ {
			got, _, e := c.gitea(ctx, who, base+"/columns/"+col.ID+"/issues?page="+strconv.Itoa(page)+"&limit="+strconv.Itoa(giteaPage), nil, dir, false)
			if e != "" {
				return nil, e
			}
			list := listOf(got)
			for _, x := range list {
				if it, ok := giteaItem(x, col.Name); ok {
					project.Items = append(project.Items, it)
				}
			}
			if len(list) < giteaPage {
				break
			}
			if len(project.Items) >= ProjectItemsMax {
				project.Complete = false
				return project, ""
			}
		}
	}
	return project, ""
}

// Move sets an item's status to option.
func (c *ProjectCLI) Move(ctx context.Context, l ProjectLink, p *RemoteProject, itemID string, option ProjectOption, dir string) string {
	if l.Provider == "github" {
		_, e := c.graphql(ctx, whoOf(l), "api graphql", [][2]string{{"query", moveMutation}, {"project", p.ID}, {"item", itemID}, {"field", p.FieldID}, {"option", option.ID}}, dir)
		return e
	}
	col, _ := strconv.ParseFloat(option.ID, 64)
	_, _, e := c.gitea(ctx, whoOf(l), giteaPrefix(l)+"/issues/"+itemID+"/move", []giteaField{{"column_id", int(col)}}, dir, true)
	return e
}

// ItemContent is what Add puts in a project: an issue (by its address) or,
// with none, a draft.
type ItemContent struct {
	URL, Repo   string
	Number      int
	Title, Body string
}

// Add adds an issue (by its address) or, with none, a draft to the
// project, at option when there is one: the new item's id. Gitea has no
// drafts.
func (c *ProjectCLI) Add(ctx context.Context, l ProjectLink, p *RemoteProject, what ItemContent, option *ProjectOption, dir string) (string, string) {
	who := whoOf(l)
	if l.Provider == "github" {
		var id string
		if what.URL != "" {
			content, e := c.graphql(ctx, who, "api graphql", [][2]string{{"query", contentQuery}, {"url", what.URL}}, dir)
			if e != "" {
				return "", e
			}
			node := strOf(objOf(content["resource"])["id"])
			if node == "" {
				return "", what.URL + " is not an issue or pull request GitHub knows"
			}
			added, e := c.graphql(ctx, who, "api graphql", [][2]string{{"query", addMutation}, {"project", p.ID}, {"content", node}}, dir)
			if e != "" {
				return "", e
			}
			id = strOf(objOf(objOf(added["addProjectV2ItemById"])["item"])["id"])
		} else {
			added, e := c.graphql(ctx, who, "api graphql", [][2]string{{"query", draftMutation}, {"project", p.ID}, {"title", what.Title}, {"body", what.Body}}, dir)
			if e != "" {
				return "", e
			}
			id = strOf(objOf(objOf(added["addProjectV2DraftIssue"])["projectItem"])["id"])
		}
		if id == "" {
			return "", "`gh api graphql` added the item but did not say its id"
		}
		if option != nil {
			if e := c.Move(ctx, l, p, id, *option, dir); e != "" {
				return "", e
			}
		}
		return id, ""
	}
	if what.Repo == "" || what.Number == 0 {
		return "", "a Gitea project takes issues only: open an issue for the card first"
	}
	issue, cli, e := c.gitea(ctx, who, "repos/"+what.Repo+"/issues/"+strconv.Itoa(what.Number), nil, dir, false)
	if e != "" {
		return "", e
	}
	idNum, isNum := objOf(issue)["id"].(float64)
	if !isNum {
		return "", "`" + cli + " api` did not say the id of issue #" + strconv.Itoa(what.Number)
	}
	id := jsString(idNum)
	column := ""
	switch {
	case option != nil:
		column = option.ID
	case p.DefaultOption != "":
		column = p.DefaultOption
	case len(p.Options) > 0:
		column = p.Options[0].ID
	}
	if column == "" {
		return "", "Gitea project " + strconv.Itoa(l.Number) + " has no columns"
	}
	// Adds it to the project if it is not there yet, then puts it in the column.
	if _, _, e := c.gitea(ctx, who, giteaPrefix(l)+"/columns/"+column+"/issues/"+id, nil, dir, true); e != "" {
		return "", e
	}
	return id, ""
}

func githubItem(n any) (RemoteItem, bool) {
	o := objOf(n)
	if o == nil || o["isArchived"] == true || strOf(o["id"]) == "" {
		return RemoteItem{}, false
	}
	c := objOf(o["content"])
	if c == nil {
		return RemoteItem{}, false
	}
	it := RemoteItem{ID: strOf(o["id"])}
	if v := objOf(o["fieldValueByName"]); v != nil && strOf(v["name"]) != "" {
		it.Status = strOf(v["name"])
		it.StatusAt = strOf(v["updatedAt"])
	}
	switch c["__typename"] {
	case "DraftIssue":
		it.Kind, it.Title, it.Body = "draft", strOf(c["title"]), strOf(c["body"])
		return it, true
	case "Issue":
		it.Kind = "issue"
	case "PullRequest":
		it.Kind = "pr"
	default:
		return RemoteItem{}, false
	}
	repo := strOf(objOf(c["repository"])["nameWithOwner"])
	num, isNum := c["number"].(float64)
	if !isNum || repo == "" {
		return RemoteItem{}, false
	}
	it.Title, it.Body, it.URL, it.Repo, it.Number = strOf(c["title"]), strOf(c["body"]), strOf(c["url"]), repo, int(num)
	if st := strOf(c["state"]); st != "" && st != "OPEN" {
		it.Closed = true
	}
	return it, true
}

func giteaItem(x any, column string) (RemoteItem, bool) {
	o := objOf(x)
	id, isID := o["id"].(float64)
	num, isNum := o["number"].(float64)
	if o == nil || !isID || !isNum {
		return RemoteItem{}, false
	}
	repo := strOf(objOf(o["repository"])["full_name"])
	if repo == "" {
		return RemoteItem{}, false
	}
	kind := "issue"
	if jsonx.Truthy(o["pull_request"]) {
		kind = "pr"
	}
	return RemoteItem{ID: jsString(id), Kind: kind, Title: strOf(o["title"]), Body: strOf(o["body"]), URL: strOf(o["html_url"]), Repo: repo, Number: int(num), Closed: o["state"] == "closed", Status: column}, true
}
