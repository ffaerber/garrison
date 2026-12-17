package home

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"garrison/control-plane/internal/gitserver"
)

type fakeBuilds struct{ log string }

func (f fakeBuilds) ChangeBuilds(_ context.Context, person, ns, repo string, n int) ([]gitserver.Build, error) {
	if person != "alice" {
		return nil, &gitserver.Error{Status: 404, Message: "no such change"}
	}
	return []gitserver.Build{{ID: 7, SHA: "abc", State: "failure", Steps: []gitserver.BuildStep{{Name: "Test", State: "failure"}}}}, nil
}

func (f fakeBuilds) BuildWithLog(_ context.Context, person, ns, repo string, id int64) (*gitserver.Build, string, error) {
	if person != "alice" || id != 7 {
		return nil, "", &gitserver.Error{Status: 404, Message: "no such build"}
	}
	return &gitserver.Build{ID: 7, SHA: "abc", State: "failure"}, f.log, nil
}

// A change's builds and one build with its log, as the person may see
// them; a long log is cut to its end, where it failed.
func TestBuildsInTheAPI(t *testing.T) {
	s, _ := server()
	s.Builds = fakeBuilds{log: strings.Repeat("x", maxLog) + "FAIL: TestColour\n"}
	h := s.APIHandler("https://app.home.test")

	var list []buildJSON
	w := apiGet(h, "alice", "/v1/changes/todo/app/3/builds")
	if json.Unmarshal(w.Body.Bytes(), &list); w.Code != 200 || len(list) != 1 || list[0].Steps[0].Name != "Test" || list[0].Log != "" {
		t.Errorf("builds: %d %s", w.Code, w.Body)
	}
	var b buildJSON
	w = apiGet(h, "alice", "/v1/builds/todo/app/7")
	if json.Unmarshal(w.Body.Bytes(), &b); w.Code != 200 || !b.Cut || len(b.Log) != maxLog || !strings.HasSuffix(b.Log, "FAIL: TestColour\n") {
		t.Errorf("build: %d %v %d", w.Code, b.Cut, len(b.Log))
	}
	if w = apiGet(h, "bob", "/v1/builds/todo/app/7"); w.Code != 404 {
		t.Errorf("bob: %d %s", w.Code, w.Body)
	}
}
