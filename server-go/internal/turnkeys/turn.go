package turnkeys

// go-bridge(turntools) parts 2 and 3: which tools a turn wants and which
// start active (op "keys", electron/turn-tool-keys.ts), and the turn's tool
// catalog, its names and order (op "catalog"). Node POSTs to TurnPath and
// gets {"result": ...} or {"fallback": reason}; on a fallback, or a failed
// request, Node's own code runs. Node keeps the tool objects themselves
// (MCP schemas, plugin tools, hooks, run_script's closure) and ACP turns.

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"slices"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/mcpclient"
	"github.com/yetone/alma/server-go/internal/toolanalysis"
	"github.com/yetone/alma/server-go/internal/turntools"
)

const (
	TurnPath   = "/__alma_go/turn/tools"
	KeysEnv    = "ALMA_GO_TURN_TOOLS_KEYS_URL"
	CatalogEnv = "ALMA_GO_TURN_TOOLS_CATALOG_URL"
)

// TurnChildEnv points the Node child at TurnPath for each op;
// ALMA_NODE_TURN_TOOLS_KEYS=1 and ALMA_NODE_TURN_TOOLS_CATALOG=1 keep the
// op in Node.
func TurnChildEnv(env []string, url string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, KeysEnv+"=") && !strings.HasPrefix(kv, CatalogEnv+"=") {
			out = append(out, kv)
		}
	}
	if os.Getenv("ALMA_NODE_TURN_TOOLS_KEYS") != "1" {
		out = append(out, KeysEnv+"="+url)
	}
	if os.Getenv("ALMA_NODE_TURN_TOOLS_CATALOG") != "1" {
		out = append(out, CatalogEnv+"="+url)
	}
	return out
}

// errNode: Node decides (a value it reads its own way, a state Go does not
// share).
var errNode = errors.New("turntools: node")

// Service answers the bridge.
type Service struct {
	DB func() *sql.DB
	// Settings is the stored settings object (nil: no row).
	Settings func(ctx context.Context) (*jsonx.Object, error)
	// Agents is getManagedAgentsSettings() (normalized).
	Agents func(ctx context.Context) (*jsonx.Object, error)
	// Boundary is getProjectBoundary's tool half (workspaces.ToolBoundary).
	Boundary func(ctx context.Context, threadID string) (restricted bool, name string, tools, mcpServers []string, err error)
	// MCP is the MCP state Go owns (nil while Node owns the connections).
	MCP func() *mcpclient.Snapshot
}

// KeysRequest is op "keys": prepareTurnRequest's effectiveToolKeys and
// initialActiveTools (an ACP turn's: no artifact tools, no skill tools, no
// active set).
type KeysRequest struct {
	ThreadID string `json:"threadId"`
	// ToolKeys is opts.toolKeys ?? [].
	ToolKeys []any `json:"toolKeys"`
	// Auto is useAutoToolSelection.
	Auto bool `json:"auto"`
	// AnalysisTools / AnalysisMcpTools are toolAnalysisResult?.tools and
	// ?.mcpTools (null: none).
	AnalysisTools    []any `json:"analysisTools"`
	AnalysisMcpTools []any `json:"analysisMcpTools"`
	// EnabledMCPServerIDs is opts.enabledMCPServerIds || [].
	EnabledMCPServerIDs []any `json:"enabledMCPServerIds"`
	// MCPSeq is the MCP state Node's copy reflects (-1: Node owns MCP).
	MCPSeq int64 `json:"mcpSeq"`
	// ToolSearchParts are turn.messages' tool-ToolSearch parts, in order.
	ToolSearchParts []any `json:"toolSearchParts"`
	NoTools         bool  `json:"noTools"`
	// ACP is an ACP provider's turn (turnToolKeys's acp).
	ACP bool `json:"acp,omitempty"`
	// SkillRequiredTools is turnSkillsResult.requiredTools when the turn
	// has skills ([] otherwise).
	SkillRequiredTools []any `json:"skillRequiredTools"`
	// SkillAutoTools are the tools in SkillRequiredTools introduced solely
	// by auto-selected skills (held back on long threads like AnalysisTools).
	SkillAutoTools []any `json:"skillAutoTools,omitempty"`
	// SkillPickedTools is the subset of SkillAutoTools required by this
	// turn's newly auto-selected skills (named in LaterTools when held back).
	SkillPickedTools []any `json:"skillPickedTools,omitempty"`
	// Catalog is Object.keys(selectedTools) (null: no tools).
	Catalog []string `json:"catalog"`
}

