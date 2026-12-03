package gateway

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"garrison/control-plane/internal/agents"
)

// The approval check, where agents decide: what does not stay with people
// needs no approval; members, the switch and data do; giving the decision
// back to people never needs one. Where people decide, nothing changes.
func TestTheCheckWhereAgentsDecide(t *testing.T) {
	decide := agents.DecideAgents
	files := map[int]string{1: "stacks/news.yaml", 2: "members.yaml", 3: "autonomy.yaml", 4: "restores/r.yaml", 5: "autonomy.yaml"}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		p := strings.TrimPrefix(r.URL.Path, "/api/v1")
		var n int
		switch {
		case p == "/repos/lab/config/raw/autonomy.yaml" && r.URL.Query().Get("ref") == "main":
			io.WriteString(w, agents.AutonomyText(decide))
		case p == "/repos/lab/config/raw/autonomy.yaml" && r.URL.Query().Get("ref") == "h3":
			io.WriteString(w, agents.AutonomyText(agents.DecidePeople))
		case p == "/repos/lab/config/raw/autonomy.yaml" && r.URL.Query().Get("ref") == "h5":
			io.WriteString(w, agents.AutonomyText(agents.DecideAgents))
		case sscan(p, "/repos/lab/config/pulls/%d/files", &n):
			io.WriteString(w, `[{"filename":"`+files[n]+`"}]`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	g := &Gitea{URL: srv.URL, User: "admin", Password: "pw"}
	ctx := context.Background()
	for n, want := range map[int]bool{1: true, 2: false, 3: true, 4: false, 5: false} {
		head := map[int]string{3: "h3", 5: "h5"}[n]
		if ok, why, err := g.agentsDecide(ctx, "lab", n, head); err != nil || ok != want {
			t.Errorf("#%d (%s): %v %q %v", n, files[n], ok, why, err)
		}
	}
	decide = agents.DecidePeople
	if ok, _, err := g.agentsDecide(ctx, "lab", 1, ""); err != nil || ok {
		t.Errorf("people decide, and a stack passed without approval: %v", err)
	}
}
