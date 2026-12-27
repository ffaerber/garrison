package home

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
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

func (f fakeBuilds) BuildStream(_ context.Context, person, ns, repo string, id, from int64) (io.ReadCloser, error) {
	if person != "alice" || id != 7 {
		return nil, &gitserver.Error{Status: 404, Message: "no such build"}
	}
	return io.NopCloser(strings.NewReader(fmt.Sprintf("id: %d\nevent: log\ndata: \"more\\n\"\n\nevent: end\ndata: {}\n\n", from+5))), nil
}

// A change's builds and one build with its log, as the person may see
// them; a long log is cut to its end, where it failed.
func TestBuildsInTheAPI(t *testing.T) {
	s, _ := server()
	s.Builds = fakeBuilds{log: strings.Repeat("x", maxLog) + "FAIL: TestColour\n"}
	h := s.APIHandler("https://app.garrison.home.test")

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
	if b.Size != maxLog+len("FAIL: TestColour\n") {
		t.Errorf("log_size %d", b.Size)
	}
	if w = apiGet(h, "bob", "/v1/builds/todo/app/7"); w.Code != 404 {
		t.Errorf("bob: %d %s", w.Code, w.Body)
	}
	// Its stream goes on from where the page's log ends.
	w = apiGet(h, "alice", "/v1/builds/todo/app/7/stream?from=100")
	if w.Code != 200 || w.Header().Get("Content-Type") != "text/event-stream" || !strings.Contains(w.Body.String(), "id: 105\nevent: log\n") || !strings.Contains(w.Body.String(), "event: end") {
		t.Errorf("stream: %d %q %s", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	if w = apiGet(h, "bob", "/v1/builds/todo/app/7/stream"); w.Code != 404 {
		t.Errorf("bob's stream: %d %s", w.Code, w.Body)
	}
}
