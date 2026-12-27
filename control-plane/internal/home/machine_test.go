package home

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/gitops"
	"garrison/control-plane/internal/machineos"
)

type fakeMachine struct {
	rep     gitops.MachineReport
	version string
	at      time.Time
}

func (f *fakeMachine) Report(context.Context) (gitops.MachineReport, error) { return f.rep, nil }
func (f *fakeMachine) Propose(_ context.Context, person, version string, at time.Time) (int, error) {
	f.version, f.at = person+" "+version, at
	return 7, nil
}

// The machine's system is the root admins': others neither see nor update
// it, and only a version that is offered is proposed.
func TestMachine(t *testing.T) {
	f := &fakeMachine{rep: gitops.MachineReport{Name: "catterick", Talos: "v1.15.0", Offers: []machineos.Release{{Version: "v1.15.1"}}}}
	s := traceServer()
	s.Machine = f
	h := s.APIHandler("https://app.garrison.home.test")
	if w := apiGet(h, "alice", "/v1/machine"); w.Code != 200 || !strings.Contains(w.Body.String(), `"v1.15.1"`) {
		t.Errorf("alice sees %d %s", w.Code, w.Body)
	}
	if w := apiGet(h, "dave", "/v1/machine"); w.Code != http.StatusForbidden {
		t.Errorf("dave sees %d %s", w.Code, w.Body)
	}
	post := func(who, body string) *httptest.ResponseRecorder {
		return apiSend(h, "POST", who, "/v1/machine/update", body)
	}
	if w := post("dave", `{"version":"v1.15.1"}`); w.Code != http.StatusForbidden || f.version != "" {
		t.Errorf("dave: %d, proposed %q", w.Code, f.version)
	}
	if w := post("alice", `{"version":"v1.14.0"}`); w.Code != http.StatusBadRequest || f.version != "" {
		t.Errorf("a version not offered: %d, proposed %q", w.Code, f.version)
	}
	if w := post("alice", `{"version":"v1.15.1"}`); w.Code != 200 || !strings.Contains(w.Body.String(), "7") || f.version != "alice v1.15.1" || time.Since(f.at) > time.Minute {
		t.Errorf("alice: %d %s, proposed %q at %s", w.Code, w.Body, f.version, f.at)
	}
	f.rep.Update = &machineos.Update{Phase: machineos.Trying}
	if w := post("alice", `{"version":"v1.15.1"}`); w.Code != http.StatusConflict {
		t.Errorf("while one goes on: %d", w.Code)
	}
}