// KeysResult is what Node applies.
type KeysResult struct {
	EffectiveToolKeys  []string `json:"effectiveToolKeys"`
	InitialActiveTools []string `json:"initialActiveTools"`
	// LaterTools are this turn's new picks a long thread doesn't load at
	// once (LongThreadTokens); the message names them instead
	// (turnprep.LaterToolsBlock).
	LaterTools []string `json:"laterTools,omitempty"`
}

// LongThreadTokens: from this context on, a tool the tool model newly picks
// isn't added to the request. The tools come first in the prompt, so one more
// tool makes the provider read the whole conversation again instead of taking
// it from its cache (GitHub #670); below it that costs less than the ToolSearch
// step the model needs to load the tool itself. turn-tool-keys.ts
// LONG_THREAD_TOKENS.
const LongThreadTokens = 32_000

// CatalogRequest is op "catalog": resolveAllAvailableTools(threadId)'s
// names and order.
type CatalogRequest struct {
	ThreadID string `json:"threadId"`
	// PluginTools are Object.keys(getPluginToolsForAISDK()), in order.
	PluginTools []string `json:"pluginTools"`
	MCPSeq      int64    `json:"mcpSeq"`
}

// CatalogEntry is one tool of the catalog before the filters.
type CatalogEntry struct {
	Name string `json:"name"`
	// From is builtin, mcp, plugin or ptc.
	From string `json:"from"`
	// Builtin is the catalog key of a built-in (Edit or EditHashline for Edit).
	Builtin string `json:"builtin,omitempty"`
}

// CatalogResult: All is the map run_script closes over (Object.fromEntries
// order, run_script last when PTC adds it); Tools are the names left after
// the project boundary and the sub-agents switch, in order.
type CatalogResult struct {
	All   []CatalogEntry `json:"all"`
	Tools []string       `json:"tools"`
}

// ServeHTTP answers {op: "keys"|"catalog", ...}.
func (s *Service) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 16<<20))
	var head struct {
		Op string `json:"op"`
	}
	if err == nil {
		err = json.Unmarshal(raw, &head)
	}
	if err != nil {
		http.Error(w, `{"error":"bad turn tools request"}`, http.StatusBadRequest)
		return
	}
	var res any
	switch head.Op {
	case "keys":
		var req KeysRequest
		if err = json.Unmarshal(raw, &req); err == nil {
			res, err = s.Keys(r.Context(), req)
		}
	case "catalog":
		var req CatalogRequest
		if err = json.Unmarshal(raw, &req); err == nil {
			res, err = s.Catalog(r.Context(), req)
		}
	default:
		err = errNode
	}
	w.Header().Set("Content-Type", "application/json")
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	if err != nil {
		_ = enc.Encode(map[string]string{"fallback": err.Error()})
		return
	}
	_ = enc.Encode(map[string]any{"result": res})
}

// ArtifactTools are the tools artifact mode injects.
var ArtifactTools = []string{"Write", "Edit", "Read", "Glob", "Bash", "Skill"}

// orderedSet is a JS Set of strings / an array grown with includes checks.
type orderedSet struct {
	list []string
	has  map[string]bool
}

func newOrderedSet() *orderedSet { return &orderedSet{has: map[string]bool{}} }

