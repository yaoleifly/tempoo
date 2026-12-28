package app

import (
	"encoding/json/v2"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/egoist/mygo/ui"

	"github.com/yetone/alma/desktop-native/internal/api"
	"github.com/yetone/alma/desktop-native/internal/theme"
)

// A commit whose push failed was pushed from a terminal: nothing is left to
// retry.
func TestGitPanelPushedElsewhere(t *testing.T) {
	var ahead atomic.Int32
	ahead.Store(1)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprintf(w, `{"isGitRepo":true,"branch":"topic","upstream":"origin/topic","ahead":%d}`, ahead.Load())
	}))
	defer srv.Close()
	a := New()
	defer a.Close()
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	s := a.artS()
	s.wsID, s.gitp.ws, s.gitp.lastBranch = "w", "w", "topic"
	refresh := func() {
		t.Helper()
		a.artGRefresh(s, false)
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("no status")
		}
	}
	s.gitp.unpushed = &artGUnpushed{branch: "topic"}
	refresh()
	if s.gitp.unpushed == nil {
		t.Error("dropped while the commit is still ahead")
	}
	ahead.Store(0)
	refresh()
	if s.gitp.unpushed != nil {
		t.Error("still asks to retry a push that is done")
	}
}

// Only a push or a checkout ends the retry of a failed push. The responses are
// what both servers send.
func TestGitPanelRetrySurvivesFailedStatus(t *testing.T) {
	fxWithLang(t, "en")
	const (
		failed   = `{"isGitRepo":true,"branch":null,"upstream":null,"ahead":0,"behind":0,"staged":[],"unstaged":[],"conflicted":[]}`
		noAnswer = `{"isGitRepo":false,"branch":null,"upstream":null,"ahead":0,"behind":0,"staged":[],"unstaged":[],"conflicted":[]}`
		pruned   = `{"isGitRepo":true,"branch":"topic","upstream":null,"ahead":0,"behind":0,"staged":[],"unstaged":[],"conflicted":[]}`
		pushed   = `{"isGitRepo":true,"branch":"topic","upstream":"origin/topic","ahead":0,"behind":0,"staged":[],"unstaged":[],"conflicted":[]}`
		other    = `{"isGitRepo":true,"branch":"other","upstream":null,"ahead":0,"behind":0,"staged":[],"unstaged":[],"conflicted":[]}`
	)
	var status atomic.Value
	var pushes atomic.Int32
	status.Store(pruned)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/workspaces/w/git/push" {
			pushes.Add(1)
		}
		io.WriteString(w, status.Load().(string))
	}))
	defer srv.Close()
	a := New()
	defer a.Close()
	posted := make(chan func(), 16)
	a.post = func(fn func()) { posted <- fn }
	a.client = api.NewClient(srv.URL)
	s := a.artS()
	s.wsID, s.gitp.ws = "w", "w"
	finish := func() {
		t.Helper()
		select {
		case fn := <-posted:
			fn()
		case <-time.After(5 * time.Second):
			t.Fatal("no response")
		}
	}
	poll := func(body string) {
		t.Helper()
		status.Store(body)
		a.artGRefresh(s, false)
		finish()
	}
	poll(pruned)
	tt := ui.NewTester(func(c *ui.Context) {
		ui.Column(c).FillWidth().FillHeight().Children(func() { a.artGMain(c, theme.Light(), s) })
	}, 360, 740)
	want := func(when string, retry bool) {
		t.Helper()
		tt.Frame()
		if tt.HasText("Retry push") != retry {
			t.Errorf("%s: %q", when, tt.Texts())
		}
	}
	s.gitp.unpushed = &artGUnpushed{branch: "topic", reason: artGPushFailed}
	poll(pruned)
	want("upstream pruned", true)
	poll(failed)
	want("status failed", true)
	poll(noAnswer)
	poll(pruned)
	want("folder was out of reach for one poll", true)

	status.Store(failed)
	tt.Frame()
	if err := tt.Click("Retry push"); err != nil {
		t.Fatal(err)
	}
	finish()
	want("branch not read before the retry", true)
	if !tt.HasText("Failed to load git status") || pushes.Load() != 0 {
		t.Errorf("%d pushes without knowing the branch, %q", pushes.Load(), tt.Texts())
	}

	poll(pushed)
	want("pushed from a terminal", false)
	a.artGRefresh(s, false)
	s.gitp.unpushed = &artGUnpushed{branch: "topic", reason: artGPushFailed}
	finish()
	want("status asked for before the commit", true)
	poll(other)
	poll(pruned)
	want("back from another branch", false)
}

