package home

import (
	"context"
	"log"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"garrison/control-plane/internal/agents"
	"garrison/control-plane/internal/events"
	"garrison/control-plane/internal/kube"
	"garrison/control-plane/internal/render"
)

// Screens are the apps' VMs (KubeVirt): their state for the apps list, and
// their screens, which the API passes on to the browser. kube.Client's.
type Screens interface {
	VMs(ctx context.Context) ([]kube.VM, error)
	Screen(ns, vm string) http.Handler
	Console(ns, vm string) http.Handler
	VMAction(ctx context.Context, ns, vm, action, by string, now time.Time) error
}

// MaySeeScreen says whether the person may use a unit's VMs' screens: a
// person of the unit, or a root admin, as for its snapshots. A screen is
// the machine's keyboard: someone who only reads the unit's config may not.
func MaySeeScreen(v events.Visibility, unit string) bool {
	return unit != agents.PlatformUnit && (v.All || v.Members[unit])
}

// withVMs adds the VMs of each environment to the apps, by namespace.
func (s *Server) withVMs(ctx context.Context, views []appView, v events.Visibility) {
	if s.Screens == nil {
		return
	}
	vms, err := s.Screens.VMs(ctx)
	if err != nil {
		log.Printf("home: VMs: %v", err)
		return
	}
	byNS := map[string][]kube.VM{}
	for _, vm := range vms {
		byNS[vm.Namespace] = append(byNS[vm.Namespace], vm)
	}
	for i := range views {
		if views[i].Unit == agents.PlatformUnit {
			continue
		}
		views[i].VMs = byNS[render.NamespaceOf(views[i].Stack)]
		views[i].Screen = len(views[i].VMs) > 0 && MaySeeScreen(v, views[i].Unit)
	}
}

var vmName = regexp.MustCompile(`^[a-z]([a-z0-9-]{0,61}[a-z0-9])?$`)

// vmOf is the namespace of the VM the request names, for a person who may
// use it (MaySeeScreen); it answers 404 itself otherwise.
func (s *Server) vmOf(w http.ResponseWriter, r *http.Request, v events.Visibility) (ns, name string, ok bool) {
	unit, stack, name := r.PathValue("unit"), r.PathValue("stack"), r.PathValue("vm")
	if !MaySeeScreen(v, unit) || !vmName.MatchString(name) {
		apiError(w, http.StatusNotFound, "no such VM")
		return "", "", false
	}
	apps, err := s.Apps.Apps(r.Context())
	if err != nil {
		apiError(w, http.StatusServiceUnavailable, "the apps cannot be read right now")
		return "", "", false
	}
	for _, a := range apps {
		if a.Unit == unit && a.Stack == stack {
			return render.NamespaceOf(a.Stack), name, true
		}
	}
	apiError(w, http.StatusNotFound, "no such VM")
	return "", "", false
}

// webSocketFromApp checks that the request is a WebSocket from Garrison's
// front end (a page of another site would act for the person, as the
// browser sends their sign-in along), answering otherwise.
func (s *Server) webSocketFromApp(w http.ResponseWriter, r *http.Request, what string) bool {
	if o := r.Header.Get("Origin"); o != "https://app.garrison."+s.Domain {
		apiError(w, http.StatusForbidden, "only Garrison's own front end opens a VM's "+what)
		return false
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		apiError(w, http.StatusBadRequest, "a VM's "+what+" is a WebSocket (subprotocol plain.kubevirt.io)")
		return false
	}
	return true
}

// apiVMScreen passes the browser's WebSocket on to the VM's screen: for the
// unit's people, from Garrison's front end only.
func (s *Server) apiVMScreen(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if !s.webSocketFromApp(w, r, "screen") {
		return
	}
	if ns, name, ok := s.vmOf(w, r, v); ok {
		log.Printf("home: %s opens the screen of %s in %s", v.Person, name, ns)
		s.Screens.Screen(ns, name).ServeHTTP(w, r)
	}
}

// apiVMConsole passes the browser's WebSocket on to the VM's serial
// console, as apiVMScreen does its screen.
func (s *Server) apiVMConsole(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	if !s.webSocketFromApp(w, r, "console") {
		return
	}
	if ns, name, ok := s.vmOf(w, r, v); ok {
		log.Printf("home: %s opens the console of %s in %s", v.Person, name, ns)
		s.Screens.Console(ns, name).ServeHTTP(w, r)
	}
}

// apiVMAction starts, stops or restarts a VM, for the unit's people and
// root admins. A VM stopped so stays stopped across deploys until started
// (kube.StoppedAnnotation).
func (s *Server) apiVMAction(w http.ResponseWriter, r *http.Request, v events.Visibility) {
	action := r.PathValue("action")
	if !slices.Contains(kube.VMActions, action) {
		apiError(w, http.StatusNotFound, "a VM can be started, stopped or restarted")
		return
	}
	ns, name, ok := s.vmOf(w, r, v)
	if !ok {
		return
	}
	if err := s.Screens.VMAction(r.Context(), ns, name, action, v.Person, time.Now()); err != nil {
		log.Printf("home: %s: %s %s in %s: %v", v.Person, action, name, ns, err)
		apiError(w, http.StatusBadGateway, "KubeVirt did not "+action+" it: "+err.Error())
		return
	}
	log.Printf("home: %s: %s %s in %s", v.Person, action, name, ns)
	verb := map[string]string{"start": "starting", "stop": "stopping", "restart": "restarting"}[action]
	msg := name + " is " + verb + "."
	if action == "stop" {
		msg += " It stays stopped, also across deploys, until someone starts it."
	}
	writeJSON(w, map[string]string{"message": msg})
}