func (o *orderedSet) add(s string) {
	if !o.has[s] {
		o.has[s] = true
		o.list = append(o.list, s)
	}
}

func strs(list []any) ([]string, error) {
	out := make([]string, 0, len(list))
	for _, v := range list {
		s, ok := v.(string)
		if !ok {
			return nil, errNode
		}
		out = append(out, s)
	}
	return out, nil
}

// Keys is prepareTurnRequest's tool selection (turnToolKeys).
func (s *Service) Keys(ctx context.Context, req KeysRequest) (*KeysResult, error) {
	db := s.db()
	if db == nil {
		return nil, errNode
	}
	toolKeys, err := strs(req.ToolKeys)
	if err != nil {
		return nil, err
	}
	// effectiveToolKeys is an array: the request's keys keep their
	// duplicates; later additions are includes-checked.
	eff := append([]string{}, toolKeys...)
	var loaded, later []string
	var longThread bool
	if req.Auto {
		eff, loaded, later, longThread, err = s.autoSelection(ctx, db, req)
		if err != nil {
			return nil, err
		}
	}
	has := func(k string) bool {
		for _, e := range eff {
			if e == k {
				return true
			}
		}
		return false
	}
	push := func(k string) {
		if !has(k) {
			eff = append(eff, k)
		}
	}
	artifacts, headless, err := threadFlags(ctx, db, req.ThreadID)
	if err != nil {
		return nil, err
	}
	if artifacts && !req.ACP {
		for _, t := range ArtifactTools {
			push(t)
		}
	}
	discovered, err := discoveredTools(req.ToolSearchParts)
	if err != nil {
		return nil, err
	}
	for _, t := range discovered {
		push(t)
	}
	res := &KeysResult{}
	if !req.NoTools && !req.ACP {
		skill, err := strs(req.SkillRequiredTools)
		if err != nil {
			return nil, err
		}
		if req.Catalog == nil {
			return nil, errNode
		}
		avail := map[string]bool{}
		for _, k := range req.Catalog {
			avail[k] = true
		}
		var autoOnly, pickedOnly map[string]bool
		var loadedAvail map[string]bool
		if longThread && len(req.SkillAutoTools) > 0 {
			at, err := strs(req.SkillAutoTools)
			if err != nil {
				return nil, err
			}
			pt, err := strs(req.SkillPickedTools)
			if err != nil {
				return nil, err
			}
			autoOnly = map[string]bool{}
			for _, t := range at {
				autoOnly[t] = true
			}
			pickedOnly = map[string]bool{}
			for _, t := range pt {
				pickedOnly[t] = true
			}
			loadedAvail = map[string]bool{}
			for _, t := range loaded {
				if avail[t] {
					loadedAvail[t] = true
				}
			}
		}
		for _, t := range skill {
			if autoOnly[t] && !has(t) && !loadedAvail[t] {
				if pickedOnly[t] && !slices.Contains(later, t) {
					later = append(later, t)
				}
				continue
			}
			push(t)
		}
		ptc, err := s.ptcEnabled(ctx)
		if err != nil {
			return nil, err
		}
		// ...and every tool an earlier turn ended with active (its row's
		// metadata.loadedTools) still in the catalog: the wire's tool list
		// only grows within a thread (activeToolSet.ts turnLoadedTools).
		withLoaded := append([]string{}, eff...)
		var kept []string
		for _, t := range loaded {
			if avail[t] && !has(t) {
				withLoaded = append(withLoaded, t)
				kept = append(kept, t)
			}
		}
		if len(kept) > 0 {
			log.Printf("[AutoToolSelection] Tools loaded on earlier turns kept active: %v", kept)
		}
		res.InitialActiveTools = BuildInitialActiveTools(withLoaded, avail, ptc, headless)
		active := map[string]bool{}
		for _, t := range res.InitialActiveTools {
			active[t] = true
		}
		for _, t := range later {
			if avail[t] && !active[t] {
				res.LaterTools = append(res.LaterTools, t)
			}
		}
		if len(res.LaterTools) > 0 {
			log.Printf("[AutoToolSelection] Long thread: new picks named, not loaded: %v", res.LaterTools)
		}
	}
	res.EffectiveToolKeys = eff
	return res, nil
}

