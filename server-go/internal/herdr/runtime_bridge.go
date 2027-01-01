package herdr

// The Service's Node hooks on the Go runtime: what Node's herdr service
// answered over the bridge (herdrPhoneRpcForGo, herdrPaneCwdForGo,
// herdrTranscriptForGo, herdrMutesForGo, herdrPinsForGo), answered by the
// Runtime once Go owns herdr.

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/lazyre"
	"github.com/yetone/alma/server-go/internal/nodebridge"
)

// phoneRPCTimeout: agent.wait and prompt --wait can block for minutes; the
// phone's own timeout decides.
const phoneRPCTimeout = 10 * time.Minute

var readOnlyRPC = lazyre.New(`\.(read|get|list)$`)

// typedFolder is files.ts withTypedFolder: the folder another device typed
// for a new workspace or tab, as this computer names it (`~/app` under
// home; on Windows `D:` as `D:\`, and a WSL folder as Windows names it).
// Anything else is params as they are.
func typedFolder(method string, params any, home string, ps pathStyle, wsl func(string) string) any {
	if method != "workspace.create" && method != "tab.create" {
		return params
	}
	p, _ := params.(*jsonx.Object)
	if p == nil {
		return params
	}
	cwd, ok := p.Val("cwd").(string)
	if !ok || jsonx.TrimJS(cwd) == "" {
		return params
	}
	if ps.win && wsl != nil {
		if in := wsl(jsonx.TrimJS(cwd)); in != "" {
			out := p.Clone()
			out.Set("cwd", in)
			return out
		}
	}
	dir, ok := folderFromInput(cwd, home, ps)
	if !ok {
		return params
	}
	out := p.Clone()
	out.Set("cwd", dir)
	return out
}

// folderElsewhere is whether a call's folder is on another of Herdr Core's
// machines: "~" there is its home, not this computer's.
func (r *Runtime) folderElsewhere(method string, params any) bool {
	p, _ := params.(*jsonx.Object)
	switch method {
	case "workspace.create":
		m, _ := strAt(p, MachineParam)
		return m != ""
	case "tab.create":
		ws, _ := strAt(p, "workspace_id")
		if ws == "" || r.Router == nil {
			return false
		}
		_, machine, _ := r.Router.WorkspaceFolder(ws, nil)
		return machine != ""
	}
	return false
}

// PhoneCall is herdrPhoneCall: one call a client made through POST
// /api/herdr/rpc (the method already allowed), its answer, and what runs
// once it is sent (after; nil for none).
func (r *Runtime) PhoneCall(method string, params any) (status int, body *jsonx.Object, after func()) {
	if params == nil {
		params = jsonx.NewObject()
	}
	if !r.folderElsewhere(method, params) {
		params = typedFolder(method, params, r.o.Home, hostPaths(), hostDir)
	}
	result, err := r.Calls.Call(method, params, phoneRPCTimeout)
	if err != nil {
		var e *RPCError
		if !errors.As(err, &e) {
			e = &RPCError{Code: "herdr_unavailable", Message: "Error: " + err.Error()}
		}
		status = http.StatusOK
		if e.Code == "herdr_unavailable" {
			status = http.StatusBadGateway
		}
		return status, obj("error", obj("code", e.Code, "message", e.Message)), nil
	}
	return http.StatusOK, obj("result", result), func() {
		if !readOnlyRPC.MatchString(method) {
			r.Hub.Kick()
		}
		// Typed into a pane someone is watching: show the echo now, not at the next tick.
		if ScreenInput(method) {
			pane := ccGet(params, "pane_id")
			r.Use.Used(pane)
			r.Use.Typed(pane)
			r.NudgeScreens(pane)
		}
	}
}

// PhoneRPC is the Service's RPC on the runtime (herdrPhoneRpcForGo).
func (r *Runtime) PhoneRPC() RPC {
	return func(_ context.Context, method string, params any, hasParams bool) (*nodebridge.Answer, bool, error) {
		if !hasParams {
			params = nil
		}
		status, body, after := r.PhoneCall(method, params)
		if after != nil {
			defer after()
		}
		return &nodebridge.Answer{Status: status, Body: body.String()}, true, nil
	}
}

