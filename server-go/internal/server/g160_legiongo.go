package server

// G160: legion on Go. Node's LegionService (electron/legion) kept
// legion.json, watched each operation's Lead children and ran the squad's
// objectives, and every `alma legion …` call went through it. Where leads
// are Go's (G159), legion is too (internal/legion): its routes are served
// here and Node, started with ALMA_GO_LEGION=1, builds none.
// ALMA_NODE_LEGION=1 leaves legion to Node.

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"time"

	"github.com/yetone/alma/server-go/internal/herdr"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lead"
	"github.com/yetone/alma/server-go/internal/legion"
	"github.com/yetone/alma/server-go/internal/mobilepush"
	"github.com/yetone/alma/server-go/internal/providers"
	"github.com/yetone/alma/server-go/internal/router"
	"github.com/yetone/alma/server-go/internal/toolgen"
)

const (
	legionGoKey   = "ALMA_GO_LEGION"   // told to Node: build no LegionService
	legionNodeKey = "ALMA_NODE_LEGION" // kill switch: 1 leaves legion to Node
)

// legionGoRegister builds the legion service when leads are Go's, and
// serves its routes.
func (s *Server) legionGoRegister(r *router.Registry) {
	if s.leads == nil || s.herdrRT == nil || s.herdrSvc == nil || os.Getenv(legionNodeKey) == "1" {
		return
	}
	h := &legionHost{s: s, lh: &leadHost{s: s}, sys: s.herdrSysInfo()}
	adoptConfigStore(s.legionFile(), "legion", mergeLegion)
	st := &providers.Streamer{DB: s.DB}
	if s.Bridge != nil {
		st.ResolveSystemProxy = s.systemProxy
	}
	gen := &toolgen.Service{DB: s.DB, Net: st}
	s.legion = legion.New(legion.Options{
		File: s.legionFile(),
		Host: h.host(),
		AskLLM: func(ctx context.Context, systemPrompt, userPrompt string) (string, error) {
			return s.herdrAskCtx(ctx, gen, systemPrompt, 90*time.Second, userPrompt)
		},
	})
	s.legion.Register(r, herdr.Group)
}

// legionGoNodeEnv tells the Node child to leave legion to Go.
func (s *Server) legionGoNodeEnv() []string {
	if s.legion == nil {
		return nil
	}
	return []string{legionGoKey + "=1"}
}

// legionHost is the LegionHost server.ts builds.
type legionHost struct {
	s   *Server
	lh  *leadHost
	sys func(context.Context) any // sysInfo, its toolchains looked up every ten minutes
}

func (h *legionHost) host() legion.Host {
	return legion.Host{
		Project:          func(id string) *legion.Project { return h.project(`"id" = ?`, id) },
		ProjectAt:        func(cwd string) *legion.Project { return h.project(`"path" = ? AND "remote_host_id" IS NULL`, cwd) },
		ProjectForFolder: h.lh.ProjectForFolder,
		InstalledAgents:  h.lh.InstalledAgents,
		Computers:        h.computers,
		CreateThread: func(ctx context.Context, title, projectID, model, effort string) (string, error) {
			return h.lh.CreateThread(ctx, title, projectID, model, effort)
		},
		SendAlma: func(ctx context.Context, threadID, text, model, effort string) (int, any) {
			return h.lh.SendAlma(ctx, threadID, text, "", model, effort)
		},
		StartHerdr: h.startHerdr,
		StartLead:  h.startLead,
		Changed:    h.changed,
		LeadStatus: h.leadStatus,
		LeadSpawn:  h.leadSpawn,
		LeadSend: func(ctx context.Context, ref, child, text string) error {
			b := jsonx.NewObject()
			b.Set("lead", ref)
			b.Set("child", child)
			b.Set("text", text)
			_, err := h.s.leads.Send(ctx, b)
			return err
		},
		Tell: func(ctx context.Context, ref, text string) (bool, error) {
			return h.s.leads.TellRef(ctx, ref, text), nil
		},
		LeadState:  h.s.leads.StateOf,
		StopTurn:   h.stopTurn,
		HoldLead:   h.s.leads.Hold,
		LetLeadGo:  h.s.leads.LetGo,
		Notify:     h.notify,
		CostOf:     h.costOf,
		LocalBase:  h.localBase,
		RemoteBase: h.remoteBase,
		Changes:    legionChanges,
	}
}

