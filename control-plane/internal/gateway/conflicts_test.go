package gateway

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"garrison/control-plane/internal/events"
)

// Lists merge entry by entry: what head adds and removes, applied to base.
func TestMergeLists(t *testing.T) {
	from := "- name: a\n- name: b\n"
	head := "- name: a\n- name: c\n"            // removed b, added c
	base := "- name: a\n- name: b\n- name: d\n" // another change added d
	out, ok := mergeLists(from, head, base)
	if !ok || out != "- name: a\n- name: d\n- name: c\n" {
		t.Errorf("list: %v %q", ok, out)
	}
	// A new file on both sides (from empty): base's, and head's added.
	if out, ok := mergeLists("", "- name: ours\n", "- name: theirs\n"); !ok || out != "- name: theirs\n- name: ours\n" {
		t.Errorf("new on both: %v %q", ok, out)
	}
	// A map of lists, as members.yaml.
	out, ok = mergeLists("admins: [alice]\nmembers: [bob]\n", "admins: [alice]\nmembers: [bob, carol]\n", "admins: [alice, dave]\nmembers: [bob]\n")
	if !ok || out != "admins:\n    - alice\n    - dave\nmembers:\n    - bob\n    - carol\n" {
		t.Errorf("map of lists: %v %q", ok, out)
	}
	// A value both changed, each its own way: no merge.
	if _, ok := mergeLists("default: a\n", "default: b\n", "default: c\n"); ok {
		t.Error("a value changed on both sides merged")
	}
}

