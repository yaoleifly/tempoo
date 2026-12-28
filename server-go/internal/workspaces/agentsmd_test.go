package workspaces

import (
	"context"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"testing"
)

// agentsMdPiece is "text", ["text", times] or {"hex": "…"}.
type agentsMdPiece string

func (p *agentsMdPiece) UnmarshalJSON(raw []byte) error {
	var h struct{ Hex string }
	switch raw[0] {
	case '"':
		return json.Unmarshal(raw, (*string)(p))
	case '{':
		if err := json.Unmarshal(raw, &h); err != nil {
			return err
		}
		b, err := hex.DecodeString(h.Hex)
		*p = agentsMdPiece(b)
		return err
	}
	var text string
	var times int
	if err := json.Unmarshal(raw, &[]any{&text, &times}); err != nil {
		return err
	}
	*p = agentsMdPiece(strings.Repeat(text, times))
	return nil
}

var agentsMdRoot = regexp.MustCompile(`\$ROOT(/[\w./-]+)`)

// The cases are shared with Node (electron/agentsMd.test.ts): both render
// exactly these texts.
func TestAgentsMd(t *testing.T) {
	raw, err := os.ReadFile("testdata/agentsmd.json")
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Intro string
		Cases []struct {
			Name, Root string
			Unix       bool
			Files      map[string]agentsMdPiece
			Links      map[string]string
			Shared     []string
			Want       []agentsMdPiece
		}
	}
	if err := json.Unmarshal(raw, &fixture); err != nil {
		t.Fatal(err)
	}
	must := func(t *testing.T, err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range fixture.Cases {
		t.Run(c.Name, func(t *testing.T) {
			if c.Unix && runtime.GOOS == "windows" {
				t.Skip("links and shared folders are Unix's")
			}
			root := t.TempDir()
			must(t, os.MkdirAll(filepath.Join(root, c.Root), 0o755))
			for name, body := range c.Files {
				p := filepath.Join(root, name)
				must(t, os.MkdirAll(filepath.Dir(p), 0o755))
				must(t, os.WriteFile(p, []byte(body), 0o644))
			}
			for name, to := range c.Links {
				must(t, os.Symlink(to, filepath.Join(root, name)))
			}
			for _, dir := range c.Shared {
				must(t, os.Chmod(filepath.Join(root, dir), 0o777|os.ModeSticky))
			}
			var b strings.Builder
			for _, p := range c.Want {
				b.WriteString(string(p))
			}
			want := strings.Replace(b.String(), "$INTRO", fixture.Intro, 1)
			want = agentsMdRoot.ReplaceAllStringFunc(want, func(s string) string {
				return filepath.Join(root, strings.TrimPrefix(s, "$ROOT"))
			})
			got := renderAgentsMd(root + string(filepath.Separator) + filepath.FromSlash(c.Root))
			if got != want {
				t.Fatalf("%d bytes, want %d\n%.1500s\n---- want\n%.1500s", len(got), len(want), got, want)
			}
		})
	}
	for _, root := range []string{"", ".", "testdata"} {
		if got := renderAgentsMd(root); got != "" {
			t.Errorf("%q: %q", root, got)
		}
	}
}

// Where the instructions go: into Alma's own turns of a project on this
// computer, after its card.
func TestTurnProjectAgentsMd(t *testing.T) {
	db := turnProjectDB(t)
	ctx := context.Background()
	dir := t.TempDir()
	app := filepath.Join(dir, "app")
	if err := os.Mkdir(app, 0o755); err != nil {
		t.Fatal(err)
	}
	for p, text := range map[string]string{dir: "Outer rule.", app: "App rule."} {
		if err := os.WriteFile(filepath.Join(p, "AGENTS.md"), []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	addWS(t, db, "bare", "Bare", app, 0, nil, nil)
	addWS(t, db, "card", "Card", app, 0, `{"focus":"f"}`, nil)
	addWS(t, db, "temp", "Temp", app, 1, nil, nil)
	addWS(t, db, "ssh", "Ssh", app, 0, nil, nil)
	for _, q := range []string{
		`UPDATE workspaces SET remote_host_id = 'h1' WHERE id = 'ssh'`,
		`INSERT INTO chat_threads (id, workspace_id, metadata) VALUES ('bare','bare',NULL), ('card','card',NULL), ('temp','temp',NULL), ('ssh','ssh',NULL), ('iso','bare','{"isolated":true}')`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	block := renderAgentsMd(app)
	if i, j := strings.Index(block, "Outer rule."), strings.Index(block, "App rule."); i < 0 || j < i {
		t.Fatalf("block:\n%s", block)
	}
	if got, err := RenderProjectContext(ctx, db, "bare", false); err != nil || got != block {
		t.Errorf("bare: %v\n%s", err, got)
	}
	got, err := RenderProjectContext(ctx, db, "card", false)
	if err != nil || !strings.HasPrefix(got, "<project_card ") || !strings.HasSuffix(got, "\n</project_card>\n"+block) {
		t.Errorf("card: %v\n%s", err, got)
	}
	for _, id := range []string{"temp", "ssh", "iso"} {
		if got, err := RenderProjectContext(ctx, db, id, false); err != nil || got != "" {
			t.Errorf("%s: %v %q", id, err, got)
		}
	}
	// An ACP agent reads its own.
	if got, err := RenderProjectContext(ctx, db, "bare", true); err != nil || got != "" {
		t.Errorf("acp: %v %q", err, got)
	}
	s := &Service{DB: func() *sql.DB { return db }}
	for body, want := range map[string]bool{`{"threadId":"bare"}`: true, `{"threadId":"bare","acp":false}`: true, `{"threadId":"bare","acp":true}`: false} {
		w := httptest.NewRecorder()
		s.ServeTurnProject(w, httptest.NewRequest(http.MethodPost, TurnProjectPath, strings.NewReader(body)))
		if has := strings.Contains(w.Body.String(), "App rule."); has != want {
			t.Errorf("%s: %s", body, w.Body.String())
		}
	}
}