// autoSelection is the auto-selection branch: the thread's earlier picks
// (every message's metadata.autoSelectedTools) merged with this turn's,
// and every tool of each MCP server either named; and loaded, the tools
// earlier turns ended with active (every message's metadata.loadedTools,
// its strings, in order), which Keys keeps active while in the catalog; and
// later, this turn's new picks when the thread is long (LongThreadTokens).
func (s *Service) autoSelection(ctx context.Context, db *sql.DB, req KeysRequest) (eff, loadedTools, later []string, longThread bool, err error) {
	enabledIDs, err := strs(req.EnabledMCPServerIDs)
	if err != nil {
		return nil, nil, nil, false, err
	}
	enabledDNS := map[string]bool{}
	for _, id := range enabledIDs {
		enabledDNS[mcpclient.ToDNSFormat(id)] = true
	}
	analyzable := map[string]bool{}
	for _, k := range toolanalysis.Keys {
		analyzable[k] = true
	}
	type row struct{ picks, loaded []string }
	var rowsRead []row
	pickedMCP, loadedMCP := false, false
	// The context the newest reply held, when it ran on Alma's tool list
	// (loadedTools) and is still in the conversation as it was.
	held := 0.0
	rows, err := db.QueryContext(ctx, `SELECT metadata FROM chat_messages WHERE thread_id = ? ORDER BY timestamp ASC`, req.ThreadID)
	if err != nil {
		return nil, nil, nil, false, errNode
	}
	defer rows.Close()
	for rows.Next() {
		var mv any
		if err := rows.Scan(&mv); err != nil {
			return nil, nil, nil, false, errNode
		}
		meta, err := jsonColumn(mv)
		if err != nil {
			return nil, nil, nil, false, err
		}
		o, ok := jsonx.AsObject(meta)
		if !ok {
			if meta != nil {
				// A JSON scalar or array: metadata?.autoSelectedTools reads
				// what JS reads off it; leave that to Node.
				return nil, nil, nil, false, errNode
			}
			continue
		}
		var r row
		if l, ok := o.Val("loadedTools").([]any); ok {
			for _, x := range l {
				if t, ok := x.(string); ok {
					r.loaded = append(r.loaded, t)
					loadedMCP = loadedMCP || strings.Contains(t, "__")
				}
			}
		}
		if u, ok := jsonx.AsObject(o.Val("usage")); ok {
			if in, _ := u.Val("inputTokens").(float64); in > 0 {
				held = 0
				if r.loaded != nil && !truthy(o.Val("isCompacted")) {
					held = in
				}
			}
		}
		if v := o.Val("autoSelectedTools"); truthy(v) {
			list, ok := v.([]any)
			if !ok {
				return nil, nil, nil, false, errNode
			}
			for _, x := range list {
				t, ok := x.(string)
				if !ok {
					return nil, nil, nil, false, errNode
				}
				r.picks = append(r.picks, t)
				pickedMCP = pickedMCP || (strings.Contains(t, "__") && enabledDNS[strings.Split(t, "__")[0]])
			}
		}
		rowsRead = append(rowsRead, r)
	}
	if rows.Err() != nil {
		return nil, nil, nil, false, errNode
	}
	cur, err := strs(req.AnalysisTools)
	if err != nil {
		return nil, nil, nil, false, err
	}
	mcpPicks, err := strs(req.AnalysisMcpTools)
	if err != nil {
		return nil, nil, nil, false, err
	}
	enabled := map[string]bool{}
	for _, id := range enabledIDs {
		enabled[id] = true
	}
	// The enabled servers' tools (mcpToolsForAnalysis: getAllTools(),
	// every server, initialized or not): needed for an MCP pick; for MCP
	// tools only loaded, when there (they only drop old whole-server rows).
	var servers []mcpServer
	var snap *mcpclient.Snapshot
	if pickedMCP || len(mcpPicks) > 0 {
		if snap, err = s.mcpView(req.MCPSeq); err != nil {
			return nil, nil, nil, false, err
		}
	} else if loadedMCP {
		snap, _ = s.mcpView(req.MCPSeq)
	}
	if snap != nil {
		for _, sv := range snap.Servers {
			if !enabled[sv.Name] {
				continue
			}
			ms := mcpServer{dns: mcpclient.ToDNSFormat(sv.Name)}
			for _, t := range sv.Tools {
				name, ok := t.Val("name").(string)
				if !ok {
					return nil, nil, nil, false, errNode
				}
				ms.tools = append(ms.tools, mcpclient.ToolID(sv.Name, name))
			}
			servers = append(servers, ms)
		}
	}
	idx := indexServers(servers)
	merged := newOrderedSet()
	loaded := newOrderedSet()
	selected := map[string]bool{}
	pickedLarge := map[string]bool{}
	// A pick from a small server brings the whole server; from a large one
	// only the tool picked (Discord: kenton).
	addPick := func(t string) {
		if sv := idx[t]; sv != nil && sv.large() {
			pickedLarge[t] = true
			return
		} else if sv != nil {
			selected[sv.dns] = true
			return
		}
		selected[strings.Split(t, "__")[0]] = true
	}
	for _, r := range rowsRead {
		for _, t := range withoutExpandedLargeServers(r.loaded, idx) {
			loaded.add(t)
		}
		for _, t := range withoutExpandedLargeServers(r.picks, idx) {
			if analyzable[t] {
				merged.add(t)
			} else if strings.Contains(t, "__") {
				if dns := strings.Split(t, "__")[0]; enabledDNS[dns] {
					addPick(t)
				}
			}
		}
	}
	if held >= LongThreadTokens && !req.ACP && !req.NoTools && slices.Contains(req.Catalog, "ToolSearch") {
		longThread = true
		cur, later = holdNew(cur, func(t string) bool { return merged.has[t] || loaded.has[t] })
		var laterMCP []string
		mcpPicks, laterMCP = holdNew(mcpPicks, func(t string) bool {
			sv := idx[t]
			if sv == nil {
				return selected[strings.Split(t, "__")[0]]
			}
			if sv.large() {
				return pickedLarge[t] || loaded.has[t]
			}
			return selected[sv.dns] || !slices.ContainsFunc(sv.tools, func(n string) bool { return !loaded.has[n] })
		})
		later = append(later, laterMCP...)
	}
	for _, t := range cur {
		merged.add(t)
	}
	for _, t := range mcpPicks {
		addPick(t)
	}
	eff = merged.list
	if len(selected) > 0 || len(pickedLarge) > 0 {
		acc := newOrderedSet()
		for _, sv := range servers {
			for _, t := range sv.tools {
				if selected[sv.dns] || pickedLarge[t] {
					acc.add(t)
				}
			}
		}
		eff = append(eff, acc.list...)
	}
	if eff == nil {
		eff = []string{}
	}
	return eff, loaded.list, later, longThread, nil
}

