package memories

// Memories by project (Discord: SongRenShuo): two repos of one product
// share their words, so a turn in one recalled the other's memories and
// answered about the wrong repo. A memory's project is its thread's
// workspace (a worktree counts as its parent; the default, temporary and
// per-chat session workspaces are no project). A turn in a project ranks
// that project's memories first, pushes another project's down, and
// labels both in the context; memories without a project rank as before.

import (
	"database/sql"
	"errors"
	"strings"

	"github.com/yetone/alma/server-go/internal/jsonx"
)

// Rank adjustments on a memory's cosine score; the score itself, shown by
// `alma memory search`, stays the similarity.
const (
	sameProjectBoost    = 0.05
	otherProjectPenalty = 0.15
)

type memProject struct{ id, name string }

type rowQuerier interface {
	QueryRow(query string, args ...any) *sql.Row
}

// workspaceProject is the project workspace ws stands for.
func workspaceProject(q rowQuerier, ws string) (memProject, error) {
	if ws == "" || ws == "default" {
		return memProject{}, nil
	}
	var id, name string
	var temp, session, worktree sql.NullInt64
	var parent sql.NullString
	err := q.QueryRow(`SELECT id, name, is_temporary, is_session, is_worktree, parent_workspace_id FROM workspaces WHERE id = ?`, ws).
		Scan(&id, &name, &temp, &session, &worktree, &parent)
	if errors.Is(err, sql.ErrNoRows) {
		return memProject{}, nil
	}
	if err != nil {
		return memProject{}, err
	}
	if temp.Int64 != 0 || session.Int64 != 0 {
		return memProject{}, nil
	}
	if worktree.Int64 != 0 && parent.Valid && parent.String != "" && parent.String != ws {
		if p, err := workspaceProject(q, parent.String); err == nil && p.id != "" {
			return p, nil
		}
	}
	return memProject{id: id, name: strings.TrimSpace(name)}, nil
}

// threadProject is the project thread belongs to; none for "".
func threadProject(q rowQuerier, thread string) (memProject, error) {
	if thread == "" {
		return memProject{}, nil
	}
	var ws sql.NullString
	err := q.QueryRow(`SELECT workspace_id FROM chat_threads WHERE id = ?`, thread).Scan(&ws)
	if errors.Is(err, sql.ErrNoRows) {
		return memProject{}, nil
	}
	if err != nil {
		return memProject{}, err
	}
	return workspaceProject(q, ws.String)
}

// threadProjectFolder is the folder of the project thread belongs to, for
// a memory server that keeps memories by folder; "" for a chat with no
// project, and for one whose folder is on another computer.
func threadProjectFolder(q rowQuerier, thread string) string {
	p, err := threadProject(q, thread)
	if err != nil || p.id == "" {
		return ""
	}
	var path, remote sql.NullString
	if q.QueryRow(`SELECT path, remote_host_id FROM workspaces WHERE id = ?`, p.id).Scan(&path, &remote) != nil || remote.String != "" {
		return ""
	}
	return path.String
}

// projectRanker finds each memory's project, one lookup per thread.
type projectRanker struct {
	q       rowQuerier
	byThrd  map[string]memProject
	current memProject
}

func (r *projectRanker) of(m *jsonx.Object) memProject {
	t, _ := m.Val("threadId").(string)
	if t == "" {
		return memProject{}
	}
	if p, ok := r.byThrd[t]; ok {
		return p
	}
	p, err := threadProject(r.q, t)
	if err != nil {
		p = memProject{}
	}
	r.byThrd[t] = p
	return p
}

// adjust is the rank change for a memory of project p.
func (r *projectRanker) adjust(p memProject) float64 {
	switch {
	case r.current.id == "" || p.id == "":
		return 0
	case p.id == r.current.id:
		return sameProjectBoost
	default:
		return -otherProjectPenalty
	}
}

// projectLabel is the note a memory's context line carries: which project
// it is from, when the turn is in one and the memory has one.
func projectLabel(m *jsonx.Object) string {
	name, _ := m.Val("projectName").(string)
	if name == "" {
		return ""
	}
	if same, _ := m.Val("projectSame").(bool); same {
		return " (this project)"
	}
	return " (from another project: " + name + ")"
}

// projectRule tells the model what the labels mean, naming the turn's
// project; "" when no memory is labelled.
func projectRule(results []any) string {
	current, other := "", false
	for _, r := range results {
		m := r.(*jsonx.Object)
		if _, ok := m.Val("projectName").(string); !ok {
			continue
		}
		if c, ok := m.Val("currentProject").(string); ok && current == "" {
			current = c
		}
		if same, _ := m.Val("projectSame").(bool); !same {
			other = true
		}
	}
	if current == "" {
		return ""
	}
	s := "This conversation is in the project \"" + current + "\"."
	if other {
		s += " A memory marked \"from another project\" is about that other project (possibly a sibling repo of the same product): never apply it to this project or answer this project's questions from it; check this workspace's own files instead."
	}
	return s
}