// project is legionProject(a workspace): a local, lasting one.
func (h *legionHost) project(where string, arg string) *legion.Project {
	db := h.lh.db()
	if db == nil {
		return nil
	}
	var id, name, path, remote sql.NullString
	var temp sql.NullInt64
	err := db.QueryRow(`SELECT "id", "name", "path", "remote_host_id", "is_temporary" FROM "workspaces" WHERE `+where+` LIMIT 1`, arg).
		Scan(&id, &name, &path, &remote, &temp)
	if err != nil || remote.String != "" || temp.Int64 != 0 {
		return nil
	}
	return &legion.Project{ID: id.String, Name: name.String, Cwd: path.String}
}

func (h *legionHost) computers(ctx context.Context) ([]legion.HostComputer, error) {
	list, err := h.lh.Computers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]legion.HostComputer, len(list))
	for i, c := range list {
		out[i] = legion.HostComputer{ID: c.ID, Label: c.Label, State: c.State}
	}
	return out, nil
}

func legionHerdrStartBody(b legion.HerdrStart) *jsonx.Object {
	body := jsonx.NewObject()
	body.Set("text", b.Text)
	body.Set("agent", b.Agent)
	body.Set("title", b.Title)
	body.Set("cwd", b.Cwd)
	if b.NewWorkspace {
		body.Set("new_workspace", true)
	}
	if b.Effort != "" {
		body.Set("reasoningEffort", b.Effort)
	}
	if b.Args != nil {
		a := make([]any, len(b.Args))
		for i, x := range b.Args {
			a[i] = x
		}
		body.Set("args", a)
	}
	return body
}

func (h *legionHost) startHerdr(ctx context.Context, b legion.HerdrStart) (string, error) {
	hh, ok := h.lh.Herdr().(leadHerdr)
	if !ok || !hh.EnsureOnline(ctx) {
		return "", errors.New("herdr is not running")
	}
	return hh.Start(ctx, legionHerdrStartBody(b))
}

// startLead is leadApi.startLead: {ref, goal, self} from a conversation
// that deploys itself, {ref, goal, title} for a new commander.
func (h *legionHost) startLead(ctx context.Context, ref, goal, title string, self bool) error {
	b := jsonx.NewObject()
	b.Set("ref", ref)
	b.Set("goal", goal)
	if title == "" {
		b.Set("self", self)
	} else {
		b.Set("title", title)
	}
	_, err := h.s.leads.StartLead(ctx, b)
	return err
}

func (h *legionHost) changed() {
	if h.s.Threads == nil {
		return
	}
	go func() {
		if err := h.s.Threads.Broadcast(context.Background(), "legion_changed", jsonx.NewObject(), nil); err != nil {
			log.Printf("[legion] broadcast %v", err)
		}
	}()
}

// leadStatus is leads.status({ref}).children; ok false where it throws.
func (h *legionHost) leadStatus(ctx context.Context, ref string) ([]legion.LeadChild, bool) {
	q := jsonx.NewObject()
	q.Set("ref", ref)
	st, err := h.s.leads.Status(ctx, q)
	if err != nil || st == nil {
		return nil, false
	}
	list, _ := st.Val("children").([]any)
	out := make([]legion.LeadChild, 0, len(list))
	for _, v := range list {
		c, ok := jsonx.AsObject(v)
		if !ok {
			continue
		}
		str := func(k string) string { x, _ := c.Val(k).(string); return x }
		n, _ := c.Val("n").(float64)
		if i, ok := c.Val("n").(int); ok {
			n = float64(i)
		}
		child := legion.LeadChild{Ref: str("ref"), N: int(n), Title: str("title"), State: str("state")}
		if r, ok := c.Val("lastReply").(string); ok {
			child.LastReply = &r
		}
		out = append(out, child)
	}
	return out, true
}