// holdNew splits picks into the ones the thread already has and the new ones.
func holdNew(picks []string, had func(string) bool) (keep, later []string) {
	for _, t := range picks {
		if had(t) {
			keep = append(keep, t)
		} else {
			later = append(later, t)
		}
	}
	return keep, later
}

// WholeServerMaxTools: an MCP server with more tools than this has only the
// tools picked for the thread sent, not all of them; ToolSearch finds the
// rest (Discord: kenton: one pick from a 150-tool server put 161 tool
// definitions on every request). turn-tool-keys.ts WHOLE_SERVER_MAX_TOOLS.
const WholeServerMaxTools = 12

type mcpServer struct {
	dns   string
	tools []string
}

func (m *mcpServer) large() bool { return len(m.tools) > WholeServerMaxTools }

func indexServers(servers []mcpServer) map[string]*mcpServer {
	idx := map[string]*mcpServer{}
	for i := range servers {
		for _, t := range servers[i].tools {
			idx[t] = &servers[i]
		}
	}
	return idx
}

// withoutExpandedLargeServers is a row's tool list without the large
// servers it names (nearly) whole: rows written under the whole-server rule
// list every tool of the server, which were never picks.
func withoutExpandedLargeServers(list []string, idx map[string]*mcpServer) []string {
	counts := map[*mcpServer]int{}
	for _, t := range list {
		if sv := idx[t]; sv != nil && sv.large() {
			counts[sv]++
		}
	}
	expanded := map[*mcpServer]bool{}
	for sv, n := range counts {
		if n > WholeServerMaxTools && float64(n) >= float64(len(sv.tools))*0.8 {
			expanded[sv] = true
		}
	}
	if len(expanded) == 0 {
		return list
	}
	var out []string
	for _, t := range list {
		if sv := idx[t]; sv == nil || !expanded[sv] {
			out = append(out, t)
		}
	}
	return out
}

