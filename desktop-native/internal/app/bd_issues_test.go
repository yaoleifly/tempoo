package app

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestBdIssuesBody(t *testing.T) {
	no := false
	cases := []struct {
		name   string
		f      bdForm
		was    *bdIssues
		want   any
		sendIt bool
	}{
		{"off, was off", bdForm{}, nil, nil, false},
		{"turned on", bdForm{issues: true, closeIssues: true}, nil, map[string]any{"label": "", "close": true}, true},
		{"turned on with a label", bdForm{issues: true, issueLabel: " alma ", closeIssues: true}, nil, map[string]any{"label": "alma", "close": true}, true},
		{"turned off", bdForm{}, &bdIssues{}, false, true},
		{"unchanged", bdForm{issues: true, issueLabel: "alma", closeIssues: true}, &bdIssues{Label: "alma"}, nil, false},
		{"unchanged, not closing", bdForm{issues: true}, &bdIssues{Close: &no}, nil, false},
		{"label changed", bdForm{issues: true, issueLabel: "bug", closeIssues: true}, &bdIssues{Label: "alma"}, map[string]any{"label": "bug", "close": true}, true},
		{"close turned off", bdForm{issues: true, closeIssues: false}, &bdIssues{}, map[string]any{"label": "", "close": false}, true},
	}
	for _, c := range cases {
		v, ok := bdIssuesBody(&c.f, c.was)
		if ok != c.sendIt || (ok && !reflect.DeepEqual(v, c.want)) {
			t.Errorf("%s: issues = %#v (sent %v), want %#v (sent %v)", c.name, v, ok, c.want, c.sendIt)
		}
	}
}

func TestBdIssuesForm(t *testing.T) {
	no := false
	var f bdForm
	bdIssuesForm(&f, nil)
	if f.issues || !f.closeIssues {
		t.Errorf("off: %+v", f)
	}
	bdIssuesForm(&f, &bdIssues{Label: "alma", Close: &no})
	if !f.issues || f.issueLabel != "alma" || f.closeIssues {
		t.Errorf("on: %+v", f)
	}
}

// The server's board and card, as GET /api/boards/:id answers them.
func TestBdIssuesDecode(t *testing.T) {
	var out struct {
		Board bdBoard  `json:"board"`
		Cards []bdCard `json:"cards"`
	}
	raw := `{"board":{"id":"b_1","name":"App","counts":{"todo":1},
		"issues":{"provider":"github","host":"github.com","repo":"acme/app","label":"alma","close":false,"skip":[3]},
		"issueRemote":{"provider":"github","host":"github.com","repo":"acme/app"},
		"issuesError":"gh is not logged in to github.com: run gh auth login --hostname github.com"},
		"cards":[{"id":"c_ozq7eq","boardId":"b_1","title":"Fix login","column":"todo",
		"issue":{"provider":"github","host":"github.com","repo":"acme/app","number":12,"url":"https://github.com/acme/app/issues/12","sig":"de04b9376a804ca7","closed":true}},
		{"id":"c_2","boardId":"b_1","title":"Local"}]}`
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		t.Fatal(err)
	}
	b := out.Board
	if b.Issues == nil || b.Issues.Repo != "acme/app" || b.Issues.Label != "alma" || b.Issues.Close == nil || *b.Issues.Close || !reflect.DeepEqual(b.Issues.Skip, []int{3}) {
		t.Errorf("issues = %+v", b.Issues)
	}
	if b.IssueRemote == nil || b.IssueRemote.Provider != "github" || b.IssuesError == "" {
		t.Errorf("issueRemote = %+v, issuesError = %q", b.IssueRemote, b.IssuesError)
	}
	is := out.Cards[0].Issue
	if is == nil || is.Number != 12 || !is.Closed || is.Host != "github.com" || is.URL == "" {
		t.Errorf("issue = %+v", is)
	}
	if out.Cards[1].Issue != nil {
		t.Errorf("a card without an issue has %+v", out.Cards[1].Issue)
	}
}

func TestBdCanCreateIssue(t *testing.T) {
	a := &App{}
	st := &bdState{boards: []bdBoard{
		{ID: "b_1", IssueRemote: &bdIssueRepo{Provider: "gitea", Host: "git.example.com", Repo: "team/tool"}},
		{ID: "b_2"},
	}}
	if !a.bdCanCreateIssue(st, &bdCard{ID: "c_1", BoardID: "b_1"}) {
		t.Error("a card on a board with a remote can open an issue")
	}
	if a.bdCanCreateIssue(st, &bdCard{ID: "c_1", BoardID: "b_1", Issue: &bdIssue{Number: 1}}) {
		t.Error("a card with an issue opens no second one")
	}
	if a.bdCanCreateIssue(st, &bdCard{ID: "c_2", BoardID: "b_2"}) {
		t.Error("a board with no remote has nowhere to open it")
	}
}

func TestBdCreateSendsTypedText(t *testing.T) {
	const typed = "Use as many subagents as the system can take."
	for _, c := range []struct {
		name, action string
		create       func(*App, *bdState, string)
		saveFails    bool
		want         []string
	}{
		{"issue", "issue", (*App).bdCreateIssue, false, []string{"PATCH", "POST issue with " + typed}},
		{"project item", "item", (*App).bdAddItem, false, []string{"PATCH", "POST item with " + typed}},
		{"text not saved", "issue", (*App).bdCreateIssue, true, []string{"PATCH"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Setenv("ALMA_NATIVE_PREFS", filepath.Join(t.TempDir(), "ui-prefs.json"))
			board := bdBoard{ID: "b1"}
			card := bdCard{ID: "c1", BoardID: "b1", Title: "Better graphics", Column: "doing"}
			reqs := make(chan string, 8)
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				switch {
				case r.Method == http.MethodPatch:
					reqs <- "PATCH"
					if c.saveFails {
						w.WriteHeader(http.StatusInternalServerError)
						return
					}
					_ = json.NewDecoder(r.Body).Decode(&card)
				case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cards/c1/"+c.action):
					reqs <- "POST " + c.action + " with " + card.Body
				case strings.HasSuffix(r.URL.Path, "/boards"):
					_ = json.NewEncoder(w).Encode(map[string]any{"boards": []bdBoard{board}})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"board": board, "cards": []bdCard{card}, "card": card})
			}))
			defer srv.Close()
			old := bdRemoteBase
			bdRemoteBase = func(string) string { return srv.URL }
			defer func() { bdRemoteBase = old }()

			posted := make(chan func(), 64)
			a := New()
			defer a.cancel()
			a.post = func(fn func()) { posted <- fn }
			st := a.bdUse("h1")
			a.bdBackend(st)
			st.boards, st.boardID, st.cards = []bdBoard{board}, "b1", []bdCard{card}
			a.bdOpenCard("c1")
			st.detForm.body = typed
			c.create(a, st, "c1")
			for st.acting != "" || st.inflight > 0 {
				select {
				case fn := <-posted:
					fn()
				case <-time.After(5 * time.Second):
					t.Fatal("no answer")
				}
			}
			close(reqs)
			var got []string
			for r := range reqs {
				got = append(got, r)
			}
			if !reflect.DeepEqual(got, c.want) {
				t.Errorf("requests = %q, want %q", got, c.want)
			}
		})
	}
}