func (h *legionHost) leadSpawn(ctx context.Context, b *jsonx.Object) (legion.Spawned, error) {
	c, err := h.s.leads.Spawn(ctx, b)
	if err != nil || c == nil {
		return legion.Spawned{}, err
	}
	str := func(k string) string { x, _ := c.Val(k).(string); return x }
	n, _ := c.Val("n").(float64)
	if i, ok := c.Val("n").(int); ok {
		n = float64(i)
	}
	return legion.Spawned{Ref: str("ref"), N: int(n), Title: str("title"), State: str("state")}, nil
}

// notify is the phone push for an operation: the commander's conversation,
// as the phone opens it (an Alma thread, or a herdr pane like an agent
// alert), and only while the user is away from this desk.
func (h *legionHost) notify(ref, title, body string, data *jsonx.Object) {
	s := h.s
	if s.Push == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	db := s.DB()
	if db == nil {
		return
	}
	if has, err := mobilepush.HasDevices(ctx, db); err != nil || !has || s.atDesk() {
		return
	}
	c := legionPush(ref, title, body, data)
	if _, err := s.Push.Notify(ctx, c); err != nil {
		log.Printf("[legion] phone push: %v", err)
	}
}

// legionPush is the push notify sends.
func legionPush(ref, title, body string, data *jsonx.Object) mobilepush.Content {
	p := lead.ParseRef(ref)
	threadID, pane := ref, ""
	if p != nil && p.Kind == "alma" {
		threadID = p.ThreadID
	} else if p != nil && p.Kind == "herdr" {
		pane = p.Pane
		threadID = "herdr:" + pane
	}
	c := mobilepush.Content{ThreadID: threadID, Title: title, Body: body, Kind: "legion"}
	set := func(k, v string) {
		for i := range c.Data {
			if c.Data[i][0] == k {
				c.Data[i][1] = v
				return
			}
		}
		c.Data = append(c.Data, [2]string{k, v})
	}
	if data != nil {
		for _, k := range data.Keys() {
			set(k, jsonx.ToString(data.Val(k)))
		}
	}
	set("lead", ref)
	if pane != "" {
		set("paneId", pane)
	}
	if p != nil && p.Kind == "herdr" && p.ComputerID != "" {
		set("computerId", p.ComputerID)
	}
	return c
}

// costOf is what a commander or a member has spent since a time: an Alma
// thread's usage rows priced, or a herdr agent's session file.
func (h *legionHost) costOf(ctx context.Context, ref string, since int64) (*float64, error) {
	p := lead.ParseRef(ref)
	if p == nil {
		return nil, nil
	}
	if p.Kind == "alma" {
		db := h.lh.db()
		if db == nil {
			return nil, nil
		}
		var provs map[string]usageProvider
		if h.s.Caps != nil {
			provs, _ = usageProviders(ctx, db)
		}
		f, err := almaCost(ctx, db, p.ThreadID, since, func(model string) *legion.Pricing {
			if model == "" || h.s.Caps == nil {
				return nil
			}
			v, err := h.s.resolveModelPricing(ctx, model, provs)
			if err != nil {
				return nil
			}
			return legion.PricingOf(v)
		})
		if err != nil {
			return nil, nil
		}
		return &f, nil
	}
	if p.ComputerID != "" {
		return nil, nil
	}
	file, err := h.lh.HerdrSessionFile(ctx, p.Pane)
	if err != nil || file == "" {
		return nil, nil
	}
	f, ok := legion.SessionCost(file, since, func(model string) *legion.Pricing {
		if model == "" || h.s.Caps == nil {
			return nil
		}
		typ := ""
		switch {
		case strings.HasPrefix(model, "claude"):
			typ = "anthropic"
		case strings.HasPrefix(model, "gpt"), strings.HasPrefix(model, "o"):
			typ = "openai"
		}
		v, err := h.s.Caps.PricingSync(ctx, model, typ)
		if err != nil {
			return nil
		}
		return legion.PricingOf(v)
	})
	if !ok {
		return nil, nil
	}
	return &f, nil
}