// A config change already on main is closed; one conflicting in its lists
// is made again on main by its author, and the old one closed.
func TestConflictsAreRepaired(t *testing.T) {
	files := map[string]map[string]string{ // ref -> path -> content
		"start": {"routines.yaml": "- name: daily\n"},
		"main":  {"routines.yaml": "- name: daily\n- name: weekly\n", "grants.yaml": "- agent: coder\n"},
		"h11":   {"routines.yaml": "- name: daily\n- name: weekly\n", "grants.yaml": "- agent: coder\n"}, // all on main already
		"h12":   {"routines.yaml": "- name: daily\n- name: topics\n"},                                    // conflicts: both added
	}
	var closed, made []string
	var feed events.Memory
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/api/v1")
		switch {
		case p == "/repos/todo/config/pulls/11/files":
			io.WriteString(w, `[{"filename":"routines.yaml"},{"filename":"grants.yaml"}]`)
		case p == "/repos/todo/config/pulls/12/files":
			io.WriteString(w, `[{"filename":"routines.yaml"}]`)
		case strings.HasPrefix(p, "/repos/todo/config/raw/"):
			c, ok := files[r.URL.Query().Get("ref")][strings.TrimPrefix(p, "/repos/todo/config/raw/")]
			if !ok {
				http.NotFound(w, r)
				return
			}
			io.WriteString(w, c)
		case strings.HasSuffix(p, "/comments"):
			io.WriteString(w, "{}")
		case r.Method == http.MethodPatch && strings.HasPrefix(p, "/repos/todo/config/pulls/"):
			closed = append(closed, p)
			io.WriteString(w, "{}")
		case p == "/repos/todo/config/contents/routines.yaml":
			io.WriteString(w, `{"sha":"s1"}`)
		case p == "/repos/todo/config/contents" && r.Method == http.MethodPost:
			var body struct {
				NewBranch string `json:"new_branch"`
				Files     []struct{ Path, Content string }
			}
			json.NewDecoder(r.Body).Decode(&body)
			for _, f := range body.Files {
				c, _ := base64.StdEncoding.DecodeString(f.Content)
				made = append(made, r.Header.Get("Sudo")+" "+body.NewBranch+" "+f.Path+": "+string(c))
			}
			io.WriteString(w, "{}")
		case p == "/repos/todo/config/pulls" && r.Method == http.MethodPost:
			io.WriteString(w, `{"number":13,"html_url":"https://git.example.com/todo/config/pulls/13"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	m := &Members{Gitea: &Gitea{URL: srv.URL, User: "admin", Password: "pw"}, Events: &feed}
	ctx := context.Background()
	m.handleConflict(ctx, "todo", "config", "todo/config#11", conflictPR{Number: 11, Title: "Routine weekly", Author: "alice",
		Head: "change/alice-11", HeadSHA: "h11", Base: "main", BaseSHA: "main", MergeBase: "start"})
	m.handleConflict(ctx, "todo", "config", "todo/config#12", conflictPR{Number: 12, Title: "Routine topics", Author: "alice",
		Head: "change/alice-12", HeadSHA: "h12", Base: "main", BaseSHA: "main", MergeBase: "start"})
	if strings.Join(closed, " ") != "/repos/todo/config/pulls/11 /repos/todo/config/pulls/12" {
		t.Errorf("closed %v", closed)
	}
	if len(made) != 1 || made[0] != "alice change/alice-12-up routines.yaml: - name: daily\n- name: weekly\n- name: topics\n" {
		t.Errorf("made again: %q", made)
	}
	var titles []string
	for _, e := range feed.All() {
		titles = append(titles, e.Kind+" "+e.Status+": "+e.Title)
	}
	if strings.Join(titles, "\n") != "conflict ok: closed todo/config#11: its change is already on main\nconflict ok: replaced todo/config#12 by todo/config#13, made again on main" {
		t.Errorf("feed:\n%s", strings.Join(titles, "\n"))
	}
}

// A change that another merged meanwhile does not conflict, but has
// nothing left to do: it is closed, saying so.
func TestTheSameChangeIsClosed(t *testing.T) {
	var closed []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/api/v1")
		switch {
		case p == "/repos/todo/config/pulls/14/files":
			io.WriteString(w, `[{"filename":"publishes.yaml"}]`)
		case p == "/repos/todo/config/pulls/15/files":
			io.WriteString(w, `[{"filename":"publishes.yaml"}]`)
		case p == "/repos/todo/config/raw/publishes.yaml":
			if r.URL.Query().Get("ref") == "h15" {
				io.WriteString(w, "- releases: two\n")
				return
			}
			io.WriteString(w, "- releases: one\n") // main, and #14's head
		case strings.HasSuffix(p, "/comments"):
			io.WriteString(w, "{}")
		case r.Method == http.MethodPatch:
			closed = append(closed, p)
			io.WriteString(w, "{}")
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	m := &Members{Gitea: &Gitea{URL: srv.URL, User: "admin", Password: "pw"}}
	ctx := context.Background()
	if done, err := m.closeIfDone(ctx, "todo", "config", conflictPR{Number: 14, HeadSHA: "h14", BaseSHA: "main", Base: "main"}); err != nil || !strings.Contains(done, "already on main") {
		t.Errorf("#14: %q %v", done, err)
	}
	if done, err := m.closeIfDone(ctx, "todo", "config", conflictPR{Number: 15, HeadSHA: "h15", BaseSHA: "main", Base: "main"}); err != nil || done != "" {
		t.Errorf("#15 has its own change: %q %v", done, err)
	}
	if strings.Join(closed, " ") != "/repos/todo/config/pulls/14" {
		t.Errorf("closed %v", closed)
	}
}

// A pull request Gitea merged without recording it (its head is on main,
// merge_base is the head) is marked merged; where Gitea refuses that, it
// is closed, saying so.
func TestALandedPullRequestIsFinished(t *testing.T) {
	for _, manual := range []bool{true, false} {
		var did []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := strings.TrimPrefix(r.URL.Path, "/api/v1")
			body, _ := io.ReadAll(r.Body)
			switch {
			case p == "/orgs/lab/repos":
				io.WriteString(w, `[{"name":"config"}]`)
			case p == "/repos/lab/config/pulls" && r.Method == http.MethodGet:
				io.WriteString(w, `[{"number":1,"merge_base":"h1","mergeable":true,"user":{"login":"alice"},"base":{"ref":"main","sha":"m2"},"head":{"ref":"change/alice-1","sha":"h1"}}]`)
			case p == "/repos/lab/config/pulls/1" && r.Method == http.MethodGet:
				io.WriteString(w, `{"state":"open","merged":false,"merge_base":"h1","head":{"sha":"h1"},"base":{"ref":"main","sha":"m2"}}`)
			case p == "/repos/lab/config/pulls/1/merge":
				did = append(did, "merge "+string(body))
				if !manual {
					w.WriteHeader(http.StatusMethodNotAllowed)
					io.WriteString(w, `{"message":"manual merge is not allowed"}`)
					return
				}
				io.WriteString(w, "{}")
			case strings.HasSuffix(p, "/comments"):
				did = append(did, "comment")
				io.WriteString(w, "{}")
			case r.Method == http.MethodPatch:
				did = append(did, "close")
				io.WriteString(w, "{}")
			default:
				http.NotFound(w, r)
			}
		}))
		m := &Members{Gitea: &Gitea{URL: srv.URL, User: "admin", Password: "pw"}}
		for range 2 { // the second time, nothing new
			if err := m.keepCurrent(context.Background(), "lab"); err != nil {
				t.Fatal(err)
			}
		}
		want := `merge {"Do":"manually-merged","merge_commit_id":"m2"}`
		if !manual {
			want += ",comment,close"
		}
		if strings.Join(did, ",") != want {
			t.Errorf("manual merge allowed %v: %v", manual, did)
		}
		srv.Close()
	}
}
