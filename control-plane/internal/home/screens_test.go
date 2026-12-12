package home

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"

	"garrison/control-plane/internal/kube"
)

// fakeScreens has a VM desk in lab's secret, and answers a screen with
// the namespace and VM it was asked for.
type fakeScreens struct{ opened []string }

func (f *fakeScreens) VMs(context.Context) ([]kube.VM, error) {
	return []kube.VM{{Namespace: "app-secret", Name: "desk", Status: "Running", Ready: true}, {Namespace: "app-grafana", Name: "odd"}}, nil
}

func (f *fakeScreens) Screen(ns, vm string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.opened = append(f.opened, ns+"/"+vm)
		w.WriteHeader(http.StatusSwitchingProtocols)
	})
}

// The apps list their VMs, and the people of the unit and root admins may
// open their screens, from Garrison's front end, as a WebSocket; nobody
// else, and never a VM of the platform's namespace.
func TestAVMsScreen(t *testing.T) {
	s := appsServer()
	f := &fakeScreens{}
	s.Screens = f
	h := s.APIHandler("https://app.home.test")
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
	ws := []string{"Origin", "https://app.home.test", "Upgrade", "websocket", "Connection", "Upgrade"}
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
	if w := apiGet(h, "erin", "/v1/apps/lab/secret/vms/desk/screen", "Origin", "https://app.home.test"); w.Code != http.StatusBadRequest {
		t.Errorf("not a WebSocket: %d", w.Code)
	}
	if len(f.opened) != 2 {
		t.Errorf("screens opened: %v", f.opened)
	}
}