// almaCost is getThreadUsageSince's rows, each priced as the usage page
// prices it.
func almaCost(ctx context.Context, db *sql.DB, threadID string, since int64, price func(model string) *legion.Pricing) (float64, error) {
	iso := time.UnixMilli(since).UTC().Format("2006-01-02T15:04:05.000Z")
	rows, err := db.QueryContext(ctx, `SELECT COALESCE(model, ''), SUM(input_tokens), SUM(output_tokens), SUM(cached_input_tokens), SUM(cache_write_input_tokens)
		FROM usage_records WHERE thread_id = ? AND timestamp >= ? GROUP BY model`, threadID, iso)
	if err != nil {
		return 0, err
	}
	type row struct {
		model string
		u     legion.Usage
	}
	var list []row
	for rows.Next() {
		var r row
		var in, out, cached, write sql.NullFloat64
		if err := rows.Scan(&r.model, &in, &out, &cached, &write); err != nil {
			rows.Close()
			return 0, err
		}
		r.u = legion.Usage{Input: in.Float64, Output: out.Float64, CachedInput: cached.Float64, CacheWriteInput: write.Float64}
		list = append(list, r)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(list) == 0 {
		return 0, nil
	}
	total := 0.0
	for _, r := range list {
		total += legion.CostOfTotals(r.u, price(r.model))
	}
	return total, nil
}

// localBase is sysInfo(macDisplayName()).
func (h *legionHost) localBase(ctx context.Context) (*jsonx.Object, error) {
	return legionObject(h.sys(ctx))
}

// remoteBase is GET /api/herdr/sysinfo on another computer; nil where it
// does not answer with one.
func (h *legionHost) remoteBase(ctx context.Context, computerID string) (*jsonx.Object, error) {
	iab := h.s.Iab
	if iab == nil || !iab.Connected() {
		return nil, nil
	}
	a := jsonx.NewObject()
	a.Set("host", computerID)
	a.Set("method", http.MethodGet)
	a.Set("path", "/api/herdr/sysinfo")
	status, v := iab.Request(ctx, "herdr-remote", a)
	return remoteSysInfo(status, v), nil
}

// remoteSysInfo is a remote sysinfo answer: an object with a number of
// cores and no error, else nil.
func remoteSysInfo(status int, v any) *jsonx.Object {
	o, ok := jsonx.AsObject(v)
	if status >= 400 || !ok || jsonx.Truthy(o.Val("error")) {
		return nil
	}
	if _, ok := o.Val("cores").(float64); !ok {
		return nil
	}
	return o
}

func legionObject(v any) (*jsonx.Object, error) {
	parsed, err := jsonx.Parse(jsonx.Marshal(v))
	if err != nil {
		return nil, err
	}
	o, _ := jsonx.AsObject(parsed)
	return o, nil
}

// legionChanges is what the squad's legion/ branches change, against HEAD.
func legionChanges(ctx context.Context, cwd string) (*legion.Changes, error) {
	run := func(args ...string) (string, error) {
		c, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		cmd := exec.CommandContext(c, "git", args...)
		cmd.Dir = cwd
		out, err := cmd.Output()
		return string(out), err
	}
	out, err := run("for-each-ref", "--format=%(refname:short)", "refs/heads/legion/")
	if err != nil {
		return nil, err
	}
	branches := []string{}
	for _, l := range strings.Split(out, "\n") {
		if l = strings.TrimSpace(l); l != "" && len(branches) < 20 {
			branches = append(branches, l)
		}
	}
	files := map[string]bool{}
	for _, b := range branches {
		d, _ := run("diff", "--name-only", "HEAD..."+b)
		for _, f := range strings.Split(d, "\n") {
			if f = strings.TrimSpace(f); f != "" {
				files[f] = true
			}
		}
	}
	return &legion.Changes{Files: len(files), Branches: branches}, nil
}