func (s *Service) mcpView(seq int64) (*mcpclient.Snapshot, error) {
	if s.MCP == nil {
		return nil, errNode
	}
	snap := s.MCP()
	if snap == nil || seq < 0 || snap.Seq != seq {
		return nil, errNode
	}
	return snap, nil
}

// discoveredTools are the ids of every finished ToolSearch's output.tools.
func discoveredTools(parts []any) ([]string, error) {
	out := newOrderedSet()
	for _, p := range parts {
		o, ok := p.(map[string]any)
		if !ok || o["type"] != "tool-ToolSearch" {
			return nil, errNode
		}
		if o["state"] != "output-available" {
			continue
		}
		output, _ := o["output"].(map[string]any)
		if output == nil {
			if truthy(o["output"]) {
				return nil, errNode
			}
			continue
		}
		tools := output["tools"]
		if !truthy(tools) {
			continue
		}
		list, ok := tools.([]any)
		if !ok {
			return nil, errNode
		}
		for _, t := range list {
			to, ok := t.(map[string]any)
			if !ok {
				return nil, errNode
			}
			id, ok := to["id"].(string)
			if !ok {
				return nil, errNode
			}
			out.add(id)
		}
	}
	return out.list, nil
}

// truthy is JS truthiness of a decoded JSON value.
func truthy(v any) bool {
	switch x := v.(type) {
	case nil:
		return false
	case bool:
		return x
	case string:
		return x != ""
	case float64:
		return x != 0
	case json.Number:
		return x != "0"
	}
	return true
}

// jsonColumn is drizzle's json-mode read: JSON.parse of the text, null for
// NULL.
func jsonColumn(v any) (any, error) {
	var text []byte
	switch x := v.(type) {
	case nil:
		return nil, nil
	case string:
		text = []byte(x)
	case []byte:
		text = x
	default:
		return nil, errNode
	}
	out, err := jsonx.Parse(text)
	if err != nil {
		return nil, errNode
	}
	return out, nil
}

// threadFlags reads getThreadById(threadId)'s enableArtifacts (boolean
// mode: Number(v) === 1) and metadata.headless === true.
func threadFlags(ctx context.Context, db *sql.DB, threadID string) (artifacts, headless bool, err error) {
	var ea, mv any
	err = db.QueryRowContext(ctx, `SELECT enable_artifacts, metadata FROM chat_threads WHERE id = ? LIMIT 1`, threadID).Scan(&ea, &mv)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, errNode
	}
	switch x := ea.(type) {
	case nil:
	case int64:
		artifacts = x == 1
	case float64:
		artifacts = x == 1
	default:
		return false, false, errNode
	}
	meta, err := jsonColumn(mv)
	if err != nil {
		return false, false, err
	}
	if o, ok := jsonx.AsObject(meta); ok {
		headless = o.Val("headless") == true
	} else if meta != nil {
		return false, false, errNode
	}
	return artifacts, headless, nil
}

