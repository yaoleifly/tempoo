package server

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/yetone/alma/server-go/internal/archiver"
	"github.com/yetone/alma/server-go/internal/jsonx"
	"github.com/yetone/alma/server-go/internal/router"
)

// archiveChildEnv tells Node (ALMA_GO_ARCHIVE_URL) that the Go server runs
// the thread archiver: Node starts none and reports turn ends to it (B54).
func archiveChildEnv(env []string, r *router.Registry, port int) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, "ALMA_GO_ARCHIVE_URL=") {
			out = append(out, kv)
		}
	}
	if r.Enabled(archiver.Group) {
		out = append(out, "ALMA_GO_ARCHIVE_URL=http://127.0.0.1:"+strconv.Itoa(port))
	}
	return out
}

// ownArchiveDir is the default workspace, this Alma's own folder.
func (s *Server) ownArchiveDir() string {
	if s.cfg.DataDir == "" {
		return ""
	}
	return filepath.Join(s.cfg.DataDir, "workspaces", "default")
}

// archiveDir is initializeThreadArchiver's folder: settings workspace.path,
// else the default workspace (userData/workspaces/default).
func (s *Server) archiveDir(ctx context.Context) (string, error) {
	st, err := s.Settings.Stored(ctx)
	if err != nil {
		return "", err
	}
	if st != nil {
		if ws, ok := jsonx.AsObject(st.Val("workspace")); ok {
			if p := ws.Val("path"); jsonx.Truthy(p) {
				ps, ok := p.(string)
				if !ok {
					return "", errors.New(`TypeError [ERR_INVALID_ARG_TYPE]: The "path" argument must be of type string`)
				}
				return ps, nil
			}
		}
	}
	return filepath.Join(s.cfg.DataDir, "workspaces", "default"), nil
}

// groupChildEnv sets name=1 in Node's environment when group is enabled:
// the Go server runs that service and Node's own stays idle.
func groupChildEnv(env []string, r *router.Registry, group, name string) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	if r.Enabled(group) {
		out = append(out, name+"=1")
	}
	return out
}

// urlChildEnv sets name to this server's loopback URL while group is Go's
// (and drops a stale one).
func urlChildEnv(env []string, r *router.Registry, group, name string, port int) []string {
	out := env[:0:0]
	for _, kv := range env {
		if !strings.HasPrefix(kv, name+"=") {
			out = append(out, kv)
		}
	}
	if r.Enabled(group) {
		out = append(out, name+"=http://127.0.0.1:"+strconv.Itoa(port))
	}
	return out
}
