package home

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"garrison/control-plane/internal/kube"
)

// fakeScreens has a VM desk in lab's secret, and answers a screen with
// the namespace and VM it was asked for.
type fakeScreens struct{ opened, done []string }

func (f *fakeScreens) VMs(context.Context) ([]kube.VM, error) {
	return []kube.VM{{Namespace: "app-secret", Name: "desk", Status: "Running", Ready: true}, {Namespace: "app-grafana", Name: "odd"}}, nil
}

func (f *fakeScreens) Screen(ns, vm string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.opened = append(f.opened, ns+"/"+vm)
		w.WriteHeader(http.StatusSwitchingProtocols)
	})
}

func (f *fakeScreens) Console(ns, vm string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.opened = append(f.opened, "console "+ns+"/"+vm)
		w.WriteHeader(http.StatusSwitchingProtocols)
	})
}

func (f *fakeScreens) VMAction(_ context.Context, ns, vm, action, by string, _ time.Time) error {
	f.done = append(f.done, by+" "+action+" "+ns+"/"+vm)
	return nil
}

// The apps list their VMs, and the people of the unit and root admins may
// open their screens, from Garrison's front end, as a WebSocket; nobody
// else, and never a VM of the platform's namespace.
func TestAVMsScreen(t *testing.T) {
	s := appsServer()
	f := &fakeScreens{}
	s.Screens = f
	h := s.APIHandler("https://app.garrison.home.test")
	var apps []appView
	json.Unmarshal(apiGet(h, "erin", "/v1/apps").Body.Bytes(), &apps)
	for _, a := range apps {
		switch a.App {
		case "secret":
			if len(a.VMs) != 1 || a.VMs[0].Name != "desk" || a.VMs[0].Status != "Running" || !a.Screen {
				t.Errorf("lab's secret: %+v", a)
			}
		case "grafana":
			if len(a.VMs) != 0 || a.Screen {
				t.Errorf("the platform's app lists VMs: %+v", a)
			}
		}
	}
	ws := []string{"Origin", "https://app.garrison.home.test", "Upgrade", "websocket", "Connection", "Upgrade"}
	if w := apiGet(h, "erin", "/v1/apps/lab/secret/vms/desk/screen", ws...); w.Code != http.StatusSwitchingProtocols || len(f.opened) != 1 || f.opened[0] != "app-secret/desk" {
		t.Errorf("erin's screen: %d %s %v", w.Code, w.Body, f.opened)
	}
	if w := apiGet(h, "root", "/v1/apps/lab/secret/vms/desk/screen", ws...); w.Code != http.StatusSwitchingProtocols {
		t.Errorf("a root admin's: %d", w.Code)
	}
	for _, c := range []struct{ who, path string }{
		{"dave", "/v1/apps/todo/todo/vms/desk/screen"},       // reads todo's config, is no person of it
		{"frank", "/v1/apps/lab/secret/vms/desk/screen"},     // not of lab
		{"erin", "/v1/apps/lab/other/vms/desk/screen"},       // no such environment
		{"root", "/v1/apps/garrison/grafana/vms/odd/screen"}, // the platform's
		{"erin", "/v1/apps/lab/secret/vms/Desk/screen"},      // no VM's name
	} {
		if w := apiGet(h, c.who, c.path, ws...); w.Code != http.StatusNotFound {
			t.Errorf("%s %s: %d", c.who, c.path, w.Code)
		}
	}
	if w := apiGet(h, "erin", "/v1/apps/lab/secret/vms/desk/screen", "Origin", "https://evil.test", "Upgrade", "websocket"); w.Code != http.StatusForbidden {
		t.Errorf("from another site: %d", w.Code)
	}
	if w := apiGet(h, "erin", "/v1/apps/lab/secret/vms/desk/screen", "Origin", "https://app.garrison.home.test"); w.Code != http.StatusBadRequest {
		t.Errorf("not a WebSocket: %d", w.Code)
	}
	if len(f.opened) != 2 {
		t.Errorf("screens opened: %v", f.opened)
	}
	if w := apiGet(h, "erin", "/v1/apps/lab/secret/vms/desk/console", ws...); w.Code != http.StatusSwitchingProtocols || f.opened[len(f.opened)-1] != "console app-secret/desk" {
		t.Errorf("erin's console: %d %v", w.Code, f.opened)
	}
	if w := apiGet(h, "frank", "/v1/apps/lab/secret/vms/desk/console", ws...); w.Code != http.StatusNotFound {
		t.Errorf("frank's console: %d", w.Code)
	}
}

// The people of the unit and root admins start, stop and restart its VMs;
// nobody else, nothing else.
func TestVMActions(t *testing.T) {
	s := appsServer()
	f := &fakeScreens{}
	s.Screens = f
	h := s.APIHandler("https://app.garrison.home.test")
	for _, c := range []struct {
		who, path string
		code      int
	}{
		{"erin", "/v1/apps/lab/secret/vms/desk/stop", http.StatusOK},
		{"root", "/v1/apps/lab/secret/vms/desk/start", http.StatusOK},
		{"erin", "/v1/apps/lab/secret/vms/desk/restart", http.StatusOK},
		{"erin", "/v1/apps/lab/secret/vms/desk/delete", http.StatusNotFound},
		{"frank", "/v1/apps/lab/secret/vms/desk/stop", http.StatusNotFound},
		{"dave", "/v1/apps/todo/todo/vms/desk/stop", http.StatusNotFound},
		{"root", "/v1/apps/garrison/grafana/vms/odd/stop", http.StatusNotFound},
	} {
		w := apiDo(h, "POST", c.who, c.path)
		if w.Code != c.code {
			t.Errorf("%s %s: %d %s", c.who, c.path, w.Code, w.Body)
		}
		if c.code == http.StatusOK && strings.HasSuffix(c.path, "/stop") && !strings.Contains(w.Body.String(), "stays stopped") {
			t.Errorf("stop says: %s", w.Body)
		}
	}
	if strings.Join(f.done, "; ") != "erin stop app-secret/desk; root start app-secret/desk; erin restart app-secret/desk" {
		t.Errorf("done: %v", f.done)
	}
}