// PaneCwd is herdrPaneCwdForGo: the pane's folder ("" for none).
func (r *Runtime) PaneCwd() PaneCwd {
	return func(_ context.Context, pane string) (string, bool, error) {
		cwd, _ := ccGet(r.PaneSession(pane), "cwd").(string)
		return cwd, true, nil
	}
}

// TranscriptFor is herdrTranscriptForGo (after prepareTranscript, as the
// chat routes do): the pane's session file, or the lookup's error code.
// What a Codex pane's lookup tried is added by the chat route itself.
func (r *Runtime) TranscriptFor() TranscriptFor {
	return func(_ context.Context, pane string) (string, string, string, string, bool, error) {
		r.Transcripts.Prepare(pane)
		f := r.Transcripts.For(pane)
		if f.Code != "" {
			return "", "", "", f.Code, true, nil
		}
		return f.Path, f.Format, f.SessionID, "", true, nil
	}
}

// PinnedTabs is pins.list().
func (s *Service) PinnedTabs() []any {
	s.pins.mu.Lock()
	defer s.pins.mu.Unlock()
	if !s.loadPins() {
		return []any{}
	}
	return stringsAny(s.pins.tabs)
}

// PinnedWorkspaces is pins.listWorkspaces().
func (s *Service) PinnedWorkspaces() []any {
	s.pins.mu.Lock()
	defer s.pins.mu.Unlock()
	if !s.loadPins() {
		return []any{}
	}
	return stringsAny(s.pins.workspaces)
}

// RuntimeMutes is MutesChanged once the runtime decides each alert from
// the Go list (Service.Muted): nothing to hand over.
func RuntimeMutes(context.Context, []string, []string) error { return nil }

// RuntimePins is PinsChanged on the runtime: the clients on /ws/herdr hear
// the new lists (herdrPinsForGo's hub.notify).
func (r *Runtime) RuntimePins() PinsChanged {
	return func(_ context.Context, tabs, workspaces []string) error {
		r.Hub.Notify(obj("type", "pins", "tabs", stringsAny(tabs), "workspaces", stringsAny(workspaces)))
		return nil
	}
}

// RuntimeGroups is GroupsChanged on the runtime: the clients on /ws/herdr hear
// the updated tab→group map.
func (r *Runtime) RuntimeGroups() GroupsChanged {
	return func(_ context.Context, groups map[string]ThreadGroup) error {
		r.Hub.Notify(obj("type", "groups", "groups", groupsToJSON(groups)))
		return nil
	}
}

// RuntimeLater is LaterChanged on the runtime: the clients on /ws/herdr hear
// the updated tab→untilMs map.
func (r *Runtime) RuntimeLater() LaterChanged {
	return func(_ context.Context, tabs map[string]int64) error {
		r.Hub.Notify(obj("type", "later", "tabs", laterToJSON(tabs)))
		return nil
	}
}

// RuntimeDone is DoneChanged on the runtime: the clients on /ws/herdr hear
// the updated tab→markedMs map.
func (r *Runtime) RuntimeDone() DoneChanged {
	return func(_ context.Context, tabs map[string]int64) error {
		r.Hub.Notify(obj("type", "done", "tabs", laterToJSON(tabs)))
		return nil
	}
}

// RuntimeSmartCategories broadcasts smart category state updates on /ws/herdr.
func (r *Runtime) RuntimeSmartCategories() func(ctx context.Context, state *jsonx.Object) error {
	return func(_ context.Context, state *jsonx.Object) error {
		r.Hub.Notify(obj("type", "smart_categories", "state", state))
		return nil
	}
}

// SmartCategoriesObj returns the current smart categories snapshot for /ws/herdr connect.
func (s *Service) SmartCategoriesObj() *jsonx.Object {
	if s.SmartCategories == nil {
		return nil
	}
	return s.SmartCategories.SnapshotObject()
}