func (s *Service) db() *sql.DB {
	if s.DB == nil {
		return nil
	}
	return s.DB()
}

func (s *Service) stored(ctx context.Context) (*jsonx.Object, error) {
	if s.Settings == nil {
		return nil, errNode
	}
	st, err := s.Settings(ctx)
	if err != nil {
		return nil, errNode
	}
	return st, nil
}

// ptcEnabled is isPtcEnabled(): advanced.programmaticToolCalling !== false.
func (s *Service) ptcEnabled(ctx context.Context) (bool, error) {
	st, err := s.stored(ctx)
	if err != nil {
		return false, err
	}
	if st == nil {
		return true, nil
	}
	adv, _ := jsonx.AsObject(st.Val("advanced"))
	if adv == nil {
		return true, nil
	}
	return adv.Val("programmaticToolCalling") != false, nil
}

// Always-on tools (electron/tools/activeToolSet.ts).
// They live in turntools (with gateChosenTools), which turnprep reads too.
var (
	AlwaysActive         = turntools.AlwaysActive
	HeadlessAlwaysActive = turntools.HeadlessAlwaysActive
	PTCActive            = turntools.PTCActive
	companions           = turntools.Companions
)

// BuildInitialActiveTools is buildInitialActiveTools.
func BuildInitialActiveTools(effective []string, available map[string]bool, ptc, headless bool) []string {
	set := newOrderedSet()
	for _, k := range effective {
		set.add(k)
	}
	always := AlwaysActive
	if headless {
		always = HeadlessAlwaysActive
	}
	for _, k := range always {
		set.add(k)
	}
	if ptc && available["run_script"] {
		for _, k := range PTCActive {
			if available[k] {
				set.add(k)
			}
		}
	}
	for _, c := range companions {
		if !set.has[c.Parent] {
			continue
		}
		for _, k := range c.With {
			if available[k] {
				set.add(k)
			}
		}
	}
	return set.list
}

