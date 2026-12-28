package turnkeys

// Request build R7b2 (PLAN.md "R7b"): a Go turn's tool catalog and tool keys
// are asked of Go in one frame on the bridge socket instead of two Node→Go
// HTTP calls to TurnPath (op "catalog", then op "keys"). Node's
// prepareTurnRequest sends, once the turn's skills are known,
//
//	{"type":"__alma_go","op":"turn_tools","reqId":"…","threadId":"…",
//	 "catalog":<op "catalog" body>,"keys"?:<op "keys" body without catalog>,
//	 "dropSkill"?:true}
//
// Go works the catalog out, takes its final names (less Skill when
// dropSkill: gateSkillTool, skills turned off) as the keys' catalog, and
// answers {"catalog":{"result":…}|{"fallback":…},"keys"?:{"result":…}|{"fallback":…}}
// (threads.Service wraps it in turn_tools_done). Node still builds the tool
// objects, looking each name up in its own built-in, MCP and plugin sets
// (resolveTurnCatalog), and runs its own reading on a fallback.

import (
	"context"
	"encoding/json"
	"log"
	"os"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// FrameEnv tells the Node child Go answers turn_tools (R7b2).
const FrameEnv = "ALMA_GO_TURN_TOOLS"

// FrameEnabled: R7b2's kill switch is ALMA_NODE_GEN_TOOLS=1 (and
// ALMA_NODE_GEN_OWNER / ALMA_NODE_GEN_REGISTRY, which keep the whole
// generation Node's).
func FrameEnabled() bool {
	return os.Getenv("ALMA_NODE_GEN_TOOLS") != "1" && os.Getenv("ALMA_NODE_GEN_OWNER") != "1" &&
		os.Getenv("ALMA_NODE_GEN_REGISTRY") != "1"
}

// FrameChildEnv sets FrameEnv=1 when Go streams turns and R7b2 is on.
func FrameChildEnv(env []string, goTurns bool) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, FrameEnv+"=") {
			out = append(out, kv)
		}
	}
	if goTurns && FrameEnabled() {
		out = append(out, FrameEnv+"=1")
	}
	return out
}

func frameAnswer(k string, v any) *jsonx.Object {
	o := jsonx.NewObject()
	o.Set(k, v)
	return o
}

func frameFallback(err error) *jsonx.Object { return frameAnswer("fallback", err.Error()) }

// Frame answers one turn_tools frame's sections.
func (s *Service) Frame(ctx context.Context, threadID string, in *jsonx.Object) *jsonx.Object {
	out := jsonx.NewObject()
	var names []string
	catalogOK, keysOK := false, false
	if cat := in.Val("catalog"); cat != nil {
		var req CatalogRequest
		err := json.Unmarshal(jsonx.Marshal(cat), &req)
		var res *CatalogResult
		if err == nil {
			res, err = s.Catalog(ctx, req)
		}
		if err != nil {
			out.Set("catalog", frameFallback(err))
		} else {
			all := make([]any, 0, len(res.All))
			for _, e := range res.All {
				o := jsonx.NewObject()
				o.Set("name", e.Name)
				o.Set("from", e.From)
				if e.Builtin != "" {
					o.Set("builtin", e.Builtin)
				}
				all = append(all, o)
			}
			r := jsonx.NewObject()
			r.Set("all", all)
			r.Set("tools", append([]string{}, res.Tools...))
			out.Set("catalog", frameAnswer("result", r))
			drop := in.Val("dropSkill") == true
			names = make([]string, 0, len(res.Tools))
			for _, n := range res.Tools {
				if drop && n == "Skill" {
					continue
				}
				names = append(names, n)
			}
			catalogOK = true
		}
	}
	if k := in.Val("keys"); k != nil {
		if !catalogOK {
			out.Set("keys", frameAnswer("fallback", "no catalog"))
		} else {
			var req KeysRequest
			err := json.Unmarshal(jsonx.Marshal(k), &req)
			var res *KeysResult
			if err == nil {
				req.Catalog = names
				res, err = s.Keys(ctx, req)
			}
			if err != nil {
				out.Set("keys", frameFallback(err))
			} else {
				r := jsonx.NewObject()
				r.Set("effectiveToolKeys", append([]string{}, res.EffectiveToolKeys...))
				if res.InitialActiveTools != nil {
					r.Set("initialActiveTools", append([]string{}, res.InitialActiveTools...))
				} else {
					r.Set("initialActiveTools", nil)
				}
				if len(res.LaterTools) > 0 {
					r.Set("laterTools", res.LaterTools)
				}
				out.Set("keys", frameAnswer("result", r))
				keysOK = true
			}
		}
	}
	log.Printf("[turn-tools] %s tools in Go (catalog %v, keys %v)", threadID, catalogOK, keysOK)
	return out
}
