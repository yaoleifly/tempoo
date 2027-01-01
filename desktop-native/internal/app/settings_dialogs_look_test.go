package app

import (
	"testing"

	"github.com/yetone/alma/desktop-native/internal/api"
)

// The MCP dialogs ask for what every server needs; what few need waits
// under Advanced.
func TestSettingsMCPDialogs(t *testing.T) {
	server := api.MCServer{ID: "1", Name: "fetch", Status: "connected", Config: api.MCConfig{Command: "uvx", Args: []string{"mcp-server-fetch"}}}
	featured := api.MCRegistryServer{ID: "gh", Name: "GitHub", Author: "GitHub", Verified: true, URL: "https://github.com/github/github-mcp-server",
		Description: "Work with repositories, issues and pull requests.",
		Installations: []api.MCMethod{
			{Name: "Docker", Description: "Runs in a container.", Prerequisites: []string{"docker"}, Config: &api.MCConfig{Command: "docker"},
				Parameters: []api.MCParam{
					{Key: "token", Name: "Access token", Description: "A personal access token", Placeholder: "ghp_…", Required: true},
					{Key: "host", Name: "Host", Default: "github.com"},
				}},
			{Name: "npx", Config: &api.MCConfig{Command: "npx"}},
		}}
	for _, x := range []struct {
		name       string
		open       func(st *mcState)
		want, hide []string
	}{
		{"add", func(st *mcState) { st.form = mcForm{}; st.add.open = true }, []string{"Command", "Advanced"}, []string{"URL", "Description"}},
		{"add-remote", func(st *mcState) { st.form = mcForm{remote: true, oauth: true}; st.add.open = true }, []string{"URL", "Not authorized yet"}, []string{"Command", "Streamable HTTP"}},
		{"add-remote-more", func(st *mcState) {
			st.form = mcForm{remote: true, more: true, err: "Couldn't reach the server"}
			st.add.open = true
		}, []string{"Streamable HTTP", "Description"}, nil},
		{"edit", func(st *mcState) {
			st.form = mcForm{name: "fetch", command: "uvx", args: "mcp-server-fetch"}
			st.edit.open = true
		}, []string{"Edit server", "Save"}, []string{"Remote"}},
		{"install", func(st *mcState) { st.instS, st.instParams = featured, map[string]string{}; st.inst.open = true }, []string{"Access token", "Advanced"}, []string{"Host"}},
		{"delete", func(st *mcState) { st.delS = server; st.del.open = true }, []string{"Delete server?"}, nil},
		{"resources", func(st *mcState) {
			st.resources = []api.MCResource{{ID: "a", ServerName: "fetch", Name: "readme.md", URI: "file:///readme.md"}}
			st.res.open = true
		}, []string{"readme.md"}, nil},
	} {
		t.Run(x.name, func(t *testing.T) {
			sh := newSettingsHarness(t, "mcp", 740)
			st := pageState[mcState](&sh.a.sw, "mcp")
			sh.frames(10)
			st.asked, st.loaded, st.resLoaded = true, true, true
			st.servers = []api.MCServer{server}
			x.open(st)
			sh.frames(40)
			voiceShot(t, sh, "mcp-dlg-"+x.name)
			for _, s := range x.want {
				if _, ok := sh.tt.Find(s); !ok {
					t.Errorf("no %q in the dialog", s)
				}
			}
			for _, s := range x.hide {
				if _, ok := sh.tt.Find(s); ok {
					t.Errorf("%q shows, want it folded away or gone", s)
				}
			}
		})
	}
}