func TestGitPanelCommit(t *testing.T) {
	fxWithLang(t, "en")
	const (
		failed = "Committed locally. Push failed."
		check  = "Committed locally. Check the branch before pushing."
	)
	for _, tc := range []struct {
		name, response, notice string
		retry                  bool
	}{
		{"old server or disabled", `{"hash":"123"}`, "", false},
		{"already pushed", `{"pushed":true}`, "", false},
		{"no remote", `{"pushed":false}`, "Committed locally. Add a Git remote before pushing.", true},
		{"rejected", `{"pushed":false,"pushError":"The commit was saved locally. Push failed."}`, failed, true},
		{"changed before retry", `{"pushError":"non-fast-forward"}`, failed, true},
		{"post-commit checkout", `{"pushed":false,"pushError":"No branch is checked out or the branch changed during the commit."}`, check, false},
		{"read failed", `{"error":"The commit was saved locally, but Git could not read it back."}`, "Committed locally. Check Git history before pushing.", false},
		{"commit failed", `{"error":"index locked"}`, "index locked", false},
		{"workspace changed", `{"pushed":false}`, "", false},
		{"branch changed", `{"pushed":false}`, check, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var commits, pushes atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var body map[string]any
				if r.Method == http.MethodPost {
					if err := json.UnmarshalRead(r.Body, &body); err != nil {
						t.Error(err)
					}
				}
				switch r.Method + " " + r.URL.Path {
				case "POST /api/workspaces/w/git/commit":
					commits.Add(1)
					if body["message"] != "changes" || body["usePushAfterCommitSetting"] != true {
						t.Errorf("desktop commit must opt in to the stored preference: %v", body)
					}
					if tc.name == "commit failed" || tc.name == "read failed" {
						w.WriteHeader(http.StatusInternalServerError)
					}
					io.WriteString(w, tc.response)
				case "GET /api/workspaces/w/git/status":
					if tc.name == "changed before retry" {
						io.WriteString(w, `{"isGitRepo":true,"branch":"other"}`)
					} else {
						io.WriteString(w, `{"isGitRepo":true,"branch":"topic"}`)
					}
				case "POST /api/workspaces/w/git/push":
					if len(body) != 1 || body["setUpstream"] != true {
						t.Errorf("push must use server defaults without force: %v", body)
					}
					if pushes.Add(1) == 1 && tc.name == "rejected" {
						http.Error(w, "still rejected", http.StatusConflict)
					}
				default:
					t.Errorf("unexpected request: %s %s", r.Method, r.URL.Path)
				}
			}))
			defer srv.Close()
			a := New()
			posted := make(chan func(), 16)
			a.post = func(fn func()) { posted <- fn }
			a.client = api.NewClient(srv.URL)
			s := a.artS()
			s.wsID, s.gitp.ws = "w", "w"
			s.gitp.status = &api.ArtGitStatus{IsGitRepo: true, Branch: new("topic"), Staged: []api.ArtGitChange{{Path: "file", Status: "M"}}}
			s.gitp.msg = "changes"
			tt := ui.NewTester(func(c *ui.Context) {
				ui.Column(c).FillWidth().FillHeight().Children(func() { a.artGMain(c, theme.Light(), s) })
			}, 360, 740)
			click := func(label string) {
				t.Helper()
				if err := tt.Click(label); err != nil {
					t.Fatalf("%v: %q", err, tt.Texts())
				}
			}
			// Hold the response off the UI thread until the repeat clicks arrive.
			finish := func() {
				t.Helper()
				select {
				case fn := <-posted:
					fn()
					tt.Frame()
				case <-time.After(5 * time.Second):
					t.Fatalf("no response: %q", tt.Texts())
				}
			}
			tt.Frame()
			click("Commit")
			click("Committing...")
			click("Push and set upstream")
			switch tc.name {
			case "workspace changed":
				s.gitp.leave(a, s)
				s.wsID, s.gitp.ws = "next", "next"
				s.gitp.status = &api.ArtGitStatus{IsGitRepo: true, Branch: new("topic")}
				s.gitp.msg = "new draft"
			case "branch changed":
				s.gitp.status.Branch = new("other")
			}
			finish()
			if commits.Load() != 1 || pushes.Load() != 0 || tt.HasText("Retry push") != tc.retry ||
				(tc.notice != "" && !tt.HasText(tc.notice)) || tt.HasText("The commit was saved locally. Push failed.") {
				t.Fatalf("commits=%d pushes=%d, %q", commits.Load(), pushes.Load(), tt.Texts())
			}
			if tc.name == "workspace changed" {
				if s.gitp.msg != "new draft" {
					t.Fatal("late commit changed the next workspace")
				}
				return
			}
			if tc.name == "commit failed" {
				if s.gitp.msg != "changes" {
					t.Fatal("failed commit lost the draft")
				}
				return
			}
			if s.gitp.msg != "" {
				t.Fatal("successful commit left the message ready to resubmit")
			}
			if !tc.retry {
				if tc.notice != "" {
					click("Push and set upstream")
					finish()
					if pushes.Load() != 1 || tt.HasText(tc.notice) {
						t.Fatalf("pushed %d times, %q", pushes.Load(), tt.Texts())
					}
				}
				return
			}
			if tc.name == "changed before retry" && !tt.HasText("non-fast-forward") {
				t.Fatal("missing push error details")
			}
			click("Retry push")
			click("Retry push")
			click("Push and set upstream")
			finish()
			want := int32(1)
			switch tc.name {
			case "changed before retry":
				want = 0
				if !tt.HasText(check) {
					t.Fatalf("missing checkout warning: %q", tt.Texts())
				}
			case "rejected":
				if !tt.HasText("still rejected") || pushes.Load() != 1 {
					t.Fatalf("retry lost the commit or duplicated the push: %q", tt.Texts())
				}
				click("Push and set upstream")
				finish()
				want = 2
			}
			if commits.Load() != 1 || pushes.Load() != want || tt.HasText("Retry push") || tt.HasText(failed) {
				t.Fatalf("after retry: commits=%d pushes=%d, %q", commits.Load(), pushes.Load(), tt.Texts())
			}
		})
	}
}
