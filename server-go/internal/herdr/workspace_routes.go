package herdr

// A workspace's more folders and its worktree setting (index.ts
// /api/herdr/workspace-dirs and /api/herdr/worktree-settings) on the Go
// runtime. The snapshot's workspaces carry both (extra_dirs,
// worktree_setting), so each change redecorates it.

import (
	"net/http"

	"github.com/yetone/alma/server-go/internal/httpx"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

func (s *Service) registerWorkspaceRoutes(r *router.Registry) {
	r.Handle(http.MethodGet, "/api/herdr/workspace-dirs", Group, false, s.workspaceDirsList)
	r.Handle(http.MethodPut, "/api/herdr/workspace-dirs", Group, true, s.workspaceDirsPut)
	r.Handle(http.MethodGet, "/api/herdr/worktree-settings", Group, false, s.worktreeSettingsGet)
	r.Handle(http.MethodPut, "/api/herdr/worktree-settings", Group, true, s.worktreeSettingsPut)
	r.Handle(http.MethodGet, "/api/herdr/worktrees", Group, false, s.worktreesGet) // worktree_list.go
	r.Handle(http.MethodPost, "/api/herdr/worktrees/remove", Group, true, s.worktreeRemove)
	r.Handle(http.MethodGet, "/api/herdr/workspace-icons", Group, false, s.workspaceIcons)
	r.Handle(http.MethodPut, "/api/herdr/workspace-icons", Group, true, s.customIconPut)
	r.Handle(http.MethodGet, "/api/herdr/search", Group, false, s.searchChats)
	r.Handle(http.MethodGet, "/api/herdr/recap", Group, false, s.recap(false))
	r.Handle(http.MethodPost, "/api/herdr/recap", Group, true, s.recap(true))
	r.Handle(http.MethodPost, "/api/herdr/replies", Group, true, s.replies) // replies.go
	r.Handle(http.MethodGet, "/api/herdr/models", Group, false, s.agentModelsRoute)
	r.Handle(http.MethodGet, "/api/herdr/agents", Group, false, s.installedAgentsRoute)
	r.Handle(http.MethodGet, "/api/herdr/rewind/points", Group, false, s.rewindPointsRoute)
	r.Handle(http.MethodGet, "/api/herdr/rewind/preview", Group, false, s.rewindPreviewRoute)
	r.Handle(http.MethodPost, "/api/herdr/rewind", Group, true, s.rewindRoute)
	r.Handle(http.MethodPost, "/api/herdr/queue/take", Group, true, s.queueTakeRoute) // queue_take.go
	r.Handle(http.MethodPost, "/api/herdr/branch", Group, true, s.branchRoute)
	r.Handle(http.MethodGet, "/api/herdr/chat/turns", Group, false, s.chatTurnsRoute)
	s.registerMachineRoutes(r) // machines.go
}

func (s *Service) workspaceDirsList(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	httpx.JSON(w, r, http.StatusOK, obj("workspaces", s.Runtime.Router.Dirs.All()))
	return nil
}

// workspaceDirsPut is PUT /api/herdr/workspace-dirs {workspace, dirs}: the
// workspace's folders now (none forgets them).
func (s *Service) workspaceDirsPut(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	rt := s.Runtime
	workspace, _ := b.Val("workspace").(string)
	if workspace == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "workspace is required")
		return nil
	}
	folder := ""
	if snap, ok := parseSnap(rt.snapshot()); ok {
		for _, ws := range listWorkspaces(snap) {
			if ws.id == workspace {
				folder = ws.folder
				break
			}
		}
	}
	list, err := NormalizeWorkspaceDirs(b.Val("dirs"), folder, rt.Router.home())
	if err != nil {
		rpcError(w, r, http.StatusBadRequest, "bad_request", err.Error())
		return nil
	}
	list = rt.Router.Dirs.Set(workspace, list)
	rt.Hub.Redecorate()
	httpx.JSON(w, r, http.StatusOK, obj("workspace", workspace, "dirs", stringsAny(list)))
	return nil
}

// worktreeSetting is {workspace, ...setting}.
func worktreeSetting(workspace string, st WorktreeSetting) *jsonx.Object {
	out := obj("workspace", workspace)
	o := st.Object()
	for _, k := range o.Keys() {
		out.Set(k, o.Val(k))
	}
	return out
}

// worktreeSettingsGet is GET /api/herdr/worktree-settings?workspace=: whether
// its new chats get a worktree of their own, and their base branch.
func (s *Service) worktreeSettingsGet(w http.ResponseWriter, r *http.Request, _ []byte, _ bool) error {
	q, ok := paneQuery(r)
	if !ok {
		return httpx.ErrDefer
	}
	workspace := q["workspace"]
	if workspace == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "workspace is required")
		return nil
	}
	rt := s.Runtime
	cwd, _, _ := rt.Router.WorkspaceFolder(workspace, nil)
	st, kept := rt.Router.Worktrees.Get(workspace, cwd)
	if !kept {
		st = WorktreeSetting{}
	}
	httpx.JSON(w, r, http.StatusOK, worktreeSetting(workspace, st))
	return nil
}

// worktreeSettingsPut is PUT /api/herdr/worktree-settings {workspace, on?,
// base?}.
func (s *Service) worktreeSettingsPut(w http.ResponseWriter, r *http.Request, body []byte, over bool) error {
	b, ok := b88Body(r, body, over)
	if !ok {
		return httpx.ErrDefer
	}
	workspace, _ := b.Val("workspace").(string)
	if workspace == "" {
		rpcError(w, r, http.StatusBadRequest, "bad_request", "workspace is required")
		return nil
	}
	var patch WorktreePatch
	if on, isBool := b.Val("on").(bool); isBool {
		patch.On = &on
	}
	// base: undefined keeps it; null clears it.
	if v, has := b.Get("base"); has {
		patch.Base, patch.HasBase = v, true
	}
	rt := s.Runtime
	cwd, _, _ := rt.Router.WorkspaceFolder(workspace, nil)
	st, err := rt.Router.Worktrees.Set(workspace, patch, cwd)
	if err != nil {
		rpcError(w, r, http.StatusBadRequest, "bad_request", err.Error())
		return nil
	}
	rt.Hub.Redecorate()
	httpx.JSON(w, r, http.StatusOK, worktreeSetting(workspace, st))
	return nil
}