// Catalog is resolveAllAvailableTools(threadId)'s names: built-ins, the MCP
// tools (and the resource tools), the plugin tools, run_script; then the
// project boundary and the sub-agents switch.
func (s *Service) Catalog(ctx context.Context, req CatalogRequest) (*CatalogResult, error) {
	snap, err := s.mcpView(req.MCPSeq)
	if err != nil {
		return nil, err
	}
	st, err := s.stored(ctx)
	if err != nil {
		return nil, err
	}
	hashline := false
	if st != nil {
		if tools, ok := jsonx.AsObject(st.Val("tools")); ok {
			hashline = tools.Val("hashlineEdit") == true
		}
	}
	res := &CatalogResult{}
	seen := map[string]bool{}
	add := func(e CatalogEntry) {
		// Object.fromEntries: a repeated key keeps its first place.
		if seen[e.Name] {
			for i := range res.All {
				if res.All[i].Name == e.Name {
					res.All[i] = e
				}
			}
			return
		}
		seen[e.Name] = true
		res.All = append(res.All, e)
	}
	for _, name := range turntools.BuiltinNames() {
		e := CatalogEntry{Name: name, From: "builtin", Builtin: name}
		if name == "Edit" && hashline {
			e.Builtin = turntools.HashlineEditKey
		}
		add(e)
	}
	// {...getMCPToolSet(), ...getMCPResourceToolSet()}
	mcp := newOrderedSet()
	hasResources := false
	for _, sv := range snap.Servers {
		if !sv.Initialized {
			continue
		}
		if len(sv.Resources) > 0 {
			hasResources = true
		}
		for _, t := range sv.Tools {
			name, ok := t.Val("name").(string)
			if !ok {
				return nil, errNode
			}
			mcp.add(mcpclient.ToolID(sv.Name, name))
		}
	}
	if hasResources {
		mcp.add("mcp_list_resources")
		mcp.add("mcp_read_resource")
	}
	for _, name := range mcp.list {
		add(CatalogEntry{Name: name, From: "mcp"})
	}
	for _, name := range req.PluginTools {
		add(CatalogEntry{Name: name, From: "plugin"})
	}
	ptc, err := s.ptcEnabled(ctx)
	if err != nil {
		return nil, err
	}
	if ptc && !seen["run_script"] && len(res.All) > 0 {
		add(CatalogEntry{Name: "run_script", From: "ptc"})
	}
	names := make([]string, len(res.All))
	for i, e := range res.All {
		if arrayIndex(e.Name) {
			// An integer-like key: JS objects list it first.
			return nil, errNode
		}
		names[i] = e.Name
	}
	if names, err = s.filterBoundary(ctx, req.ThreadID, names); err != nil {
		return nil, err
	}
	if s.Agents == nil {
		return nil, errNode
	}
	agents, err := s.Agents(ctx)
	if err != nil || agents == nil {
		return nil, errNode
	}
	sub, ok := agents.Val("subagents").(bool) // settings.SubagentsEnabled
	if !ok {
		return nil, errNode
	}
	res.Tools = names[:0:0]
	for _, n := range names {
		if !sub && n == "Task" {
			continue
		}
		res.Tools = append(res.Tools, n)
	}
	return res, nil
}

// boundaryCompanions ride along with their parent capability
// (projectCard.ts TOOL_COMPANIONS).
var boundaryCompanions = companions

// filterBoundary is filterToolsByProjectBoundary over the names.
func (s *Service) filterBoundary(ctx context.Context, threadID string, names []string) ([]string, error) {
	if s.Boundary == nil {
		return nil, errNode
	}
	restricted, wsName, tools, mcpServers, err := s.Boundary(ctx, threadID)
	if err != nil {
		return nil, errNode
	}
	if !restricted {
		return names, nil
	}
	var toolAllow, mcpAllow map[string]bool
	if len(tools) > 0 {
		toolAllow = map[string]bool{}
		for _, t := range tools {
			toolAllow[t] = true
		}
		for _, c := range boundaryCompanions {
			if toolAllow[c.Parent] {
				for _, k := range c.With {
					toolAllow[k] = true
				}
			}
		}
		toolAllow["AttemptCompletion"] = true
	}
	if len(mcpServers) > 0 {
		mcpAllow = map[string]bool{}
		for _, m := range mcpServers {
			mcpAllow[m] = true
		}
	}
	out := make([]string, 0, len(names))
	dropped := 0
	for _, key := range names {
		// key.split('__')[0], falsy when the key starts with "__".
		if server, _, _ := strings.Cut(key, "__"); server != "" && server != key {
			if mcpAllow != nil && !mcpAllow[server] {
				dropped++
				continue
			}
		} else if toolAllow != nil && !toolAllow[key] {
			dropped++
			continue
		}
		out = append(out, key)
	}
	if dropped > 0 {
		log.Printf("[ProjectBoundary] %q: dropped %d tools outside the project's allow-list", wsName, dropped)
	}
	return out, nil
}

// arrayIndex is a key JS orders before every other (a canonical array index).
func arrayIndex(k string) bool {
	if k == "" || len(k) > 10 || (len(k) > 1 && k[0] == '0') {
		return false
	}
	n := 0
	for i := 0; i < len(k); i++ {
		if k[i] < '0' || k[i] > '9' {
			return false
		}
		n = n*10 + int(k[i]-'0')
	}
	return n < 1<<32-1
}
